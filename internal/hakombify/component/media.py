"""What kombify may show and control on the players of this home: `media.overview`, `media.show`, `media.command`,
`media.control` and `media.volume`.

The same rules as in every other kombify home: only a public https address, only on a player whose integration really
shows what it is given, every target is checked before anything changes on one of them, and only the named players play.
The player fetches the address itself, or its integration does it for the player. Libraries, a slideshow, a queue and
announcements need a kombify home server.

Of a player kombify learns the name, room, volume, whether it is on and plays, and what it can be told: its commands, its
inputs with the one that is selected, and the keys of its remote control. What it plays stays in the home, except for what
kombify itself put there.

A control acts on one player and never on its group. A key goes to that player or to the remote control of the same
device, and only with a name of `media_keys`.

An entity id means something in one Home Assistant only, so every id of a target or session names this one as well:
`ha:<installation>:<entity id>`. An id without an installation, or with another one, is refused before anything changes.
"""

import asyncio
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass, field
from datetime import datetime, timedelta
import hashlib
import logging
import math
from pathlib import PurePosixPath
import re
import secrets
import time
from typing import Any
import unicodedata
from urllib.parse import unquote, urlsplit

from homeassistant.const import ATTR_ENTITY_ID, STATE_OFF, STATE_UNAVAILABLE, STATE_UNKNOWN
from homeassistant.core import Context, HomeAssistant, State, callback
from homeassistant.exceptions import HomeAssistantError, ServiceNotFound, ServiceValidationError
from homeassistant.helpers import device_registry as dr, entity_registry as er
from homeassistant.helpers.entity import entity_sources
from homeassistant.helpers.network import is_hass_url
from homeassistant.util import dt as dt_util

from .home import HomeRefusal, _area, _plain
from .media_keys import KEYS, REMOTE_KEYS, REMOTE_ORDER, WEBOS, keys_on

_LOGGER = logging.getLogger(__name__)

_OVERVIEW = "media.overview"
_SHOW = "media.show"
_COMMAND = "media.command"
_CONTROL = "media.control"
_VOLUME = "media.volume"
# Every operation: whether it changes something, and the parameters it takes.
MEDIA_OPERATIONS: dict[str, tuple[bool, set[str]]] = {
    _OVERVIEW: (False, set()),
    _SHOW: (True, {"url", "media", "targetIds", "title"}),
    _COMMAND: (True, {"sessionId", "command", "showId", "position", "on", "mode"}),
    _CONTROL: (True, {"targetId", "action", "on", "input", "key", "repeats"}),
    _VOLUME: (True, {"targetId", "volume"}),
}

_DOMAIN = "media_player"
_PREFIX = "ha:"
_MAX_PLAYERS = 200
_MAX_TARGETS = 32
_MAX_INPUTS = 64
# Bits of a player's `supported_features`.
_PAUSE, _SEEK, _VOLUME_SET, _VOLUME_MUTE, _PREVIOUS, _NEXT, _TURN_ON, _TURN_OFF = 1, 2, 4, 8, 16, 32, 128, 256
_PLAY_MEDIA, _VOLUME_STEP, _SELECT_SOURCE, _STOP = 512, 1024, 2048, 4096
_PLAY, _SHUFFLE, _REPEAT, _GROUPING = 16384, 32768, 262144, 524288

# What `media_player.play_media` of an integration does with an address: the media it shows, read in the source of Home
# Assistant 2026.12. An integration that is not listed offers nothing, so a player never claims more than it does.
_SHOWN: dict[str, tuple[str, ...]] = {
    "cast": ("image", "video", "audio"),
    "dlna_dmr": ("image", "video", "audio"),
    "fully_kiosk": ("video", "audio"),
    "kodi": ("video", "audio"),
    "roku": ("video", "audio"),
} | dict.fromkeys(
    (
        "bang_olufsen",
        "bluesound",
        "esphome",
        "heos",
        "linkplay",
        "mpd",
        "music_assistant",
        "openhome",
        "sonos",
        "squeezebox",
        "vlc_telnet",
        "wiim",
        "yamaha_musiccast",
    ),
    ("audio",),
)
# These change the channel or start an app and do nothing with a picture, film or sound at an address, although they have
# the feature. Some of them even answer success.
_TUNER_ONLY = {"androidtv_remote", "braviatv", "onkyo", "panasonic_viera", "philips_js", "samsungtv", "webostv"}
_KINDS = {"image": "photos", "video": "films", "audio": "music"}
_PICTURE_TYPES = {
    ".png": "image/png",
    ".gif": "image/gif",
    ".webp": "image/webp",
    ".avif": "image/avif",
    ".bmp": "image/bmp",
    ".svg": "image/svg+xml",
}
# Every command: the service it calls, the feature it needs, and what the session is afterwards.
_COMMANDS = {
    "pause": ("media_pause", _PAUSE, "paused"),
    "resume": ("media_play", _PLAY, "playing"),
    "next": ("media_next_track", _NEXT, "playing"),
    "previous": ("media_previous_track", _PREVIOUS, "playing"),
    "stop": ("media_stop", _STOP, "paused"),
    "seek": ("media_seek", _SEEK, None),
    "shuffle": ("shuffle_set", _SHUFFLE, None),
    "repeat": ("repeat_set", _REPEAT, None),
}
# The commands with a value: the parameter that carries it and the field of the service. The session goes on as it is.
_COMMAND_VALUES = {
    "seek": ("position", "seek_position"),
    "shuffle": ("on", "shuffle"),
    "repeat": ("mode", "repeat"),
}
_REPEAT_MODES = ("off", "one", "all")
_SEEK_MAX = 864_000
# Every action of `media.control` and the parameters it takes besides the player. All but `repeats` are needed.
_ACTIONS: dict[str, set[str]] = {
    "turn_on": set(),
    "turn_off": set(),
    "mute": {"on"},
    "volume_up": {"repeats"},
    "volume_down": {"repeats"},
    "input": {"input"},
    "key": {"key", "repeats"},
}
_MAX_REPEATS = 20
# The pause after a press in seconds. Home Assistant's own, 0.4, would make every single press that slow.
_KEY_DELAY = 0.1

# Start and confirmation together stay below the time one request may take, however many players there are.
_START_WINDOW = 10.0
_PART_WINDOW = 4.0
_PART_STEP = 0.1
_JOIN_WINDOW = 4.0
_GROUP_WINDOW = 3.0
_CONFIRM_WINDOW = 7.0
_CONFIRM_STEP = 0.5
_CALL_WINDOW = 15.0
_MAX_SHOWS = 64

_ID = re.compile(r"[A-Za-z0-9][A-Za-z0-9._:-]{0,127}")
_ENTITY_ID = re.compile(r"media_player\.[a-z0-9_]{1,242}")
_TARGET_ID = re.compile(rf"{_PREFIX}(home-assistant-[0-9a-f]{{32}}):({_ENTITY_ID.pattern})")
_ADDRESS = re.compile(r"https://[A-Za-z0-9\-._~:/?\[\]@!$&'()*+,;=%]+")
_ADDRESS_MAX = 2048
# A public name: at least two labels, and the last one starts with a letter, which an IP address never does.
_PUBLIC_NAME = re.compile(r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?")
# Names that never lead to the public web, and Home Assistant's own remote address.
_HOME_NAMES = (
    ".local",
    ".localhost",
    ".localdomain",
    ".internal",
    ".intranet",
    ".lan",
    ".home",
    ".corp",
    ".private",
    ".arpa",
    ".test",
    ".example",
    ".invalid",
    ".onion",
    ".alt",
    ".fritz.box",
    ".speedport.ip",
    ".ui.nabu.casa",
)
_TITLE_MAX = 200
_FILE_TITLE_MAX = 80

# Refuses with a `HomeRefusal` when the request that started a show may no longer act on this home.
type _Check = Callable[[float], Awaitable[None]]


def _unreachable() -> HomeRefusal:
    return HomeRefusal("media_target_unreachable", 409)


def _not_playable() -> HomeRefusal:
    return HomeRefusal("media_item_not_playable", 422)


def _unsupported() -> HomeRefusal:
    """The player does not take this command or control."""
    return HomeRefusal("media_command_unsupported", 422)


def _unknown_outcome() -> HomeRefusal:
    return HomeRefusal("media_outcome_unknown", 502)


def _group_unconfirmed() -> HomeRefusal:
    """A group may have changed, but nobody was given the address."""
    return HomeRefusal("media_group_unconfirmed", 502)


def _invalid() -> HomeRefusal:
    return HomeRefusal("homelab_app_params_invalid", 400)


def _line(text: str, limit: int) -> str:
    """Return the text as one line without invisible characters, which could hide or turn around what is read."""
    kept = "".join(
        " " if c.isspace() else c
        for c in text
        if c.isspace() or unicodedata.category(c) not in ("Cc", "Cf", "Co", "Cs")
    )
    return " ".join(kept.replace("\ufffd", "").split())[:limit].strip()


def _whole(value: object, lowest: int, highest: int) -> bool:
    return isinstance(value, int) and not isinstance(value, bool) and lowest <= value <= highest


def _input_name(value: object) -> bool:
    """Whether this is a name on one line. It goes to the device as it is, so nothing is taken out of it."""
    return (
        isinstance(value, str)
        and bool(value.strip())
        and len(value) <= 128
        and not any(unicodedata.category(c) in ("Cc", "Cs") or c in "\u2028\u2029" for c in value)
    )


def _public_address(address: str) -> bool:
    """Whether this is an https address with the form of a public name.

    Refused are an IP address in any notation, a name of a home network, a user name or password and a fragment. The
    name is not resolved and the address not opened.
    """
    if len(address) > _ADDRESS_MAX or not _ADDRESS.fullmatch(address):
        return False
    try:
        parsed = urlsplit(address)
        host, port = parsed.hostname or "", parsed.port
    except ValueError:
        return False
    if "@" in parsed.netloc or parsed.netloc.endswith(":") or port == 0:
        return False
    return len(host) <= 253 and bool(_PUBLIC_NAME.fullmatch(host)) and not f".{host}".endswith(_HOME_NAMES)


def _title_of(address: str) -> str:
    """Name a show that got no title: the file name of the address, else its host."""
    parsed = urlsplit(address)
    return _line(PurePosixPath(unquote(parsed.path)).name, _FILE_TITLE_MAX) or str(parsed.hostname)


def _extension(address: str) -> str:
    return PurePosixPath(urlsplit(address).path).suffix.lower()


def _target_id(installation: str, entity_id: str) -> str:
    """Return the id of a player as a target and as a session."""
    return f"{_PREFIX}{installation}:{entity_id}"


def _player_of(target_id: str) -> tuple[str, str] | None:
    """Read a `_target_id` back into installation and entity id, or answer None for anything else."""
    match = _TARGET_ID.fullmatch(target_id)
    return (match[1], match[2]) if match else None


def _group_of(state: State | None) -> tuple[str, ...]:
    """The players that play together with this one, itself included and the leader first. Empty when it plays alone.

    A player that lists others but not itself is a fixed group with a name of its own. It is one target. A member that
    Home Assistant cannot name stays in the group as an empty name, so it counts as somebody nobody selected.
    """
    members = state.attributes.get("group_members") if state else None
    if state is None or not isinstance(members, (list, tuple)) or len(members) < 2 or state.entity_id not in members:
        return ()
    return tuple(member if isinstance(member, str) else "" for member in members)


def _time(at: datetime) -> str:
    return dt_util.as_utc(at).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def _progress(state: State) -> dict[str, Any]:
    """Return how far a film or sound of kombify is, as far as the player says it."""

    def seconds(name: str) -> float | None:
        value = state.attributes.get(name)
        known = isinstance(value, (int, float)) and not isinstance(value, bool) and math.isfinite(value) and value >= 0
        return value if known else None

    progress: dict[str, Any] = {}
    if (position := seconds("media_position")) is not None:
        progress["position"] = position
        if isinstance(at := state.attributes.get("media_position_updated_at"), datetime):
            progress["position_updated_at"] = _time(at)
    if duration := seconds("media_duration"):
        progress["duration"] = duration
    return progress


@dataclass(frozen=True, slots=True)
class _Player:
    """A player and the facts about its device that decide what it shows."""

    installation: str
    state: State
    integration: str
    device_domains: frozenset[str]
    model: str
    # The remote controls of the same device, as integration and entity id: reviewed ones that answer.
    remotes: tuple[tuple[str, str], ...] = ()

    @property
    def entity_id(self) -> str:
        return self.state.entity_id

    @property
    def target_id(self) -> str:
        return _target_id(self.installation, self.entity_id)

    @property
    def target_ids(self) -> list[str]:
        """The ids of this player and of everyone it plays together with."""
        return [_target_id(self.installation, entity_id) for entity_id in dict.fromkeys((self.entity_id, *self.group))]

    @property
    def device_class(self) -> str:
        return str(self.state.attributes.get("device_class") or "")

    @property
    def away(self) -> bool:
        return self.state.state in (STATE_UNAVAILABLE, STATE_UNKNOWN)

    @property
    def name(self) -> str:
        return _plain(self.state.attributes.get("friendly_name")) or self.entity_id

    def can(self, feature: int) -> bool:
        features = self.state.attributes.get("supported_features")
        return isinstance(features, int) and bool(features & feature)

    @property
    def off(self) -> bool:
        return self.state.state == STATE_OFF

    @property
    def reachable(self) -> bool:
        """Whether something can be done with the player as it is.

        A television or receiver that Home Assistant cannot switch on stays off whatever it is told. Any other player may
        start with what it is given.
        """
        return not self.away and (not self.off or self.can(_TURN_ON) or self.device_class not in ("tv", "receiver"))

    @property
    def muted(self) -> bool | None:
        """Whether the player is muted, or None when it does not say so."""
        muted = self.state.attributes.get("is_volume_muted")
        return muted if isinstance(muted, bool) and not self.off else None

    @property
    def level(self) -> int | None:
        """The volume from 0 to 100, or None when the player tells none."""
        level = self.state.attributes.get("volume_level")
        if not isinstance(level, (int, float)) or not math.isfinite(level):
            return None
        return max(0, min(100, int(level * 100 + 0.5)))

    @property
    def steps(self) -> bool:
        """Whether the volume moves by one step: Home Assistant does it from a volume it knows where the player cannot."""
        return not self.off and (self.can(_VOLUME_STEP) or (self.can(_VOLUME_SET) and self.level is not None))

    @property
    def mutes(self) -> bool:
        """Whether the player can be muted and says whether it is. Without that one that only toggles does the opposite."""
        return self.can(_VOLUME_MUTE) and self.muted is not None

    @property
    def inputs(self) -> list[str]:
        """The names the player can be switched to now. Android Debug Bridge closes an app whose name starts with `!`."""
        names = self.state.attributes.get("source_list")
        if self.off or not self.can(_SELECT_SOURCE) or not isinstance(names, (list, tuple)):
            return []
        kept = dict.fromkeys(name for name in names if _input_name(name) and not name.startswith("!"))
        return list(kept)[:_MAX_INPUTS]

    @property
    def keypad(self) -> tuple[str | None, Mapping[str, str]]:
        """The entity that takes the keys of this player and their names there. None when the player has no known keys.

        Of several remote controls the one of the player's own integration counts, else the first of `REMOTE_ORDER`. Two
        of the same integration on one device are ambiguous, so neither is used.
        """
        if self.integration == WEBOS:
            return self.entity_id, REMOTE_KEYS[WEBOS]
        for integration in (self.integration, *REMOTE_ORDER):
            own = [entity_id for platform, entity_id in self.remotes if platform == integration]
            if len(own) == 1:
                return own[0], keys_on(integration, self.device_class == "tv")
        return None, {}

    @property
    def keys(self) -> list[str]:
        """The keys the player takes now. One that is off takes nothing but `power`.

        `power` uses the player's own services where it has them, since they switch to a state and do not toggle.
        """
        if self.off:
            return ["power"] if self.can(_TURN_ON) and (self.integration == WEBOS or self.remotes) else []
        remote, names = self.keypad
        if remote is None:
            return []
        own = {"power": self.can(_TURN_OFF), "volume_up": self.steps, "volume_down": self.steps, "mute": self.mutes}
        return [key for key in KEYS if key in names or own.get(key)]

    @property
    def controls(self) -> list[str]:
        """What `media.control` does with the player now.

        Switching it on and off is named whatever it is, so nobody switches off what kombify cannot switch on again
        without knowing it.
        """
        if self.away:
            return []
        offered = {
            "power_on": self.can(_TURN_ON),
            "power_off": self.can(_TURN_OFF),
            "mute": self.mutes,
            "volume_step": self.steps,
            "input": bool(self.inputs),
            "keys": bool(self.keys),
        }
        return [control for control, there in offered.items() if there]

    @property
    def commands(self) -> list[str]:
        """The session commands the player takes, by the features Home Assistant checks before it runs one."""
        return [command for command, (_, feature, _) in _COMMANDS.items() if self.can(feature)]

    @property
    def shows(self) -> tuple[str, ...]:
        """What the player shows from an address."""
        if not self.can(_PLAY_MEDIA):
            return ()
        if self.integration == "cast" and self.device_class in ("speaker", "receiver"):
            return ("audio",)
        if self._dashboard:
            return ()
        return _SHOWN.get(self.integration, ())

    @property
    def _dashboard(self) -> bool:
        """A display of Music Assistant, which takes nothing but the dashboards of Music Assistant."""
        return self.integration == "music_assistant" and self.device_class == "tv"

    @property
    def group(self) -> tuple[str, ...]:
        """The players that play together with this one: `_group_of` its state."""
        return _group_of(self.state)

    @property
    def leads(self) -> bool:
        """Whether others play what this player plays."""
        return self.group[:1] == (self.entity_id,)

    @property
    def has_picture(self) -> bool:
        """A TV, or a Cast device that is no speaker: Home Assistant gives those no device class at all."""
        if self.device_class == "tv":
            return self.integration not in _TUNER_ONLY and not self._dashboard
        return not self.device_class and (self.integration == "cast" or "cast" in self.device_domains)

    @property
    def form(self) -> str | None:
        """The kind of device, from facts only and never from a name."""
        if self.device_class == "tv":
            return "tv"
        if self.device_class in ("speaker", "receiver"):
            return "speaker"
        domains = self.device_domains | {self.integration}
        if "fully_kiosk" in domains:
            return "tablet"
        if domains & {"androidtv", "androidtv_remote"}:
            return "tv"
        if "sonos" in domains:
            return "speaker"
        if "cast" in domains and not self.device_class:
            return "display" if "hub" in self.model.lower().split() else "tv"
        return None

    def names(self, address: str) -> bool:
        """Whether the player carries this address in any state, so a later report of it may be older than a new call."""
        return self.state.attributes.get("media_content_id") == address

    def holds(self, address: str) -> bool:
        """Whether the player reports exactly this address, also while it still loads."""
        return self.plays(address) or (
            self.state.state == "buffering" and self.state.attributes.get("media_content_id") == address
        )

    def plays(self, address: str) -> bool:
        """Whether the player itself reports exactly this address and shows it now."""
        return (
            self.state.state in ("playing", "paused", "on") and self.state.attributes.get("media_content_id") == address
        )


@callback
def _remotes(hass: HomeAssistant, device: dr.DeviceEntry) -> tuple[tuple[str, str], ...]:
    """Return the remote controls of a device that answer, as integration and entity id.

    Home Assistant keeps one device per integration, so a television that is there twice (Samsung and DLNA) is recognized
    by the network address or UPnP id both name. A name proves nothing.
    """

    def connections(of: dr.DeviceEntry) -> set[tuple[str, str]]:
        # A part of a device (Home Assistant calls it a child) has none.
        return set() if getattr(of, "parent_device_id", None) else of.connections

    entities, devices = er.async_get(hass), dr.async_get(hass)
    found: list[tuple[str, str]] = []
    for platform in REMOTE_KEYS:
        for config_entry in hass.config_entries.async_entries(platform):
            for entry in er.async_entries_for_config_entry(entities, config_entry.entry_id):
                if entry.domain != "remote" or entry.device_id is None:
                    continue
                other = devices.async_get(entry.device_id)
                if other is None or (other.id != device.id and connections(other).isdisjoint(connections(device))):
                    continue
                state = hass.states.get(entry.entity_id)
                if state and state.state not in (STATE_UNAVAILABLE, STATE_UNKNOWN):
                    found.append((platform, entry.entity_id))
    return tuple(found)


@callback
def _player(hass: HomeAssistant, installation: str, state: State) -> _Player:
    entry = er.async_get(hass).async_get(state.entity_id)
    source = entity_sources(hass).get(state.entity_id)
    device = dr.async_get(hass).async_get(entry.device_id) if entry and entry.device_id else None
    return _Player(
        installation=installation,
        state=state,
        integration=entry.platform if entry else str(source["domain"]) if source else "",
        device_domains=frozenset(str(identifier[0]) for identifier in device.identifiers) if device else frozenset(),
        model=str(device.model or "") if device else "",
        remotes=_remotes(hass, device) if device else (),
    )


@dataclass(slots=True)
class _Claim:
    """One player’s claim on a sent address. Players can split up before they report what happened."""

    # Counts the sent addresses of all shows.
    order: int
    # A report of the address would prove nothing: it was there before, or another show sent it too.
    contested: bool
    # The call has not ended. It gives no right yet, and whatever ends before it takes nothing from it.
    sending: bool = True
    # The request got no answer to the call. The claim is good only once the players report the address.
    lost: bool = False
    # Since when this player reports the address.
    at: datetime | None = None

    @property
    def void(self) -> bool:
        """Nobody can ever tell whether this call brought the address. It stays noted, as it contests later claims."""
        return self.lost and self.contested


@dataclass(slots=True)
class _Show:
    """One address kombify put on players, and by target id the claim it has on each of them.

    `held` are the named players that carried the address before this show changed anything.
    """

    address: str
    media: str
    title: str
    held: frozenset[str] = frozenset()
    show_id: str = field(default_factory=lambda: f"shw_{secrets.token_hex(12)}")
    players: dict[str, _Claim] = field(default_factory=dict)


@dataclass(slots=True)
class _Part:
    """One player, or one group that plays together, that a show was started on. It names them by target id."""

    leader: str
    members: Sequence[str]
    refusal: HomeRefusal | None = None

    @property
    def lost(self) -> bool:
        """The address was sent and the answer lost, so the players may play it."""
        return self.refusal is not None and self.refusal.code == "media_outcome_unknown"


class Media:
    """Answers the media operations and remembers, in memory only, which address it put on which player."""

    def __init__(self, hass: HomeAssistant, instance: str) -> None:
        """Start without any show.

        `instance` is what `async_installation` answered. It names this Home Assistant in every id and in kombify's room
        directory.
        """
        self._hass = hass
        self._instance = instance
        self._shows: list[_Show] = []
        self._sent = 0

    async def async_run(self, operation: str, params: Mapping[str, Any], check: _Check) -> tuple[int, dict[str, Any]]:
        """Carry out one operation and return its status and answer.

        The caller has just proven the request. A show makes several calls over some seconds, so it runs `check` again
        before each of them. A step or a press that is repeated runs it in between. Every other operation makes one call
        at once.
        """
        if operation == _SHOW:
            return 202, await self._async_show(params, check)
        if operation == _COMMAND:
            return 202, await self._async_command(params)
        if operation == _CONTROL:
            return 202, await self._async_control(params, check)
        if operation == _VOLUME:
            return 200, await self._async_volume(params)
        return 200, self._overview()

    @callback
    def _overview(self) -> dict[str, Any]:
        """Read the players as `kombify.media.overview.v1`."""
        players = [
            _player(self._hass, self._instance, state)
            for state in sorted(self._hass.states.async_all(_DOMAIN), key=lambda state: state.entity_id)
            if _ENTITY_ID.fullmatch(state.entity_id)
        ][:_MAX_PLAYERS]
        listed = {player.entity_id for player in players}
        return {
            "schema": "kombify.media.overview.v1",
            # Only the Gateway knows the household; it fills this in, and the kombify room of each player.
            "space_id": "",
            "sources": [],
            "targets": [self._target(player) for player in players],
            "sessions": [session for player in players if (session := self._session(player, listed))],
        }

    def _target(self, player: _Player) -> dict[str, Any]:
        target: dict[str, Any] = {
            "id": player.target_id,
            "provider": "home_assistant",
            "name": player.name,
            "capabilities": ["sound", "picture"] if player.has_picture else ["sound"],
            "status": "ready" if player.reachable else "unreachable",
            "volume": player.level,
            "shows": list(player.shows),
            "controls": player.controls,
        }
        target |= _area(self._hass, self._instance, player.entity_id)
        if form := player.form:
            target["form"] = form
        if player.away:
            return target
        if player.off or player.can(_TURN_ON) or player.can(_TURN_OFF):
            target["power"] = "off" if player.off else "on"
        if player.muted is not None:
            target["muted"] = player.muted
        if inputs := player.inputs:
            target["inputs"] = [{"id": name, "name": name} for name in inputs]
            if (source := player.state.attributes.get("source")) in inputs:
                target["input"] = source
        if keys := player.keys:
            target["keys"] = keys
        return target

    def _session(self, player: _Player, listed: set[str]) -> dict[str, Any] | None:
        """Describe what runs on a player. Only a show of kombify is named; anything else is just "it plays"."""
        if player.group and not player.leads:
            return None  # The leader of the group carries the session.
        show = self._held(player)
        if show and (self._unready(player.group or [player.entity_id]) or not self._keeps(show, player.target_ids)):
            show = None
        state = player.state.state
        if show and state != "paused":
            state = "playing"
        if state not in ("playing", "paused"):
            return None
        others = [member for member in player.group if member != player.entity_id and member in listed]
        session: dict[str, Any] = {
            "id": player.target_id,
            "target_ids": [player.target_id, *(_target_id(self._instance, member) for member in others)],
            "state": state,
            "kind": _KINDS[show.media] if show else "films" if player.has_picture else "music",
            "source_id": None,
            "item": {
                "id": "now:" + hashlib.sha256(player.target_id.encode("ascii")).hexdigest(),
                "title": show.title if show else player.name,
                "subtitle": None,
                "artwork_url": None,
            },
            "commands": player.commands,
        }
        shuffle, repeat = player.state.attributes.get("shuffle"), player.state.attributes.get("repeat")
        if player.can(_SHUFFLE) and isinstance(shuffle, bool):
            session["shuffle"] = shuffle
        if player.can(_REPEAT) and repeat in _REPEAT_MODES:
            session["repeat"] = str(repeat)
        if show:
            session["show_id"] = show.show_id
            session |= _progress(player.state)
            # Only the members that still agree on this leader share its observation.
            if player.plays(show.address) and (since := self._seen(show, player.target_ids)):
                session["shown_at"] = _time(since)
        return session

    def _newest(self, target_id: str, address: str) -> _Show | None:
        """Return the show that sent the player this address last and may call it its own."""
        newest: tuple[int, _Show] | None = None
        for show in self._shows:
            claim = show.players.get(target_id)
            if claim is None or claim.sending or claim.void or show.address != address:
                continue
            if newest is None or newest[0] < claim.order:
                newest = claim.order, show
        return newest[1] if newest else None

    def _keeps(self, show: _Show, target_ids: Sequence[str]) -> bool:
        """Whether the address of the show on all of these players is still this show."""
        return all(self._newest(target_id, show.address) is show for target_id in target_ids)

    def _held(self, player: _Player) -> _Show | None:
        """Return the newest show whose address the player still reports."""
        address = player.state.attributes.get("media_content_id")
        if not isinstance(address, str) or not player.holds(address):
            return None
        show = self._newest(player.target_id, address)
        if show and show.players[player.target_id].lost and not player.plays(address):
            return None
        return show

    def _seen(self, show: _Show, target_ids: Sequence[str]) -> datetime | None:
        """Note that these players report the show, and answer since when. Nothing when it is not theirs to claim."""
        if not self._keeps(show, target_ids):
            return None
        for target_id in target_ids:
            claim = show.players[target_id]
            claim.at = claim.at or dt_util.utcnow()
            self._drop([target_id], claim.order - 1)
        return show.players[target_ids[0]].at

    def _drop(self, target_ids: Sequence[str], last: int) -> None:
        """Take players out of every show that sent them its address up to this one, except where a call still runs."""
        for show in self._shows:
            for target_id in target_ids:
                if (claim := show.players.get(target_id)) and not claim.sending and claim.order <= last:
                    del show.players[target_id]

    def _claim(self, show: _Show, players: Sequence[_Player]) -> dict[str, _Claim]:
        """Record one send. Ambiguity affects the whole call, but observations belong to individual players."""
        self._sent += 1
        contested = any(player.target_id in show.held or player.names(show.address) for player in players)
        recently = dt_util.utcnow() - timedelta(seconds=_START_WINDOW)
        for other in self._shows:
            if other is show or other.address != show.address:
                continue
            for player in players:
                # The address can still appear after an unobserved call. Seeing a former group mate play it
                # does not settle this player's claim.
                rival = other.players.get(player.target_id)
                if rival is None or (rival.at and rival.at < recently):
                    continue
                contested = True
                if rival.at is None:
                    rival.contested = True
        claims = {player.target_id: _Claim(self._sent, contested) for player in players}
        show.players.update(claims)
        self._shows = [other for other in self._shows if other is not show and other.players][1 - _MAX_SHOWS :]
        self._shows.append(show)
        return claims

    def _settle(self, show: _Show, claims: Mapping[str, _Claim], accepted: bool, refused: bool) -> None:
        """Keep what became of a call. It can end long after its request, which then answered that nobody knows."""
        for target_id, claim in claims.items():
            claim.sending = False
            if show.players.get(target_id) is not claim:
                continue
            if refused:
                del show.players[target_id]
            elif accepted and not claim.void:
                claim.lost = False
                self._drop([target_id], claim.order - 1)
            else:
                claim.lost = True

    def _own(self, target_id: str) -> str:
        """Return the entity id of a player of this home, or refuse an id of another installation or of none."""
        installation, entity_id = _player_of(target_id) or ("", "")
        if installation != self._instance:
            raise _unreachable()
        return entity_id

    def _there(self, entity_id: str) -> _Player | None:
        """Return the player as it is now, or nothing when it is gone, disabled or away."""
        state = self._hass.states.get(entity_id)
        player = _player(self._hass, self._instance, state) if state else None
        return None if player is None or player.away else player

    def _ready(self, entity_id: str) -> _Player:
        """Return the player as it is now, or refuse when it is not there."""
        if (player := self._there(entity_id)) is None:
            raise _unreachable()
        return player

    def _own_address(self, address: str) -> bool:
        """Whether the address is one of this Home Assistant, which would sign it for the player."""
        host = urlsplit(address).hostname
        for own in (self._hass.config.external_url, self._hass.config.internal_url):
            if own and urlsplit(own).hostname == host:
                return True
        try:
            return is_hass_url(self._hass, address)
        except ValueError as err:  # A name in invalid punycode.
            raise _invalid() from err

    async def _async_call(
        self,
        service: str,
        data: dict[str, Any],
        within: float = _CALL_WINDOW,
        ended: Callable[[bool, bool], None] | None = None,
        *,
        domain: str = _DOMAIN,
    ) -> None:
        """Call one service of a player. It runs on when nobody waits any more, so it never ends halfway."""
        if within <= 0:
            raise HomeRefusal("media_start_window_elapsed", 409)
        call = self._hass.async_create_task(
            self._hass.services.async_call(domain, service, data, blocking=True, context=Context()),
            f"kombify {domain}.{service}",
        )

        def completed(task: asyncio.Task[Any]) -> None:
            error = None if task.cancelled() else task.exception()
            if ended:
                ended(
                    not task.cancelled() and error is None, isinstance(error, (ServiceNotFound, ServiceValidationError))
                )

        call.add_done_callback(completed)
        done, _ = await asyncio.wait({call}, timeout=within)
        if not done or call.cancelled():
            raise _unknown_outcome()
        if (err := call.exception()) is None:
            return
        if isinstance(err, (ServiceNotFound, ServiceValidationError)):
            raise _not_playable() from err
        if not isinstance(err, HomeAssistantError):
            _LOGGER.debug("%s.%s failed: %s", domain, service, type(err).__name__)
        raise _unknown_outcome() from err

    async def _async_show(self, params: Mapping[str, Any], check: _Check) -> dict[str, Any]:
        """Put one picture, film or sound from a public address on the named players."""
        address, media, title = params.get("url"), params.get("media"), params.get("title", "")
        named = params.get("targetIds")
        target_ids = named.split(",") if isinstance(named, str) else []
        if (
            not isinstance(address, str)
            or not _public_address(address)
            or not isinstance(media, str)
            or media not in _KINDS
            or not isinstance(title, str)
            or len(title) > _TITLE_MAX
            or not 1 <= len(target_ids) <= _MAX_TARGETS
            or not all(_TARGET_ID.fullmatch(target_id) for target_id in target_ids)
        ):
            raise _invalid()
        target_ids = list(dict.fromkeys(target_ids))
        entity_ids = [self._own(target_id) for target_id in target_ids]
        if self._own_address(address):
            raise _not_playable()
        # Every player is checked before anything changes on one of them.
        players = [self._ready(entity_id) for entity_id in entity_ids]
        if any(media not in player.shows for player in players):
            raise _not_playable()

        held = frozenset(player.target_id for player in players if player.names(address))
        show = _Show(address, media, _line(title, _TITLE_MAX) or _title_of(address), held)
        until = time.monotonic() + _START_WINDOW
        groups = await asyncio.gather(
            *(self._async_start(show, group, until, check) for group in _groups(media, players))
        )
        parts = [part for group in groups for part in group]
        taken = [part for part in parts if part.refusal is None or part.lost]
        # A lost connection, denied permission or changed home ends the request. Report any earlier sends as they
        # stand, without waiting to confirm them after the proof ended. With no send, keep the exact refusal.
        stopped = next(
            (part.refusal for part in parts if part.refusal and not part.refusal.code.startswith("media_")), None
        )
        if not taken:
            group_error = next(
                (part.refusal for part in parts if part.refusal and part.refusal.code == "media_group_unconfirmed"),
                None,
            )
            raise stopped or group_error or parts[0].refusal or _unknown_outcome()
        confirmed = set() if stopped else await self._async_confirmed(show, taken)
        return _shown(show, target_ids, parts, confirmed)

    async def _async_start(self, show: _Show, group: Sequence[_Player], until: float, check: _Check) -> list[_Part]:
        """Start a show on players as one group, or on each for itself when they do not get together.

        When the answer of a call that parts or joins them is lost, it may still run, so nothing more is sent to them.
        The same holds when they were joined and do not report it.
        """
        parts: list[_Part] = []

        def end(players: Sequence[_Player], refusal: HomeRefusal) -> list[_Part]:
            """Start nothing on these players."""
            if refusal.code == "media_outcome_unknown":
                refusal = _group_unconfirmed()
            parts.append(_Part(players[0].target_id, [player.target_id for player in players], refusal))
            return parts

        try:
            stuck, after = await self._async_part_from_others(group, until, check)
        except HomeRefusal as err:
            return end(group, err)
        if stuck:
            # The show would play where nobody asked for it.
            end([player for player in group if player.entity_id in stuck], _not_playable())
            group = [player for player in group if player.entity_id not in stuck]
            if not group:
                return parts
        # Waiting for a follower to leave can take seconds. An unrelated player that disappeared
        # during the wait does not prevent the remaining players from forming a safe group.
        ready: list[_Player] = []
        for original in group:
            player = self._there(original.entity_id)
            if player is None:
                end([original], _unreachable())
            else:
                ready.append(player)
        if not ready:
            return parts
        group = ready
        leader = next((player for player in group if player.leads), group[0])
        group = [leader, *(player for player in group if player is not leader)]
        members = [player.entity_id for player in group]
        if joined := not self._agree(members):
            try:
                if await self._async_settled(lambda: self._unjoinable(members), until):
                    after = time.monotonic()
                await check(after)
                if refusal := self._unjoinable(members):
                    raise refusal
                window = min(_JOIN_WINDOW, until - time.monotonic())
                await self._async_call("join", {ATTR_ENTITY_ID: leader.entity_id, "group_members": members[1:]}, window)
            except HomeRefusal as err:
                if err.code != "media_item_not_playable":
                    return end(group, err)
                # Only a definite refusal permits individual starts. Check each group again before sending.
                after = time.monotonic()
                return [*parts, *await self._async_subgroups(show, group, until, check, after)]
            after = time.monotonic()
        return [*parts, await self._async_play(show, members, until, check, after, joined)]

    async def _async_subgroups(
        self, show: _Show, group: Sequence[_Player], until: float, check: _Check, after: float
    ) -> list[_Part]:
        """After a definite join refusal, play once per remaining, fully named group."""
        available = {player.entity_id for player in group}
        starts: list[Sequence[str]] = []
        refused: list[_Part] = []
        for original in group:
            entity_id = original.entity_id
            if entity_id not in available:
                continue
            player = self._there(entity_id)
            leader = self._there(player.group[0]) if player and player.group else player
            # A follower may name its leader only, so the leader says who belongs to the group.
            members = tuple(dict.fromkeys(leader.group)) or (leader.entity_id,) if leader else ()
            if entity_id not in members or members[0] != leader.entity_id or not available.issuperset(members):
                refused.append(_Part(original.target_id, [original.target_id], _not_playable()))
                available.discard(entity_id)
                continue
            starts.append(members)
            available.difference_update(members)
        return [
            *refused,
            *await asyncio.gather(*(self._async_play(show, members, until, check, after) for members in starts)),
        ]

    def _tied(self, entity_ids: Sequence[str]) -> bool:
        """Whether one of these players plays together with anyone else.

        Every player of the home is asked, as one that nobody named may count itself to a group its leader leaves out.
        """
        named = set(entity_ids)
        return any(
            not named.isdisjoint(group := _group_of(state)) and not named.issuperset((state.entity_id, *group))
            for state in self._hass.states.async_all(_DOMAIN)
        )

    def _agree(self, entity_ids: Sequence[str]) -> bool:
        """Whether the first of these players says that it leads all of them, and each other one that it follows it.

        A follower may leave out the other followers, as some integrations do.
        """
        groups = [_group_of(self._hass.states.get(entity_id)) for entity_id in entity_ids]
        return len(groups) == 1 or (
            set(entity_ids) <= set(groups[0]) and all(group[:1] == (entity_ids[0],) for group in groups)
        )

    def _mixed(self, entity_ids: Sequence[str]) -> HomeRefusal | None:
        """Refuse when one of these players is gone or plays together with anyone else."""
        if any(self._there(entity_id) is None for entity_id in entity_ids):
            return _unreachable()
        return _not_playable() if self._tied(entity_ids) else None

    def _unjoinable(self, entity_ids: Sequence[str]) -> HomeRefusal | None:
        """Refuse when the others cannot join the first of these players, because it follows or they are `_mixed`."""
        group = _group_of(self._hass.states.get(entity_ids[0]))
        return self._mixed(entity_ids) or (_not_playable() if group and group[0] != entity_ids[0] else None)

    def _unready(self, entity_ids: Sequence[str]) -> HomeRefusal | None:
        """Refuse unless exactly these players would play what the first one is given."""
        return self._mixed(entity_ids) or (None if self._agree(entity_ids) else _group_unconfirmed())

    async def _async_settled(self, refused: Callable[[], HomeRefusal | None], until: float) -> bool:
        """Wait a moment for the players to report a change, until nothing is refused. Answer whether that took time."""
        until = min(until, time.monotonic() + _GROUP_WINDOW)
        waited = False
        while refusal := refused():
            if refusal.code == "media_target_unreachable" or time.monotonic() >= until:
                raise refusal
            await asyncio.sleep(_PART_STEP)
            waited = True
        return waited

    async def _async_play(
        self, show: _Show, members: Sequence[str], until: float, check: _Check, after: float, joined: bool = False
    ) -> _Part:
        """Give the address to the first of these players once they are ready, which plays it for all of them.

        `joined` says that this show just changed their group.
        """
        target_ids = [_target_id(self._instance, member) for member in members]
        part = _Part(target_ids[0], target_ids)
        try:
            if await self._async_settled(lambda: self._unready(members), until):
                after = time.monotonic()
            await check(after)
            # Nothing waits from here to the call, so what the players report now still holds there.
            if refusal := self._unready(members):
                raise refusal
            players = [self._ready(member) for member in members]
            integration = players[0].integration
            data: dict[str, Any] = {
                ATTR_ENTITY_ID: members[0],
                "media_content_id": show.address,
                "media_content_type": _content_type(show, integration),
                "announce": False,
            }
            if integration in ("cast", "dlna_dmr"):
                data["extra"] = {"title": show.title}
            within = until - time.monotonic()
            if within <= 0:
                raise HomeRefusal("media_start_window_elapsed", 409)
            # An overview during preparation must still see the previous show, even for the same address.
            claims = self._claim(show, players)
            try:
                await self._async_call(
                    "play_media", data, within, lambda accepted, refused: self._settle(show, claims, accepted, refused)
                )
            except BaseException:
                # Also when the request was cancelled: whatever a running call still answers reaches nobody.
                for claim in claims.values():
                    claim.lost = claim.lost or claim.sending
                raise
        except HomeRefusal as err:
            # Nobody saw what became of a group that this show joined and that lost a player since.
            part.refusal = _group_unconfirmed() if joined and err.code == "media_target_unreachable" else err
        return part

    async def _async_part_from_others(
        self, group: Sequence[_Player], until: float, check: _Check
    ) -> tuple[set[str], float]:
        """Ask each named player at most once to leave a mixed group. Never issue a command to a bystander.

        Asking a leader to leave can disband the whole group. Leave it alone and refuse it if still mixed.
        """
        named = {player.entity_id for player in group}

        def mixed() -> set[str]:
            """The players that play with somebody unnamed, or with one of the named that does."""
            free = set(named)
            while stuck := {
                entity_id
                for entity_id in free
                if (player := self._there(entity_id)) is not None and not free.issuperset(player.group)
            }:
                free -= stuck
            return named - free

        leaving = mixed()
        if not leaving:
            return set(), 0.0
        until = min(until, time.monotonic() + _PART_WINDOW)

        asked: set[str] = set()

        async def leave(entity_id: str) -> HomeRefusal | None:
            try:
                await check(0.0)
                player = self._there(entity_id)
                if player and not player.leads and entity_id in mixed():
                    await self._async_call("unjoin", {ATTR_ENTITY_ID: entity_id}, until - time.monotonic())
                    asked.add(entity_id)
            except HomeRefusal as err:
                return err
            return None

        # A single multi-player service call can return the first refusal while a sibling is still in flight.
        replies = await asyncio.gather(*(leave(member) for member in sorted(leaving)))
        for reply in replies:
            if reply and reply.code == "media_outcome_unknown":
                raise reply
        for reply in replies:
            if reply and reply.code != "media_item_not_playable":
                raise reply
        while (stuck := mixed()) & asked and time.monotonic() < until:
            await asyncio.sleep(_PART_STEP)
        return stuck, time.monotonic()

    async def _async_confirmed(self, show: _Show, sent: Sequence[_Part]) -> set[str]:
        """Wait a few seconds for the players to report the address themselves, and answer those that did.

        A part whose report would not prove this show is not waited for.
        """
        until = time.monotonic() + _CONFIRM_WINDOW
        confirmed: set[str] = set()
        while True:
            waiting: list[_Part] = []
            for part in sent:
                claim = show.players.get(part.leader)
                if claim is None or claim.void:
                    continue
                members = [self._own(member) for member in part.members]
                leader = self._there(members[0])
                if (
                    leader
                    and leader.plays(show.address)
                    and self._unready(members) is None
                    and self._seen(show, part.members)
                ):
                    confirmed.add(part.leader)
                else:
                    waiting.append(part)
            sent = waiting
            if not sent or time.monotonic() >= until:
                return confirmed
            await asyncio.sleep(_CONFIRM_STEP)

    async def _async_command(self, params: Mapping[str, Any]) -> dict[str, Any]:
        """Pause, resume, skip, stop or seek what runs on a player, or change its order."""
        command, show_id = params.get("command"), params.get("showId")
        if (
            not isinstance(command, str)
            or command not in _COMMANDS
            or not _command_value(command, params)
            or not isinstance(params.get("sessionId"), str)
            or not _TARGET_ID.fullmatch(params["sessionId"])
            or ("showId" in params and not (isinstance(show_id, str) and _ID.fullmatch(show_id)))
        ):
            raise _invalid()
        entity_id = self._own(params["sessionId"])
        player = self._ready(entity_id)
        # A session belongs to its leader. A former leader must not pause somebody else's group.
        if (player.group and not player.leads) or self._unready(player.group or [entity_id]):
            raise HomeRefusal("media_session_changed", 409)
        # A caller that names its show never stops what someone else started in the meantime, nor a player that joined.
        if show_id and (
            (active := self._held(player)) is None
            or active.show_id != show_id
            or not self._keeps(active, player.target_ids)
        ):
            raise HomeRefusal("media_session_changed", 409)
        service, feature, state = _COMMANDS[command]
        if not player.can(feature):
            raise _unsupported()
        data: dict[str, Any] = {ATTR_ENTITY_ID: entity_id}
        if value := _COMMAND_VALUES.get(command):
            data[value[1]] = params[value[0]]
        before = self._sent  # An address that is sent while the player stops is not the one that was stopped.
        await self._async_ask(service, data)
        if command == "stop":
            self._drop(player.target_ids, before)
        return {"state": state or ("paused" if player.state.state == "paused" else "playing")}

    async def _async_ask(
        self, service: str, data: dict[str, Any], within: float = _CALL_WINDOW, domain: str = _DOMAIN
    ) -> None:
        """Call a service that plays nothing: when Home Assistant declines it, the player does not take it."""
        try:
            await self._async_call(service, data, within, domain=domain)
        except HomeRefusal as err:
            raise _unsupported() if err.code == "media_item_not_playable" else err from err

    async def _async_control(self, params: Mapping[str, Any], check: _Check) -> dict[str, Any]:
        """Switch one player on or off or to an input, mute it, move its volume by steps or press a key."""
        target_id, action = params.get("targetId"), params.get("action")
        given = params.keys() - {"targetId", "action"}
        if (
            not isinstance(target_id, str)
            or not _TARGET_ID.fullmatch(target_id)
            or not isinstance(action, str)
            or (takes := _ACTIONS.get(action)) is None
            or not given <= takes
            or not takes - {"repeats"} <= given
            or ("on" in given and not isinstance(params["on"], bool))
            or ("input" in given and not _input_name(params["input"]))
            or ("key" in given and params["key"] not in KEYS)
            or ("repeats" in given and not _whole(params["repeats"], 1, _MAX_REPEATS))
        ):
            raise _invalid()
        player = self._ready(self._own(target_id))
        call = _control_call(player, action, params)
        if call is None:
            return {"accepted": True}
        before, until = self._sent, time.monotonic() + _CALL_WINDOW
        for done in range(call.times):
            if done:
                try:
                    await check(0.0)
                except HomeRefusal as err:
                    # Some of the steps are done already, so "refused" would be wrong.
                    raise _unknown_outcome() from err
            try:
                await self._async_ask(call.service, call.data, until - time.monotonic(), call.domain)
            except HomeRefusal as err:
                raise _unknown_outcome() if done else err from err
        if call.switches:
            # What kombify showed here is gone from the screen, and does not come back by itself.
            self._drop([target_id], before)
        return {"accepted": True}

    async def _async_volume(self, params: Mapping[str, Any]) -> dict[str, Any]:
        """Set the volume of one player."""
        target_id, volume = params.get("targetId"), params.get("volume")
        if not isinstance(target_id, str) or not _TARGET_ID.fullmatch(target_id) or not _whole(volume, 0, 100):
            raise _invalid()
        entity_id = self._own(target_id)
        if not self._ready(entity_id).can(_VOLUME_SET):
            raise _not_playable()
        await self._async_call("volume_set", {ATTR_ENTITY_ID: entity_id, "volume_level": volume / 100})
        return {"volume": volume}


def _command_value(command: str, params: Mapping[str, Any]) -> bool:
    """Whether a session command comes with exactly its own value."""
    needs = {_COMMAND_VALUES[command][0]} if command in _COMMAND_VALUES else set()
    return params.keys() - {"sessionId", "command", "showId"} == needs and (
        ("position" not in needs or _whole(params["position"], 0, _SEEK_MAX))
        and ("on" not in needs or isinstance(params["on"], bool))
        and ("mode" not in needs or params["mode"] in _REPEAT_MODES)
    )


@dataclass(frozen=True, slots=True)
class _Call:
    """What a control becomes on one player: a service call, made this often."""

    service: str
    data: dict[str, Any]
    domain: str = _DOMAIN
    times: int = 1
    # It turns the screen or the sound away from what plays there.
    switches: bool = False


def _control_call(player: _Player, action: str, params: Mapping[str, Any]) -> _Call | None:
    """Return the call for a control, or None when the player already is what was asked for.

    That is not sent again: several integrations can only toggle, and would do the opposite.
    """
    own = {ATTR_ENTITY_ID: player.entity_id}
    controls, repeats = player.controls, params.get("repeats", 1)
    if action in ("turn_on", "turn_off"):
        on = action == "turn_on"
        if ("power_on" if on else "power_off") not in controls:
            raise _unsupported()
        return _Call(action, own, switches=True) if on == player.off else None
    if action == "mute":
        if not player.mutes:
            raise _unsupported()
        on = params["on"]
        return _Call("volume_mute", own | {"is_volume_muted": on}) if on != player.muted else None
    if action in ("volume_up", "volume_down"):
        if not player.steps:
            raise _unsupported()
        return _Call(action, own, times=repeats)
    if action == "input":
        if params["input"] not in player.inputs:
            raise _unsupported()
        return _Call("select_source", own | {"source": params["input"]}, switches=True)
    return _key_call(player, params["key"], repeats)


def _key_call(player: _Player, key: str, repeats: int) -> _Call:
    """Return the call for a key. `power` and `mute` are pressed once, however often they were asked for."""
    if key not in player.keys:
        raise _unsupported()
    own = {ATTR_ENTITY_ID: player.entity_id}
    if key == "power" and (player.off or player.can(_TURN_OFF)):
        return _Call("turn_on" if player.off else "turn_off", own, switches=True)
    remote, names = player.keypad
    name = names.get(key)
    if name is None:  # The player does what its remote control has no key for.
        if key == "mute":
            return _Call("volume_mute", own | {"is_volume_muted": not player.muted})
        return _Call(key, own, times=repeats)
    if key in ("power", "mute"):
        repeats = 1
    if player.integration == WEBOS:
        return _Call("button", own | {"button": name}, WEBOS, repeats, key == "power")
    data = {ATTR_ENTITY_ID: remote, "command": [name], "num_repeats": repeats, "delay_secs": _KEY_DELAY}
    return _Call("send_command", data, "remote", switches=key == "power")


def _groups(media: str, players: Sequence[_Player]) -> list[list[_Player]]:
    """Sort players into those that can play film or sound together and those that play for themselves."""
    groups: list[list[_Player]] = []
    together: dict[str, list[_Player]] = {}
    for player in players:
        if media == "image" or not player.integration or not player.can(_GROUPING):
            groups.append([player])
        elif player.integration in together:
            together[player.integration].append(player)
        else:
            together[player.integration] = group = [player]
            groups.append(group)
    return groups


def _content_type(show: _Show, integration: str) -> str:
    """Return the type of the play call: the picture's own, that of a stream where it is known, else the kind."""
    if show.media == "audio":
        return "music"
    extension = _extension(show.address)
    if show.media == "image":
        return _PICTURE_TYPES.get(extension, "image/jpeg")
    if extension == ".m3u8" and integration in ("cast", "roku"):
        return "application/vnd.apple.mpegurl"
    return "video"


def _shown(show: _Show, target_ids: Sequence[str], parts: Sequence[_Part], confirmed: set[str]) -> dict[str, Any]:
    """Say per target what happened: it took the address, it reports it, it refused, or nobody knows."""
    part_of = {member: part for part in parts for member in part.members}
    answer: dict[str, Any] = {
        "session_id": "",
        "show_id": show.show_id,
        "target_ids": [],
        "confirmed_target_ids": [],
        "refused": [],
        "unknown_target_ids": [],
    }
    for target_id in target_ids:
        part = part_of[target_id]
        if part.leader in confirmed:
            answer["confirmed_target_ids"].append(target_id)
        elif part.lost:
            answer["unknown_target_ids"].append(target_id)
            continue
        elif part.refusal:
            answer["refused"].append({"target_id": target_id, "error_code": part.refusal.code})
            continue
        answer["target_ids"].append(target_id)
        answer["session_id"] = answer["session_id"] or part.leader
    if not answer["session_id"]:
        answer["session_id"] = next(part.leader for part in parts if part.lost)
    answer["confirmed"] = len(answer["confirmed_target_ids"]) == len(target_ids)
    return answer
