"""Keep installation-local keys out of every backup Home Assistant makes, by itself or for the Supervisor."""

from homeassistant.core import HomeAssistant

from .device_sign_in import device_keys
from .local_read import local_read


async def async_pre_backup(hass: HomeAssistant) -> None:
    """Empty the private key files before they are copied."""
    await local_read(hass).async_begin_backup()
    try:
        await device_keys(hass).async_begin_backup()
    except BaseException:
        await local_read(hass).async_end_backup()
        raise


async def async_post_backup(hass: HomeAssistant) -> None:
    """Put them back, restoring both key files even when the first restore raises."""
    try:
        await local_read(hass).async_end_backup()
    finally:
        await device_keys(hass).async_end_backup()
