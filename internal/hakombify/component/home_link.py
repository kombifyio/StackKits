"""The home's outbound connection to kombify.

Home Assistant connects out to kombify; nothing connects in. A request that arrives on the connection is only transport:
before anything is read or switched, kombify is asked again whether exactly this request is still allowed.
"""

import asyncio
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Mapping
from datetime import datetime
from email.utils import parsedate_to_datetime
import hashlib
import json
import logging
import math
import random
import re
import secrets
import time
from typing import TYPE_CHECKING, Any
import uuid

import aiohttp

from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import instance_id, issue_registry as ir
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.storage import Store
from homeassistant.util import dt as dt_util

from .api import KombifyClient
from .auth import KombifyAuth, KombifyError, KombifySignInNeeded, KombifyUnavailable
from .const import (
    API_ORIGIN,
    AUTH_CLIENT_ID,
    CONF_CLIENT_ID,
    CONF_CONNECTION_ID,
    CONF_DEVICE_ID,
    CONF_REFRESH_TOKEN,
    CONNECTION_DISCONNECTED,
    CONNECTION_REMOVED,
    CONNECTION_TAKEN,
    CONNECTION_UNPROVEN,
    DOMAIN,
)
from .device_sign_in import DeviceSignInTransport, device_keys
from .home import HomeRefusal, async_home_command, check_place, home_camera, home_place, home_state
from .media import MEDIA_OPERATIONS, Media
from .support import backup_provider

if TYPE_CHECKING:
    from .restore import RestorePoint

_LOGGER = logging.getLogger(__name__)

_RUNTIME = f"{API_ORIGIN}/v1/connectors/homelab/runtime"
_PLAN_ISSUE = "plan_without_home"
_REFUSED_ISSUE = "home_refused"
_AWAY_ISSUE = "home_unreachable"
_TAKEN_ISSUE = "home_taken"
_UNPROVEN_ISSUE = "home_unproven"
_ISSUES = (_PLAN_ISSUE, _REFUSED_ISSUE, _AWAY_ISSUE, _TAKEN_ISSUE, _UNPROVEN_ISSUE, "home_identity_unavailable")
# Answers after which only the person can connect this home again.
_ENDED = {
    "home_assistant_connection_disconnected": CONNECTION_DISCONNECTED,
    "home_assistant_connection_removed": CONNECTION_REMOVED,
    "home_assistant_installation_in_use": CONNECTION_TAKEN,
}
_HEARTBEAT = 30
_RENEW_BEFORE = 7 * 24 * 60 * 60
_BACKOFF_MAX = 300
# A short interruption heals by itself; only a longer one is worth a notice.
_AWAY_NOTICE = 10 * 60
_REQUEST_TIMEOUT = 20
_FINISH_TIMEOUT = 30
_MAX_FRAME = 256 * 1024
_MAX_PARALLEL = 8
_REMEMBERED = 1024
_REQUEST_ID = re.compile(r"^[A-Za-z0-9._:-]{8,160}$")
_INSTALLATION = re.compile(r"home-assistant-[0-9a-f]{32}")
_SETUP_SECRET = re.compile(r"[A-Za-z0-9_-]{43}")
_INSTANCE_ID = re.compile(r"[a-fA-F0-9]{32}|[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}")
_TIMEOUT = aiohttp.ClientTimeout(total=15)
_STATE = "home.state"
_CAMERA = "home.camera"
_COMMAND = "home.command"
_PLACE = "home.place"
# Every operation: its app, whether it changes something, and the parameters it takes.
_OPERATIONS: dict[str, tuple[str, bool, set[str]]] = {
    _STATE: ("smart_home", False, set()),
    _CAMERA: ("smart_home", False, {"installation", "entityId"}),
    _COMMAND: (
        "smart_home",
        True,
        {"installation", "entityId", "actionType", "brightnessPct", "temperature", "volumePct", "muted"},
    ),
    _PLACE: (
        "smart_home",
        True,
        {"installation", "placeKind", "placeMode", "placeId", "name", "level", "floorId", "noFloor"},
    ),
} | {operation: ("media", *rules) for operation, rules in MEDIA_OPERATIONS.items()}

# These name an entity, floor or area, which means something in one installation only, so they name that one too.
# The ids of players carry it themselves, and `Media` refuses those of another one.
_BOUND = {_CAMERA, _COMMAND, _PLACE}


def _retry_seconds(header: str | None) -> int | None:
    """Keep the wait from the authorization service. Never forward a header or an error page."""
    value = (header or "").strip()
    if not value:
        return None
    if value.isascii() and value.isdecimal():
        digits = value.lstrip("0") or "0"
        return min(2**53 - 1, int(digits[:17]))
    try:
        date = parsedate_to_datetime(value)
        if date.tzinfo is not None:
            return max(0, math.ceil(date.timestamp() - time.time()))
    except (TypeError, ValueError, OverflowError, OSError):
        pass
    return None


class _Refused(Exception):
    """kombify no longer accepts this connection's credential."""


class _Ended(Exception):
    """Only the person can connect this home again: it was removed, is connected elsewhere or cannot prove itself."""

    def __init__(self, reason: str) -> None:
        """Keep which of them it was."""
        super().__init__(reason)
        self.reason = reason


async def async_installation(hass: HomeAssistant) -> str | None:
    """Name this installation without giving away its own ID, or answer None when Home Assistant has no valid one.

    The StackKits integration reports the same name (`stackkits/installation`), so kombify recognizes one Home Assistant
    on both routes. Change them only together.
    """
    try:
        value: object = await instance_id.async_get(hass)
    except (HomeAssistantError, OSError, LookupError, TypeError, ValueError, RuntimeError) as err:
        # A storage or decoding failure can contain the ID in its message.
        _LOGGER.warning("Home Assistant's instance ID cannot be read (%s)", type(err).__name__)
        return None
    if not isinstance(value, str) or not _INSTANCE_ID.fullmatch(value) or not value.replace("-", "").strip("0"):
        return None
    return f"home-assistant-{hashlib.sha256(value.encode()).hexdigest()[:32]}"


def token_keeper(hass: HomeAssistant, entry: ConfigEntry) -> Callable[[str, str], None]:
    """Answer what replaces a refresh token in the entry, unless a new sign-in is already there."""

    @callback
    def keep(previous: str, token: str) -> None:
        if entry.data[CONF_REFRESH_TOKEN] == previous:
            hass.config_entries.async_update_entry(entry, data={**entry.data, CONF_REFRESH_TOKEN: token})

    return keep


async def async_end_disconnected(hass: HomeAssistant, entry: ConfigEntry, keep: Callable[[str, str], None]) -> None:
    """End the sign-in of a home the person disconnected. Raises `KombifyError` until that is confirmed.

    It is the last chance to finish a disconnect that kombify was interrupted in, so that is tried first, but not for long.
    """
    refresh_token = entry.data[CONF_REFRESH_TOKEN]
    session = async_get_clientsession(hass)
    client_id = entry.data.get(CONF_CLIENT_ID, AUTH_CLIENT_ID)
    device_id = entry.data.get(CONF_DEVICE_ID)
    if device_id or client_id != AUTH_CLIENT_ID:
        if not device_id:
            raise KombifyUnavailable("device_id_missing")
        key = await device_keys(hass).async_get(device_id)
        if not refresh_token and key is None:
            return
        if key is None:
            # Restored copy without this home's installation-local key: never touch the original home's sign-in.
            _LOGGER.warning("Skipping remote sign-out because this copy holds no local key for its device record")
            keep(refresh_token, "")
            return
        latest_refresh = refresh_token
        connection_id = entry.data.get(CONF_CONNECTION_ID)
        if refresh_token:
            auth = KombifyAuth(session, refresh_token, keep, client_id=client_id)
            try:
                async with asyncio.timeout(_FINISH_TIMEOUT):
                    if connection_id and (secret := await SetupSecret(hass, entry.entry_id).async_get()):
                        await KombifyClient(session, auth).async_disconnect_home(connection_id, secret)
            except (KombifyError, TimeoutError) as err:
                _LOGGER.info("kombify could not be asked whether the disconnect is complete (%s)", type(err).__name__)
            finally:
                await auth.async_close()
            latest_refresh = auth.refresh_token
        await DeviceSignInTransport(session, key).async_revoke_self(device_id, key_store=device_keys(hass))
        await device_keys(hass).async_forget(device_id)
        if latest_refresh:
            keep(latest_refresh, "")
        return
    if not refresh_token:
        return
    auth = KombifyAuth(session, refresh_token, keep, client_id=client_id)
    connection_id = entry.data.get(CONF_CONNECTION_ID)
    try:
        async with asyncio.timeout(_FINISH_TIMEOUT):
            if connection_id and (secret := await SetupSecret(hass, entry.entry_id).async_get()):
                await KombifyClient(session, auth).async_disconnect_home(connection_id, secret)
    except (KombifyError, TimeoutError) as err:
        _LOGGER.info("kombify could not be asked whether the disconnect is complete (%s)", type(err).__name__)
    await auth.async_end()
    keep(auth.refresh_token, "")


class SetupSecret:
    """The proof that a call belongs to the setup this home began, so that a lost first answer can be asked for again.

    It has a file of its own: Home Assistant writes an entry a second after a change, which can be after the first call.
    It belongs to one entry, is told to kombify only and never logged.
    """

    def __init__(self, hass: HomeAssistant, entry_id: str) -> None:
        """Prepare the file; nothing is read yet."""
        self._hass = hass
        self._entry_id = entry_id

    def _store(self) -> Store[dict[str, str]]:
        return Store(self._hass, 1, f"{DOMAIN}.setup", private=True, atomic_writes=True)

    async def async_get(self) -> str | None:
        """Answer the secret of this entry, if it has one."""
        try:
            kept = await self._store().async_load()
        except (HomeAssistantError, OSError) as err:
            _LOGGER.error("The setup of the kombify connection cannot be read (%s)", type(err).__name__)
            raise KombifyUnavailable("home_setup_unreadable") from err
        except (AttributeError, KeyError, TypeError, ValueError):
            # Valid JSON, but not a file Home Assistant writes. Its content is not logged.
            kept = None
        if not isinstance(kept, dict) or kept.get("entry") != self._entry_id:
            return None
        secret = kept.get("secret")
        return secret if isinstance(secret, str) and _SETUP_SECRET.fullmatch(secret) else None

    async def async_create(self) -> str:
        """Choose a secret and answer it once it is on the disk."""
        secret = secrets.token_urlsafe(32)
        await self._store().async_save({"entry": self._entry_id, "secret": secret})
        # Home Assistant only logs a failed write, and puts one off while it stops.
        if await self.async_get() != secret:
            _LOGGER.error("The setup of the kombify connection cannot be saved, so this home is not connected yet")
            raise KombifyUnavailable("home_setup_not_saved")
        return secret

    async def async_forget(self) -> bool:
        """Drop the secret, so that the next setup has one of its own. Answers whether it is gone."""
        try:
            await self._store().async_remove()
        except OSError as err:
            _LOGGER.error("The setup of the kombify connection cannot be removed (%s)", type(err).__name__)
            return False
        return True


def request_digest(app: str, operation: str, instance_id: str, params: Mapping[str, Any]) -> str:
    """Digest of one request, byte for byte as the Gateway computes it (JSON.stringify with sorted parameters)."""

    def number(value: Any) -> Any:
        # JSON has one number type: 21.0 is written as 21.
        return int(value) if isinstance(value, float) and value.is_integer() else value

    canonical = {"a": app, "o": operation, "i": instance_id, "p": {key: number(params[key]) for key in sorted(params)}}
    return hashlib.sha256(json.dumps(canonical, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()


@callback
def async_show_ended(hass: HomeAssistant, reason: str) -> None:
    """Explain why this home stays apart until the next sign-in. A removed one needs no notice beside the sign-in."""
    async_show_issue(hass, {CONNECTION_TAKEN: _TAKEN_ISSUE, CONNECTION_UNPROVEN: _UNPROVEN_ISSUE}.get(reason))


@callback
def async_show_issue(hass: HomeAssistant, name: str | None) -> None:
    """Show the one notice that is true for this home now, or none."""
    for other in _ISSUES:
        if other != name:
            ir.async_delete_issue(hass, DOMAIN, other)
    if name:
        ir.async_create_issue(
            hass, DOMAIN, name, is_fixable=False, severity=ir.IssueSeverity.WARNING, translation_key=name
        )


class HomeLink:
    """Keeps the home connected and answers its requests."""

    def __init__(
        self,
        hass: HomeAssistant,
        session: aiohttp.ClientSession,
        client: KombifyClient,
        resource_id: str,
        connection_id: str | None,
        setup: SetupSecret,
        on_connected: Callable[[str], None],
        on_sign_in_needed: Callable[[], None],
        on_ended: Callable[[str], Awaitable[None]],
        *,
        states_only: bool,
    ) -> None:
        """Prepare the connection; `async_run` holds it.

        `resource_id` is what `async_installation` answered. `connection_id` is the one this home had before, if any.
        `states_only` refuses everything but reading states.
        """
        self._hass = hass
        self._session = session
        self._client = client
        self._resource_id = resource_id
        self._connection_id = connection_id
        self._setup = setup
        self._on_connected = on_connected
        self._on_sign_in_needed = on_sign_in_needed
        self._on_ended = on_ended
        self._states_only = states_only
        self._media = Media(hass, resource_id)
        self._restore: RestorePoint | None = None
        self._identity: dict[str, Any] = {}
        self._credential = ""
        self._socket: aiohttp.ClientWebSocketResponse | None = None
        self._expires_at = 0.0
        self._refusals = 0
        self._away_since: float | None = None
        self._seen: OrderedDict[str, None] = OrderedDict()
        self._running = asyncio.Semaphore(_MAX_PARALLEL)

    async def _async_pair(self) -> None:
        """Connect this home to the person's kombify, or renew its credential. The credential is never written to disk."""
        secret = await self._setup.async_get()
        if secret is None:
            if self._connection_id is not None:
                # The id alone proves nothing, so kombify is not even asked. The person decides about the old connection.
                raise _Ended(CONNECTION_UNPROVEN)
            secret = await self._setup.async_create()
        try:
            answer = await self._client.async_connect_home(
                self._resource_id, self._hass.config.location_name, self._connection_id, secret
            )
        except KombifyError as err:
            if reason := _ENDED.get(err.code):
                raise _Ended(reason) from err
            raise
        try:
            issued = answer["runtimeCredential"]
            expires: datetime | None = dt_util.parse_datetime(issued["expiresAt"])
            identity = {
                key: str(answer["identity"][key])
                for key in ("orgId", "ownerId", "connectorId", "connectorInstanceId", "resourceId")
            }
            if expires is None or identity["resourceId"] != self._resource_id:
                raise ValueError
            self._credential = str(issued["credential"])
        except (KeyError, TypeError, ValueError) as err:
            raise KombifyUnavailable("home_connection_invalid") from err
        self._identity = identity
        self._expires_at = expires.timestamp()
        if self._connection_id != identity["connectorInstanceId"]:
            self._connection_id = identity["connectorInstanceId"]
            self._on_connected(self._connection_id)
        ir.async_delete_issue(self._hass, DOMAIN, _PLAN_ISSUE)

    async def async_run(self) -> None:
        """Stay connected until cancelled."""
        delay = 0.0
        while True:
            started = time.monotonic()
            try:
                if not self._credential or self._expires_at - time.time() < _RENEW_BEFORE:
                    await self._async_pair()
                await self._async_connected()
            except KombifySignInNeeded:
                async_show_issue(self._hass, None)
                self._on_sign_in_needed()
                return
            except _Ended as err:
                # The person decides whether this home comes back, never this loop and never a restart.
                _LOGGER.warning("kombify does not connect this home without a new sign-in (%s)", err.reason)
                await self._on_ended(err.reason)
                return
            except _Refused:
                # Asking for a new credential tells whether the home was removed or only the credential has ended.
                self._credential = ""
                self._note_refusal()
            except KombifyUnavailable as err:
                _LOGGER.debug("kombify is not reachable: %s", err.code)
                self._note_away()
            except KombifyError as err:
                _LOGGER.warning("kombify refused to connect this home: %s", err.code)
                if err.code == "home_assistant_bridge_entitlement_required":
                    async_show_issue(self._hass, _PLAN_ISSUE)
                    delay = _BACKOFF_MAX
                else:
                    # Right after signing in, kombify may still be preparing the account: ask once more soon.
                    delay = _BACKOFF_MAX if self._note_refusal() else 15.0
            except (aiohttp.ClientError, TimeoutError, OSError) as err:
                _LOGGER.debug("The connection to kombify ended: %s", type(err).__name__)
                self._note_away()
            delay = 1.0 if time.monotonic() - started > 60 else min(max(1.0, delay * 2), _BACKOFF_MAX)
            await asyncio.sleep(delay * random.uniform(0.7, 1.3))

    def _note_refusal(self) -> bool:
        """Count a refusal and tell the person from the second one in a row. Answers whether they were told."""
        self._refusals += 1
        if self._refusals < 2:
            return False
        async_show_issue(self._hass, _REFUSED_ISSUE)
        return True

    def _note_away(self) -> None:
        """Tell the person once the connection has been away for a while."""
        self._refusals = 0
        now = time.monotonic()
        if self._away_since is None:
            self._away_since = now
        elif now - self._away_since >= _AWAY_NOTICE:
            async_show_issue(self._hass, _AWAY_ISSUE)

    def _headers(self) -> dict[str, str]:
        return {
            "Authorization": f"Bearer {self._credential}",
            "X-Kombify-Org-Id": self._identity["orgId"],
            "X-Kombify-Connector-Instance-Id": self._identity["connectorInstanceId"],
            "X-Kombify-Resource-Id": self._identity["resourceId"],
        }

    def _heartbeat(self) -> dict[str, Any]:
        now = dt_util.utcnow().strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"
        return {
            "kind": "heartbeat",
            "envelope": {
                "schemaVersion": "kombify.homelab.connectivity.v1",
                "identity": self._identity,
                "heartbeatAt": now,
                "idempotencyKey": f"heartbeat:{uuid.uuid4()}",
                "health": "ok",
            },
        }

    async def _async_beat(self) -> None:
        async with self._session.post(
            f"{_RUNTIME}/events",
            json=self._heartbeat(),
            headers=self._headers(),
            timeout=_TIMEOUT,
            allow_redirects=False,
        ) as response:
            if response.status in (401, 403):
                raise _Refused
            if response.status >= 400:
                raise KombifyUnavailable("heartbeat_refused", response.status)

    async def _async_connected(self) -> None:
        """Hold one connection. The first heartbeat creates the state the connection is attached to."""
        await self._async_beat()
        try:
            socket = await self._session.ws_connect(
                f"{_RUNTIME.replace('https://', 'wss://')}/socket",
                headers=self._headers(),
                timeout=aiohttp.ClientWSTimeout(ws_close=10),
                heartbeat=_HEARTBEAT,
                max_msg_size=_MAX_FRAME,
            )
        except aiohttp.WSServerHandshakeError as err:
            if err.status in (401, 403):
                raise _Refused from err
            raise
        _LOGGER.debug("Connected to kombify")
        self._refusals, self._away_since = 0, None
        async_show_issue(self._hass, None)
        async with socket:
            self._socket = socket
            tasks = [asyncio.create_task(self._async_listen(socket)), asyncio.create_task(self._async_beats())]
            try:
                done, _ = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
                for task in done:
                    task.result()
            finally:
                self._socket = None
                for task in tasks:
                    task.cancel()
                await asyncio.gather(*tasks, return_exceptions=True)

    async def _async_listen(self, socket: aiohttp.ClientWebSocketResponse) -> None:
        async for message in socket:
            if message.type is aiohttp.WSMsgType.TEXT and (command := self._command(message.data)):
                # On its own, so that a lost connection never stops a call halfway.
                self._hass.async_create_background_task(self._async_answer(socket, command), "kombify home request")

    async def _async_beats(self) -> None:
        """Report the home until its credential is due for renewal."""
        while self._expires_at - time.time() > _RENEW_BEFORE:
            await asyncio.sleep(_HEARTBEAT)
            await self._async_beat()

    @staticmethod
    def _command(raw: str) -> dict[str, Any] | None:
        try:
            frame = json.loads(raw)
        except ValueError:
            return None
        return frame if isinstance(frame, dict) and frame.get("kind") == "homelab_app_request" else None

    async def _async_answer(self, socket: aiohttp.ClientWebSocketResponse, command: dict[str, Any]) -> None:
        authorization = command.get("authorization")
        authorization = authorization if isinstance(authorization, dict) else {}
        result: dict[str, Any] = {
            "kind": "homelab_app_result",
            "identity": self._identity,
            "requestId": command.get("requestId"),
            "requestSha256": authorization.get("requestSha256"),
        }
        try:
            async with self._running:
                status, body = await self._async_execute(socket, command, authorization)
                result |= {"status": status, "body": body}
        except HomeRefusal as err:
            result |= {"status": err.status, "error": {"code": err.code}}
            if err.status == 429 and err.retry_after is not None:
                result["error"]["retryAfterSeconds"] = err.retry_after
        except TimeoutError:
            result |= {"status": 502, "error": {"code": "homelab_app_outcome_uncertain"}}
        except Exception as err:
            # A decoder or integration failure may contain an address or the raw installation id.
            _LOGGER.exception("A request from kombify failed (%s)", type(err).__name__, exc_info=False)
            result |= {"status": 502, "error": {"code": "homelab_app_outcome_uncertain"}}
        try:
            await socket.send_str(json.dumps(result, ensure_ascii=False, separators=(",", ":")))
        except (aiohttp.ClientError, ConnectionError, RuntimeError):
            _LOGGER.debug("The connection to kombify ended before an answer was sent")

    async def _async_execute(
        self, socket: aiohttp.ClientWebSocketResponse, command: dict[str, Any], authorization: dict[str, Any]
    ) -> tuple[int, dict[str, Any]]:
        """Check one request, ask kombify again whether it may run, and run it once. Returns its status and answer."""
        mismatch = HomeRefusal("homelab_app_authorization_mismatch", 403)
        request_id, operation = command.get("requestId"), command.get("operation")
        expires_at, access = authorization.get("expiresAt"), authorization.get("access")
        if (
            command.get("identity") != self._identity
            or not isinstance(request_id, str)
            or not _REQUEST_ID.fullmatch(request_id)
        ):
            raise mismatch
        known = _OPERATIONS.get(operation) if isinstance(operation, str) else None
        if known is None or command.get("app") != known[0]:
            raise HomeRefusal("homelab_app_operation_unknown", 404)
        app, writes, allowed = known
        if self._states_only and operation != _STATE:
            raise HomeRefusal("home_assistant_version_unreviewed", 409)
        if (
            not authorization.get("leaseId")
            or not isinstance(expires_at, int)
            or expires_at <= time.time()
            or access != ("write" if writes else "read")
        ):
            raise mismatch
        params = command.get("params") or {}
        if not isinstance(params, dict) or not set(params) <= allowed:
            raise HomeRefusal("homelab_app_params_invalid", 400)
        target = params.get("installation")
        if operation in _BOUND and (not isinstance(target, str) or not _INSTALLATION.fullmatch(target)):
            raise HomeRefusal("homelab_app_params_invalid", 400)
        digest = request_digest(app, operation, self._identity["connectorInstanceId"], params)
        if digest != authorization.get("requestSha256"):
            raise mismatch
        if operation in _BOUND and target != self._resource_id:
            raise HomeRefusal("home_installation_changed", 409)
        # Older integrations reject the signed mode as an unknown field, before any name-based update.
        if operation == _PLACE and params.get("placeMode") != ("update" if "placeId" in params else "create"):
            raise HomeRefusal("homelab_app_params_invalid", 400)
        verified_at = time.monotonic()
        until = await self._async_authorize(request_id, digest, expires_at)
        installation = await async_installation(self._hass)
        # Nothing waits between these checks and the start of the operation, so what they find still holds there.
        if request_id in self._seen:
            # Sent again after a lost answer: whether it ran is known to nobody, so it is never run twice.
            raise HomeRefusal("homelab_app_outcome_uncertain", 409)
        remaining = self._remaining(socket, installation, until)
        self._seen[request_id] = None
        if len(self._seen) > _REMEMBERED:
            self._seen.popitem(last=False)
        async with asyncio.timeout(min(remaining, _REQUEST_TIMEOUT)):
            if operation == _STATE:
                return 200, home_state(self._hass, self._resource_id, offer_actions=not self._states_only)
            if operation == _CAMERA:
                return 200, home_camera(self._hass, params)
            if operation == _COMMAND:
                return 200, await async_home_command(self._hass, params)
            if operation == _PLACE:
                check_place(self._hass, params)
                if self._restore is None:
                    provider = await self._hass.async_add_executor_job(backup_provider)
                    if provider is None:
                        raise HomeRefusal("home_backup_missing", 409)
                    self._restore = provider(self._hass)
                await self._restore.async_require()
                # A first backup may take time. A withdrawn or expired
                # permission cannot authorize a change after that wait.
                self._remaining(socket, await async_installation(self._hass), until)
                checked = await self._async_authorize(request_id, digest, until)
                await self._restore.async_settle()
                self._remaining(socket, await async_installation(self._hass), min(until, checked))
                self._restore.confirm()
                return 200, home_place(self._hass, params)

            # Groups that finished waiting together can share a proof requested after their wait.
            # A denial applies to every remaining part of this one request, even if a later read might succeed.
            checking = asyncio.Lock()
            denied: HomeRefusal | None = None

            async def check(after: float) -> None:
                nonlocal until, verified_at, denied
                async with checking:
                    if denied:
                        raise denied
                    try:
                        self._remaining(socket, await async_installation(self._hass), until)
                        if after and after >= verified_at:
                            started = time.monotonic()
                            until = min(until, await self._async_authorize(request_id, digest, until))
                            self._remaining(socket, await async_installation(self._hass), until)
                            verified_at = started
                    except HomeRefusal as err:
                        denied = err
                        raise

            return await self._media.async_run(operation, params, check)

    @callback
    def _remaining(self, socket: aiohttp.ClientWebSocketResponse, installation: str | None, until: int) -> float:
        """Answer how long a request may still act, or refuse when its connection, home or authorization has ended."""
        if socket is not self._socket or socket.closed:
            # Removed, signed out, refused or just offline since the request came: nobody would hear the answer.
            raise HomeRefusal("home_connection_ended", 409)
        if installation != self._resource_id:
            raise HomeRefusal("home_installation_changed", 409)
        remaining = until - time.time()
        if remaining <= 0:
            raise HomeRefusal("homelab_app_authorization_expired", 403)
        return remaining

    async def _async_authorize(self, request_id: str, digest: str, expires_at: int) -> int:
        """Ask kombify whether this exact request is still allowed, and until when. Anything but a clear yes is a no."""
        denied = HomeRefusal("homelab_app_authorization_denied", 403)
        body = {"identity": self._identity, "requestId": request_id, "requestSha256": digest}
        try:
            async with self._session.post(
                f"{_RUNTIME}/relay/authorize",
                json=body,
                headers={"Authorization": f"Bearer {self._credential}"},
                timeout=_TIMEOUT,
                allow_redirects=False,
            ) as response:
                if response.status == 429:
                    raise HomeRefusal(
                        "rate_limited", 429, retry_after=_retry_seconds(response.headers.get("Retry-After"))
                    )
                proof = await response.json(content_type=None)
                status = response.status
        except (aiohttp.ClientError, TimeoutError, ValueError) as err:
            raise denied from err
        if status != 200 or not isinstance(proof, dict):
            raise denied
        until = proof.get("expiresAt")
        if (
            proof.get("ok") is not True
            or proof.get("identity") != self._identity
            or proof.get("requestId") != request_id
            or proof.get("requestSha256") != digest
            or not isinstance(until, int)
            or not time.time() < until <= expires_at
        ):
            raise denied
        return until
