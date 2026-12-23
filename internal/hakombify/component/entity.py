"""What the kombify entities share."""

from homeassistant.helpers.device_registry import DeviceEntryType, DeviceInfo
from homeassistant.helpers.entity import Entity

from . import KombifyConfigEntry
from .const import DOMAIN


class KombifyEntity(Entity):
    """One voice or conversation service of the signed-in person's kombify."""

    _attr_has_entity_name = True

    def __init__(self, entry: KombifyConfigEntry) -> None:
        """Belong to the one kombify entry."""
        self._entry = entry
        self._attr_unique_id = entry.entry_id
        self._attr_device_info = DeviceInfo(
            identifiers={(DOMAIN, entry.entry_id)},
            name="kombify",
            manufacturer="kombify",
            entry_type=DeviceEntryType.SERVICE,
        )
