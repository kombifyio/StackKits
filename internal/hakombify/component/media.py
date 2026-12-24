"""What kombify may show and control on the players of this home: `media.overview`, `media.show`, `media.command` and
`media.volume`.

The contract is companion/docs/MEDIA-API.md, the rules are those of the kombify home host (services/agents,
kombify-connect `media_show.go` and `media_ha.go`): only a public https address, only on a player whose integration
really shows what it is given, every target is checked before anything changes on one of them, and only the named players
play. The player fetches the address itself, or its integration does it for the player. Libraries, a slideshow and
announcements stay with that host.

Of a player kombify learns the name, room, volume and whether it plays. What it plays stays in the home, except for what
kombify itself put there.
"""

import asyncio
from collections.abc import Callable, Mapping, Sequence
from contextlib import suppress
from dataclasses import dataclass, field
from datetime import datetime
import logging
import math
from pathlib import PurePosixPath
import re
import secrets
import time
from typing import Any
import unicodedata
from urllib.parse import unquote, urlsplit

from homeassistant.const import ATTR_ENTITY_ID, STATE_UNAVAILABLE, STATE_UNKNOWN
from homeassistant.core import Context, HomeAssistant, State, callback
from homeassistant.exceptions import HomeAssistantError, ServiceNotFound, ServiceValidationError
from homeassistant.helpers import device_registry as dr, entity_registry as er
from homeassistant.helpers.entity import entity_sources
from homeassistant.helpers.network import is_hass_url
from homeassistant.util import dt as dt_util

from .home import HomeRefusal, _area, _plain

_LOGGER = logging.getLogger(__name__)

_OVERVIEW = "media.overview"
_SHOW = "media.show"
_COMMAND = "media.command"
_VOLUME = "media.volume"
# Every operation: whether it changes something, and the parameters it takes.
MEDIA_OPERATIONS: dict[str, tuple[bool, set[str]]] = {
    _OVERVIEW: (False, set()),
    _SHOW: (True, {"url", "media", "targetIds", "title"}),
    _COMMAND: (True, {"sessionId", "command", "showId"}),
    _VOLUME: (True, {"targetId", "volume"}),
}

_DOMAIN = "media_player"
_PREFIX = "ha:"
_MAX_PLAYERS = 200
_MAX_TARGETS = 32
# Bits of a player's `supported_features`.
_VOLUME_SET, _PLAY_MEDIA, _GROUPING = 4, 512, 524288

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
# Every command: the service it calls and what the session is afterwards.
_COMMANDS = {
    "pause": ("media_pause", "paused"),
    "resume": ("media_play", "playing"),
    "next": ("media_next_track", "playing"),
    "previous": ("media_previous_track", "playing"),
    "stop": ("media_stop", "paused"),
}

# Start and confirmation together stay below the time one request may take, however many players there are.
_START_WINDOW = 10.0
_PART_WINDOW = 4.0
_PART_AGAIN = 1.5
_PART_STEP = 0.1
_JOIN_WINDOW = 4.0
_CONFIRM_WINDOW = 7.0
_CONFIRM_STEP = 0.5
_CALL_WINDOW = 15.0
_MAX_SHOWS = 64

_ID = re.compile(r"[A-Za-z0-9][A-Za-z0-9._:-]{0,127}")
_ENTITY_ID = re.compile(r"media_player\.[a-z0-9_]+")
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


def _unreachable() -> HomeRefusal:
    return HomeRefusal("media_target_unreachable", 409)


def _not_playable() -> HomeRefusal:
    return HomeRefusal("media_item_not_playable", 422)


def _unknown_outcome() -> HomeRefusal:
    return HomeRefusal("media_outcome_unknown", 502)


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


def _entity_of(target_id: object) -> str | None:
    """Return the player an id of the contract names, or None when it names none of this home's."""
    entity_id = target_id.removeprefix(_PREFIX) if isinstance(target_id, str) else ""
    return entity_id if target_id == f"{_PREFIX}{entity_id}" and _ENTITY_ID.fullmatch(entity_id) else None


def _time(at: datetime) -> str:
    return dt_util.as_utc(at).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


@dataclass(frozen=True, slots=True)
class _Player:
    """A player and the facts about its device that decide what it shows."""

    state: State
    integration: str
    device_domains: frozenset[str]
    model: str

    @property
    def entity_id(self) -> str:
        return self.state.entity_id

    @property
    def target_id(self) -> str:
        return f"{_PREFIX}{self.state.entity_id}"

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
        """The players that play together with this one, itself included and the leader first. Empty when it plays alone.

        A player that lists others but not itself is a fixed group with a name of its own. It is one target.
        """
        members = self.state.attributes.get("group_members")
        if not isinstance(members, (list, tuple)) or len(members) < 2 or self.entity_id not in members:
            return ()
        return tuple(member for member in members if isinstance(member, str))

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
def _player(hass: HomeAssistant, state: State) -> _Player:
    entry = er.async_get(hass).async_get(state.entity_id)
    source = entity_sources(hass).get(state.entity_id)
    device = dr.async_get(hass).async_get(entry.device_id) if entry and entry.device_id else None
    return _Player(
        state=state,
        integration=entry.platform if entry else str(source["domain"]) if source else "",
        device_domains=frozenset(str(identifier[0]) for identifier in device.identifiers) if device else frozenset(),
        model=str(device.model or "") if device else "",
    )


@dataclass(slots=True)
class _Show:
    """One address kombify put on players, and since when each of them reports it.

    `running` are the players whose start has not ended: whatever finishes before it, this address may still land there.
    """

    address: str
    media: str
    title: str
    show_id: str = field(default_factory=lambda: f"shw_{secrets.token_hex(12)}")
    players: dict[str, datetime | None] = field(default_factory=dict)
    running: set[str] = field(default_factory=set)

    def known(self, player: _Player) -> list[str]:
        """The players of this show that are the player or play together with it."""
        return [
            entity_id for entity_id in dict.fromkeys((player.entity_id, *player.group)) if entity_id in self.players
        ]

    def on(self, player: _Player) -> bool:
        """Whether the player still reports the address of this show."""
        return player.holds(self.address) and bool(self.known(player))


@dataclass(slots=True)
class _Part:
    """One player, or one group that plays together, that a show was started on."""

    leader: str
    members: Sequence[str]
    refusal: HomeRefusal | None = None

    @property
    def lost(self) -> bool:
        """The answer was lost, so the address may be on the player."""
        return self.refusal is not None and self.refusal.code == "media_outcome_unknown"


class Media:
    """Answers the media operations and remembers, in memory only, which address it put on which player."""

    def __init__(self, hass: HomeAssistant) -> None:
        """Start without any show."""
        self._hass = hass
        self._shows: list[_Show] = []

    async def async_run(self, operation: str, params: Mapping[str, Any]) -> tuple[int, dict[str, Any]]:
        """Carry out one operation and return its status and answer."""
        if operation == _SHOW:
            return 202, await self._async_show(params)
        if operation == _COMMAND:
            return 202, await self._async_command(params)
        if operation == _VOLUME:
            return 200, await self._async_volume(params)
        return 200, self._overview()

    @callback
    def _overview(self) -> dict[str, Any]:
        """Read the players as `kombify.media.overview.v1`."""
        players = [
            _player(self._hass, state)
            for state in sorted(self._hass.states.async_all(_DOMAIN), key=lambda state: state.entity_id)
            if _ENTITY_ID.fullmatch(state.entity_id) and _ID.fullmatch(f"{_PREFIX}{state.entity_id}")
        ][:_MAX_PLAYERS]
        listed = {player.entity_id for player in players}
        return {
            "schema": "kombify.media.overview.v1",
            # Only the Gateway knows the household; it fills this in.
            "space_id": "",
            "sources": [],
            "targets": [self._target(player) for player in players],
            "sessions": [session for player in players if (session := self._session(player, listed))],
        }

    def _target(self, player: _Player) -> dict[str, Any]:
        level = player.state.attributes.get("volume_level")
        known = isinstance(level, (int, float)) and math.isfinite(level)
        target: dict[str, Any] = {
            "id": player.target_id,
            "provider": "home_assistant",
            "name": player.name,
            "room_id": None,
            "capabilities": ["sound", "picture"] if player.has_picture else ["sound"],
            "status": "unreachable" if player.away else "ready",
            "volume": max(0, min(100, int(level * 100 + 0.5))) if known else None,
            "shows": list(player.shows),
        }
        if area := _area(self._hass, player.entity_id):
            target["room_hint"] = area
        if form := player.form:
            target["form"] = form
        return target

    def _session(self, player: _Player, listed: set[str]) -> dict[str, Any] | None:
        """Describe what runs on a player. Only a show of kombify is named; anything else is just "it plays"."""
        members = player.state.attributes.get("group_members")
        members = members if isinstance(members, (list, tuple)) else []
        if player.group and not player.leads:
            return None  # The leader of the group carries the session.
        show = self._held(player)
        state = player.state.state
        if show and state != "paused":
            state = "playing"
        if state not in ("playing", "paused"):
            return None
        others = [member for member in members if member != player.entity_id and member in listed]
        session: dict[str, Any] = {
            "id": player.target_id,
            "target_ids": [player.target_id, *(f"{_PREFIX}{member}" for member in others)],
            "state": state,
            "kind": _KINDS[show.media] if show else "films" if player.has_picture else "music",
            "source_id": None,
            "item": {
                "id": f"now:{player.entity_id}",
                "title": show.title if show else player.name,
                "subtitle": None,
                "artwork_url": None,
            },
        }
        if show:
            session["show_id"] = show.show_id
            if player.plays(show.address) and (since := self._seen(show, player)):
                session["shown_at"] = _time(since)
        return session

    def _held(self, player: _Player) -> _Show | None:
        """Return the newest show whose address the player still reports."""
        return next((show for show in reversed(self._shows) if show.on(player)), None)

    def _seen(self, show: _Show, player: _Player) -> datetime | None:
        """Note that the player reports the show, and answer since when."""
        known = show.known(player)
        since = next((at for entity_id in known if (at := show.players[entity_id])), None)
        if known and since is None:
            since = dt_util.utcnow()
            show.players.update(dict.fromkeys(known, since))
            self._replace_earlier(show, known)
        return since

    def _replace_earlier(self, show: _Show, entity_ids: Sequence[str]) -> None:
        """Take players out of every show that started before this one and has ended its start there."""
        started = next((index for index, other in enumerate(self._shows) if other is show), 0)
        self._drop(self._shows[:started], entity_ids)

    def _drop(self, shows: Sequence[_Show], entity_ids: Sequence[str]) -> None:
        """Take players out of shows, except where a start is still running."""
        for show in shows:
            for entity_id in entity_ids:
                if entity_id not in show.running:
                    show.players.pop(entity_id, None)

    def _settle(self, show: _Show, part: _Part) -> None:
        """Keep what became of one part of a show. A player whose answer was lost stays in the earlier shows too."""
        if part.refusal is None:
            self._replace_earlier(show, part.members)
        elif not part.lost:
            for entity_id in part.members:
                show.players.pop(entity_id, None)

    def _there(self, entity_id: str) -> _Player | None:
        """Return the player as it is now, or nothing when it is gone, disabled or away."""
        state = self._hass.states.get(entity_id)
        player = _player(self._hass, state) if state else None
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
        ended: Callable[[], None] | None = None,
    ) -> None:
        """Call one service of a player. It runs on when nobody waits any more, so it never ends halfway."""
        call = self._hass.async_create_task(
            self._hass.services.async_call(_DOMAIN, service, data, blocking=True, context=Context()),
            f"kombify {_DOMAIN}.{service}",
        )
        call.add_done_callback(lambda done: done.cancelled() or done.exception())
        if ended:
            call.add_done_callback(lambda _: ended())
        done, _ = await asyncio.wait({call}, timeout=max(0.0, within))
        if not done or call.cancelled():
            raise _unknown_outcome()
        if (err := call.exception()) is None:
            return
        if isinstance(err, (ServiceNotFound, ServiceValidationError)):
            raise _not_playable() from err
        if not isinstance(err, HomeAssistantError):
            _LOGGER.debug("%s.%s failed: %s", _DOMAIN, service, type(err).__name__)
        raise _unknown_outcome() from err

    async def _async_show(self, params: Mapping[str, Any]) -> dict[str, Any]:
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
            or not all(_ID.fullmatch(target_id) for target_id in target_ids)
        ):
            raise _invalid()
        entity_ids: list[str] = []
        for target_id in dict.fromkeys(target_ids):
            if (entity_id := _entity_of(target_id)) is None:
                raise _not_playable()
            entity_ids.append(entity_id)
        if self._own_address(address):
            raise _not_playable()
        # Every player is checked before anything changes on one of them.
        players = [self._ready(entity_id) for entity_id in entity_ids]
        if any(media not in player.shows for player in players):
            raise _not_playable()

        show = _Show(address, media, _line(title, _TITLE_MAX) or _title_of(address), players=dict.fromkeys(entity_ids))
        # Known before the first player starts: shows that overlap keep the order they started in, and one whose request
        # ends early can still be stopped.
        self._shows.append(show)
        if len(self._shows) > _MAX_SHOWS:
            self._shows = [other for other in self._shows if other.players][-_MAX_SHOWS:]
        until = time.monotonic() + _START_WINDOW
        every = frozenset(entity_ids)
        groups = await asyncio.gather(
            *(self._async_start(show, group, every, until) for group in _groups(media, players))
        )
        parts = [part for group in groups for part in group]
        taken = [part for part in parts if part.refusal is None or part.lost]
        if not taken:
            raise parts[0].refusal or _unknown_outcome()
        confirmed = await self._async_confirmed(show, [part.leader for part in taken])
        return _shown(show, entity_ids, parts, confirmed)

    async def _async_start(
        self, show: _Show, group: Sequence[_Player], named: frozenset[str], until: float
    ) -> list[_Part]:
        """Start a show on players as one group, or on each for itself when they do not get together."""
        parts: list[_Part] = []
        if stuck := await self._async_part_from_others(group, named, until):
            # Nothing starts on them: the show would play where nobody asked for it.
            parts.append(_Part(stuck[0], stuck, _not_playable()))
            self._settle(show, parts[0])
            group = [player for player in group if player.entity_id not in stuck]
            if not group:
                return parts
        leader = next((player for player in group if player.leads), group[0])
        members = [leader.entity_id, *(player.entity_id for player in group if player is not leader)]
        if len(group) > 1 and not (leader.leads and self._together(members)):
            window = min(_JOIN_WINDOW, until - time.monotonic())
            try:
                await self._async_call("join", {ATTR_ENTITY_ID: leader.entity_id, "group_members": members[1:]}, window)
            except HomeRefusal:
                alone = (self._async_play(show, player, [player.entity_id], until) for player in group)
                return [*parts, *await asyncio.gather(*alone)]
        return [*parts, await self._async_play(show, leader, members, until)]

    def _together(self, entity_ids: Sequence[str]) -> bool:
        """Whether every one of the players says that it plays together with all the others."""
        players = [self._there(entity_id) for entity_id in entity_ids]
        return all(player is not None and set(entity_ids) <= set(player.group) for player in players)

    async def _async_play(self, show: _Show, leader: _Player, members: Sequence[str], until: float) -> _Part:
        """Give the address to one player, which plays it for its group."""
        data: dict[str, Any] = {
            ATTR_ENTITY_ID: leader.entity_id,
            "media_content_id": show.address,
            "media_content_type": _content_type(show, leader.integration),
            "announce": False,
        }
        if leader.integration in ("cast", "dlna_dmr"):
            data["extra"] = {"title": show.title}
        part = _Part(leader.entity_id, members)
        try:
            self._ready(leader.entity_id)  # Home Assistant passes over a player that went away, without an error.
            # A stop or a later show may have taken the players out while they still got together.
            show.players.update({member: None for member in members if member not in show.players})
            show.running.update(members)
            await self._async_call(
                "play_media", data, until - time.monotonic(), lambda: show.running.difference_update(members)
            )
        except HomeRefusal as err:
            part.refusal = err
        self._settle(show, part)
        return part

    async def _async_part_from_others(self, group: Sequence[_Player], named: frozenset[str], until: float) -> list[str]:
        """Part the players of `group` from everyone they play together with and nobody named. Answer who is not parted.

        A member of a group plays through its leader, so without this the whole group would play. A named member leaves
        its group. A named leader stays and the others leave, unless one of them is not there to be told.
        """
        leaving: dict[str, None] = {}
        for player in group:
            strangers = [member for member in player.group if member not in named]
            if strangers and player.group[0] in named and all(self._there(member) for member in strangers):
                leaving.update(dict.fromkeys(strangers))
            elif strangers:
                leaving[player.entity_id] = None

        def mixed(entity_id: str) -> bool:
            if player := self._there(entity_id):
                return any((member in named) != (entity_id in named) for member in player.group)
            # One that went away says nothing, so the named players tell whether they still play with it.
            others = [self._there(other) for other in named]
            return entity_id not in named and any(other is not None and entity_id in other.group for other in others)

        until = min(until, time.monotonic() + _PART_WINDOW)
        left = list(leaving)
        while left and time.monotonic() < until:
            # Again for the ones that are still there: some systems lose one of two that leave at the same moment. What
            # counts is what the players say, not the answer of the call.
            with suppress(HomeRefusal):
                await self._async_call("unjoin", {ATTR_ENTITY_ID: left}, until - time.monotonic())
            pause = min(until, time.monotonic() + _PART_AGAIN)
            while (left := [member for member in leaving if mixed(member)]) and time.monotonic() < pause:
                await asyncio.sleep(_PART_STEP)
        others = {member for member in left if member not in named}
        return [player.entity_id for player in group if player.entity_id in left or others.intersection(player.group)]

    async def _async_confirmed(self, show: _Show, leaders: Sequence[str]) -> set[str]:
        """Wait a few seconds for the players to report the address themselves, and answer those that did."""
        until = time.monotonic() + _CONFIRM_WINDOW
        confirmed: set[str] = set()
        while True:
            for leader in leaders:
                state = self._hass.states.get(leader)
                if leader not in confirmed and state and (player := _player(self._hass, state)).plays(show.address):
                    self._seen(show, player)
                    confirmed.add(leader)
            if len(confirmed) == len(leaders) or time.monotonic() >= until:
                return confirmed
            await asyncio.sleep(_CONFIRM_STEP)

    async def _async_command(self, params: Mapping[str, Any]) -> dict[str, Any]:
        """Pause, resume, skip or stop what runs on a player."""
        command, show_id = params.get("command"), params.get("showId")
        if (
            not isinstance(command, str)
            or command not in _COMMANDS
            or not isinstance(params.get("sessionId"), str)
            or not _ID.fullmatch(params["sessionId"])
            or ("showId" in params and not (isinstance(show_id, str) and _ID.fullmatch(show_id)))
        ):
            raise _invalid()
        if (entity_id := _entity_of(params["sessionId"])) is None:
            raise _unreachable()
        player = self._ready(entity_id)
        # A caller that names its show never stops what someone else started in the meantime.
        if show_id and not any(show.show_id == show_id and show.on(player) for show in self._shows):
            raise HomeRefusal("media_session_changed", 409)
        service, state = _COMMANDS[command]
        before = list(self._shows)  # A show that starts while the player stops is not the one that was stopped.
        await self._async_call(service, {ATTR_ENTITY_ID: entity_id})
        if command == "stop":
            self._drop(before, (player.entity_id, *player.group))
        return {"state": state}

    async def _async_volume(self, params: Mapping[str, Any]) -> dict[str, Any]:
        """Set the volume of one player."""
        target_id, volume = params.get("targetId"), params.get("volume")
        if (
            not isinstance(target_id, str)
            or not _ID.fullmatch(target_id)
            or not isinstance(volume, int)
            or isinstance(volume, bool)
            or not 0 <= volume <= 100
        ):
            raise _invalid()
        if (entity_id := _entity_of(target_id)) is None:
            raise _unreachable()
        if not self._ready(entity_id).can(_VOLUME_SET):
            raise _not_playable()
        await self._async_call("volume_set", {ATTR_ENTITY_ID: entity_id, "volume_level": volume / 100})
        return {"volume": volume}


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


def _shown(show: _Show, entity_ids: Sequence[str], parts: Sequence[_Part], confirmed: set[str]) -> dict[str, Any]:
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
    add: Callable[[str, str], None] = lambda key, entity_id: answer[key].append(f"{_PREFIX}{entity_id}")
    for entity_id in entity_ids:
        part = part_of[entity_id]
        if part.leader in confirmed:
            add("confirmed_target_ids", entity_id)
        elif part.lost:
            add("unknown_target_ids", entity_id)
            continue
        elif part.refusal:
            answer["refused"].append({"target_id": f"{_PREFIX}{entity_id}", "error_code": part.refusal.code})
            continue
        add("target_ids", entity_id)
        answer["session_id"] = answer["session_id"] or f"{_PREFIX}{part.leader}"
    if not answer["session_id"]:
        answer["session_id"] = f"{_PREFIX}{next(part.leader for part in parts if part.lost)}"
    answer["confirmed"] = len(answer["confirmed_target_ids"]) == len(entity_ids)
    return answer
