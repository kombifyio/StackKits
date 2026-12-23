"""What kombify may read and switch in this home: `home.state`, `home.command` and `home.camera`.

The same rules as every other kombify home host (services/agents, kombify-connect `smart_home.go` and
`smart_home_provider.go`): a closed list of reversible actions, and never a lock, alarm, gate, garage or siren. Those
stay status only, by domain and by name. Nothing here creates, configures or deletes anything in Home Assistant.
"""

from collections.abc import Mapping
from datetime import datetime
import math
import re
from typing import Any
import unicodedata

from yarl import URL

from homeassistant.const import ATTR_ENTITY_ID, UnitOfTemperature
from homeassistant.core import Context, HomeAssistant, State, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import area_registry as ar, device_registry as dr, entity_registry as er
from homeassistant.util import dt as dt_util

# Order decides what survives the cap in a large home: what a person controls or reads at a glance comes first.
_DOMAINS = (
    "light",
    "switch",
    "scene",
    "climate",
    "cover",
    "media_player",
    "lock",
    "alarm_control_panel",
    "siren",
    "weather",
    "camera",
    "sensor",
    "binary_sensor",
    "person",
)
_MAX_ENTITIES = 400
_DEVICE_CLASSES = {
    "sensor": {
        "temperature",
        "humidity",
        "power",
        "energy",
        "battery",
        "carbon_dioxide",
        "pm25",
        "illuminance",
        "gas",
        "water",
    },
    "binary_sensor": {
        "door",
        "window",
        "opening",
        "garage_door",
        "motion",
        "occupancy",
        "smoke",
        "moisture",
        "gas",
        "carbon_monoxide",
        "battery",
    },
}
_COMMON_ATTRIBUTES = (
    "brightness",
    "current_temperature",
    "temperature",
    "hvac_mode",
    "unit_of_measurement",
    "temperature_unit",
    "min_temp",
    "max_temp",
)
_ATTRIBUTES: dict[str, tuple[str, ...]] = {
    "person": (),
    "camera": (),
    "sensor": ("unit_of_measurement", "device_class", "state_class", "last_reset"),
    "binary_sensor": ("unit_of_measurement", "device_class", "state_class"),
    "cover": (*_COMMON_ATTRIBUTES, "current_position", "device_class"),
    # Volume only: what is playing says something about the person.
    "media_player": ("volume_level", "is_volume_muted", "device_class"),
    "weather": (*_COMMON_ATTRIBUTES, "humidity", "wind_speed", "wind_speed_unit"),
}
_TOKEN_ATTRIBUTES = {"hvac_mode", "device_class", "state_class"}

_RISK_DOMAINS = {"lock", "alarm_control_panel", "siren"}
# Matched anywhere in the id or name, which fails safe (a "clock" stays status only).
_RISK_WORDS = ("garage", "alarm", "lock", "gate", "siren")
_SCENE_MEMBERS = {"light", "switch", "climate"}
# Only window coverings move reversibly; a door, garage, gate or window, or a cover without a class, does not count.
_COVER_CLASSES = {"awning", "blind", "curtain", "shade", "shutter"}
# Which actions an entity offers by its `supported_features`; any bit of the mask is enough.
_FEATURE_ACTIONS = {
    "cover": ((1, "cover.open"), (2, "cover.close"), (8, "cover.stop")),
    "media_player": (
        (16384, "media_player.media_play"),
        (1, "media_player.media_pause"),
        (4096, "media_player.media_stop"),
        (32, "media_player.media_next_track"),
        (16, "media_player.media_previous_track"),
        (4 | 1024, "media_player.volume_up"),
        (4 | 1024, "media_player.volume_down"),
        (4, "media_player.volume_set"),
        (8, "media_player.volume_mute"),
    ),
}
_DOMAIN_ACTIONS: dict[str, tuple[str, ...]] = {
    "light": ("light.toggle", "light.turn_on", "light.turn_off", "light.brightness"),
    "switch": ("switch.toggle",),
    "scene": ("scene.activate",),
    "climate": ("climate.set_temperature",),
}
_SERVICES = {
    "light.toggle": ("light", "toggle"),
    "light.turn_on": ("light", "turn_on"),
    "light.turn_off": ("light", "turn_off"),
    "light.brightness": ("light", "turn_on"),
    "switch.toggle": ("switch", "toggle"),
    "scene.activate": ("scene", "turn_on"),
    "climate.set_temperature": ("climate", "set_temperature"),
    "cover.open": ("cover", "open_cover"),
    "cover.close": ("cover", "close_cover"),
    "cover.stop": ("cover", "stop_cover"),
} | {action: ("media_player", action.partition(".")[2]) for _, action in _FEATURE_ACTIONS["media_player"]}
# The one value an action carries, by its name on the wire.
_VALUES = {
    "light.brightness": "brightnessPct",
    "climate.set_temperature": "temperature",
    "media_player.volume_set": "volumePct",
    "media_player.volume_mute": "muted",
}

_ENTITY_ID = re.compile(r"^[a-z0-9_]+\.[a-z0-9_]+$")
_TOKEN = re.compile(r"^[A-Za-z0-9_\-.:+]*$")
_TAG = re.compile(r"<[^>]*>")


class HomeRefusal(Exception):
    """A read or command this home does not carry out."""

    def __init__(self, code: str, status: int) -> None:
        """Keep the stable reason and its status."""
        super().__init__(code)
        self.code = code
        self.status = status


def _plain(value: object, limit: int = 128) -> str:
    """Return a name or unit as plain text: no markup and no invisible characters."""
    text = _TAG.sub("", str(value or ""))
    return "".join(c for c in text if unicodedata.category(c) not in ("Cc", "Cf") and c not in "[]()!*_`<>")[:limit]


def _token(value: object, limit: int = 128) -> str:
    """Return a state or mode as the token it is; anything else reads as `unknown`, never as half a word."""
    text = str(value)
    return text[:limit] if _TOKEN.fullmatch(text) else "unknown"


def _high_risk(entity_id: str, *names: object) -> bool:
    entity_id = entity_id.lower()
    texts = [entity_id]
    for name in names:
        text = unicodedata.normalize("NFKC", str(name or ""))
        texts.append(_plain(text, len(text)).casefold())
    return (
        entity_id.partition(".")[0] in _RISK_DOMAINS
        or entity_id.startswith("cover.gate")
        or any(word in text for word in _RISK_WORDS for text in texts)
    )


def _names(hass: HomeAssistant, state: State) -> list[object]:
    """Every name of an entity: a relay renamed to "Button" is still on the device "Garage door"."""
    names: list[object] = [state.attributes.get("friendly_name")]
    if entry := er.async_get(hass).async_get(state.entity_id):
        names += [entry.name, entry.original_name]
        if entry.device_id and (device := dr.async_get(hass).async_get(entry.device_id)):
            names += [device.name_by_user, device.name]
    return names


def _safe(hass: HomeAssistant, state: State, within: tuple[str, ...] = ()) -> bool:
    """Whether this entity may be switched: neither it nor anything a scene or group switches with it is high risk."""
    if _high_risk(state.entity_id, *_names(hass, state)):
        return False
    if within and state.domain == "cover" and state.attributes.get("device_class") not in _COVER_CLASSES:
        return False
    members, scene = state.attributes.get(ATTR_ENTITY_ID), state.domain == "scene"
    if members is None:
        return not scene
    if not isinstance(members, (list, tuple)) or not members:
        return False
    within = (*within, state.entity_id)
    for entity_id in members:
        if not isinstance(entity_id, str) or entity_id in within or _high_risk(entity_id):
            return False
        if scene and entity_id.partition(".")[0] not in _SCENE_MEMBERS:
            return False
        found = hass.states.get(entity_id)
        # A group may name a device that no longer exists; a scene has to be known completely.
        if (found is None and scene) or (found is not None and not _safe(hass, found, within)):
            return False
    return True


def _actions(hass: HomeAssistant, state: State) -> list[str]:
    if not _ENTITY_ID.fullmatch(state.entity_id) or not _safe(hass, state):
        return []
    if state.domain not in _FEATURE_ACTIONS:
        return list(_DOMAIN_ACTIONS.get(state.domain, ()))
    features = state.attributes.get("supported_features")
    if state.domain == "cover" and state.attributes.get("device_class") not in _COVER_CLASSES:
        return []
    return [action for mask, action in _FEATURE_ACTIONS[state.domain] if isinstance(features, int) and features & mask]


def _attributes(state: State, temperature_unit: str) -> dict[str, Any]:
    kept: dict[str, Any] = {}
    for key in _ATTRIBUTES.get(state.domain, _COMMON_ATTRIBUTES):
        value = state.attributes.get(key)
        if key == "last_reset":
            at = (
                value
                if isinstance(value, datetime)
                else dt_util.parse_datetime(value)
                if isinstance(value, str)
                else None
            )
            if at is not None:
                kept[key] = dt_util.as_utc(at).strftime("%Y-%m-%dT%H:%M:%SZ")
        elif isinstance(value, (bool, int, float)):
            # "Not a number" has no JSON form; one such value would make the whole answer unreadable.
            if math.isfinite(value):
                kept[key] = value
        elif isinstance(value, str):
            kept[key] = _token(value, 64) if key in _TOKEN_ATTRIBUTES else _plain(value)
    if state.domain == "climate":
        # Home Assistant reports and reads climate temperatures in its own unit, whatever the device uses.
        kept["temperature_unit"] = temperature_unit
    return kept


def _area(hass: HomeAssistant, entity_id: str) -> str:
    entry = er.async_get(hass).async_get(entity_id)
    if entry is None:
        return ""
    area_id = entry.area_id
    if area_id is None and entry.device_id and (device := dr.async_get(hass).async_get(entry.device_id)):
        area_id = dr.async_get_effective_area_id(hass, device)
    area = ar.async_get(hass).async_get_area(area_id) if area_id else None
    return _plain(area.name) if area else ""


def _own_page(hass: HomeAssistant) -> dict[str, str]:
    """Home Assistant's own page, when its external address is a plain https origin that a browser can open."""
    try:
        url = URL(hass.config.external_url or "")
        usable = url.scheme == "https" and url.host and not (url.user or url.password or url.query or url.fragment)
    except ValueError:
        return {}
    return {"open_url": f"{url.origin()}/"} if usable and url.path in ("", "/") else {}


@callback
def home_state(hass: HomeAssistant, *, offer_actions: bool) -> dict[str, Any]:
    """Read the home as `kombify.home.state.v1`. Without `offer_actions` every device is status only."""
    unit = hass.config.units.temperature_unit
    entities: list[dict[str, Any]] = []
    for domain in _DOMAINS:
        classes = _DEVICE_CLASSES.get(domain)
        for state in hass.states.async_all(domain):
            if len(entities) == _MAX_ENTITIES:
                break
            if not _ENTITY_ID.fullmatch(state.entity_id):
                continue
            if classes is not None and state.attributes.get("device_class") not in classes:
                continue
            # Of a person only home or away: no zone, no area and no moment of the change.
            person = domain == "person"
            actions = _actions(hass, state) if offer_actions else []
            entities.append(
                {
                    "entity_id": state.entity_id,
                    "domain": domain,
                    "provider": "home_assistant",
                    "state": ("home" if state.state == "home" else "not_home") if person else _token(state.state),
                    "friendly_name": _plain(state.attributes.get("friendly_name")),
                    "area_name": "" if person else _area(hass, state.entity_id),
                    "attributes": _attributes(state, unit),
                    "last_changed": "" if person else state.last_changed.isoformat(),
                    "controllable": bool(actions),
                    "allowed_actions": actions,
                }
            )
    return {
        "schema": "kombify.home.state.v1",
        "entities": entities,
        "providers": [{"provider": "home_assistant", "status": "ok", **_own_page(hass)}],
    }


@callback
def home_camera(hass: HomeAssistant, params: Mapping[str, Any]) -> dict[str, Any]:
    """Answer for one camera as `kombify.home.camera.v1`: its page in Home Assistant, never an address of its picture.

    Such an address carries a Home Assistant access token, and those stay in the home.
    """
    entity_id = str(params.get("entityId"))
    state = hass.states.get(entity_id)
    if state is None or state.domain != "camera":
        raise HomeRefusal("home_camera_unknown", 404)
    page = _own_page(hass)
    off = state.state in ("unavailable", "unknown")
    reason = "camera_unavailable" if off else "camera_token_unavailable" if page else "no_public_address"
    return {"schema": "kombify.home.camera.v1", "entity_id": entity_id, "reason": reason, **page}


def _bounded(value: object, low: float, high: float) -> bool:
    return isinstance(value, (int, float)) and not isinstance(value, bool) and low <= value <= high


def _value_allowed(action: str, value: object) -> bool:
    if action == "climate.set_temperature":
        return _bounded(value, 5, 35)
    if action == "media_player.volume_mute":
        return isinstance(value, bool)
    return isinstance(value, int) and _bounded(value, 0, 100)


async def async_home_command(hass: HomeAssistant, params: Mapping[str, Any]) -> dict[str, Any]:
    """Carry out one reversible action on one entity."""
    entity_id, action = str(params.get("entityId")), str(params.get("actionType"))
    if _high_risk(entity_id):
        raise HomeRefusal("home_high_risk_actuator_forbidden", 403)
    carried = _VALUES.get(action)
    value: Any = params.get(carried) if carried else None
    if (
        not _ENTITY_ID.fullmatch(entity_id)
        or action not in _SERVICES
        or action.partition(".")[0] != entity_id.partition(".")[0]
        or any((name in params) != (name == carried) for name in _VALUES.values())
        or (carried and not _value_allowed(action, value))
    ):
        raise HomeRefusal("home_command_not_allowed", 400)
    state = hass.states.get(entity_id)
    if state is None:
        raise HomeRefusal("home_entity_unknown", 404)
    if not _safe(hass, state):
        raise HomeRefusal("home_high_risk_actuator_forbidden", 403)
    if action not in _actions(hass, state):
        raise HomeRefusal("home_command_not_allowed", 400)

    data: dict[str, Any] = {ATTR_ENTITY_ID: entity_id}
    if action == "light.brightness":
        data["brightness_pct"] = value
    elif action == "climate.set_temperature":
        # The wire carries °C; Home Assistant reads the value in its own unit.
        celsius = float(value)
        fahrenheit = hass.config.units.temperature_unit == UnitOfTemperature.FAHRENHEIT
        data["temperature"] = round(celsius * 9 / 5 + 32, 1) if fahrenheit else celsius
    elif action == "media_player.volume_set":
        data["volume_level"] = value / 100
    elif action == "media_player.volume_mute":
        data["is_volume_muted"] = value
    domain, service = _SERVICES[action]
    try:
        await hass.services.async_call(domain, service, data, blocking=True, context=Context())
    except HomeAssistantError as err:
        raise HomeRefusal("home_command_outcome_unknown", 502) from err
    changed = hass.states.get(entity_id)
    return {
        "entity_id": entity_id,
        "action_type": action,
        "status": "success",
        "new_state": _token(changed.state) if changed else None,
    }
