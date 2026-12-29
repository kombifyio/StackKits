"""kombify for Home Assistant: the Companion as assistant, and this home for the Companion."""

from dataclasses import dataclass
import logging

from homeassistant.config_entries import ConfigEntry
from homeassistant.const import Platform, __version__
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import ConfigEntryAuthFailed, ConfigEntryError, ConfigEntryNotReady
from homeassistant.helpers import config_validation as cv, issue_registry as ir
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.typing import ConfigType

from .api import KombifyClient
from .auth import KombifyAuth, KombifyError, KombifySignInNeeded
from .const import CONF_CONNECTION_ID, CONF_CONNECTION_REFUSED, CONF_REFRESH_TOKEN, DOMAIN
from .home_link import HomeLink, async_installation, async_show_ended, async_show_issue
from .support import Support, async_support

_LOGGER = logging.getLogger(__name__)

PLATFORMS = [Platform.CONVERSATION, Platform.STT, Platform.TTS]
_STATES_ISSUE = "version_states_only"
CONFIG_SCHEMA = cv.empty_config_schema(DOMAIN)


@dataclass(slots=True)
class KombifyData:
    """What is needed while the entry is loaded."""

    client: KombifyClient
    platforms: list[Platform]


type KombifyConfigEntry = ConfigEntry[KombifyData]


async def async_setup(hass: HomeAssistant, config: ConfigType) -> bool:
    """Offer the sign-in where StackKits installed the integration, and start looking for devices there."""
    support = await async_support(hass)
    connected = bool(hass.config_entries.async_entries(DOMAIN))
    if support is not Support.FULL:
        # A connected home that still reads states is told so by its entry.
        if support is Support.NONE or not connected:
            _notice(hass, "version_unknown", ir.IssueSeverity.ERROR)
        return True
    from .discovery import async_offer_sign_in, async_read_lan  # noqa: PLC0415

    if DOMAIN in config and not connected:
        async_offer_sign_in(hass)
    hass.async_create_background_task(async_read_lan(hass), "kombify device discovery")
    return True


def _notice(hass: HomeAssistant, name: str, severity: ir.IssueSeverity) -> None:
    ir.async_create_issue(
        hass,
        DOMAIN,
        name,
        is_fixable=False,
        severity=severity,
        translation_key=name,
        translation_placeholders={"version": __version__},
    )


async def async_setup_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> bool:
    """Start kombify for the signed-in person. On a version nobody has reviewed, only the states are read."""
    support = await async_support(hass)
    if support is Support.NONE:
        raise ConfigEntryError(
            translation_domain=DOMAIN,
            translation_key="version_unknown",
            translation_placeholders={"version": __version__},
        )
    if support is Support.STATES:
        _notice(hass, _STATES_ISSUE, ir.IssueSeverity.WARNING)

    @callback
    def keep(**values: str) -> None:
        hass.config_entries.async_update_entry(entry, data={**entry.data, **values})

    session = async_get_clientsession(hass)
    auth = KombifyAuth(session, entry.data[CONF_REFRESH_TOKEN], lambda token: keep(**{CONF_REFRESH_TOKEN: token}))
    client = KombifyClient(session, auth)
    try:
        await auth.async_token()
    except KombifySignInNeeded as err:
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from err
    except KombifyError as err:
        raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="kombify_unreachable") from err

    entry.runtime_data = KombifyData(client, PLATFORMS if support is Support.FULL else [])
    if support is Support.FULL:
        from .assistant import async_add_assistant  # noqa: PLC0415
        from .discovery import HomeDevices  # noqa: PLC0415

        await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
        await async_add_assistant(hass, entry)
        devices = HomeDevices(hass, entry, client)
        devices.async_listen()
        entry.async_create_background_task(hass, devices.async_run(), "kombify devices")

    if (installation := await async_installation(hass)) is None:
        # Without a name of its own this home could be taken for another one. Everything else works without the link.
        _LOGGER.error("Home Assistant has no valid instance ID, so the Companion cannot read or switch this home")
        async_show_issue(hass, "home_identity_unavailable")
        return True
    if reason := entry.data.get(CONF_CONNECTION_REFUSED):
        async_show_ended(hass, reason)
        entry.async_start_reauth(hass)
        return True
    link = HomeLink(
        hass,
        session,
        client,
        installation,
        entry.data.get(CONF_CONNECTION_ID),
        lambda connection_id: keep(**{CONF_CONNECTION_ID: connection_id}),
        lambda: entry.async_start_reauth(hass),
        lambda reason: keep(**{CONF_CONNECTION_REFUSED: reason}),
        states_only=support is Support.STATES,
    )
    entry.async_create_background_task(hass, link.async_run(), "kombify home connection")
    return True


async def async_unload_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> bool:
    """Stop kombify. The home's connection ends with the entry's background tasks, and so do its notices."""
    async_show_issue(hass, None)
    return await hass.config_entries.async_unload_platforms(entry, entry.runtime_data.platforms)


async def async_remove_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> None:
    """Take this home out of the person's kombify, end the sign-in and remove the assistant."""
    ir.async_delete_issue(hass, DOMAIN, _STATES_ISSUE)
    if await async_support(hass) is Support.FULL:
        from .assistant import async_remove_assistant  # noqa: PLC0415

        await async_remove_assistant(hass, entry)
    session = async_get_clientsession(hass)
    auth = KombifyAuth(session, entry.data[CONF_REFRESH_TOKEN], lambda _: None)
    try:
        if connection_id := entry.data.get(CONF_CONNECTION_ID):
            await KombifyClient(session, auth).async_disconnect_home(connection_id)
    except KombifyError as err:
        _LOGGER.warning("This home could not be removed from kombify (%s); disconnect it there", err.code)
    try:
        await auth.async_end()
    except KombifyError as err:
        _LOGGER.warning("The kombify sign-in could not be ended (%s); sign this device out there", err.code)
