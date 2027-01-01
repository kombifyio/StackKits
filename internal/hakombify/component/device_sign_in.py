"""Installation-local device key, backup exclusion, discovery, enrollment and refresh-family binding.

Each Home Assistant installation generates and keeps its own EC P-256 key in Home Assistant's private storage,
separate from the config entry and emptied during backups so restored copies never share or replay an original home's
private key or rotating refresh-token family.

When discovery advertises a dedicated Home Assistant registration distinct from the shared device client, a device
record (`dvr_...`) is enrolled with a fresh sign-in bearer and DPoP proof, exchanges a short-lived signed assertion
for a rotating refresh-token family, and binds that exact family on the record via the assertion's `jti`.
"""

import asyncio
import base64
import binascii
from dataclasses import dataclass
from email.utils import parsedate_to_datetime
import hashlib
import json
import logging
import os
from pathlib import Path
import re
import secrets
import tempfile
import time
from typing import Any, Literal, TypeGuard
from urllib.parse import urlsplit

import aiohttp
from cryptography.hazmat.primitives.asymmetric import ec
import jwt

from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.storage import Store
from homeassistant.util.hass_dict import HassKey

from .auth import KombifyError, KombifySignInNeeded, KombifyUnavailable
from .const import API_ORIGIN, AUTH_CLIENT_ID, AUTH_ORIGIN, CONF_DEVICE_ID, DOMAIN

_LOGGER = logging.getLogger(__name__)

APP_ID = "home-assistant"
PLATFORM = "linux"
CUSTODY_CLASS = "software"
DEFAULT_DISPLAY_NAME = "Home Assistant"
DEVICE_SIGN_IN_SUBJECT_TOKEN_TYPE = "urn:kombify:device-sign-in"
TOKEN_EXCHANGE_GRANT_TYPE = "urn:ietf:params:oauth:grant-type:token-exchange"
DISCOVERY_PATH = "/.well-known/kombify-client"

_TIMEOUT = aiohttp.ClientTimeout(total=20)
_DISCOVERY_TIMEOUT = aiohttp.ClientTimeout(total=10)
_STORAGE_VERSION = 1
_STORAGE_KEY = f"{DOMAIN}.device_sign_in"

_DEVICE_ID = re.compile(r"^dvr_[0-9A-HJKMNP-TV-Z]{26}$")
_ASSERTION_JTI = re.compile(r"^dva_[A-Za-z0-9_-]{32}$")
_CLIENT_ID = re.compile(r"^[A-Za-z0-9]{32}$")
_BASE64URL_43 = re.compile(r"^[A-Za-z0-9_-]{43}$")
_NONCE = re.compile(r"^[\x21-\x7e]{1,128}$")
_CONTROL = re.compile(r"[\x00-\x1f\x7f]")

_MAX_DISPLAY_NAME = 64
_MAX_ASSERTION_BYTES = 4096

# Refusals where the installation must ask the person to sign in again.
_ASK_CODES = frozenset(
    {
        "device_unknown",
        "device_revoked",
        "device_key_conflict",
        "device_enrollment_stale",
        "device_authentication_required",
    }
)
# Refusals that are temporary: keep the installation's state and retry later.
_TRANSIENT_CODES = frozenset(
    {
        "use_dpop_nonce",
        "device_proof_replayed",
        "device_proof_clock",
        "device_enrollment_limited",
        "device_rate_limited",
        "device_exchange_running",
        "device_exchange_limited",
        "device_sign_in_unavailable",
        "session_renewal_required",
    }
)
_AUTH0_TRANSIENT = frozenset({"slow_down", "too_many_requests", "temporarily_unavailable", "server_error"})
_AUTH0_OPERATOR = frozenset({"invalid_client", "unauthorized_client"})

type DeviceRecordStatus = Literal["active", "revoked", "unknown"]

_DEVICE_KEYS: HassKey["DeviceSignInKeyStore"] = HassKey(f"{DOMAIN}_device_sign_in")


def _b64url_encode(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _b64url_decode(value: str) -> bytes:
    padding = "=" * (-len(value) % 4)
    return base64.urlsafe_b64decode(f"{value}{padding}")


def _normalize_htu(url: str) -> str:
    """RFC 9449 §4.2 `htu`: lowercase scheme and host, no query or fragment."""
    parsed = urlsplit(url)
    scheme = parsed.scheme.lower()
    host = (parsed.hostname or "").lower()
    if not scheme or not host:
        raise ValueError("DPoP target URL requires scheme and host")
    port = parsed.port
    default_port = (scheme == "https" and port == 443) or (scheme == "http" and port == 80)
    netloc = host if port is None or default_port else f"{host}:{port}"
    path = parsed.path or "/"
    return f"{scheme}://{netloc}{path}"


def _bounded_display_name(display_name: str | None) -> str:
    """Normalize a display name to 1..64 printable characters without control bytes."""
    cleaned = _CONTROL.sub("", (display_name or "").strip())
    if not cleaned:
        return DEFAULT_DISPLAY_NAME
    return cleaned[:_MAX_DISPLAY_NAME].strip() or DEFAULT_DISPLAY_NAME


def _subject_from_id_token(id_token: Any) -> str | None:
    """Read the `sub` claim from an ID token received directly from the sign-in server over TLS."""
    if not isinstance(id_token, str) or not id_token:
        return None
    try:
        parts = id_token.split(".")
        if len(parts) < 2:
            return None
        payload = json.loads(_b64url_decode(parts[1]))
    except (ValueError, binascii.Error):
        return None
    subject = payload.get("sub") if isinstance(payload, dict) else None
    return subject if isinstance(subject, str) and subject else None


def _non_negative_int(value: Any) -> TypeGuard[int]:
    return isinstance(value, int) and not isinstance(value, bool) and value >= 0


async def async_discover_dedicated_client(session: aiohttp.ClientSession) -> str | None:
    """Return the dedicated Home Assistant client ID when discovery advertises it.

    Returns `None` ONLY on an explicit, non-retryable not-yet-configured Gateway response (`400 client_kind_unsupported`
    before the profile rolls out, or `503 home_assistant_client_not_configured` while its registration is unset).
    Raises `KombifyUnavailable` on every network failure, timeout, service error, misconfiguration, ambiguous response,
    or malformed/colliding `200` so sign-in refuses instead of falling back to an unmanageable shared client.
    """
    expected_issuer = f"{AUTH_ORIGIN.rstrip('/')}/"
    expected_audience = API_ORIGIN.rstrip("/")
    url = f"{expected_audience}{DISCOVERY_PATH}"
    try:
        async with session.get(
            url,
            params={"client_kind": APP_ID},
            headers={"Accept": "application/json"},
            timeout=_DISCOVERY_TIMEOUT,
            allow_redirects=False,
        ) as response:
            status = response.status
            try:
                parsed = await response.json(content_type=None)
            except (aiohttp.ClientError, ValueError):
                parsed = None
    except (aiohttp.ClientError, TimeoutError) as err:
        raise KombifyUnavailable("discovery_unreachable") from err

    body = parsed if isinstance(parsed, dict) else None
    if status == 200:
        if (
            body is None
            or body.get("version") != "1"
            or body.get("deployment_mode") != "cloud"
            or body.get("base_url") != expected_audience
        ):
            raise KombifyUnavailable("discovery_answer_invalid", status)
        oidc = body.get("oidc")
        if not isinstance(oidc, dict):
            raise KombifyUnavailable("discovery_answer_invalid", status)
        client_id = oidc.get("client_id")
        scopes = oidc.get("scopes")
        if (
            oidc.get("flow") != "device_authorization"
            or oidc.get("issuer") != expected_issuer
            or oidc.get("audience") != expected_audience
            or not isinstance(scopes, list)
            or not all(isinstance(scope, str) for scope in scopes)
            or "openid" not in scopes
            or "offline_access" not in scopes
            or not isinstance(client_id, str)
            or not _CLIENT_ID.fullmatch(client_id)
            or client_id == AUTH_CLIENT_ID
        ):
            raise KombifyUnavailable("discovery_answer_invalid", status)
        return client_id

    if (
        status == 400
        and body is not None
        and body.get("error_code") == "invalid_request"
        and body.get("reason_code") == "client_kind_unsupported"
        and body.get("retryable") is False
    ):
        return None
    if (
        status == 503
        and body is not None
        and body.get("error_code") == "client_discovery_unavailable"
        and body.get("reason_code") == "home_assistant_client_not_configured"
        and body.get("retryable") is False
    ):
        return None
    code = _refusal_code(body, status) if body is not None else f"http_{status}"
    raise KombifyUnavailable(code, status)


@dataclass(frozen=True, slots=True)
class DeviceKey:
    """An installation-local EC P-256 keypair used to sign RFC 9449 ES256 DPoP proofs."""

    private_key: ec.EllipticCurvePrivateKey
    public_jwk: dict[str, str]
    private_d: str

    @classmethod
    def generate(cls) -> "DeviceKey":
        """Create a fresh EC P-256 keypair for one Home Assistant installation."""
        return cls._from_private_key(ec.generate_private_key(ec.SECP256R1()))

    @classmethod
    def from_private_d(cls, value: str) -> "DeviceKey":
        """Restore an EC P-256 keypair from its 32-byte base64url private scalar."""
        if not isinstance(value, str) or not _BASE64URL_43.fullmatch(value):
            raise ValueError("Invalid P-256 private scalar encoding")
        raw = _b64url_decode(value)
        if len(raw) != 32:
            raise ValueError("Invalid P-256 private scalar length")
        private_value = int.from_bytes(raw, "big")
        if private_value <= 0:
            raise ValueError("Invalid P-256 private scalar value")
        return cls._from_private_key(ec.derive_private_key(private_value, ec.SECP256R1()))

    @classmethod
    def _from_private_key(cls, key: ec.EllipticCurvePrivateKey) -> "DeviceKey":
        pub = key.public_key().public_numbers()
        priv = key.private_numbers()
        public_jwk = {
            "kty": "EC",
            "crv": "P-256",
            "x": _b64url_encode(pub.x.to_bytes(32, "big")),
            "y": _b64url_encode(pub.y.to_bytes(32, "big")),
        }
        return cls(
            private_key=key,
            public_jwk=public_jwk,
            private_d=_b64url_encode(priv.private_value.to_bytes(32, "big")),
        )

    def sign_dpop_proof(
        self,
        method: str,
        url: str,
        *,
        nonce: str | None = None,
        now: int | None = None,
    ) -> str:
        """Sign one single-use ES256 `dpop+jwt` proof bound to `method`, `url` and optional `nonce`."""
        payload: dict[str, Any] = {
            "jti": secrets.token_urlsafe(24),
            "htm": method.upper(),
            "htu": _normalize_htu(url),
            "iat": int(time.time()) if now is None else int(now),
        }
        if nonce is not None:
            if not _NONCE.fullmatch(nonce):
                raise ValueError("Invalid DPoP nonce")
            payload["nonce"] = nonce
        token = jwt.encode(
            payload,
            self.private_key,
            algorithm="ES256",
            headers={"typ": "dpop+jwt", "alg": "ES256", "jwk": dict(self.public_jwk)},
        )
        return token if isinstance(token, str) else token.decode("ascii")


class DeviceSignInKeyStore:
    """Installation-local private storage for enrolled device keys, keyed by `device_id` (`dvr_...`).

    Kept in Home Assistant's private storage file (`kombify.device_sign_in`) apart from config entries, and emptied
    while Home Assistant takes a backup so backups and clones never carry a home's private signing key.
    """

    def __init__(self, hass: HomeAssistant) -> None:
        """Prepare the store; nothing is read yet."""
        self._hass = hass
        self._lock = asyncio.Lock()
        self.reconcile_lock = asyncio.Lock()
        self._devices: dict[str, str] | None = None
        self._unconfirmed: dict[str, set[str]] | None = None
        self._backup = False
        self._in_flight: set[str] = set()

    def begin_flow(self, device_id: str) -> None:
        """Mark `device_id` as actively being enrolled so startup cleanup does not touch it mid-flow."""
        if _DEVICE_ID.fullmatch(device_id):
            self._in_flight.add(device_id)

    def end_flow(self, device_id: str) -> None:
        """Clear the in-flight marker once `device_id` is referenced by a config entry or aborted."""
        self._in_flight.discard(device_id)

    def is_in_flight(self, device_id: str) -> bool:
        """Return whether `device_id` belongs to an enrollment flow running in this process."""
        return device_id in self._in_flight

    def _store(self) -> Store[dict[str, Any]]:
        return Store(self._hass, _STORAGE_VERSION, _STORAGE_KEY, private=True, atomic_writes=True)

    def _backup_journal_path(self) -> Path:
        config_dir = getattr(getattr(self._hass, "config", None), "config_dir", None) or "default"
        digest = hashlib.sha256(str(config_dir).encode("utf-8")).hexdigest()[:24]
        state_root = os.environ.get("XDG_STATE_HOME")
        candidates = [
            Path(state_root) / "kombify-homeassistant" if state_root else Path.home() / ".local" / "state" / "kombify-homeassistant",
            Path(tempfile.gettempdir()) / "kombify-homeassistant",
        ]
        for base in candidates:
            try:
                base.mkdir(parents=True, exist_ok=True)
                os.chmod(base, 0o700)
                return base / f"device-sign-in-backup-{digest}.json"
            except OSError:
                continue
        return Path(tempfile.gettempdir()) / f".kombify-device-sign-in-backup-{digest}.json"

    @staticmethod
    def _parse_state(kept: Any) -> tuple[dict[str, str], dict[str, set[str]]]:
        if not isinstance(kept, dict):
            return {}, {}
        raw = kept.get("devices")
        devices = (
            {
                device_id: scalar
                for device_id, scalar in raw.items()
                if isinstance(device_id, str)
                and _DEVICE_ID.fullmatch(device_id)
                and isinstance(scalar, str)
                and _BASE64URL_43.fullmatch(scalar)
            }
            if isinstance(raw, dict)
            else {}
        )
        raw_unconfirmed = kept.get("unconfirmed")
        unconfirmed: dict[str, set[str]] = {}
        if isinstance(raw_unconfirmed, dict):
            for device_id, jtis in raw_unconfirmed.items():
                if not isinstance(device_id, str) or not _DEVICE_ID.fullmatch(device_id) or not isinstance(jtis, list):
                    continue
                valid_jtis = {jti for jti in jtis if isinstance(jti, str) and _ASSERTION_JTI.fullmatch(jti)}
                if valid_jtis:
                    unconfirmed[device_id] = valid_jtis
        return devices, unconfirmed

    @staticmethod
    def _serialize_state(devices: dict[str, str], unconfirmed: dict[str, set[str]]) -> dict[str, Any]:
        normalized_unconfirmed = {
            device_id: sorted(jtis) for device_id, jtis in sorted(unconfirmed.items()) if jtis
        }
        payload: dict[str, Any] = {"devices": devices}
        if normalized_unconfirmed:
            payload["unconfirmed"] = normalized_unconfirmed
        return payload

    def _write_backup_journal_sync(self, devices: dict[str, str], unconfirmed: dict[str, set[str]]) -> None:
        journal = self._backup_journal_path()
        tmp = journal.parent / f".{journal.name}.{secrets.token_hex(12)}.tmp"
        encoded = json.dumps(self._serialize_state(devices, unconfirmed), separators=(",", ":")).encode("utf-8")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            view = memoryview(encoded)
            written = 0
            while written < len(view):
                chunk = os.write(fd, view[written:])
                if chunk <= 0:
                    raise OSError("short write to backup journal")
                written += chunk
            os.fsync(fd)
        except BaseException:
            os.close(fd)
            try:
                tmp.unlink(missing_ok=True)
            except OSError:
                pass
            raise
        os.close(fd)
        os.replace(tmp, journal)
        try:
            dir_fd = os.open(journal.parent, os.O_RDONLY)
            try:
                os.fsync(dir_fd)
            finally:
                os.close(dir_fd)
        except OSError:
            pass

    def _read_backup_journal_sync(self) -> tuple[dict[str, str], dict[str, set[str]]] | None:
        journal = self._backup_journal_path()
        if not journal.exists():
            return None
        try:
            parsed = json.loads(journal.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return None
        return self._parse_state(parsed)

    def _remove_backup_journal_sync(self) -> None:
        try:
            self._backup_journal_path().unlink(missing_ok=True)
        except OSError:
            pass

    async def _async_read_state(self) -> tuple[dict[str, str], dict[str, set[str]]]:
        try:
            kept = await self._store().async_load()
        except (HomeAssistantError, OSError) as err:
            _LOGGER.error("The kombify device key store cannot be read (%s)", type(err).__name__)
            raise KombifyUnavailable("device_key_unreadable") from err
        except (AttributeError, KeyError, TypeError, ValueError):
            return {}, {}
        return self._parse_state(kept)

    async def _async_write_state(self, devices: dict[str, str], unconfirmed: dict[str, set[str]]) -> None:
        """Write and read back: Home Assistant only logs a failed write and defers writes during stop."""
        payload = self._serialize_state(devices, unconfirmed)
        await self._store().async_save(payload)
        saved_devices, saved_unconfirmed = await self._async_read_state()
        expected_unconfirmed = {
            device_id: set(jtis) for device_id, jtis in (payload.get("unconfirmed") or {}).items()
        }
        if saved_devices != devices or saved_unconfirmed != expected_unconfirmed:
            _LOGGER.error("The kombify device key store could not be verified after saving")
            raise KombifyUnavailable("device_key_not_saved")

    async def _async_load_locked(self) -> tuple[dict[str, str], dict[str, set[str]]]:
        if self._devices is None or self._unconfirmed is None:
            devices, unconfirmed = await self._async_read_state()
            # Crash recovery: if HA restarted between async_pre_backup and async_post_backup,
            # restore keys and unconfirmed JTIs from the out-of-backup private journal first.
            recovered = self._read_backup_journal_sync()
            if recovered is not None:
                rec_devices, rec_unconfirmed = recovered
                merged_devices = {**rec_devices, **devices}
                merged_unconfirmed: dict[str, set[str]] = {did: set(jtis) for did, jtis in rec_unconfirmed.items()}
                for did, jtis in unconfirmed.items():
                    merged_unconfirmed.setdefault(did, set()).update(jtis)
                if merged_devices != devices or merged_unconfirmed != unconfirmed:
                    await self._async_write_state(merged_devices, merged_unconfirmed)
                self._remove_backup_journal_sync()
                devices, unconfirmed = merged_devices, merged_unconfirmed
            self._devices, self._unconfirmed = devices, unconfirmed
        return self._devices, self._unconfirmed

    async def async_get(self, device_id: str) -> DeviceKey | None:
        """Return the installation-local `DeviceKey` for `device_id`, or `None` if absent."""
        if not _DEVICE_ID.fullmatch(device_id):
            return None
        async with self._lock:
            devices, _ = await self._async_load_locked()
            scalar = devices.get(device_id)
        if scalar is None:
            return None
        try:
            return DeviceKey.from_private_d(scalar)
        except ValueError:
            return None

    async def async_all(self) -> dict[str, DeviceKey]:
        """Return every valid installation-local key currently stored on disk."""
        async with self._lock:
            devices, _ = await self._async_load_locked()
            stored = dict(devices)
        keys: dict[str, DeviceKey] = {}
        for device_id, scalar in stored.items():
            try:
                keys[device_id] = DeviceKey.from_private_d(scalar)
            except ValueError:
                continue
        return keys

    async def async_is_unconfirmed(self, device_id: str) -> bool:
        """Return whether `device_id` has any unconfirmed token exchange whose binding was never proved."""
        if not _DEVICE_ID.fullmatch(device_id):
            return False
        async with self._lock:
            _, unconfirmed = await self._async_load_locked()
            return bool(unconfirmed.get(device_id))

    async def async_mark_unconfirmed(self, device_id: str, assertion_jti: str) -> None:
        """Durably record an in-flight token exchange (`assertion_jti`) before contacting Auth0."""
        if not _DEVICE_ID.fullmatch(device_id):
            raise ValueError("Invalid device_id format")
        if not _ASSERTION_JTI.fullmatch(assertion_jti):
            raise ValueError("Invalid assertion_jti format")
        async with self._lock:
            if self._backup:
                raise KombifyUnavailable("device_key_backup_in_progress")
            devices, current_unconfirmed = await self._async_load_locked()
            next_unconfirmed = {did: set(jtis) for did, jtis in current_unconfirmed.items()}
            next_unconfirmed.setdefault(device_id, set()).add(assertion_jti)
            await self._async_write_state(dict(devices), next_unconfirmed)
            self._unconfirmed = next_unconfirmed

    async def async_clear_unconfirmed(self, device_id: str, assertion_jti: str) -> None:
        """Clear ONLY this `assertion_jti` once its binding or definite refusal is proved; prior losses remain."""
        if not _DEVICE_ID.fullmatch(device_id) or not _ASSERTION_JTI.fullmatch(assertion_jti):
            return
        async with self._lock:
            if self._backup:
                raise KombifyUnavailable("device_key_backup_in_progress")
            devices, current_unconfirmed = await self._async_load_locked()
            if assertion_jti not in current_unconfirmed.get(device_id, set()):
                return
            next_unconfirmed = {did: set(jtis) for did, jtis in current_unconfirmed.items()}
            remaining = next_unconfirmed[device_id]
            remaining.discard(assertion_jti)
            if not remaining:
                next_unconfirmed.pop(device_id, None)
            await self._async_write_state(dict(devices), next_unconfirmed)
            self._unconfirmed = next_unconfirmed

    async def async_put(self, device_id: str, key: DeviceKey) -> None:
        """Persist `key` under `device_id` on disk first and in memory once verified."""
        if not _DEVICE_ID.fullmatch(device_id):
            raise ValueError("Invalid device_id format")
        async with self._lock:
            if self._backup:
                raise KombifyUnavailable("device_key_backup_in_progress")
            current_devices, unconfirmed = await self._async_load_locked()
            devices = dict(current_devices)
            devices[device_id] = key.private_d
            copied_unconfirmed = {did: set(jtis) for did, jtis in unconfirmed.items()}
            await self._async_write_state(devices, copied_unconfirmed)
            self._devices = devices

    async def async_forget(self, device_id: str) -> bool:
        """Remove `device_id`'s key from storage unless an unconfirmed exchange requires preserving it."""
        if not _DEVICE_ID.fullmatch(device_id):
            return True
        try:
            async with self._lock:
                current_devices, current_unconfirmed = await self._async_load_locked()
                if current_unconfirmed.get(device_id):
                    _LOGGER.warning(
                        "Preserving kombify device key because a token exchange could not be confirmed bound"
                    )
                    return False
                devices = {name: scalar for name, scalar in current_devices.items() if name != device_id}
                if not self._backup:
                    copied_unconfirmed = {did: set(jtis) for did, jtis in current_unconfirmed.items()}
                    await self._async_write_state(devices, copied_unconfirmed)
                self._devices = devices
        except (KombifyError, HomeAssistantError, OSError) as err:
            _LOGGER.error("The kombify device key store cannot be updated (%s)", type(err).__name__)
            return False
        return True

    async def async_begin_backup(self) -> None:
        """Stage keys and unconfirmed JTIs to a private out-of-backup journal before emptying the stored file."""
        async with self._lock:
            current_devices, current_unconfirmed = await self._async_load_locked()
            kept_devices = dict(current_devices)
            kept_unconfirmed = {did: set(jtis) for did, jtis in current_unconfirmed.items()}
            if kept_devices or kept_unconfirmed:
                self._write_backup_journal_sync(kept_devices, kept_unconfirmed)
            self._backup = True
            try:
                # Keep unconfirmed JTI markers (public IDs only, no private keys) in durable storage
                # even during backup so a reboot or container recreation cannot lose unconfirmed state.
                await self._async_write_state({}, kept_unconfirmed)
            except BaseException:
                try:
                    await self._async_write_state(kept_devices, kept_unconfirmed)
                    self._remove_backup_journal_sync()
                except BaseException:
                    # Keep `_backup = True` and journal on disk so `async_end_backup()` or restart can restore.
                    raise
                self._backup = False
                raise

    async def async_end_backup(self) -> None:
        """Restore the key file after backup completes, then remove the out-of-backup journal."""
        async with self._lock:
            if self._backup:
                devices, unconfirmed = await self._async_load_locked()
                copied_unconfirmed = {did: set(jtis) for did, jtis in unconfirmed.items()}
                await self._async_write_state(dict(devices), copied_unconfirmed)
                self._remove_backup_journal_sync()
                self._backup = False


def device_keys(hass: HomeAssistant) -> DeviceSignInKeyStore:
    """Return this Home Assistant instance's installation-local device key store."""
    if _DEVICE_KEYS not in hass.data:
        hass.data[_DEVICE_KEYS] = DeviceSignInKeyStore(hass)
    return hass.data[_DEVICE_KEYS]


async def async_reconcile_orphaned_keys(hass: HomeAssistant, session: aiohttp.ClientSession) -> None:
    """Revoke and forget any persisted device keys that no config entry references and no flow owns.

    Covers interrupted first pairings (crash/restart before config entry flush), failed removals, and unproved
    reauth replacements. Only forgets a key once the server reports the record revoked and no credential open.
    """
    store = device_keys(hass)
    async with store.reconcile_lock:
        try:
            stored = await store.async_all()
        except KombifyError:
            return
        if not stored:
            return
        referenced = {
            device_id
            for entry in hass.config_entries.async_entries(DOMAIN)
            if isinstance(device_id := entry.data.get(CONF_DEVICE_ID), str)
        }
        for device_id, key in stored.items():
            if device_id in referenced or store.is_in_flight(device_id):
                continue
            try:
                await DeviceSignInTransport(session, key).async_revoke_self(device_id, key_store=store)
            except KombifyError as err:
                # Never forget on `device_unknown`: it can also mean invalid proof or idle expiry
                # with pending cleanup. Keep the key until an authenticated DELETE confirms revocation.
                _LOGGER.warning("Orphaned kombify device record could not be revoked yet (%s)", err.code)
            else:
                await store.async_forget(device_id)


@dataclass(frozen=True, slots=True)
class _DeviceAssertion:
    """Short-lived signed assertion returned by `POST /v1/devices/{device_id}/sign-in`."""

    assertion: str
    jti: str
    subject_token_type: str
    client_id: str
    scope: str
    audience: str


@dataclass(frozen=True, slots=True)
class BoundSignIn:
    """Server-confirmed bound rotating refresh-token family for one Home Assistant installation."""

    access_token: str
    refresh_token: str
    expires_in: int
    subject: str | None


def _refusal_code(body: dict[str, Any], status: int) -> str:
    for field in ("error_code", "reason_code", "error"):
        value = body.get(field)
        if isinstance(value, str) and value:
            return value
    return f"http_{status}"


def _server_clock_offset(date_header: str | None) -> int | None:
    if not date_header:
        return None
    try:
        parsed = parsedate_to_datetime(date_header)
    except (TypeError, ValueError, OverflowError):
        return None
    if parsed.tzinfo is None:
        return None
    return int(parsed.timestamp()) - int(time.time())


def _raise_device_refusal(status: int, body: dict[str, Any]) -> None:
    code = _refusal_code(body, status)
    if code in _ASK_CODES or body.get("ask") is True:
        raise KombifySignInNeeded(code, status)
    if code in _TRANSIENT_CODES or body.get("retryable") is True or status >= 500 or status == 429:
        raise KombifyUnavailable(code, status)
    raise KombifyError(code, status)


class DeviceSignInTransport:
    """DPoP-authenticated Device Sign-In v2 transport for one Home Assistant installation.

    Handles nonce challenges (`use_dpop_nonce`), one-shot clock offset adjustment (`device_proof_clock`),
    device enrollment (`POST /v1/devices`), assertion exchange + exact refresh-family binding
    (`POST /v1/devices/{device_id}/sign-in`, `POST /oauth/token`, `POST /v1/devices/{device_id}/families`),
    record status (`POST /v1/devices/{device_id}/status`), and single-record self-revocation
    (`DELETE /v1/devices/{device_id}`).
    """

    def __init__(self, session: aiohttp.ClientSession, key: DeviceKey) -> None:
        """Bind the transport to an `aiohttp.ClientSession` and one installation-local `DeviceKey`."""
        self._session = session
        self._key = key
        self._api_origin = API_ORIGIN.rstrip("/")
        self._auth_origin = AUTH_ORIGIN.rstrip("/")
        self._nonce: str | None = None
        self._clock_offset: int = 0

    def _now(self) -> int:
        return int(time.time()) + self._clock_offset

    async def _async_dpop_request(
        self,
        method: str,
        path: str,
        *,
        payload: dict[str, Any] | None = None,
        bearer: str | None = None,
        nonce_required: bool = True,
    ) -> tuple[int, dict[str, Any]]:
        """Send one DPoP-signed JSON request, retrying once on `use_dpop_nonce` or `device_proof_clock`."""
        url = f"{self._api_origin}{path}"
        nonce = self._nonce if nonce_required else None
        clock_retried = False

        for attempt in range(3):
            proof = self._key.sign_dpop_proof(method, url, nonce=nonce, now=self._now())
            headers = {
                "Accept": "application/json",
                "DPoP": proof,
            }
            if bearer is not None:
                headers["Authorization"] = f"Bearer {bearer}"
            if payload is not None:
                headers["Content-Type"] = "application/json"

            try:
                async with self._session.request(
                    method,
                    url,
                    headers=headers,
                    json=payload,
                    timeout=_TIMEOUT,
                    allow_redirects=False,
                ) as response:
                    raw_nonce = (response.headers.get("dpop-nonce") or "").strip()
                    next_nonce = raw_nonce if _NONCE.fullmatch(raw_nonce) else None
                    if next_nonce is not None:
                        self._nonce = next_nonce
                    date_header = response.headers.get("Date")
                    try:
                        parsed = await response.json(content_type=None)
                    except (aiohttp.ClientError, ValueError):
                        parsed = {}
                    body = parsed if isinstance(parsed, dict) else {}
                    status = response.status
            except (aiohttp.ClientError, TimeoutError) as err:
                raise KombifyUnavailable("device_sign_in_unreachable") from err

            if status in (200, 201):
                return status, body

            code = _refusal_code(body, status)
            if code == "use_dpop_nonce" and next_nonce is not None and attempt < 2:
                nonce = next_nonce
                continue
            if code == "device_proof_clock" and not clock_retried and attempt < 2:
                offset = _server_clock_offset(date_header)
                if offset is not None:
                    self._clock_offset = offset
                    clock_retried = True
                    if next_nonce is not None:
                        nonce = next_nonce
                    continue
            _raise_device_refusal(status, body)

        raise KombifyUnavailable("device_sign_in_unavailable")

    async def async_enroll(self, access_token: str, *, display_name: str) -> str:
        """Enroll this installation-local key via `POST /v1/devices` and return the server-issued `device_id`."""
        if not access_token:
            raise ValueError("access_token is required")
        payload = {
            "app_id": APP_ID,
            "platform": PLATFORM,
            "custody_class": CUSTODY_CLASS,
            "display_name": _bounded_display_name(display_name),
        }
        _, body = await self._async_dpop_request("POST", "/v1/devices", payload=payload, bearer=access_token)
        device_id = body.get("device_id")
        if not isinstance(device_id, str) or not _DEVICE_ID.fullmatch(device_id) or not isinstance(
            body.get("created"), bool
        ):
            raise KombifyUnavailable("device_enroll_answer_invalid")
        return device_id

    async def _async_request_assertion(self, device_id: str, *, expected_client_id: str) -> _DeviceAssertion:
        if not _DEVICE_ID.fullmatch(device_id):
            raise ValueError("Invalid device_id format")
        if not _CLIENT_ID.fullmatch(expected_client_id):
            raise ValueError("Invalid expected_client_id format")

        _, body = await self._async_dpop_request(
            "POST",
            f"/v1/devices/{device_id}/sign-in",
            payload={"client": APP_ID},
        )
        assertion = body.get("assertion")
        jti = body.get("jti")
        expires_in = body.get("expires_in")
        subject_token_type = body.get("subject_token_type")
        returned_device_id = body.get("device_id")
        client_id = body.get("client_id")
        scope = body.get("scope")
        audience = body.get("audience")
        scopes = scope.split() if isinstance(scope, str) else []
        if (
            not isinstance(assertion, str)
            or not assertion
            or len(assertion) > _MAX_ASSERTION_BYTES
            or not isinstance(jti, str)
            or not _ASSERTION_JTI.fullmatch(jti)
            or not isinstance(expires_in, int)
            or isinstance(expires_in, bool)
            or expires_in <= 0
            or subject_token_type != DEVICE_SIGN_IN_SUBJECT_TOKEN_TYPE
            or returned_device_id != device_id
            or client_id != expected_client_id
            or "openid" not in scopes
            or "offline_access" not in scopes
            or audience != self._api_origin
        ):
            raise KombifyUnavailable("device_assertion_answer_invalid")

        return _DeviceAssertion(
            assertion=assertion,
            jti=jti,
            subject_token_type=subject_token_type,
            client_id=client_id,
            scope=scope,
            audience=audience,
        )

    async def _async_exchange_assertion(self, assertion: _DeviceAssertion) -> BoundSignIn:
        form = {
            "grant_type": TOKEN_EXCHANGE_GRANT_TYPE,
            "client_id": assertion.client_id,
            "subject_token": assertion.assertion,
            "subject_token_type": assertion.subject_token_type,
            "audience": assertion.audience,
            "scope": assertion.scope,
        }
        try:
            async with self._session.post(
                f"{self._auth_origin}/oauth/token",
                data=form,
                timeout=_TIMEOUT,
                allow_redirects=False,
            ) as response:
                try:
                    parsed = await response.json(content_type=None)
                except (aiohttp.ClientError, ValueError):
                    parsed = {}
                body = parsed if isinstance(parsed, dict) else {}
                status = response.status
        except (aiohttp.ClientError, TimeoutError) as err:
            raise KombifyUnavailable("sign_in_unreachable") from err

        if status == 200:
            access_token = body.get("access_token")
            refresh_token = body.get("refresh_token")
            expires_in = body.get("expires_in", 0)
            if (
                not isinstance(access_token, str)
                or not access_token
                or not isinstance(refresh_token, str)
                or not refresh_token
                or not _non_negative_int(expires_in)
            ):
                raise KombifyUnavailable("sign_in_answer_invalid", status)
            return BoundSignIn(
                access_token=access_token,
                refresh_token=refresh_token,
                expires_in=expires_in,
                subject=_subject_from_id_token(body.get("id_token")),
            )

        error = body.get("error")
        if status in (400, 401, 403) and isinstance(error, str) and error not in _AUTH0_TRANSIENT | _AUTH0_OPERATOR:
            raise KombifySignInNeeded(error, status)
        raise KombifyUnavailable(error if isinstance(error, str) else "sign_in_unavailable", status)

    async def _async_bind_family(
        self,
        device_id: str,
        access_token: str,
        *,
        assertion_jti: str,
        expected_client_id: str,
    ) -> None:
        # Auth0 can take several seconds to list a new credential. Until then the server answers `bound: false`,
        # and the same assertion may ask again.
        for delay in (1, 2, 3, 4, None):
            _, body = await self._async_dpop_request(
                "POST",
                f"/v1/devices/{device_id}/families",
                payload={"jti": assertion_jti},
                bearer=access_token,
            )
            bound = body.get("bound")
            if body.get("device_id") != device_id or body.get("client_id") != expected_client_id or not isinstance(
                bound, bool
            ):
                raise KombifyUnavailable("device_family_answer_invalid")
            if bound:
                return
            if delay is not None:
                await asyncio.sleep(delay)
        raise KombifyError("device_family_not_bound")

    async def async_sign_in_and_bind(
        self,
        device_id: str,
        *,
        expected_client_id: str,
        expected_subject: str | None = None,
        key_store: DeviceSignInKeyStore | None = None,
    ) -> BoundSignIn:
        """Request an assertion, exchange it for a rotating family, verify subject, and confirm exact binding.

        Records the exchange as unconfirmed before contacting Auth0 and clears that state only after exact family
        binding succeeds or Auth0 returns a definite refusal proving no refresh token was minted.
        """
        assertion = await self._async_request_assertion(device_id, expected_client_id=expected_client_id)
        if key_store is not None:
            await key_store.async_mark_unconfirmed(device_id, assertion.jti)
        try:
            tokens = await self._async_exchange_assertion(assertion)
        except KombifySignInNeeded:
            if key_store is not None:
                await key_store.async_clear_unconfirmed(device_id, assertion.jti)
            raise
        if expected_subject is not None and tokens.subject is not None and tokens.subject != expected_subject:
            raise KombifyError("device_subject_mismatch")
        await self._async_bind_family(
            device_id,
            tokens.access_token,
            assertion_jti=assertion.jti,
            expected_client_id=assertion.client_id,
        )
        if key_store is not None:
            await key_store.async_clear_unconfirmed(device_id, assertion.jti)
        return tokens

    async def async_check_status(self, device_id: str) -> DeviceRecordStatus:
        """Check whether this enrolled record is `active`, `revoked` or `unknown` via key proof."""
        if not _DEVICE_ID.fullmatch(device_id):
            raise ValueError("Invalid device_id format")
        _, body = await self._async_dpop_request(
            "POST",
            f"/v1/devices/{device_id}/status",
            payload={"client": APP_ID},
            nonce_required=False,
        )
        status = body.get("status")
        if body.get("device_id") != device_id or status not in ("active", "revoked", "unknown"):
            raise KombifyUnavailable("device_status_answer_invalid")
        return status

    async def async_revoke_self(
        self,
        device_id: str,
        *,
        key_store: DeviceSignInKeyStore | None = None,
    ) -> None:
        """Revoke only this single enrolled `device_id` using its own installation-local key proof.

        Raises `KombifyUnavailable` unless the server confirms `status == "revoked"` with `credentials_pending == 0`
        and `credentials_terminal == 0` and no unconfirmed token exchange is recorded locally for `device_id`.
        """
        if not _DEVICE_ID.fullmatch(device_id):
            raise ValueError("Invalid device_id format")
        status, body = await self._async_dpop_request(
            "DELETE",
            f"/v1/devices/{device_id}",
            nonce_required=False,
        )
        deleted = body.get("credentials_deleted")
        pending = body.get("credentials_pending")
        terminal = body.get("credentials_terminal")
        if (
            body.get("device_id") != device_id
            or body.get("status") != "revoked"
            or not _non_negative_int(deleted)
            or not _non_negative_int(pending)
            or not _non_negative_int(terminal)
        ):
            raise KombifyUnavailable("device_revoke_answer_invalid", status)
        if pending or terminal:
            raise KombifyUnavailable("device_family_revocation_unproven", status)
        if key_store is not None and await key_store.async_is_unconfirmed(device_id):
            raise KombifyUnavailable("device_exchange_unconfirmed", status)
