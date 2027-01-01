"""The person's kombify sign-in: the device grant for setup, and access tokens while running.

The only thing kept is the person's refresh token, in Home Assistant's own config entry. Every renewal rotates it, and a
spent one that is replayed ends the whole sign-in, so the new one is stored before the access token is used.
"""

import asyncio
import base64
import binascii
from collections.abc import Callable
import contextlib
from dataclasses import dataclass
import json
import time
from typing import Any

import aiohttp

from .const import API_ORIGIN, AUTH_CLIENT_ID, AUTH_ORIGIN, AUTH_SCOPE

_TIMEOUT = aiohttp.ClientTimeout(total=20)
_EXPIRY_MARGIN = 60
# These OAuth codes say nothing about the sign-in itself; any other code on a refusal is definite.
_TEMPORARY = {"authorization_pending", "slow_down", "too_many_requests", "temporarily_unavailable", "server_error"}
_OPERATOR = {"invalid_client", "unauthorized_client"}


class KombifyError(Exception):
    """A request to kombify failed. `code` is a stable reason without content or credentials."""

    def __init__(self, code: str, status: int = 0) -> None:
        """Keep the reason and, if there was one, the HTTP status."""
        super().__init__(code)
        self.code = code
        self.status = status


class KombifyUnavailable(KombifyError):
    """kombify does not answer right now. The sign-in is unaffected."""


class KombifySignInNeeded(KombifyError):
    """The person has to sign in again."""


@dataclass(frozen=True, slots=True)
class DeviceCode:
    """One pending sign-in: the link and code to show, and what polls for its approval."""

    device_code: str
    user_code: str
    link: str
    link_with_code: str
    interval: int
    expires_at: float


@dataclass(frozen=True, slots=True)
class SignIn:
    """A completed sign-in."""

    subject: str
    refresh_token: str
    access_token: str = ""
    expires_in: int = 0
    client_id: str = AUTH_CLIENT_ID


async def _post(session: aiohttp.ClientSession, path: str, form: dict[str, str]) -> tuple[int, dict[str, Any]]:
    try:
        async with session.post(f"{AUTH_ORIGIN}{path}", data=form, timeout=_TIMEOUT, allow_redirects=False) as response:
            body = await response.json(content_type=None)
            return response.status, body if isinstance(body, dict) else {}
    except (aiohttp.ClientError, TimeoutError, ValueError) as err:
        raise KombifyUnavailable("sign_in_unreachable") from err


async def async_request_code(
    session: aiohttp.ClientSession, *, client_id: str = AUTH_CLIENT_ID, scope: str = AUTH_SCOPE
) -> DeviceCode:
    """Ask for a link and code the person can approve on any device."""
    status, body = await _post(
        session, "/oauth/device/code", {"client_id": client_id, "scope": scope, "audience": API_ORIGIN}
    )
    try:
        code = DeviceCode(
            device_code=str(body["device_code"]),
            user_code=str(body["user_code"]),
            link=str(body["verification_uri"]),
            link_with_code=str(body["verification_uri_complete"]),
            interval=max(1, int(body.get("interval", 5))),
            expires_at=time.monotonic() + int(body["expires_in"]),
        )
    except (KeyError, TypeError, ValueError) as err:
        raise KombifyUnavailable("sign_in_unavailable", status) from err
    # The address is shown as a link and as a QR code: only kombify's own sign-in page may end up there.
    if status != 200 or not all(link.startswith(f"{AUTH_ORIGIN}/") for link in (code.link, code.link_with_code)):
        raise KombifyUnavailable("sign_in_unavailable", status)
    return code


async def async_wait_for_approval(
    session: aiohttp.ClientSession,
    code: DeviceCode,
    *,
    client_id: str = AUTH_CLIENT_ID,
    require_refresh_token: bool = True,
) -> SignIn:
    """Wait until the person approved the code. Raises `KombifySignInNeeded` when it was declined or ran out."""
    interval = code.interval
    while time.monotonic() < code.expires_at:
        await asyncio.sleep(interval)
        try:
            status, body = await _post(
                session,
                "/oauth/token",
                {
                    "grant_type": "urn:ietf:params:oauth:grant-type:device_code",
                    "device_code": code.device_code,
                    "client_id": client_id,
                },
            )
        except KombifyUnavailable:
            continue
        if status == 200:
            raw_refresh = body.get("refresh_token")
            raw_access = body.get("access_token")
            raw_expires = body.get("expires_in", 0)
            expires_in = (
                raw_expires
                if isinstance(raw_expires, int) and not isinstance(raw_expires, bool) and raw_expires > 0
                else 0
            )
            if require_refresh_token:
                if not isinstance(raw_refresh, str) or not raw_refresh:
                    raise KombifyUnavailable("sign_in_answer_invalid", status)
                return SignIn(
                    subject=_subject(body.get("id_token")),
                    refresh_token=raw_refresh,
                    access_token=raw_access if isinstance(raw_access, str) else "",
                    expires_in=expires_in,
                    client_id=client_id,
                )
            if not isinstance(raw_access, str) or not raw_access:
                raise KombifyUnavailable("sign_in_answer_invalid", status)
            return SignIn(
                subject=_subject(body.get("id_token")),
                refresh_token="",
                access_token=raw_access,
                expires_in=expires_in,
                client_id=client_id,
            )
        error = body.get("error")
        if error == "slow_down":
            interval += 5
        elif isinstance(error, str) and error not in _TEMPORARY:
            raise KombifySignInNeeded(error, status)
    raise KombifySignInNeeded("expired_token")


def _subject(id_token: Any) -> str:
    """The person's account id. The token came straight from the sign-in server over TLS, so it is only read."""
    try:
        payload = str(id_token).split(".")[1]
        subject = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))["sub"]
    except (IndexError, KeyError, TypeError, ValueError, binascii.Error) as err:
        raise KombifyUnavailable("sign_in_answer_invalid") from err
    if not isinstance(subject, str) or not subject:
        raise KombifyUnavailable("sign_in_answer_invalid")
    return subject


class KombifyAuth:
    """Access tokens for one signed-in person."""

    def __init__(
        self,
        session: aiohttp.ClientSession,
        refresh_token: str,
        store: Callable[[str, str], None],
        *,
        client_id: str = AUTH_CLIENT_ID,
        access_token: str = "",
        expires_in: int = 0,
    ) -> None:
        """`store` gets a refresh token that was replaced and the one that replaces it."""
        self._session = session
        self._refresh_token = refresh_token
        self._store = store
        self._client_id = client_id
        self._access_token = access_token
        self._expires_at = (
            time.monotonic() + (max(1, expires_in - _EXPIRY_MARGIN) if expires_in > 0 else _EXPIRY_MARGIN)
            if access_token
            else 0.0
        )
        self._renewal: asyncio.Task[None] | None = None
        self._closed = False

    @property
    def refresh_token(self) -> str:
        """The latest refresh token of this sign-in."""
        return self._refresh_token

    def invalidate(self, token: str) -> None:
        """Forget an access token kombify refused, unless a newer one is already in use."""
        if self._access_token == token:
            self._access_token = ""

    async def async_token(self) -> str:
        """Return a valid access token. Raises `KombifySignInNeeded` once the sign-in has ended."""
        self._check_open()
        if not self._access_token or time.monotonic() >= self._expires_at:
            # One renewal for everyone who waits: a refresh token is good for one use, also when a waiting caller gives up.
            if self._renewal is None or self._renewal.done():
                self._renewal = asyncio.ensure_future(self._async_exchange())
                self._renewal.add_done_callback(lambda renewal: renewal.cancelled() or renewal.exception())
            await asyncio.shield(self._renewal)
            self._check_open()
        return self._access_token

    def _check_open(self) -> None:
        if self._closed:
            raise KombifySignInNeeded("sign_in_ended")

    async def async_close(self) -> None:
        """Stop using the sign-in at once, for everyone. Waits until a renewal that already runs has stored its token."""
        self._closed = True
        self._access_token = ""
        if self._renewal is not None:
            with contextlib.suppress(KombifyError):
                await asyncio.shield(self._renewal)
        self._access_token = ""

    async def async_end(self) -> None:
        """End the sign-in for good. Raises until the sign-in server confirmed it; nothing uses the sign-in meanwhile."""
        await self.async_close()
        for delay in (1, 3, None):
            try:
                return await self._async_revoke()
            except KombifyError:
                if delay is None:
                    raise
            await asyncio.sleep(delay)

    async def _async_revoke(self) -> None:
        form = {"client_id": self._client_id, "token": self._refresh_token}
        try:
            async with self._session.post(
                f"{AUTH_ORIGIN}/oauth/revoke", data=form, timeout=_TIMEOUT, allow_redirects=False
            ) as response:
                if response.status >= 300:
                    raise KombifyUnavailable(f"http_{response.status}", response.status)
        except (aiohttp.ClientError, TimeoutError) as err:
            raise KombifyUnavailable("sign_in_unreachable") from err

    async def _async_exchange(self) -> None:
        if not self._refresh_token:
            raise KombifySignInNeeded("sign_in_needed")
        form = {"grant_type": "refresh_token", "client_id": self._client_id, "refresh_token": self._refresh_token}
        try:
            status, body = await _post(self._session, "/oauth/token", form)
        except KombifyUnavailable:
            # An answer lost on the way is given again for the same token within the server's 30 second leeway.
            status, body = await _post(self._session, "/oauth/token", form)
        token, error = body.get("access_token"), body.get("error")
        if status == 200 and isinstance(token, str) and token:
            rotated = body.get("refresh_token")
            if isinstance(rotated, str) and rotated and rotated != self._refresh_token:
                previous, self._refresh_token = self._refresh_token, rotated
                self._store(previous, rotated)
            self._access_token = token
            self._expires_at = time.monotonic() + max(0, int(body.get("expires_in", 0)) - _EXPIRY_MARGIN)
            return
        if status in (400, 401, 403) and isinstance(error, str) and error not in _TEMPORARY | _OPERATOR:
            raise KombifySignInNeeded(error, status)
        raise KombifyUnavailable(error if isinstance(error, str) else "sign_in_unavailable", status)
