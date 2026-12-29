"""The reviewed Home Assistant versions and the interfaces this integration needs.

Outside the range nobody has read what the interfaces mean, so nothing acts there: no command, no assistant, no discovery.
Only the plain states of the devices still reach kombify, since Home Assistant releases every month and an update must not
take a home out of kombify. Without an interface it needs, the integration does not start and says so. Raising
`REVIEWED_BEFORE` takes a review of the new release.
"""

from collections.abc import Callable
from enum import Enum
from importlib import import_module
import logging
from typing import TYPE_CHECKING

from homeassistant.const import MAJOR_VERSION, MINOR_VERSION, __version__
from homeassistant.core import HomeAssistant

if TYPE_CHECKING:
    from .restore import RestorePoint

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
    (f"{_HELPERS}.area_registry", "AreaRegistry.async_list_areas"),
    (f"{_HELPERS}.floor_registry", "async_get"),
    (f"{_HELPERS}.floor_registry", "FloorRegistry.async_list_floors"),
    (f"{_HELPERS}.device_registry", "async_get"),
    (f"{_HELPERS}.device_registry", "DeviceRegistry.async_get"),
    (f"{_HELPERS}.device_registry", "async_get_effective_area_id"),
    (f"{_HELPERS}.entity_registry", "async_get"),
    (f"{_HELPERS}.entity_registry", "EntityRegistry.async_get"),
)
# The same for everything else, as far as Home Assistant does not promise it to custom components.
_INTERFACES: tuple[tuple[str, str], ...] = (
    (f"{_HELPERS}.area_registry", "AreaRegistry.async_create"),
    (f"{_HELPERS}.area_registry", "AreaRegistry.async_get_area_by_name"),
    (f"{_HELPERS}.area_registry", "AreaRegistry.async_update"),
    (f"{_HELPERS}.floor_registry", "FloorRegistry.async_create"),
    (f"{_HELPERS}.floor_registry", "FloorRegistry.async_get_floor_by_name"),
    (f"{_HELPERS}.floor_registry", "FloorRegistry.async_update"),
    (f"{_HELPERS}.floor_registry", "FloorRegistry.async_get_floor"),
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
    (f"{_HELPERS}.entity_registry", "async_entries_for_config_entry"),
    (f"{_HELPERS}.network", "is_hass_url"),
    ("homeassistant.loader", "async_get_zeroconf"),
    (f"{_HELPERS}.discovery_flow", "async_create_flow"),
    (f"{_HELPERS}.service_info.zeroconf", "ZeroconfServiceInfo"),
    # The two own modules that stand on these. They are imported here, off the event loop, and only when they may run.
    (f"{__package__}.assistant", "async_add_assistant"),
    (f"{__package__}.discovery", "HomeDevices"),
)


_BACKUP = "homeassistant.components.backup"
_BACKUP_INTERFACES = (
    (_BACKUP, "async_get_manager"),
    (_BACKUP, "BackupManager.async_create_backup"),
    (_BACKUP, "LocalBackupAgent.get_backup_path"),
    (_BACKUP, "BackupAgent.async_download_backup"),
    (_BACKUP, "BackupAgent.async_get_backup"),
    (_BACKUP, "BackupAgent.async_list_backups"),
    (f"{_BACKUP}.manager", "KnownBackups.get"),
    (f"{_HELPERS}.recorder", "async_migration_in_progress"),
    ("homeassistant.util.async_iterator", "AsyncIteratorReader.abort"),
    ("securetar", "SecureTarDecryptStream"),
    ("securetar", "SecureTarRootKeyContext"),
    (f"{__package__}.restore", "restore_point"),
)


def backup_provider() -> Callable[[HomeAssistant], "RestorePoint"] | None:
    """Load backup support off the event loop, only when editing places. A missing interface leaves reads available."""
    if missing := _missing_interface(_BACKUP_INTERFACES):
        _LOGGER.error("Home Assistant %s has no %s, which kombify needs to verify backups", __version__, missing)
        return None
    from .restore import restore_point  # noqa: PLC0415

    return restore_point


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
