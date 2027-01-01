"""kombify for Home Assistant: the Companion as assistant, and this home for the Companion."""

from dataclasses import dataclass
import logging

from homeassistant.config_entries import ConfigEntry
from homeassistant.const import Platform, __version__
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import ConfigEntryAuthFailed, ConfigEntryError, ConfigEntryNotReady, HomeAssistantError
from homeassistant.helpers import config_validation as cv, issue_registry as ir
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.typing import ConfigType

from .api import KombifyClient
from .auth import KombifyAuth, KombifyError, KombifySignInNeeded, KombifyUnavailable
from .const import (
    AUTH_CLIENT_ID,
    CONF_CLIENT_ID,
    CONF_CONNECTION_ID,
    CONF_CONNECTION_REFUSED,
    CONF_DEVICE_ID,
    CONF_REFRESH_TOKEN,
    CONNECTION_DISCONNECTED,
    DOMAIN,
)
from .device_sign_in import DeviceKey, DeviceSignInTransport, async_reconcile_orphaned_keys, device_keys
from .home_link import (
    HomeLink,
    SetupSecret,
    async_end_disconnected,
    async_installation,
    async_show_ended,
    async_show_issue,
    token_keeper,
)
from .local_read import (
    async_remove_local_read,
    async_setup_local_read,
    async_unload_local_read,
    async_watch_local_reads,
    is_local_read,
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
    async_watch_local_reads(hass)
    hass.async_create_background_task(
        async_reconcile_orphaned_keys(hass, async_get_clientsession(hass)),
        "kombify orphaned device cleanup",
    )
    support = await async_support(hass)
    connected = any(not is_local_read(entry) for entry in hass.config_entries.async_entries(DOMAIN))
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
    if is_local_read(entry):
        return await async_setup_local_read(hass, entry)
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
    device_id = entry.data.get(CONF_DEVICE_ID)
    raw_client_id = entry.data.get(CONF_CLIENT_ID)
    if device_id:
        device_keys(hass).end_flow(device_id)
    hass.async_create_background_task(
        async_reconcile_orphaned_keys(hass, session),
        "kombify orphaned device cleanup",
    )
    if device_id and (not isinstance(raw_client_id, str) or not raw_client_id or raw_client_id == AUTH_CLIENT_ID):
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed")
    if not device_id and isinstance(raw_client_id, str) and raw_client_id and raw_client_id != AUTH_CLIENT_ID:
        raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed")
    client_id = raw_client_id if isinstance(raw_client_id, str) and raw_client_id else AUTH_CLIENT_ID
    key: DeviceKey | None = None
    if device_id:
        try:
            key = await device_keys(hass).async_get(device_id)
        except KombifyUnavailable as err:
            raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="kombify_unreachable") from err
        if key is None:
            # A backup or clone carries no private device key; ask for a fresh sign-in without replaying tokens.
            raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed")
        try:
            record_status = await DeviceSignInTransport(session, key).async_check_status(device_id)
        except KombifySignInNeeded as err:
            if err.code == "device_revoked":
                raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from err
            record_status = "unknown"
        except KombifyError:
            # Admit in doubt when status cannot be verified; keep the current sign-in intact.
            record_status = "unknown"
        if record_status == "revoked":
            # Its credentials may still be open. The key stays until a removal confirms that none is left.
            raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed")
    auth = KombifyAuth(
        session,
        entry.data[CONF_REFRESH_TOKEN],
        token_keeper(hass, entry),
        client_id=client_id,
    )
    client = KombifyClient(session, auth)
    try:
        await auth.async_token()
    except KombifySignInNeeded as err:
        if not device_id or key is None:
            raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from err
        # A hard restart during token rotation can leave a spent refresh token while this installation's key is valid.
        # Recover only with an exact server-confirmed bound family; never accept an unbound token.
        try:
            bound = await DeviceSignInTransport(session, key).async_sign_in_and_bind(
                device_id,
                expected_client_id=client_id,
                expected_subject=entry.unique_id or None,
                key_store=device_keys(hass),
            )
        except KombifySignInNeeded as recover_err:
            # Retain the local key even on `device_unknown` (which can reflect idle expiry with pending
            # cleanup); only an authenticated DELETE confirming zero pending/terminal credentials forgets it.
            raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from recover_err
        except KombifyUnavailable as recover_err:
            raise ConfigEntryNotReady(translation_domain=DOMAIN, translation_key="kombify_unreachable") from recover_err
        except KombifyError as recover_err:
            raise ConfigEntryAuthFailed(translation_domain=DOMAIN, translation_key="sign_in_needed") from recover_err
        keep(**{CONF_REFRESH_TOKEN: bound.refresh_token})
        auth = KombifyAuth(
            session,
            bound.refresh_token,
            token_keeper(hass, entry),
            client_id=client_id,
            access_token=bound.access_token,
            expires_in=bound.expires_in,
        )
        client = KombifyClient(session, auth)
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
    if is_local_read(entry):
        return await async_unload_local_read(hass, entry)
    async_show_issue(hass, None)
    if not await hass.config_entries.async_unload_platforms(entry, entry.runtime_data.platforms):
        return False
    # Whatever comes next starts with the latest refresh token.
    await entry.runtime_data.auth.async_close()
    return True


async def async_remove_entry(hass: HomeAssistant, entry: KombifyConfigEntry) -> None:
    """Remove the assistant, take this home out of the person's kombify and end the sign-in.

    A copy of a home has the connection id and the sign-in of its original. A dedicated sign-in ends only with this
    installation's own local device key; otherwise the person can remove it in kombify under Settings > Devices >
    Signed-in devices and disconnect the home in Companion Studio under Settings > Integrations > Home Assistant. A
    legacy shared sign-in ends only when kombify confirms this home's setup secret; otherwise the person can disconnect
    the home in Companion Studio under Settings > Integrations > Home Assistant and the sign-in expires unused.
    """
    if is_local_read(entry):
        await async_remove_local_read(hass, entry)
        return
    ir.async_delete_issue(hass, DOMAIN, _STATES_ISSUE)
    if await async_support(hass) is Support.FULL:
        from .assistant import async_remove_assistant  # noqa: PLC0415

        await async_remove_assistant(hass, entry)
    setup = SetupSecret(hass, entry.entry_id)
    refused = entry.data.get(CONF_CONNECTION_REFUSED)
    device_id = entry.data.get(CONF_DEVICE_ID)
    client_id = entry.data.get(CONF_CLIENT_ID, AUTH_CLIENT_ID)
    if device_id or client_id != AUTH_CLIENT_ID:
        try:
            if not device_id:
                raise KombifyError("device_id_missing")
            if refused == CONNECTION_DISCONNECTED:
                await async_end_disconnected(hass, entry, lambda _previous, _token: None)
                return
            key = await device_keys(hass).async_get(device_id)
            if key is None:
                _LOGGER.warning(
                    "The connection and the sign-in of this home were left as they are, because this installation"
                    " holds no local key for its device record and may be a copy. If it is not a copy, remove this"
                    " Home Assistant in kombify under Settings > Devices > Signed-in devices and disconnect the home"
                    " in Companion Studio under Settings > Integrations > Home Assistant."
                )
                return
            session = async_get_clientsession(hass)
            connection_id = entry.data.get(CONF_CONNECTION_ID)
            if connection_id and not refused:
                auth = KombifyAuth(
                    session, entry.data[CONF_REFRESH_TOKEN], lambda _previous, _token: None, client_id=client_id
                )
                try:
                    if secret := await setup.async_get():
                        await KombifyClient(session, auth).async_disconnect_home(connection_id, secret)
                except KombifyError as err:
                    _LOGGER.warning("kombify did not disconnect this home (%s)", err.code)
                finally:
                    await auth.async_close()
            await DeviceSignInTransport(session, key).async_revoke_self(device_id, key_store=device_keys(hass))
            await device_keys(hass).async_forget(device_id)
            return
        except KombifyError as err:
            _LOGGER.error("kombify could not prove that this home's sign-in was revoked (%s)", err.code)
            raise HomeAssistantError(translation_domain=DOMAIN, translation_key="removal_unconfirmed") from err
        finally:
            await setup.async_forget()
    confirmed = False
    try:
        if refused == CONNECTION_DISCONNECTED:
            await async_end_disconnected(hass, entry, lambda _previous, _token: None)
            return
        connection_id = entry.data.get(CONF_CONNECTION_ID)
        session = async_get_clientsession(hass)
        auth = KombifyAuth(session, entry.data[CONF_REFRESH_TOKEN], lambda _previous, _token: None, client_id=client_id)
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
        " copied from. If it is not a copy, disconnect it in Companion Studio under Settings > Integrations >"
        " Home Assistant. The sign-in expires when nothing uses it"
    )
