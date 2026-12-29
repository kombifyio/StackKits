"""Calls to kombify on behalf of the signed-in person."""

import asyncio
import base64
from collections import OrderedDict
from collections.abc import AsyncIterable, AsyncIterator
import json
import logging
from typing import Any
import uuid

import aiohttp

from .auth import KombifyAuth, KombifyError, KombifySignInNeeded, KombifyUnavailable
from .const import API_ORIGIN

_LOGGER = logging.getLogger(__name__)

_TIMEOUT = aiohttp.ClientTimeout(total=30)
# An answer may take as long as the work behind it; it only must not fall silent.
_CONVERSATION_TIMEOUT = aiohttp.ClientTimeout(total=None, sock_connect=15, sock_read=90)
_MAX_ANSWER_BYTES = 2 * 1024 * 1024
_MAX_AUDIO_BYTES = 16 * 1024 * 1024
_REMEMBERED_CONVERSATIONS = 64
# New conversations the Companion gets ready for before one of them has to become a question to it.
_AHEAD_WITHOUT_QUESTION = 3
# The person already ended the connection this home proved to be its own.
_DISCONNECTED = "home_assistant_connection_disconnected"


class KombifyClient:
    """The person's access to kombify."""

    def __init__(self, session: aiohttp.ClientSession, auth: KombifyAuth) -> None:
        """Use the person's sign-in for every call."""
        self._session = session
        self._auth = auth
        self._conversations: OrderedDict[str, str] = OrderedDict()
        self._ahead: OrderedDict[str, str] = OrderedDict()
        self._ahead_left = 0

    async def _async_open(
        self, method: str, path: str, *, body: Any = None, timeout: aiohttp.ClientTimeout = _TIMEOUT, accept: str
    ) -> aiohttp.ClientResponse:
        """Send one signed-in request. A refused access token is replaced once."""
        for attempt in range(2):
            token = await self._auth.async_token()
            try:
                response = await self._session.request(
                    method,
                    f"{API_ORIGIN}{path}",
                    json=body,
                    headers={"Authorization": f"Bearer {token}", "Accept": accept},
                    timeout=timeout,
                    allow_redirects=False,
                )
            except (aiohttp.ClientError, TimeoutError) as err:
                raise KombifyUnavailable("kombify_unreachable") from err
            if response.status != 401:
                return response
            response.release()
            self._auth.invalidate(token)
            if attempt:
                break
        raise KombifySignInNeeded("sign_in_refused", 401)

    async def async_json(
        self, method: str, path: str, body: Any = None, *, limit: int = _MAX_ANSWER_BYTES
    ) -> tuple[int, dict[str, Any]]:
        """Send one JSON request and return its status and answer."""
        response = await self._async_open(method, path, body=body, accept="application/json")
        try:
            raw = bytearray()
            async with response:
                async for chunk in response.content.iter_chunked(65536):
                    raw += chunk
                    if len(raw) > limit:
                        raise KombifyUnavailable("answer_too_large", response.status)
            answer = json.loads(raw) if raw else {}
        except (aiohttp.ClientError, TimeoutError) as err:
            raise KombifyUnavailable("kombify_unreachable") from err
        except ValueError:
            answer = {}
        return response.status, answer if isinstance(answer, dict) else {}

    async def async_connect_home(
        self, resource_id: str, name: str, connection_id: str | None, setup_secret: str
    ) -> dict[str, Any]:
        """Connect this home, or renew its connection. Answers the identity and the runtime credential.

        With `connection_id` kombify only renews that connection: a home the person removed does not come back by itself.
        Without it kombify makes a new connection, or answers again with the one it made for the same `setup_secret`.
        """
        request = {"resourceId": resource_id, "displayName": name[:80], "setupSecret": setup_secret}
        if connection_id:
            request["connectorInstanceId"] = connection_id
        status, body = await self.async_json("POST", "/v1/connectors/home-assistant/instances", request)
        if status != 201:
            raise _refusal(status, body)
        return body

    async def async_disconnect_home(self, connector_instance_id: str, setup_secret: str) -> None:
        """Remove this home from the person's kombify. Returns only when kombify confirmed that this home's connection ended.

        A copy of the home can have the same id. kombify checks `setup_secret` first and changes nothing if it is another one.
        It confirms the same way that the person already disconnected this home in Companion Studio. A disconnect that was
        interrupted, there or here, is taken up again with the key kombify names for it.
        """
        proof = {"setupSecret": setup_secret}
        confirmation: dict[str, Any] | None = None
        ended = False
        for delay in (1, 3, None):
            try:
                if confirmation is None:
                    impact = await self._async_disconnect_impact(connector_instance_id, setup_secret)
                    # Only a disconnect that already ended the connection is offered again.
                    ended = ended or impact.get("resume") is True
                    confirmation = {
                        "previewId": impact.get("previewId"),
                        "impactDigest": impact.get("impactDigest"),
                        "idempotencyKey": impact.get("idempotencyKey") or str(uuid.uuid4()),
                        **proof,
                    }
                status, body = await self.async_json(
                    "DELETE", f"/v1/connectors/home-assistant/instances/{connector_instance_id}", confirmation
                )
                if status == 200:
                    return
                refusal = _refusal(status, body)
            except KombifyError as err:
                refusal = err
            if refusal.code == _DISCONNECTED:
                if confirmation is None:
                    return
                # The person was faster. Ask again whether anything of that disconnect is left to finish.
                confirmation, ended = None, True
            elif refusal.code == "disconnect_propagation_pending":
                ended = True
            elif not isinstance(refusal, KombifyUnavailable):
                break
            if delay is not None:
                await asyncio.sleep(delay)
        if not ended:
            raise refusal
        _LOGGER.warning(
            "kombify ended this home's connection but is not done with what belongs to it (%s)", refusal.code
        )

    async def async_home_disconnected(self, connector_instance_id: str, setup_secret: str) -> bool:
        """Answer whether the person already disconnected this home. Changes nothing for a connected one."""
        try:
            impact = await self._async_disconnect_impact(connector_instance_id, setup_secret)
        except KombifyError as err:
            if err.code == _DISCONNECTED:
                return True
            raise
        return impact.get("resume") is True

    async def _async_disconnect_impact(self, connector_instance_id: str, setup_secret: str) -> dict[str, Any]:
        target = {"kind": "home-assistant-instance", "connectorInstanceId": connector_instance_id}
        status, impact = await self.async_json(
            "POST", "/v1/connectors/disconnect-impact", {"target": target, "setupSecret": setup_secret}
        )
        if status != 200:
            raise _refusal(status, impact)
        return impact

    async def async_transcribe(self, wav: bytes, language: str) -> str:
        """Turn one spoken request into text."""
        status, body = await self.async_json(
            "POST",
            "/v1/speechkit/dictation/transcribe",
            {"audio_base64": base64.b64encode(wav).decode(), "format": "wav", "language": language},
        )
        if status != 200 or not isinstance(body.get("text"), str):
            raise _refusal(status, body)
        return body["text"].strip()

    async def async_synthesize(self, text: str, language: str) -> tuple[str, bytes]:
        """Speak one piece of text. Answers the audio format and the audio."""
        status, body = await self.async_json(
            "POST",
            "/v1/speechkit/tts/synthesize",
            {"text": text, "locale": language, "format": "mp3"},
            limit=_MAX_AUDIO_BYTES,
        )
        if status != 200:
            raise _refusal(status, body)
        try:
            return str(body["format"]), base64.b64decode(body["audio_base64"], validate=True)
        except (KeyError, TypeError, ValueError) as err:
            raise KombifyUnavailable("voice_answer_invalid", status) from err

    async def _async_conversation(self, conversation_id: str, title: str) -> str:
        """Return the person's kombify conversation that belongs to this one in Home Assistant, opening it once."""
        if known := self._conversations.get(conversation_id):
            self._conversations.move_to_end(conversation_id)
            return known
        request: dict[str, Any] = {"title": title[:80], "metadata": {"surface": "home-assistant"}}
        # The id the Companion got ready under. It serves one attempt: refused or lost, the next one opens without it.
        if ahead := self._ahead.pop(conversation_id, None):
            request["id"] = ahead
        status, body = await self.async_json("POST", "/v1/ai/sessions", request)
        if status not in (200, 201) or not isinstance(body.get("id"), str) or not body["id"]:
            raise _refusal(status, body) if status >= 400 else KombifyUnavailable("conversation_invalid", status)
        _remember(self._conversations, conversation_id, body["id"])
        self._ahead_left = _AHEAD_WITHOUT_QUESTION
        return body["id"]

    async def async_warm_up(self, conversation_id: str) -> None:
        """Let the Companion get ready while the person is still speaking.

        Only the id of the conversation goes out, nothing the person says. A new conversation gets its id here and is
        opened under it with the person's sentence, so nothing understood leaves no empty one in the person's list. That
        stops after a few recordings nobody asked the Companion about, because Home Assistant or another assistant answers
        them, until it is asked again. A failure changes nothing, since the request itself meets and reports it.
        """
        try:
            session_id = self._conversations.get(conversation_id)
            body: dict[str, Any] = {}
            if session_id is None:
                if self._ahead_left == 0:
                    await self._auth.async_token()
                    return
                self._ahead_left -= 1
                session_id = self._ahead.get(conversation_id) or str(uuid.uuid4())
                _remember(self._ahead, conversation_id, session_id)
                body["newConversation"] = True
            body |= {"threadId": session_id, "sessionId": session_id}
            await self.async_json("POST", "/ag-ui/workbench-orchestrator/warmup", body)
        except KombifyError as err:
            _LOGGER.debug("The Companion was not warmed up: %s", err.code)

    async def async_converse(self, text: str, conversation_id: str, language: str) -> AsyncIterator[str]:
        """Ask the Companion and stream its answer.

        Only the person's words go out. Which tools the Companion uses is decided by its own equipment in kombify;
        nothing here offers it Home Assistant's, and nothing hands the request back to an Assist pipeline. The run is
        marked as spoken, so the answer is short and has no links or markup that a voice would read out.
        """
        session_id = await self._async_conversation(conversation_id, text)
        run_id = str(uuid.uuid4())
        request = {
            "threadId": session_id,
            "runId": run_id,
            "sessionId": session_id,
            "idempotencyKey": run_id,
            "mode": "live-governed",
            "messages": [{"role": "user", "content": text}],
            "forwardedProps": {
                "surfaceContext": {
                    "version": 2,
                    "surface": "home-assistant",
                    "locale": language,
                    "inputMode": "voice_agent",
                    "scope": {"kind": "none"},
                }
            },
        }
        response = await self._async_open(
            "POST",
            "/ag-ui/workbench-orchestrator/runs",
            body=request,
            timeout=_CONVERSATION_TIMEOUT,
            accept="text/event-stream",
        )
        try:
            async with response:
                if response.status != 200:
                    try:
                        body = await response.json(content_type=None)
                    except (aiohttp.ClientError, TimeoutError, ValueError):
                        body = {}
                    raise _refusal(response.status, body if isinstance(body, dict) else {})
                async for delta in _async_answer(response.content.iter_any()):
                    yield delta
        except KombifyError:
            # The person may have deleted the conversation in kombify: the next request opens a new one.
            self._conversations.pop(conversation_id, None)
            raise

    async def async_report_found(self, catalog_id: str, device_id: str) -> int:
        """Record a device Home Assistant has just found, as a pseudonymous id."""
        body = {"catalog_id": catalog_id, "route": "found", "state": "found", "device_id": device_id}
        return (await self.async_json("POST", "/v1/connect/onboardings", body))[0]

    async def async_known_devices(self) -> set[str]:
        """The devices kombify already has a setup record for."""
        status, body = await self.async_json("GET", "/v1/connect/onboardings")
        if status != 200:
            raise _refusal(status, body)
        rows = body.get("onboardings")
        return {str(row.get("device_id")) for row in rows if isinstance(row, dict)} if isinstance(rows, list) else set()

    async def async_check_in(self, device_id: str, name: str, board: str, version: str) -> int:
        """Report a voice satellite that Home Assistant has set up."""
        body = {
            "schema": "kombify.edge_device.checkin.v1",
            "kind": "home-satellite",
            "board": board,
            "firmware_version": version,
            "display_name": name,
        }
        return (await self.async_json("PUT", f"/v1/connect/edge-devices/{device_id}", body))[0]


def _remember(ids: OrderedDict[str, str], conversation_id: str, session_id: str) -> None:
    """Keep the kombify id of a conversation, and only the most recent ones."""
    ids[conversation_id] = session_id
    ids.move_to_end(conversation_id)
    if len(ids) > _REMEMBERED_CONVERSATIONS:
        ids.popitem(last=False)


def _refusal(status: int, body: dict[str, Any]) -> KombifyError:
    """Name a refusal by kombify's own reason code, never by its content."""
    error = body.get("error")
    code = body.get("reason_code") or body.get("reason") or (error.get("code") if isinstance(error, dict) else error)
    code = code if isinstance(code, str) and code.replace("_", "").isalnum() else f"http_{status}"
    if status in (408, 425, 429) or status >= 500:
        return KombifyUnavailable(code, status)
    return KombifyError(code, status)


async def _async_answer(chunks: AsyncIterable[bytes]) -> AsyncIterator[str]:
    """Read the text of a Companion run."""
    answered = False
    try:
        async for data in _async_events(chunks):
            try:
                event = json.loads(data)
            except ValueError as err:
                raise KombifyUnavailable("answer_invalid") from err
            kind = event.get("type") if isinstance(event, dict) else None
            if kind == "RUN_ERROR":
                raise _refusal(503, {"reason": event.get("code") or "companion_failed"})
            if kind == "RUN_FINISHED":
                if not answered:
                    raise KombifyUnavailable("answer_empty")
                return
            if kind == "TEXT_MESSAGE_START" and answered:
                yield "\n"
            elif kind == "TEXT_MESSAGE_CONTENT" and isinstance(event.get("delta"), str) and event["delta"]:
                answered = True
                yield event["delta"]
    except (aiohttp.ClientError, TimeoutError) as err:
        raise KombifyUnavailable("answer_interrupted") from err
    raise KombifyUnavailable("answer_interrupted")


async def _async_events(chunks: AsyncIterable[bytes]) -> AsyncIterator[str]:
    """Split a server-sent event stream into the data of its events."""
    buffer = b""
    data: list[str] = []
    async for chunk in chunks:
        buffer += chunk
        if len(buffer) > _MAX_ANSWER_BYTES:
            raise KombifyUnavailable("answer_too_large")
        while (end := buffer.find(b"\n")) >= 0:
            line, buffer = buffer[:end].rstrip(b"\r").decode("utf-8", "replace"), buffer[end + 1 :]
            if line.startswith("data:"):
                data.append(line[5:].removeprefix(" "))
            elif not line and data:
                yield "\n".join(data)
                data = []
    if data:
        yield "\n".join(data)
