"""New voice devices in the home: found, reported to kombify, and checked in once Home Assistant has set them up.

Two sources find devices. Home Assistant's own discovery, and in a StackKits-managed home, where Home Assistant sits on
an isolated network without multicast, a small helper on the host that browses for it and hands over what it saw on a
private socket. Both end as ordinary Home Assistant discoveries; adding a device stays the person's decision there.
Google Cast and Sonos would then look for their players by multicast themselves, so they are told where those are.
"""

import asyncio
import base64
from fnmatch import fnmatch
import hashlib
import hmac
from ipaddress import ip_address
import json
import logging
from pathlib import Path
import re
from typing import Any

from homeassistant.config_entries import (
    SIGNAL_CONFIG_ENTRY_CHANGED,
    SOURCE_IGNORE,
    SOURCE_SYSTEM,
    SOURCE_ZEROCONF,
    ConfigEntry,
    ConfigEntryChange,
    ConfigEntryState,
)
from homeassistant.const import STATE_UNAVAILABLE
from homeassistant.core import CALLBACK_TYPE, HomeAssistant, callback
from homeassistant.data_entry_flow import UnknownFlow
from homeassistant.helpers import device_registry as dr, discovery_flow, entity_registry as er
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.event import async_track_state_added_domain
from homeassistant.helpers.service_info import zeroconf
from homeassistant.loader import async_get_zeroconf

from .api import KombifyClient
from .auth import KombifyError, KombifySignInNeeded
from .const import DOMAIN, LAN_DISCOVERY_SOCKET

_LOGGER = logging.getLogger(__name__)

_CHECK_IN_EVERY = 5 * 60
_SOCKET_RETRY = 30
_MAX_LINE = 8192
_MAX_DEVICES = 32
_ESPHOME = "_esphomelib._tcp.local."
_SATELLITE = "assist_satellite"
_CAST = "cast"
_CAST_TYPE = "_googlecast._tcp.local."
_CAST_HOSTS = "known_hosts"
_SONOS = "sonos"
_SONOS_TYPE = "_sonos._tcp.local."

VOICE_PE = "home-assistant-voice-pe"
ECHO_TECHO5 = "echo-techo5"
KOMBIFY_TECHO5 = "techo5-echo-show"
# The board a converted Echo announces is Amazon's name of the model.
_ECHO_BOARDS = {"checkers", "cronos", "crown", "athena", "radar", "donut", "crumpet", "cupcake"}


@callback
def async_offer_sign_in(hass: HomeAssistant) -> None:
    """Show kombify under the discovered devices of a home that StackKits manages."""
    discovery_flow.async_create_flow(hass, DOMAIN, {"source": SOURCE_SYSTEM}, {})


def device_id(hardware_id: str, subject: str) -> str:
    """Name a device the way every kombify device is named: stable for this person, and no hardware address."""
    digest = hmac.new(hardware_id.encode(), f"kombify-connect-device:v1:{subject}".encode(), hashlib.sha256).digest()
    return "dev_" + base64.urlsafe_b64encode(digest).decode().rstrip("=")


def _recognized(properties: dict[str, Any]) -> str | None:
    """Name the voice device behind an ESPHome announcement. Any other ESPHome device is not kombify's business."""
    project = str(properties.get("project_name", ""))
    if project.endswith("Home Assistant Voice PE"):
        return VOICE_PE
    if project.startswith("kombify-techo5"):
        return KOMBIFY_TECHO5
    return ECHO_TECHO5 if properties.get("board") in _ECHO_BOARDS else None


class HomeDevices:
    """Reports the home's voice devices to the person's kombify."""

    def __init__(self, hass: HomeAssistant, entry: ConfigEntry, client: KombifyClient) -> None:
        """Belong to the one kombify entry, whose unique id is the person's account id."""
        self._hass = hass
        self._entry = entry
        self._client = client
        self._subject = str(entry.unique_id)
        self._reported: set[str] | None = None
        self._changed = asyncio.Event()

    @callback
    def async_listen(self) -> None:
        """Look again as soon as a device is discovered or a satellite appears."""

        @callback
        def changed(*_: Any) -> None:
            self._changed.set()

        self._entry.async_on_unload(self._hass.config_entries.flow.async_subscribe_flow(changed))
        self._entry.async_on_unload(async_track_state_added_domain(self._hass, _SATELLITE, changed))

    async def async_run(self) -> None:
        """Report until cancelled."""
        while True:
            self._changed.clear()
            try:
                await self._async_check_in()
                await self._async_report_found()
            except KombifySignInNeeded:
                self._entry.async_start_reauth(self._hass)
                return
            except KombifyError as err:
                _LOGGER.debug("The home's devices were not reported: %s", err.code)
            try:
                async with asyncio.timeout(_CHECK_IN_EVERY):
                    await self._changed.wait()
                # Several devices often answer at once after a restart.
                await asyncio.sleep(2)
            except TimeoutError:
                pass

    async def _async_report_found(self) -> None:
        found: dict[str, str] = {}

        def matches(info: zeroconf.ZeroconfServiceInfo) -> bool:
            mac = info.properties.get("mac")
            if info.type == _ESPHOME and mac and (kind := _recognized(info.properties)):
                found[device_id(dr.format_mac(mac), self._subject)] = kind
            return False

        self._hass.config_entries.flow.async_progress_by_init_data_type(zeroconf.ZeroconfServiceInfo, matches)
        if not found:
            return
        if self._reported is None:
            self._reported = await self._client.async_known_devices()
        for identifier, kind in found.items():
            if identifier not in self._reported:
                status = await self._client.async_report_found(kind, identifier)
                _LOGGER.debug("Reported a found %s: %s", kind, status)
                # A refusal is tried again: kombify may be busy, or not know this kind of device yet.
                if status < 400 or status == 409:
                    self._reported.add(identifier)

    async def _async_check_in(self) -> None:
        entities, devices = er.async_get(self._hass), dr.async_get(self._hass)
        satellites = [state for state in self._hass.states.async_all(_SATELLITE) if state.state != STATE_UNAVAILABLE]
        for state in satellites[:_MAX_DEVICES]:
            entity = entities.async_get(state.entity_id)
            device = devices.async_get(entity.device_id) if entity and entity.device_id else None
            if entity is None or device is None:
                continue
            mac = next((value for kind, value in device.connections if kind == dr.CONNECTION_NETWORK_MAC), None)
            status = await self._client.async_check_in(
                device_id(mac or entity.unique_id, self._subject),
                (device.name_by_user or device.name or "Voice satellite")[:64],
                _board(entity.platform, device.manufacturer, device.model),
                re.sub(r"[^0-9A-Za-z.+-].*", "", device.sw_version or "")[:32] or "unknown",
            )
            if status >= 400:
                _LOGGER.debug("A voice satellite was not checked in: %s", status)


def _board(platform: str, manufacturer: str | None, model: str | None) -> str:
    if (model or "").endswith("Home Assistant Voice PE"):
        return VOICE_PE
    if manufacturer == "kombify-techo5":
        return KOMBIFY_TECHO5
    if manufacturer == "TECHO5":
        return ECHO_TECHO5
    return f"{re.sub('[^a-z0-9]+', '-', platform)[:40]}-voice-satellite"


class _Players:
    """Tells Google Cast and Sonos where the players are that the helper sees.

    Both forget the discovery that started their setup and look again by multicast, which does not reach Home Assistant
    here. Cast asks every address it is given; Sonos takes a speaker from a discovery that arrives while it runs.
    """

    def __init__(self, hass: HomeAssistant) -> None:
        """Know no player yet."""
        self._hass = hass
        self._seen: dict[str, zeroconf.ZeroconfServiceInfo] = {}
        # The last address of every Cast device, also of one that is switched off and may come back with another.
        self._cast: dict[str, str] = {}
        self._told: set[str] = set()

    @callback
    def async_listen(self) -> CALLBACK_TYPE:
        """Tell an integration as soon as the person has added it."""
        return async_dispatcher_connect(self._hass, SIGNAL_CONFIG_ENTRY_CHANGED, self._async_entry_changed)

    @callback
    def async_found(self, info: zeroconf.ZeroconfServiceInfo) -> None:
        """Keep a player, and give Cast its address. A running Sonos takes it from the discovery itself."""
        if info.type not in (_CAST_TYPE, _SONOS_TYPE):
            return
        self._seen[info.name] = info
        if info.type == _CAST_TYPE:
            self._async_place(info)

    @callback
    def async_lost(self, name: str) -> None:
        """Forget a player that left. Cast keeps its address until the device shows up at another one."""
        self._seen.pop(name, None)

    @callback
    def _async_entry_changed(self, change: ConfigEntryChange, entry: ConfigEntry) -> None:
        if entry.source == SOURCE_IGNORE:
            return
        if entry.domain == _CAST and change is ConfigEntryChange.ADDED:
            # Before its setup, which reads the addresses once.
            self._async_set_addresses(entry, [*(entry.data.get(_CAST_HOSTS) or []), *self._cast.values()])
        elif entry.domain == _SONOS and entry.state is not ConfigEntryState.LOADED:
            self._told.discard(entry.entry_id)
        elif entry.domain == _SONOS and entry.entry_id not in self._told:
            self._told.add(entry.entry_id)
            for info in [info for info in self._seen.values() if info.type == _SONOS_TYPE]:
                # Not as a new discovery: the one the person just accepted still counts as running and would hide it.
                self._hass.async_create_background_task(
                    self._hass.config_entries.flow.async_init(_SONOS, context={"source": SOURCE_ZEROCONF}, data=info),
                    "kombify sonos discovery",
                )

    @callback
    def _async_place(self, info: zeroconf.ZeroconfServiceInfo) -> None:
        """Give Cast the address of a device that is new or has moved, and take back the one it left."""
        addresses = [str(ip) for ip in info.ip_addresses if ip.version == 4 and not ip.is_link_local]
        before = self._cast.get(info.name)
        if not addresses or before in addresses:
            return
        address = addresses[0]
        # Cast asks a screen only once. At the address of a device that is gone, it has to be made to ask again.
        gone = [name for name, held in self._cast.items() if held == address and name not in self._seen]
        for name in gone:
            del self._cast[name]
        self._cast[info.name] = address
        for entry in self._hass.config_entries.async_entries(_CAST, include_ignore=False):
            hosts = entry.data.get(_CAST_HOSTS) or []
            if gone:
                hosts = [host for host in hosts if host != address]
                self._async_set_addresses(entry, hosts)
            kept = [host for host in hosts if host != before or host in self._cast.values()]
            self._async_set_addresses(entry, [*kept, address])

    @callback
    def _async_set_addresses(self, entry: ConfigEntry, addresses: list[str]) -> None:
        hosts = list(dict.fromkeys(addresses))
        if hosts != list(entry.data.get(_CAST_HOSTS) or []):
            self._hass.config_entries.async_update_entry(entry, data={**entry.data, _CAST_HOSTS: hosts})


async def async_read_lan(hass: HomeAssistant) -> None:
    """Pass on what the host's discovery helper sees. Ends at once where there is no helper."""
    path = Path(LAN_DISCOVERY_SOCKET)
    if not await hass.async_add_executor_job(path.parent.is_dir):
        return
    matchers = await async_get_zeroconf(hass)
    players = _Players(hass)
    players.async_listen()
    while True:
        try:
            reader, writer = await asyncio.open_unix_connection(str(path), limit=_MAX_LINE)
        except OSError:
            await asyncio.sleep(_SOCKET_RETRY)
            continue
        try:
            while line := await reader.readline():
                _async_handle(hass, matchers, players, line)
        except (OSError, ValueError) as err:
            _LOGGER.debug("Reading the discovery helper ended: %s", type(err).__name__)
        finally:
            writer.close()
        await asyncio.sleep(_SOCKET_RETRY)


@callback
def _async_handle(
    hass: HomeAssistant, matchers: dict[str, list[dict[str, Any]]], players: _Players, line: bytes
) -> None:
    """Turn one sighting into the discovery Home Assistant would have made itself."""
    try:
        record = json.loads(line)
        if record["schema"] != "kombify.lan_discovery.v1":
            return
        addresses = [ip_address(value) for value in record["addresses"]]
        info = zeroconf.ZeroconfServiceInfo(
            ip_address=addresses[0],
            ip_addresses=addresses,
            port=int(record["port"]),
            hostname=str(record["hostname"]),
            type=str(record["type"]),
            name=str(record["name"]),
            properties={str(key): str(value) for key, value in record["properties"].items()},
        )
    except (AttributeError, IndexError, KeyError, TypeError, ValueError):
        _LOGGER.debug("The discovery helper sent a line that cannot be read")
        return
    if record.get("event") == "lost":
        players.async_lost(info.name)
        for flow in hass.config_entries.flow.async_progress_by_init_data_type(
            zeroconf.ZeroconfServiceInfo, lambda known: known.type == info.type and known.name == info.name
        ):
            try:
                hass.config_entries.flow.async_abort(flow["flow_id"])
            except UnknownFlow:
                continue
        return
    players.async_found(info)
    for matcher in matchers.get(info.type, []):
        if _matches(matcher, info):
            discovery_flow.async_create_flow(hass, matcher["domain"], {"source": SOURCE_ZEROCONF}, info)


def _matches(matcher: dict[str, Any], info: zeroconf.ZeroconfServiceInfo) -> bool:
    if "name" in matcher and not fnmatch(info.name.lower(), matcher["name"]):
        return False
    return all(
        fnmatch(str(info.properties.get(key) or "").lower(), pattern)
        for key, pattern in matcher.get("properties", {}).items()
    )
