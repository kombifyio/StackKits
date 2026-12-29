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
from .const import CONF_CONNECTION_ID, CONF_CONNECTION_REFUSED, CONF_REFRESH_TOKEN, CONNECTION_DISCONNECTED, DOMAIN
from .home_link import (
    HomeLink,
    SetupSecret,
    async_end_disconnected,
    async_installation,
    async_show_ended,
    async_show_issue,
    token_keeper,
)
from .support import Support, async_support

_LOGGER = logging.getLogger(__name__)

PLATFORMS = [Platform.CONVERSATION, Platform.STT, Platform.TTS]
_STATES_ISSUE = "version_states_only"
CONFIG_SCHEMA = cv.empty_config_schema(DOMAIN)


@dataclass(slots=True)
class KombifyData:
    """What is needed while the entry is loaded."""

    auth: KombifyAuth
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
    if entry.data.get(CONF_CONNECTION_REFUSED) == CONNECTION_DISCONNECTED:
        # Nothing of kombify runs any more. Home Assistant asks again, ever more slowly, until the sign-in has ended.
        try:
            await async_end_disconnected(hass, entry, token_keeper(hass, entry))
        except KombifyError as err:
            raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="kombify_unreachable") from err
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed")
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
    auth = KombifyAuth(session, entry.data[CONF_REFRESH_TOKEN], token_keeper(hass, entry))
    client = KombifyClient(session, auth)
    try:
        await auth.async_token()
    except KombifySignInNeeded as err:
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from err
    except KombifyError as err:
        raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="kombify_unreachable") from err

    entry.runtime_data = KombifyData(auth, client, PLATFORMS if support is Support.FULL else [])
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

    async def ended(reason: str) -> None:
        if entry.data[CONF_REFRESH_TOKEN] != auth.refresh_token:
            # The person has signed in again meanwhile, and this is about the time before.
            return
        keep(**{CONF_CONNECTION_REFUSED: reason})
        if reason == CONNECTION_DISCONNECTED:
            # The assistant and everything else stop now. Setting up again then ends the sign-in and asks for a new one.
            await auth.async_close()
            hass.config_entries.async_schedule_reload(entry.entry_id)
            return
        async_show_ended(hass, reason)
        entry.async_start_reauth(hass)

    link = HomeLink(
        hass,
        session,
        client,
        installation,
        entry.data.get(CONF_CONNECTION_ID),
        SetupSecret(hass, entry.entry_id),
        lambda connection_id: keep(**{CONF_CONNECTION_ID: connection_id}),
        lambda: entry.async_start_reauth(hass),
        ended,
        states_only=support is Support.STATES,
    )
    entry.async_create_background_task(hass, link.async_run(), "kombify home connection")
    return True


async def async_unload_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> bool:
    """Stop kombify. The home's connection ends with the entry's background tasks, and so do its notices."""
    async_show_issue(hass, None)
    if not await hass.config_entries.async_unload_platforms(entry, entry.runtime_data.platforms):
        return False
    # Whatever comes next starts with the latest refresh token.
    await entry.runtime_data.auth.async_close()
    return True


async def async_remove_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> None:
    """Remove the assistant, take this home out of the person's kombify and end the sign-in.

    A copy of a home has the connection id and the sign-in of its original. Both end only when kombify confirms that the
    connection was set up with this home's own secret, also when the person disconnected it before. Otherwise the person
    can disconnect the home in Companion Studio. The sign-in then stays until it expires unused: only this home held it.
    """
    ir.async_delete_issue(hass, DOMAIN, _STATES_ISSUE)
    if await async_support(hass) is Support.FULL:
        from .assistant import async_remove_assistant  # noqa: PLC0415

        await async_remove_assistant(hass, entry)
    setup = SetupSecret(hass, entry.entry_id)
    refused = entry.data.get(CONF_CONNECTION_REFUSED)
    try:
        if refused == CONNECTION_DISCONNECTED:
            await async_end_disconnected(hass, entry, lambda _previous, _token: None)
            return
        confirmed = False
        connection_id = entry.data.get(CONF_CONNECTION_ID)
        session = async_get_clientsession(hass)
        auth = KombifyAuth(session, entry.data[CONF_REFRESH_TOKEN], lambda _previous, _token: None)
        if connection_id and not refused and (secret := await setup.async_get()):
            await KombifyClient(session, auth).async_disconnect_home(connection_id, secret)
            confirmed = True
            await auth.async_end()
            return
    except KombifyError as err:
        if refused == CONNECTION_DISCONNECTED or confirmed:
            _LOGGER.warning("The kombify sign-in could not be ended (%s). It expires when nothing uses it", err.code)
            return
        _LOGGER.warning("kombify did not disconnect this home (%s)", err.code)
    finally:
        await setup.async_forget()
    _LOGGER.warning(
        "The connection and the sign-in of this home were left as they are, because they can belong to the home it was"
        " copied from. If it is not a copy, disconnect it in Companion Studio. The sign-in expires when nothing uses it"
    )
