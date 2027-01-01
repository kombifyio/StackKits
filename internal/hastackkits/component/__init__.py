"""What Home Assistant needs to know about the home that StackKits set up around it.

It sits on an isolated container network behind the router of the home. Two things do not work there by themselves:

- Home Assistant treats the `http:` part of its configuration as a trial and drops it after five minutes unless a person
  confirms it in the browser. Without it, every request that comes through the router is refused with 400.
- A voice device or speaker is given an address of the container network for its audio, which it cannot reach.

It also tells StackKits on the node which installation it is talking to, so that the rooms of one Home Assistant are
never taken for those of another. And it shows the theme of the home until somebody here chooses a theme.
"""

import asyncio
from collections.abc import Awaitable, Callable
from functools import wraps
import hashlib
from ipaddress import IPv4Interface, ip_address, ip_network
import json
import logging
from pathlib import Path
import re
from typing import Any

from homeassistant.components import websocket_api
from homeassistant.components.http.config import async_get_and_load_store
from homeassistant.const import EVENT_HOMEASSISTANT_STARTED
from homeassistant.core import Event, HomeAssistant
from homeassistant.helpers import config_validation as cv, instance_id
from homeassistant.helpers.network import is_hass_url
from homeassistant.helpers.typing import ConfigType
from homeassistant.setup import async_when_setup

_LOGGER = logging.getLogger(__name__)

DOMAIN = "stackkits"
# The theme StackKits makes from the Stack Identity (foundation/app_identity_looks.cue).
_HOME_THEME = "Homelab"
CONFIG_SCHEMA = cv.empty_config_schema(DOMAIN)

# The LAN discovery helper on the host; the directory exists only where it runs.
_SOCKET = Path("/run/kombify-lan-discovery/discovery.sock")
_ADDRESS_SCHEMA = "stackkits.lan_address.v1"
_SOCKET_RETRY = 5
_MAX_LINE = 8192

# The only two paths the router lets through on the LAN. Both end in a random name that Home Assistant makes for one
# piece of audio.
_AUDIO = re.compile(r"https?://[^/]+(/api/(?:tts_proxy|esphome/ffmpeg_proxy)/.+)")
# Everything that carries an address to an ESPHome device: a spoken answer, an announcement, a media player.
_SENDERS = ("send_voice_assistant_event", "send_voice_assistant_announcement_await_response", "media_player_command")


async def async_setup(hass: HomeAssistant, config: ConfigType) -> bool:
    """Name this installation, keep the router trusted, and give voice devices an address they reach."""
    websocket_api.async_register_command(hass, _installation)
    websocket_api.async_register_command(hass, _home_graph_backup)
    await _async_keep_router_trusted(hass, config.get("http"))
    if await hass.async_add_executor_job(_SOCKET.parent.is_dir):
        lan = _Lan()
        hass.async_create_background_task(lan.async_follow(), "stackkits lan address")
        async_when_setup(hass, "esphome", _audio_over_lan(lan))
    async_when_setup(hass, "frontend", _async_show_home_theme)
    return True


# Read by internal/homegraph over the local WebSocket.
@websocket_api.websocket_command({"type": "stackkits/installation"})
@websocket_api.require_admin
@websocket_api.async_response
async def _installation(hass: HomeAssistant, connection: websocket_api.ActiveConnection, msg: dict[str, Any]) -> None:
    """Name this installation without giving away its own ID.

    The personal kombify integration computes the same name in home_link.async_installation
    so kombify recognizes one Home Assistant on both routes. Change them only together.
    """
    name = _installation_name(await instance_id.async_get(hass))
    if name is None:
        connection.send_error(msg["id"], "installation_unavailable", "Home Assistant has no valid instance ID")
        return
    connection.send_result(msg["id"], {"installation": name})


def _installation_name(value: str) -> str | None:
    if (
        not isinstance(value, str)
        or not re.fullmatch(r"[a-fA-F0-9]{32}|[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}", value)
        or not value.replace("-", "").strip("0")
    ):
        return None
    return f"home-assistant-{hashlib.sha256(value.encode()).hexdigest()[:32]}"


@websocket_api.websocket_command({"type": "stackkits/home_graph_backup", "installation": str, "request": str})
@websocket_api.require_admin
@websocket_api.async_response
async def _home_graph_backup(
    hass: HomeAssistant, connection: websocket_api.ActiveConnection, msg: dict[str, Any]
) -> None:
    """Return a receipt for this request only. Keep credentials and the actual archive here."""
    request = msg.get("request")
    try:
        from .backup import BackupPending, async_backup  # noqa: PLC0415

        instance = await instance_id.async_get(hass)
        name = _installation_name(instance)
        if (
            name is None
            or name != msg.get("installation")
            or not isinstance(request, str)
            or not re.fullmatch(r"[a-f0-9]{32}", request)
        ):
            raise ValueError
        try:
            identifier = await async_backup(hass, instance, request)
        except BackupPending:
            connection.send_error(msg["id"], "backup_pending", "Retry this backup request after Home Assistant is ready")
            return
        if await instance_id.async_get(hass) != instance:
            raise ValueError
    except Exception:  # Archive and integration errors can contain private paths or settings.
        connection.send_error(msg["id"], "backup_unverified", "A local Home Assistant backup could not be verified")
        return
    connection.send_result(msg["id"], {"installation": name, "request": request, "backup_id": identifier})


async def _async_keep_router_trusted(hass: HomeAssistant, wanted: dict[str, Any] | None) -> None:
    """Confirm the `http:` part StackKits wrote, in place of the click Home Assistant waits for.

    What a person set in Home Assistant's own interface stays, as long as the router remains trusted.
    """
    if not wanted or not wanted.get("use_x_forwarded_for"):
        return

    def missing(settings: dict[str, Any] | None) -> list[str]:
        # Networks, not text: the file says 127.0.0.1 where Home Assistant keeps 127.0.0.1/32.
        known = [ip_network(proxy) for proxy in (settings or {}).get("trusted_proxies", [])]
        return [str(proxy) for proxy in map(ip_network, wanted["trusted_proxies"]) if proxy not in known]

    def trusts(settings: dict[str, Any] | None) -> bool:
        return bool(settings and settings.get("use_x_forwarded_for") and not missing(settings))

    store = await async_get_and_load_store(hass)
    if trusts(store.stable):
        return
    if trusts(store.pending) and store.pending["error"] is None:
        # The first start of this home: the running server already has the settings.
        await store.async_promote_pending()
        return
    # The trial of an earlier start ran out. This start runs without the settings, the next one has them.
    proxies = [*store.stable.get("trusted_proxies", []), *missing(store.stable)]
    await store.async_set_pending({**store.stable, "use_x_forwarded_for": True, "trusted_proxies": proxies})
    await store.async_promote_pending()

    async def restart(_: Event) -> None:
        _LOGGER.warning("Restarting once to trust the router of this home again")
        await hass.services.async_call("homeassistant", "restart")

    hass.bus.async_listen_once(EVENT_HOMEASSISTANT_STARTED, restart)


async def _async_show_home_theme(hass: HomeAssistant, _: str) -> None:
    """Make the theme of the home the default one while nobody chose a default.

    Home Assistant stores a default theme as soon as an administrator sets one, also when that is its own. Every person
    can still choose another theme in their profile.
    """
    from homeassistant.components.frontend.helpers import (  # noqa: PLC0415 - loaded only with the frontend
        DATA_DEFAULT_THEME,
        DATA_THEMES,
        DATA_THEMES_STORE,
    )

    if _HOME_THEME not in hass.data.get(DATA_THEMES, {}):
        return
    chosen = await hass.data[DATA_THEMES_STORE].async_load()
    if not isinstance(chosen, dict) or DATA_DEFAULT_THEME not in chosen:
        hass.data[DATA_DEFAULT_THEME] = _HOME_THEME


class _Lan:
    """The addresses of the host on the home network, as the helper reports them."""

    def __init__(self) -> None:
        """Know no address yet."""
        self._default = ""
        self._interfaces: list[IPv4Interface] = []

    def toward(self, device: str) -> str:
        """Name the address of the host that a device reaches: on its own network if the host is there too."""
        try:
            ip = ip_address(device)
        except ValueError:
            return self._default
        return next((str(own.ip) for own in self._interfaces if ip in own.network), self._default)

    async def async_follow(self) -> None:
        """Read the helper until Home Assistant stops. It reports again when the address changes."""
        while True:
            try:
                reader, writer = await asyncio.open_unix_connection(str(_SOCKET), limit=_MAX_LINE)
                try:
                    while line := await reader.readline():
                        self._read(line)
                finally:
                    writer.close()
            except (OSError, ValueError) as err:
                _LOGGER.debug("The LAN helper cannot be read: %s", type(err).__name__)
            await asyncio.sleep(_SOCKET_RETRY)

    def _read(self, line: bytes) -> None:
        record = json.loads(line)
        if record.get("schema") == _ADDRESS_SCHEMA:
            self._interfaces = [IPv4Interface(value) for value in record["interfaces"]]
            self._default = str(record["address"])


def _audio_over_lan(lan: _Lan) -> Callable[[HomeAssistant, str], Awaitable[None]]:
    """Exchange the address of audio at the one place where it leaves for the device.

    Setting `internal_url` instead would also change the links people open, and Home Assistant itself has to keep
    reading its own media without the detour over the router.
    """

    async def patch(hass: HomeAssistant, _: str) -> None:
        from aioesphomeapi import APIClient  # noqa: PLC0415 - loaded only in a home that has such a device

        def reachable(client: APIClient, value: Any) -> Any:
            if isinstance(value, dict):
                return {key: reachable(client, item) for key, item in value.items()}
            if not isinstance(value, str) or not (audio := _AUDIO.fullmatch(value)) or not is_hass_url(hass, value):
                return value
            host = lan.toward(client.connected_address or client.address)
            return f"http://{host}{audio[1]}" if host else value

        def exchanging(send: Callable[..., Any]) -> Callable[..., Any]:
            @wraps(send)
            def with_reachable_addresses(client: APIClient, *args: Any, **kwargs: Any) -> Any:
                return send(client, *(reachable(client, arg) for arg in args), **reachable(client, kwargs))

            return with_reachable_addresses

        for name in _SENDERS:
            if send := getattr(APIClient, name, None):
                setattr(APIClient, name, exchanging(send))
            else:
                _LOGGER.warning("This Home Assistant has no %s: voice devices may stay silent", name)

    return patch
