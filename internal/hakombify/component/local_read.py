"""One yes or no for one Homelab: did the chosen automation bring the chosen device to the chosen value again?

The owner fixes all of it here, in Home Assistant, and confirms it. Homelab gets no Home Assistant token, needs no kombify
account and names no entity and no value when it asks. The answer carries no state, no attribute and no name.

Offer, grant, request and answer are EdDSA JWTs (RFC 7519, RFC 8037) made by PyJWT, which Home Assistant itself uses. Each
side keeps its own private key and knows the public one of the other.
"""

import asyncio
from collections import OrderedDict
from collections.abc import Mapping
from datetime import datetime
from ipaddress import ip_address
import logging
import re
import secrets
import time
from typing import Any

from aiohttp import web
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
import jwt

from homeassistant.config_entries import SIGNAL_CONFIG_ENTRY_CHANGED, ConfigEntry, ConfigEntryChange
from homeassistant.core import CoreState, HomeAssistant, State, callback
from homeassistant.exceptions import ConfigEntryAuthFailed, ConfigEntryError, ConfigEntryNotReady, HomeAssistantError
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.http import HomeAssistantView
from homeassistant.helpers.network import is_cloud_connection
from homeassistant.helpers.storage import Store
from homeassistant.util.hass_dict import HassKey
from homeassistant.util.network import is_local

from .const import DOMAIN
from .home_link import async_installation
from .support import reviewed_version

_LOGGER = logging.getLogger(__name__)

# What an entry of this kind holds. Nothing in it is secret; the key and the marks have a file of their own.
CONF_KIND = "kind"
KIND_LOCAL_READ = "local_read"
CONF_HOMELAB = "homelab"
CONF_INSTALLATION = "installation"
CONF_GRANT = "grant"
CONF_TRIGGER = "trigger"
CONF_AUTOMATION = "automation"
CONF_DEVICE = "device"
CONF_STATE = "state"
CONF_AMOUNT = "amount"

# The one purpose there is. Another one would be another grant.
PURPOSE = "automation-effect"
PATH = "/api/kombify/local_read"
_OFFER = "kombify-ha-read-offer+jwt"
_GRANT = "kombify-ha-read-grant+jwt"
_REQUEST = "kombify-ha-read-request+jwt"
_ANSWER = "kombify-ha-read+jwt"

# The steady states of a device and the one number that belongs to them, as in `observed_effects.go` of Homelab.
DEVICES: dict[str, tuple[tuple[str, ...], str | None, float, float]] = {
    "light": (("on", "off"), "brightness", 1, 255),
    "switch": (("on", "off"), None, 0, 0),
    "fan": (("on", "off"), "percentage", 1, 100),
    "cover": (("open", "closed"), "current_position", 1, 100),
    "climate": (("off", "heat", "cool", "heat_cool", "auto", "dry", "fan_only"), "temperature", -50, 100),
}

_LEEWAY = 30
_LIFETIME = 60
_MAX_TOKEN = 4096
_REMEMBERED = 1024
# One answer every few seconds and a few checks a day are enough after an outage, and too little to follow a home.
_PAUSE = 5
_CHECKS = 10
_DAY = 24 * 60 * 60
_ID = re.compile(r"[A-Za-z0-9_-]{16,64}")
_KEY = re.compile(r"[A-Za-z0-9_-]{43}")

_LOCAL_READ: HassKey["LocalRead"] = HassKey(f"{DOMAIN}_local_read")


class Refused(Exception):
    """Nothing is answered. The reason says what would help, never what is in the home."""


def _verify(token: str, kind: str, key: str, **options: Any) -> dict[str, Any]:
    """Check a JWT of exactly this kind against exactly this key."""
    if jwt.get_unverified_header(token).get("typ") != kind:
        raise jwt.InvalidTokenError
    known = jwt.PyJWK({"kty": "OKP", "crv": "Ed25519", "x": key}, algorithm="EdDSA")
    return jwt.decode(token, known, algorithms=["EdDSA"], leeway=_LEEWAY, **options)


def read_offer(code: str) -> str:
    """Answer the public key of the Homelab that made this code. The code is signed, so a typing error shows."""
    code = "".join(code.split())
    try:
        if len(code) > _MAX_TOKEN:
            raise ValueError
        key = jwt.decode(code, options={"verify_signature": False})["iss"]
        if not isinstance(key, str) or not _KEY.fullmatch(key):
            raise ValueError
        offer = _verify(code, _OFFER, key, issuer=key, options={"require": ["iss", "iat", "exp"]})
        if offer.get("purpose") != PURPOSE:
            raise ValueError
    except (jwt.PyJWTError, KeyError, TypeError, ValueError) as err:
        raise Refused("offer_invalid") from err
    return key


def target_allowed(device: str, state: str, amount: float | None) -> bool:
    """Whether a device of this kind can stay at this value."""
    states, name, low, high = DEVICES.get(device.partition(".")[0], ((), None, 0, 0))
    if state not in states or amount is None:
        return state in states
    return name is not None and state not in ("off", "closed") and low <= amount <= high


def grant_code(data: Mapping[str, Any], key: Ed25519PrivateKey) -> str:
    """Answer the code for Homelab: what the owner allowed and the public key. It holds nothing secret."""
    claims = {
        "iss": data[CONF_INSTALLATION],
        "aud": data[CONF_HOMELAB],
        "iat": int(time.time()),
        "jti": data[CONF_GRANT],
        "key": jwt.algorithms.OKPAlgorithm.to_jwk(key, as_dict=True)["x"],
        "purpose": PURPOSE,
    } | {name: data[name] for name in (CONF_TRIGGER, CONF_AUTOMATION, CONF_DEVICE, CONF_STATE, CONF_AMOUNT)}
    return jwt.encode(claims, key, algorithm="EdDSA", headers={"typ": _GRANT})


class LocalRead:
    """The grants of this home: their keys, their marks and where each check began.

    They are in one file apart from the entries. It is written before an answer leaves, and is empty on the disk while
    Home Assistant makes a backup. So a backup carries no grant, and a restored home needs a new confirmation.
    """

    def __init__(self, hass: HomeAssistant) -> None:
        """Prepare the file; nothing is read yet."""
        self.hass = hass
        self.lock = asyncio.Lock()
        self.entries: dict[str, ConfigEntry] = {}
        self._grants: dict[str, dict[str, Any]] | None = None
        self._backup = False
        self._listening = False
        self._seen: OrderedDict[str, None] = OrderedDict()
        self._answered: dict[str, float] = {}

    def _store(self) -> Store[dict[str, Any]]:
        return Store(self.hass, 1, f"{DOMAIN}.{KIND_LOCAL_READ}", private=True, atomic_writes=True)

    async def _async_read(self) -> dict[str, dict[str, Any]]:
        try:
            kept = await self._store().async_load()
        except (AttributeError, KeyError, TypeError, ValueError):
            # Valid JSON, but not a file Home Assistant writes. Its content is not logged.
            kept = None
        grants = kept.get("grants") if isinstance(kept, dict) else None
        return grants if isinstance(grants, dict) else {}

    async def _async_write(self, grants: dict[str, dict[str, Any]]) -> None:
        """Write and read back: Home Assistant only logs a failed write, and puts one off while it stops."""
        await self._store().async_save({"grants": grants})
        if await self._async_read() != grants:
            raise HomeAssistantError("The kombify file for the local read could not be saved")

    async def _async_grants(self) -> dict[str, dict[str, Any]]:
        if self._grants is None:
            self._grants = await self._async_read()
        return self._grants

    async def _async_keep(self, grant: str, value: dict[str, Any] | None) -> None:
        """Change one grant on the disk first and in memory only once that is certain."""
        grants = {name: kept for name, kept in (await self._async_grants()).items() if name != grant}
        if value is not None:
            grants[grant] = value
        if not self._backup:
            await self._async_write(grants)
        self._grants = grants

    async def async_has(self, grant: str) -> bool:
        """Whether this home still holds the key of a grant."""
        async with self.lock:
            return grant in await self._async_grants()

    async def async_allow(self, grant: str, key: Ed25519PrivateKey) -> None:
        """Keep the key of a grant the owner has confirmed."""
        pair = jwt.algorithms.OKPAlgorithm.to_jwk(key, as_dict=True)
        async with self.lock:
            if self._backup:
                raise HomeAssistantError("Home Assistant is making a backup")
            await self._async_keep(grant, {"x": pair["x"], "d": pair["d"], "now": "", "next": "", "checks": [], "answered": {}})

    @callback
    def async_listen(self, entry: ConfigEntry) -> None:
        """Answer the Homelab of an entry. The address exists only once there is one."""
        self.entries[entry.data[CONF_GRANT]] = entry
        if not self._listening:
            self.hass.http.register_view(LocalReadView(self))
            self._listening = True

    async def async_forget(self, grant: str) -> None:
        """End a grant."""
        async with self.lock:
            if grant in await self._async_grants():
                await self._async_keep(grant, None)

    async def async_begin_backup(self) -> None:
        """Empty the file. If that fails, so does the backup, instead of carrying a key along."""
        async with self.lock:
            await self._async_grants()
            self._backup = True
            try:
                await self._async_write({})
            except BaseException:
                self._backup = False
                raise

    async def async_end_backup(self) -> None:
        """Put the file back. If Home Assistant stops before, the grants have ended and need a new confirmation."""
        async with self.lock:
            if self._backup:
                await self._async_write(await self._async_grants())
                self._backup = False

    async def async_answer(self, token: str) -> str:
        """Answer one request of one Homelab, once."""
        try:
            grant = jwt.get_unverified_header(token).get("kid")
            entry = self.entries[grant]
            homelab, installation = entry.data[CONF_HOMELAB], entry.data[CONF_INSTALLATION]
            required = {"require": ["iss", "aud", "iat", "exp", "jti"]}
            request = _verify(token, _REQUEST, homelab, issuer=homelab, audience=installation, options=required)
            jti, check, mark = request["jti"], request["check"], request.get("mark", "")
            if not (_ID.fullmatch(jti) and _ID.fullmatch(check) and isinstance(mark, str)):
                raise ValueError
            if request["exp"] - request["iat"] > _LIFETIME or jti in self._seen:
                raise ValueError
        except (jwt.PyJWTError, KeyError, TypeError, ValueError) as err:
            raise Refused("refused") from err
        self._seen[jti] = None
        while len(self._seen) > _REMEMBERED:
            self._seen.popitem(last=False)
        async with self.lock:
            if self._backup or self.hass.state is not CoreState.running:
                raise Refused("busy")
            if await async_installation(self.hass) != installation or grant not in self.entries:
                raise Refused("refused")
            kept = (await self._async_grants()).get(grant)
            if kept is None:
                raise Refused("confirm_again")
            # On the disk before an answer leaves, so a request stays answered after a restart, whatever the clocks say.
            now = time.time()
            answered = {one: until for one, until in kept["answered"].items() if until >= now}
            if jti in answered:
                raise Refused("refused")
            answered[jti] = request["exp"] + _LEEWAY
            # One mark is in use and one is offered. The offered one counts from its first use, so a lost answer costs
            # nothing. Of two copies of this home or of Homelab, only the one that went on reads on.
            if mark and mark == kept["next"]:
                kept = {**kept, "now": mark, "next": secrets.token_urlsafe(16)}
            elif mark != kept["now"]:
                raise Refused("confirm_again")
            elif not kept["next"]:
                kept = {**kept, "next": secrets.token_urlsafe(16)}
            if time.monotonic() - self._answered.get(grant, -_PAUSE) < _PAUSE:
                raise Refused("wait")
            kept = {**self._checked(entry.data, kept, check), "answered": answered}
            await self._async_keep(grant, kept)
            self._answered[grant] = time.monotonic()
        now = int(time.time())
        claims = {
            "iss": installation,
            "aud": homelab,
            "iat": now,
            "exp": now + _LIFETIME,
            "jti": jti,
            "check": check,
            "mark": kept["next"],
            "shown": kept["checks"][-1]["shown"],
        }
        key = jwt.PyJWK({"kty": "OKP", "crv": "Ed25519", "x": kept["x"], "d": kept["d"]}, algorithm="EdDSA")
        return jwt.encode(claims, key.key, algorithm="EdDSA", headers={"typ": _ANSWER, "kid": grant})

    def _checked(self, data: Mapping[str, Any], kept: dict[str, Any], check: str) -> dict[str, Any]:
        """Begin a check or go on with the last one. A yes stays. A new check ends the one before."""
        now = time.time()
        checks = [one for one in kept["checks"] if one is kept["checks"][-1] or now - one["at"] < _DAY]
        if not checks or checks[-1]["id"] != check:
            if any(one["id"] == check for one in checks):
                raise Refused("refused")
            if sum(now - one["at"] < _DAY for one in checks) >= _CHECKS:
                raise Refused("wait")
            checks.append({"id": check, "at": now, "start": None, "shown": False})
        current = checks[-1]
        if not current["shown"]:
            start, shown = effect(self.hass, data, current["start"])
            checks[-1] = {**current, "start": start, "shown": shown}
        return {**kept, "checks": checks}


def effect(
    hass: HomeAssistant, data: Mapping[str, Any], start: dict[str, Any] | None
) -> tuple[dict[str, Any] | None, bool]:
    """Answer where the check began and whether a whole run since then reached the target.

    The rules are those of `missingEffect` in Homelab: Home Assistant itself links the trigger, the run it started and what
    that run changed, and each of the three is newer than at the start.
    """
    trigger, automation, device = (hass.states.get(data[name]) for name in (CONF_TRIGGER, CONF_AUTOMATION, CONF_DEVICE))
    if trigger is None or automation is None or device is None or automation.state != "on":
        return start, False
    if start is None:
        latest = max(state.last_updated_timestamp for state in (trigger, automation, device))
        return {
            CONF_TRIGGER: trigger.context.id,
            CONF_AUTOMATION: automation.context.id,
            CONF_DEVICE: device.context.id,
            "at": latest,
        }, False
    run, ran = automation.context, automation.attributes.get("last_triggered")
    shown = (
        start[CONF_TRIGGER] != trigger.context.id
        and start[CONF_AUTOMATION] != run.id
        and start[CONF_DEVICE] != device.context.id
        and run.parent_id is not None
        and run.parent_id == trigger.context.id
        and run.id == device.context.id
        and isinstance(ran, datetime)
        and start["at"] < trigger.last_updated_timestamp <= ran.timestamp() <= device.last_updated_timestamp
        and _reached(data, device)
    )
    return start, shown


def _reached(data: Mapping[str, Any], device: State) -> bool:
    if device.state != data[CONF_STATE]:
        return False
    if (amount := data[CONF_AMOUNT]) is None:
        return True
    return device.attributes.get(DEVICES[device.domain][1]) == amount


class LocalReadView(HomeAssistantView):
    """The one address a Homelab reads. It takes no Home Assistant sign-in, only the signed request of a grant."""

    url = PATH
    name = "api:kombify:local_read"
    requires_auth = False

    def __init__(self, reads: LocalRead) -> None:
        """Answer from the grants of this home."""
        self._reads = reads

    async def get(self, request: web.Request) -> web.Response:
        """Answer a signed request, or say in one word why not."""
        headers = {"Cache-Control": "no-store"}
        kind, _, token = request.headers.get("Authorization", "").partition(" ")
        try:
            # As for Home Assistant's own users who may sign in at home only.
            if is_cloud_connection(self._reads.hass) or not is_local(ip_address(request.remote or "")):
                raise Refused("refused")
            if kind != "Bearer" or len(token) > _MAX_TOKEN or request.query_string:
                raise Refused("refused")
            answer = await self._reads.async_answer(token)
        except ValueError:
            return web.json_response({"error": "refused"}, status=403, headers=headers)
        except Refused as err:
            return web.json_response({"error": str(err)}, status=403, headers=headers)
        except (HomeAssistantError, OSError) as err:
            _LOGGER.error("A local read was not answered, because its mark could not be saved (%s)", type(err).__name__)
            return web.json_response({"error": "busy"}, status=403, headers=headers)
        return web.Response(text=answer, content_type="application/jwt", headers=headers)


def local_read(hass: HomeAssistant) -> LocalRead:
    """Answer the grants of this home."""
    if _LOCAL_READ not in hass.data:
        hass.data[_LOCAL_READ] = LocalRead(hass)
    return hass.data[_LOCAL_READ]


def is_local_read(entry: ConfigEntry) -> bool:
    """Whether an entry is a local read. Every other one is the connection to a kombify account."""
    return entry.data.get(CONF_KIND) == KIND_LOCAL_READ


async def async_setup_local_read(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Answer the Homelab of this entry, if this is still the home that was confirmed."""
    if not reviewed_version():
        raise ConfigEntryError(translation_domain=DOMAIN, translation_key="local_read_version")
    reads = local_read(hass)
    grant = entry.data[CONF_GRANT]
    try:
        installation = await async_installation(hass)
        if installation not in (None, entry.data[CONF_INSTALLATION]):
            # This is another home, so the key can never answer here.
            await reads.async_forget(grant)
        confirmed = installation is not None and await reads.async_has(grant)
    except (HomeAssistantError, OSError) as err:
        raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="local_read_storage") from err
    # Its Homelab is told that a confirmation is missing, and nobody else.
    reads.async_listen(entry)
    # A restored backup has no key, and another installation is not the one the owner confirmed.
    if not confirmed:
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="local_read_confirm")
    return True


@callback
def async_watch_local_reads(hass: HomeAssistant) -> None:
    """End the grant of an entry as soon as it is disabled: without the integration nobody would empty a backup.

    Home Assistant unloads only what is loaded, so an entry whose setup failed would keep its key otherwise.
    """

    @callback
    def changed(change: ConfigEntryChange, entry: ConfigEntry) -> None:
        if change is ConfigEntryChange.UPDATED and entry.domain == DOMAIN and entry.disabled_by and is_local_read(entry):
            hass.async_create_task(async_remove_local_read(hass, entry), "kombify local read disabled")

    async_dispatcher_connect(hass, SIGNAL_CONFIG_ENTRY_CHANGED, changed)


async def async_unload_local_read(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Stop answering. Whoever disables a loaded entry gets the answer once its key is gone."""
    reads = local_read(hass)
    reads.entries.pop(entry.data[CONF_GRANT], None)
    if entry.disabled_by:
        await reads.async_forget(entry.data[CONF_GRANT])
    return True


async def async_remove_local_read(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """End the grant on this side for good."""
    local_read(hass).entries.pop(entry.data[CONF_GRANT], None)
    await local_read(hass).async_forget(entry.data[CONF_GRANT])
