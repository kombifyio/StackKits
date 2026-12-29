"""What kombify may read and switch in this home: `home.state`, `home.command`, `home.camera` and `home.place`.

The same rules as in every other kombify home: a closed list of reversible actions, and never a lock, alarm, gate,
garage or siren. Those stay status only, by domain and by name. The one thing that changes Home Assistant itself is
`home.place`: it creates or renames a floor or an area when the owner of the home says so in kombify, and only once Home
Assistant holds a backup of itself (`restore.py`). Nothing here deletes anything in Home Assistant.
"""

from collections.abc import Mapping
from datetime import datetime
from functools import lru_cache
import math
import re
from typing import Any
import unicodedata

from yarl import URL

from homeassistant.const import ATTR_ENTITY_ID, STATE_UNAVAILABLE, UnitOfTemperature
from homeassistant.core import Context, HomeAssistant, State, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import (
    area_registry as ar,
    device_registry as dr,
    entity_registry as er,
    floor_registry as fr,
)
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
# A missing entry outside this set can hide a control, a group or a protected device.
_READ_ONLY_DOMAINS = frozenset({"weather", "camera", "sensor", "binary_sensor", "person"})
_MAX_ENTITIES = 400
_MAX_ROOMS = 256
_MAX_FLOORS = 32
_MAX_PLACE_NAME = 80
# Only what tells one room from another: a home with more devices is matched by its room names.
_MAX_DEVICES = 512
# What tells that two systems mean one physical device; only for matching, never logged and never on an entity.
_MAX_REFS = 8
_MAX_DEVICE_ENTITIES = 16
_UUID = re.compile("[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}")
# A Loxone control, or one output of it (`<uuid>/<output>`).
_LOXONE_UUID = re.compile("[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{16}(/[a-z0-9]{1,24})?")
_HARDWARE = {"mac": ("mac", 12), "zigbee": ("zigbee", 16)}
# What devices report instead of a serial number.
_NO_SERIAL = {
    "unknown",
    "none",
    "null",
    "n/a",
    "na",
    "undefined",
    "default",
    "not specified",
    "not available",
    "serial number",
    "to be filled by o.e.m.",
    "123456789",
    "1234567890",
}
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
# Matched anywhere in the id or name of every device, which fails safe (a "clock" stays status only).
_RISK_WORDS = ("garage", "alarm", "lock", "gate", "siren")
# A relay that opens a door is a plain switch to Home Assistant, and only its name tells. So the kinds a relay can hide
# behind are also checked for the words below, in every language kombify speaks. They are matched in `_words`: small
# letters without accents, "ü" as "ue", and one space around every word.
_NAMED_KINDS = {"switch", "light", "cover", "scene"}
_ARABIC = " [وف]?[بلك]?(?:ال|لل)?"
_RISK_NAMES = re.compile(
    "|".join(
        (
            "siren",
            # English
            "door| bolts? |deadbolt| latch(?:es)? |safes? ",
            # German, also as Home Assistant writes it into an id: "haustur"
            "tuer| tur(?:en)? |(?:haus|wohnungs|eingangs|keller|balkon|terrassen|garten|hof|neben|hinter|vorder)tur(?:en)? ",
            "(?:schiebe|zimmer|sauna|holz|glas|stall|flur|buro)tur(?:en)? ",
            " tur(?:offner|schloss|summer|kontakt|klingel|sprech|riegel)",
            "(?: |[bdefghlmnrtz]|haus|glas|park|werk|auto|elektro)tor(?:e|en|es)? ",
            "(?:eingangs|ausgangs|einfahrts|zufahrts|betriebs|sektions|grundstuecks|wirtschafts)tor(?:e|en|es)? ",
            " tor(?:antrieb|oeffner|offner|steuer|schalt|motor|taster|kontakt|relais)",
            "pforte|gatter|schloss|schloesser|riegel|tresor",
            # Spanish
            "puerta|porton| porteros? |cerradura|cerrojo|pestillo|candado|garaje|cochera",
            " verjas? | cancelas? |barrera| cajas? fuertes? ",
            # French
            " portes? |portail|portillon|portier|barriere",
            "serrure|verrou| cadenas | loquets? | gaches? | coffres? ",
            # Hindi, also in Latin letters
            "दरवाज|द्वार| गेट|फाटक|गैराज|गैरेज|गराज|गेराज| ताल(?:ा|े|ों) | लॉक|कुंडी|कुण्डी|िटकनी",
            " बोल्ट |अलार्म|सायरन|साइरन|तिजोरी| सेफ | डोर|darwa[jz]|darvaz|tijori|phatak",
            # Arabic
            f"{_ARABIC}باب(?:ي|ك|ه|ها|نا|ين|ان)? |بواب|{_ARABIC}(?:قفل|اقفال)|مزلاج|ترباس|انذار|صفار[ةه]|صافر[ةه]",
            f"{_ARABIC}خز(?:ن|ين)[ةه] |[كجگق]راج|كاراج|{_ARABIC}مراب ",
            # Chinese
            "[门門]|[锁鎖闩閂]|[车車][库庫]|保[险險][箱柜櫃]",
            "警[报報笛铃鈴]|[报報]警|防[盗盜]|[布撤]防",
        )
    )
)
# Words that hide one of the above and name no door: "indoor", "natürlich", "Türkis", "geschlossen", "porte-serviettes".
# Most count only where a word begins: "Saunatür" ends like "Natur" and is a door.
_HARMLESS_NAMES = re.compile(
    " (?:in|out)door| natuer| lektuer| ouvertuer| tuerk(?:is|ei)| (?:men|kon|inven)tor|geschloss|schlossen |"
    " portes? (?:serviettes?|manteaux?|parapluies?|plantes?|velos?|bouteilles?|cles?) | cadenas de |"
    "द्वार[ाक]| गेटवे| डोरी| [热熱澳厦廈][门門]"
)
# An entrance is also the room behind it, where a lamp is a lamp.
_HALL_NAMES = re.compile("[门門][厅廳口]")
_ENTRANCE_NAMES = re.compile(
    "entrance| entry|eing(?:a|ae)ng| entradas? | portal(?:es)? | entrees? |प्रवेश|एंट्र|"
    f"{_ARABIC}(?:مدخل|مداخل)|入口|玄[关關]|[门門][厅廳口]"
)
# What moves "at the balcony door" is the shutter in front of it.
_GLASS_DOORS = re.compile(
    "(?:balkon|terrassen|veranda)tue?r(?:en)?|(?:patio|balcony|terrace|french) doors?|portes? fenetres?|"
    "portes? (?:de |du )?(?:la )?(?:balcon|terrasse|patio)|puertas? (?:de |del )?(?:la )?(?:balcon|terraza|patio)|"
    "(?:बालकनी|छत) (?:का |के |की )?दरवाज|باب (?:ال)?(?:شرف|بلكون|تراس)|[阳陽]台[门門]"
)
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

    def __init__(self, code: str, status: int, *, retry_after: int | None = None) -> None:
        """Keep the stable reason and its status."""
        super().__init__(code)
        self.code = code
        self.status = status
        self.retry_after = retry_after


def _plain(value: object, limit: int = 128) -> str:
    """Return a name or unit as plain text: no markup and no invisible characters."""
    text = _TAG.sub("", str(value or ""))
    return "".join(c for c in text if unicodedata.category(c) not in ("Cc", "Cf") and c not in "[]()!*_`<>")[:limit]


def _token(value: object, limit: int = 128) -> str:
    """Return a state or mode as the token it is; anything else reads as `unknown`, never as half a word."""
    text = str(value)
    return text[:limit] if _TOKEN.fullmatch(text) else "unknown"


def _registry_label(value: str) -> str:
    """Keep punctuation in registry data. Voice and device descriptions still use _plain."""
    if not isinstance(value, str):
        return ""
    text = "".join(c for c in value if unicodedata.category(c) not in ("Cc", "Cf", "Cs", "Zl", "Zp"))
    if any(c in text for c in "<>`") or re.search(
        r"\][\[(]|^\s*(?:(?:[-+*]|[0-9]{1,9}[.)])\s+)*\[(?:\\.|[^\]\\])+\]:", text
    ):
        text = _plain(text)
    # Keep the inventory within the receiving system's limit of 255 UTF-16 code units.
    text = text[:128]
    if len(text.encode("utf-16-le")) > 510:
        text = text[:-1]
    # Combining marks, variation selectors and blank braille or Hangul fillers cannot name a place alone.
    if not any(unicodedata.category(c)[0] in "LNPS" and c not in "\u115f\u1160\u2800\u3164\uffa0" for c in text):
        return ""
    return text


def _words(text: str) -> str:
    """Return a name as small words with one space around each, however it is written: accents, capitals, "ü" or "ue"."""
    text = unicodedata.normalize("NFKC", text)
    text = "".join(f" {c}" if before.islower() and c.isupper() else c for before, c in zip(f" {text}", text)).casefold()
    text = unicodedata.normalize("NFD", text.replace("ä", "ae").replace("ö", "oe").replace("ü", "ue"))
    # Kept are letters and the vowel signs and the virama (9) of Hindi. Accents, Arabic vowels and the nukta go.
    kept = (c for c in text if unicodedata.combining(c) in (0, 9) and c != "ـ" and unicodedata.category(c) != "Cf")
    return f" {' '.join(''.join(c if unicodedata.category(c)[0] in 'LM' else ' ' for c in kept).split())} "


@lru_cache(maxsize=4096)
def _named_risk(kind: str, name: str) -> bool:
    """Whether a switch, light, cover or scene is called a door, entrance, gate, garage, lock, bolt, alarm, siren or safe."""
    if kind not in _NAMED_KINDS:
        return False
    words = _words(name)
    if kind == "cover":
        words = _GLASS_DOORS.sub(" ", words)
    if kind != "light" and _ENTRANCE_NAMES.search(words):
        return True
    return bool(_RISK_NAMES.search(_HARMLESS_NAMES.sub(" x ", _HALL_NAMES.sub(" x ", words))))


def _high_risk(entity_id: str, *names: object) -> bool:
    entity_id = entity_id.lower()
    kind, _, own_id = entity_id.partition(".")
    texts = [entity_id]
    for name in names:
        text = unicodedata.normalize("NFKC", str(name or ""))
        texts.append(_plain(text, len(text)).casefold())
    return (
        kind in _RISK_DOMAINS
        or entity_id.startswith("cover.gate")
        or any(word in text for word in _RISK_WORDS for text in texts)
        or any(_named_risk(kind, str(name)) for name in (own_id, *names) if name)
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


def _area(hass: HomeAssistant, instance: str, entity_id: str) -> dict[str, str]:
    """The room of an entity: its reference for kombify's room directory, and its name, which is only a label."""
    entry = er.async_get(hass).async_get(entity_id)
    if entry is None:
        return {}
    area_id = entry.area_id
    if area_id is None and entry.device_id and (device := dr.async_get(hass).async_get(entry.device_id)):
        area_id = dr.async_get_effective_area_id(hass, device)
    area = ar.async_get(hass).async_get_area(area_id) if area_id else None
    return {"area_name": _plain(area.name), "place": f"home_assistant/{instance}/{area.id}"} if area else {}


def _system_ref(system: object, value: object) -> str | None:
    """Return the reference of a device another system names by its own id, when that id is well formed."""
    text = str(value).lower()
    if system == "smartthings" and _UUID.fullmatch(text):
        digits = text.replace("-", "")
        return f"smartthings:{digits[:8]}-{digits[8:12]}-{digits[12:16]}-{digits[16:20]}-{digits[20:]}"
    if system == "loxone" and _LOXONE_UUID.fullmatch(text):
        return f"loxone:{text}"
    return None


def _hardware_ref(kind: object, value: object) -> str | None:
    """Return the reference of a hardware address; all zero or all f is none."""
    if kind not in _HARDWARE:
        return None
    prefix, length = _HARDWARE[kind]
    digits = re.sub("[:.-]", "", str(value).lower())
    if len(digits) != length or not re.fullmatch("[0-9a-f]+", digits) or digits in ("0" * length, "f" * length):
        return None
    return f"{prefix}:{digits}"


def _serial_ref(value: object) -> str | None:
    """Return the reference of a serial number, unless it is only a placeholder."""
    text = value.strip() if isinstance(value, str) else ""
    filler = set(text.lower()) - set(" -_.:")
    if (
        len(text) > _MAX_PLACE_NAME
        or any(unicodedata.category(c) in ("Cc", "Cf") for c in text)
        or text.lower() in _NO_SERIAL
        or not filler
        or (len(filler) == 1 and filler <= set("0fx?"))
    ):
        return None
    return f"serial:{text}"


def _refs(device: dr.DeviceEntry) -> list[str]:
    # A service or a hub entry is no physical device.
    if device.entry_type is dr.DeviceEntryType.SERVICE:
        return []
    refs = {_system_ref(*identifier) for identifier in device.identifiers if len(identifier) == 2}
    refs |= {_hardware_ref(*connection) for connection in device.connections}
    refs.add(_serial_ref(device.serial_number))
    return sorted(ref for ref in refs if ref)[:_MAX_REFS]


def _devices(hass: HomeAssistant, entity_ids: list[str]) -> list[dict[str, Any]]:
    """The devices behind these entities, with their room, so kombify recognizes one it knows from another system."""
    entities, devices = er.async_get(hass), dr.async_get(hass)
    members: dict[str, list[str]] = {}
    for entity_id in entity_ids:
        entry = entities.async_get(entity_id)
        if entry is not None and entry.device_id:
            members.setdefault(entry.device_id, []).append(entity_id)
    found: list[dict[str, Any]] = []
    for device_id in sorted(members):
        if not (device := devices.async_get(device_id)):
            continue
        area_id = dr.async_get_effective_area_id(hass, device)
        item: dict[str, Any] = {"id": device.id, "name": _plain(device.name_by_user or device.name) or device.id}
        if area_id:
            item["room"] = area_id
        if refs := _refs(device):
            item["refs"] = refs
            for key, value in (("maker", device.manufacturer), ("model", device.model)):
                if plain := _plain(value, _MAX_PLACE_NAME):
                    item[key] = plain
            item["entities"] = sorted(members[device_id])[:_MAX_DEVICE_ENTITIES]
        found.append(item)
    return found if len(found) <= _MAX_DEVICES else []


@callback
def _inventories(hass: HomeAssistant, instance: str, entity_ids: list[str], *, editable: bool) -> list[dict[str, Any]]:
    """Every floor and room of this home, or nothing: a list with a missing room would look as if it were gone.

    `editable` says that `home_place` works here.
    """
    floors = sorted(fr.async_get(hass).async_list_floors(), key=lambda floor: floor.floor_id)
    areas = sorted(ar.async_get(hass).async_list_areas(), key=lambda area: area.id)
    if len(floors) > _MAX_FLOORS or len(areas) > _MAX_ROOMS:
        return []
    return [
        {
            "system": "home_assistant",
            "instance": instance,
            "name": _plain(hass.config.location_name) or "Home Assistant",
            "editable": editable,
            "floors": [
                {"id": floor.floor_id, "name": _registry_label(floor.name) or floor.floor_id}
                | ({} if floor.level is None else {"level": floor.level})
                for floor in floors
            ],
            "rooms": [
                {"id": area.id, "name": _registry_label(area.name) or area.id}
                | ({"floor": area.floor_id} if area.floor_id else {})
                for area in areas
            ],
            "devices": _devices(hass, entity_ids),
        }
    ]


def _own_page(hass: HomeAssistant) -> dict[str, str]:
    """Home Assistant's own page, when its external address is a plain https origin that a browser can open."""
    try:
        url = URL(hass.config.external_url or "")
        usable = url.scheme == "https" and url.host and not (url.user or url.password or url.query or url.fragment)
    except ValueError:
        return {}
    return {"open_url": f"{url.origin()}/"} if usable and url.path in ("", "/") else {}


@callback
def home_state(hass: HomeAssistant, instance: str, *, offer_actions: bool) -> dict[str, Any]:
    """Read the home as `kombify.home.state.v1`. Without `offer_actions` every device is status only.

    `instance` names this Home Assistant in kombify's room directory. The provider and every entity carry it as
    `installation`, also without a room: a request about an entity has to name it again.
    """
    unit = hass.config.units.temperature_unit
    entities: list[dict[str, Any]] = []
    incomplete = False
    controls_complete = True
    listed: set[str] = set()
    capped = False
    for index, domain in enumerate(_DOMAINS):
        classes = _DEVICE_CLASSES.get(domain)
        for state in hass.states.async_all(domain):
            if not state.entity_id.startswith(f"{domain}."):
                incomplete = True
                controls_complete = False
                continue
            if classes is not None and state.attributes.get("device_class") not in classes:
                continue
            if len(state.entity_id) > 255 or not _ENTITY_ID.fullmatch(state.entity_id) or state.entity_id in listed:
                incomplete = True
                controls_complete = False
                continue
            if len(entities) == _MAX_ENTITIES:
                incomplete = capped = True
                controls_complete = controls_complete and all(item in _READ_ONLY_DOMAINS for item in _DOMAINS[index:])
                break
            listed.add(state.entity_id)
            # Of a person only home or away: no zone, no area and no moment of the change.
            person = domain == "person"
            actions = _actions(hass, state) if offer_actions else []
            entities.append(
                {
                    "entity_id": state.entity_id,
                    "domain": domain,
                    "provider": "home_assistant",
                    "installation": instance,
                    "state": ("home" if state.state == "home" else "not_home") if person else _token(state.state),
                    "friendly_name": _plain(state.attributes.get("friendly_name")),
                    "area_name": "",
                    "attributes": _attributes(state, unit),
                    "last_changed": "" if person else state.last_changed.isoformat(),
                    "controllable": bool(actions),
                    "allowed_actions": actions,
                }
                | ({} if person else _area(hass, instance, state.entity_id))
            )
        if capped:
            break
    inventories = (
        []
        if incomplete
        else _inventories(
            hass,
            instance,
            [entity["entity_id"] for entity in entities if entity["domain"] != "person"],
            editable=offer_actions,
        )
    )
    provider = {"provider": "home_assistant", "installation": instance, "status": "ok", **_own_page(hass)}
    if not inventories:
        provider["incomplete"] = True
        # The limit was reached after all controls. A registry failure alone proves no such thing.
        if capped and controls_complete:
            provider["controls_complete"] = True
    return {
        "schema": "kombify.home.state.v1",
        "entities": entities,
        "providers": [provider],
        "inventories": inventories,
    }


def validate_place(params: Mapping[str, Any]) -> str | None:
    """Check the request both before preparing a backup and at the registry. Return the optional new name."""
    kind, place_id, level = params.get("placeKind"), params.get("placeId"), params.get("level")
    floor_id = params.get("floorId")
    if (
        kind not in ("floor", "room")
        or ("placeId" in params and (not isinstance(place_id, str) or not place_id.strip()))
        or ("level" in params and (kind != "floor" or type(level) is not int or not -100 <= level <= 200))
        or ("floorId" in params and (kind != "room" or not isinstance(floor_id, str) or not floor_id.strip()))
        or ("noFloor" in params and (kind != "room" or params["noFloor"] is not True or floor_id is not None))
    ):
        raise HomeRefusal("home_place_invalid", 400)
    if place_id and "name" not in params:
        if not any(field in params for field in ("floorId", "noFloor", "level")):
            raise HomeRefusal("home_place_invalid", 400)
        return None
    name = params.get("name")
    if (
        not isinstance(name, str)
        or not name
        or len(name) > _MAX_PLACE_NAME
        or name != name.strip()
        or name != _registry_label(name)
        or len(name.encode("utf-16-le")) > 2 * _MAX_PLACE_NAME
    ):
        raise HomeRefusal("home_place_invalid", 400)
    return name


@callback
def check_place(hass: HomeAssistant, params: Mapping[str, Any]) -> None:
    """Reject an impossible change before starting a backup. The write checks the live registries again."""
    name = validate_place(params)
    place_id = params.get("placeId")
    floors = fr.async_get(hass)
    if params.get("floorId") and floors.async_get_floor(params["floorId"]) is None:
        raise HomeRefusal("home_place_unknown", 404)
    if params["placeKind"] == "room":
        areas = ar.async_get(hass)
        if place_id and areas.async_get_area(place_id) is None:
            raise HomeRefusal("home_place_unknown", 404)
        if name and (area := areas.async_get_area_by_name(name)) and area.id != place_id:
            raise HomeRefusal("home_place_name_taken", 409)
    else:
        if place_id and floors.async_get_floor(place_id) is None:
            raise HomeRefusal("home_place_unknown", 404)
        if name and (floor := floors.async_get_floor_by_name(name)) and floor.floor_id != place_id:
            raise HomeRefusal("home_place_name_taken", 409)


@callback
def home_place(hass: HomeAssistant, params: Mapping[str, Any]) -> dict[str, Any]:
    """Create or change one floor or area as the owner said in kombify, and answer with what Home Assistant has now.

    Creation never edits an existing place. An update needs its registry id, even if a name looks identical.
    Home Assistant treats some different names as one, for example "Gäste WC" and "GästeWC".
    """
    kind, place_id, level = params.get("placeKind"), params.get("placeId"), params.get("level")
    floor_id, no_floor = params.get("floorId"), params.get("noFloor") is True
    name = validate_place(params)
    floors, areas = fr.async_get(hass), ar.async_get(hass)
    room = kind == "room"
    if floor_id is not None and floors.async_get_floor(str(floor_id)) is None:
        raise HomeRefusal("home_place_unknown", 404)
    changes: dict[str, Any] = {} if level is None else {"level": level}
    if floor_id is not None or no_floor:
        changes["floor_id"] = floor_id
    if name is not None:
        changes["name"] = name
    try:
        if room:
            if place_id is None:
                area = areas.async_create(**changes)
            elif areas.async_get_area(place_id) is not None:
                area = areas.async_update(place_id, **changes)
            else:
                raise HomeRefusal("home_place_unknown", 404)
            result = {"id": area.id, "name": area.name} | ({"floor": area.floor_id} if area.floor_id else {})
        else:
            if place_id is None:
                floor = floors.async_create(**changes)
            elif floors.async_get_floor(place_id) is not None:
                floor = floors.async_update(place_id, **changes)
            else:
                raise HomeRefusal("home_place_unknown", 404)
            result = {"id": floor.floor_id, "name": floor.name} | (
                {} if floor.level is None else {"level": floor.level}
            )
    except ValueError as err:
        # Home Assistant has another floor or area of this name.
        raise HomeRefusal("home_place_name_taken", 409) from err
    # As `home.state` will name it.
    result["name"] = _registry_label(result["name"]) or result["id"]
    return {"schema": "kombify.home.place.v1", "kind": kind, "installation": params["installation"], **result}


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
    return {
        "schema": "kombify.home.camera.v1",
        "entity_id": entity_id,
        "installation": params["installation"],
        "reason": reason,
        **page,
    }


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
    # Before any call, so that kombify may try the same device through another system. An unavailable entity no longer
    # says all that decides `_safe`, but its names still do.
    if state.state == STATE_UNAVAILABLE and not _high_risk(entity_id, *_names(hass, state)):
        raise HomeRefusal("home_entity_unavailable", 409)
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
        "installation": params["installation"],
        "action_type": action,
        "status": "success",
        "new_state": _token(changed.state) if changed else None,
    }
