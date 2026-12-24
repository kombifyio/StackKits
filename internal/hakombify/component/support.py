"""The reviewed Home Assistant versions and the interfaces this integration needs.

Outside the range nobody has read what the interfaces mean, so nothing acts there: no command, no assistant, no discovery.
Only the plain states of the devices still reach kombify, since Home Assistant releases every month and an update must not
take a home out of kombify. Without an interface it needs, the integration does not start and says so. Raising
`REVIEWED_BEFORE` is a reviewed change (speechkit/homeassistant/README.md, "Raising the version range").
"""

from enum import Enum
from importlib import import_module
import logging

from homeassistant.const import MAJOR_VERSION, MINOR_VERSION, __version__
from homeassistant.core import HomeAssistant

_LOGGER = logging.getLogger(__name__)

REVIEWED_FROM = (2026, 9)
REVIEWED_BEFORE = (2027, 1)

_PIPELINE = "homeassistant.components.assist_pipeline.pipeline"
_CONVERSATION = "homeassistant.components.conversation"
_HELPERS = "homeassistant.helpers"
# Module and attribute path of what reading the states needs.
_STATE_INTERFACES: tuple[tuple[str, str], ...] = (
    ("homeassistant.core", "StateMachine.async_all"),
    (f"{_HELPERS}.area_registry", "async_get"),
    (f"{_HELPERS}.area_registry", "AreaRegistry.async_get_area"),
    (f"{_HELPERS}.device_registry", "async_get"),
    (f"{_HELPERS}.device_registry", "DeviceRegistry.async_get"),
    (f"{_HELPERS}.device_registry", "async_get_effective_area_id"),
    (f"{_HELPERS}.entity_registry", "async_get"),
    (f"{_HELPERS}.entity_registry", "EntityRegistry.async_get"),
)
# The same for everything else, as far as Home Assistant does not promise it to custom components.
_INTERFACES: tuple[tuple[str, str], ...] = (
    (_PIPELINE, "async_create_default_pipeline"),
    (_PIPELINE, "async_update_pipeline"),
    (_PIPELINE, "async_get_pipelines"),
    (_PIPELINE, "PipelineStorageCollection.async_get_preferred_item"),
    (_PIPELINE, "PipelineStorageCollection.async_set_preferred_item"),
    (_PIPELINE, "PipelineStorageCollection.async_delete_item"),
    (_CONVERSATION, "ConversationEntity._async_handle_message"),
    (_CONVERSATION, "ChatLog.async_add_delta_content_stream"),
    (_CONVERSATION, "async_get_result_from_chat_log"),
    ("homeassistant.components.stt", "SpeechToTextEntity.async_process_audio_stream"),
    ("homeassistant.components.tts", "TextToSpeechEntity.async_get_tts_audio"),
    ("homeassistant.config_entries", "ConfigEntriesFlowManager.async_subscribe_flow"),
    (f"{_HELPERS}.chat_session", "current_session.get"),
    ("homeassistant.data_entry_flow", "FlowManager.async_progress_by_init_data_type"),
    (f"{_HELPERS}.entity", "entity_sources"),
    (f"{_HELPERS}.network", "is_hass_url"),
    ("homeassistant.loader", "async_get_zeroconf"),
    (f"{_HELPERS}.discovery_flow", "async_create_flow"),
    (f"{_HELPERS}.service_info.zeroconf", "ZeroconfServiceInfo"),
    # The two own modules that stand on these. They are imported here, off the event loop, and only when they may run.
    (f"{__package__}.assistant", "async_add_assistant"),
    (f"{__package__}.discovery", "HomeDevices"),
)


class Support(Enum):
    """What kombify may do on this Home Assistant."""

    FULL = "full"
    STATES = "states"
    NONE = "none"


def reviewed_version() -> bool:
    """Whether this Home Assistant release lies in the reviewed range."""
    return REVIEWED_FROM <= (MAJOR_VERSION, MINOR_VERSION) < REVIEWED_BEFORE


async def async_support(hass: HomeAssistant) -> Support:
    """Find out what kombify may do on this Home Assistant."""
    reviewed = reviewed_version()
    needed = (*_STATE_INTERFACES, *_INTERFACES) if reviewed else _STATE_INTERFACES
    if missing := await hass.async_add_executor_job(_missing_interface, needed):
        _LOGGER.error("Home Assistant %s has no %s, which kombify needs", __version__, missing)
        return Support.NONE
    if not reviewed:
        _LOGGER.warning(
            "Home Assistant %s is outside the versions kombify was reviewed for; it only reads states", __version__
        )
        return Support.STATES
    return Support.FULL


def _missing_interface(needed: tuple[tuple[str, str], ...]) -> str | None:
    """Name the first needed interface this Home Assistant does not have. Runs in an executor, since it imports."""
    for module, path in needed:
        try:
            value: object = import_module(module)
            for part in path.split("."):
                value = getattr(value, part)
        except (ImportError, AttributeError):
            return f"{module}.{path}"
        if not callable(value):
            return f"{module}.{path}"
    return None
