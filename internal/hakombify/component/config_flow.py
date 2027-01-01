"""Connecting kombify: one link with a code, or the same as a QR code. Nothing to type here."""

import asyncio
from collections.abc import Mapping
import contextlib
from dataclasses import replace
import logging
import secrets
import time
from typing import Any, Literal

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
import voluptuous as vol

from homeassistant.config_entries import SOURCE_REAUTH, ConfigEntry, ConfigFlow, ConfigFlowResult
from homeassistant.const import __version__
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import selector
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.translation import async_translate_state

from .api import KombifyClient
from .auth import (
    DeviceCode,
    KombifyAuth,
    KombifyError,
    KombifySignInNeeded,
    SignIn,
    async_request_code,
    async_wait_for_approval,
)
from .const import (
    ASSISTANT_EVERYWHERE,
    ASSISTANT_SELECTABLE,
    AUTH_BOOTSTRAP_SCOPE,
    AUTH_CLIENT_ID,
    AUTH_SCOPE,
    CONF_ASSISTANT,
    CONF_CLIENT_ID,
    CONF_CONNECTION_ID,
    CONF_CONNECTION_REFUSED,
    CONF_DEVICE_ID,
    CONF_REFRESH_TOKEN,
    CONNECTION_DISCONNECTED,
    DOMAIN,
)
from .device_sign_in import (
    DeviceKey,
    DeviceSignInTransport,
    async_discover_dedicated_client,
    async_reconcile_orphaned_keys,
    device_keys,
)
from .home_link import SetupSecret, async_end_disconnected, async_installation, token_keeper
from .local_read import (
    CONF_AMOUNT,
    CONF_AUTOMATION,
    CONF_DEVICE,
    CONF_GRANT,
    CONF_HOMELAB,
    CONF_INSTALLATION,
    CONF_KIND,
    CONF_STATE,
    CONF_TRIGGER,
    DEVICES,
    KIND_LOCAL_READ,
    Refused,
    async_remove_local_read,
    grant_code,
    is_local_read,
    local_read,
    read_offer,
    target_allowed,
)
from .support import Support, async_support, reviewed_version

_LOGGER = logging.getLogger(__name__)

_QR_SCALE = 4
_QR_MARGIN = 4
# Device enrollment requires a fresh sign-in (at most 5 minutes old).
_ENROLLMENT_FRESHNESS_SECONDS = 300


def _qr(link: str) -> str:
    """Draw the link as inline SVG, dark on white so that it scans in the dark theme too.

    Home Assistant's frontend keeps only `d`, `stroke` and `transform` of a path, so both colours are drawn as lines.
    """
    import pyqrcode  # noqa: PLC0415

    rows = pyqrcode.create(link).code
    size = len(rows) + 2 * _QR_MARGIN
    dark = [
        f"M{x + _QR_MARGIN} {y + _QR_MARGIN}.5h1"
        for y, row in enumerate(rows)
        for x, module in enumerate(row)
        if module
    ]
    lines = {"#fff": [f"M0 {y}.5h{size}" for y in range(size)], "#000": dark}
    paths = (f'<path transform="scale({_QR_SCALE})" stroke="{color}" d="{"".join(d)}"/>' for color, d in lines.items())
    return f'<svg height="{size * _QR_SCALE}" width="{size * _QR_SCALE}">{"".join(paths)}</svg>'


class KombifyConfigFlow(ConfigFlow, domain=DOMAIN):
    """Sign in and choose who answers, or let a Homelab ask about one automation without an account."""

    VERSION = 1

    _code: DeviceCode
    _qr_code: str
    _sign_in: SignIn
    _signed_in_at: float = 0.0
    _client_id: str = AUTH_CLIENT_ID
    _bound_device_id: str | None = None
    _assistant: str | None = None
    _approval: asyncio.Task[SignIn] | None = None
    # A local read while the owner chooses it. Its key is kept only once the owner is done.
    _read: dict[str, Any]
    _read_key: Ed25519PrivateKey
    _read_code: str

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Start from the link or from "Add integration"."""
        if self._has_account():
            return await self.async_step_local_read()
        return self.async_show_menu(step_id="user", menu_options=["account", "local_read"])

    async def async_step_account(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Connect the home to a kombify account."""
        return await self.async_step_sign_in()

    def _has_account(self) -> bool:
        """A home has at most one kombify account. Local reads are entries of their own and do not count."""
        return any(not is_local_read(entry) for entry in self._async_current_entries(include_ignore=False))

    async def async_step_system(self, discovery_info: dict[str, Any]) -> ConfigFlowResult:
        """Wait to be opened where StackKits installed the integration; a code would run out unseen."""
        await self.async_set_unique_id(DOMAIN)
        return await self.async_step_confirm()

    async def async_step_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Begin once the person asks for it."""
        if user_input is None:
            self._set_confirm_only()
            return self.async_show_form(step_id="confirm")
        return await self.async_step_sign_in()

    async def async_step_reauth(self, entry_data: Mapping[str, Any]) -> ConfigFlowResult:
        """The sign-in ended, or the home was removed in kombify. A local read needs a new confirmation."""
        if entry_data.get(CONF_KIND) == KIND_LOCAL_READ:
            return await self.async_step_local_read_again()
        return await self.async_step_reauth_confirm()

    async def async_step_reauth_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Begin again once the person asks for it."""
        if user_input is None:
            return self.async_show_form(step_id="reauth_confirm")
        return await self.async_step_sign_in()

    async def async_step_sign_in(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Show link, code and QR code until the person has approved them on any device."""
        if self.source != SOURCE_REAUTH and self._has_account():
            return self.async_abort(reason="already_configured")
        if self._approval is None:
            support = await async_support(self.hass)
            # A connected home keeps its states on a version nobody has reviewed, so its sign-in can be renewed there.
            if support is Support.NONE or (support is Support.STATES and self.source != SOURCE_REAUTH):
                return self.async_abort(reason="version_unknown", description_placeholders={"version": __version__})
            session = async_get_clientsession(self.hass)
            await async_reconcile_orphaned_keys(self.hass, session)
            try:
                dedicated = await async_discover_dedicated_client(session)
            except KombifyError:
                return self.async_abort(reason="kombify_unreachable")
            is_dedicated_reauth = self.source == SOURCE_REAUTH and (
                bool(self._get_reauth_entry().data.get(CONF_DEVICE_ID))
                or self._get_reauth_entry().data.get(CONF_CLIENT_ID, AUTH_CLIENT_ID) != AUTH_CLIENT_ID
            )
            if is_dedicated_reauth:
                if dedicated is None:
                    return self.async_abort(reason="kombify_unreachable")
                self._client_id = dedicated
            else:
                self._client_id = dedicated or AUTH_CLIENT_ID
            self._bound_device_id = None
            use_dedicated = self._client_id != AUTH_CLIENT_ID
            try:
                self._code = await async_request_code(
                    session,
                    client_id=self._client_id,
                    scope=AUTH_BOOTSTRAP_SCOPE if use_dedicated else AUTH_SCOPE,
                )
            except KombifyError:
                return self.async_abort(reason="kombify_unreachable")
            self._qr_code = await self.hass.async_add_executor_job(_qr, self._code.link_with_code)
            self._approval = self.hass.async_create_task(
                async_wait_for_approval(
                    session,
                    self._code,
                    client_id=self._client_id,
                    require_refresh_token=not use_dedicated,
                )
            )
        if not self._approval.done():
            return self.async_show_progress(
                step_id="sign_in",
                progress_action="approve",
                description_placeholders={
                    "link": self._code.link_with_code,
                    "code": self._code.user_code,
                    "qr_code": self._qr_code,
                },
                progress_task=self._approval,
            )
        approval, self._approval = self._approval, None
        try:
            self._sign_in = approval.result()
        except (KombifyError, asyncio.CancelledError):
            return self.async_show_progress_done(next_step_id="not_approved")
        self._signed_in_at = time.monotonic()
        return self.async_show_progress_done(next_step_id="signed_in")

    async def async_step_not_approved(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The code ran out or was declined: offer a new one."""
        if user_input is None:
            return self.async_show_form(step_id="not_approved")
        return await self.async_step_sign_in()

    async def async_step_signed_in(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Continue a renewed sign-in, or ask the one question a new one has."""
        await self.async_set_unique_id(self._sign_in.subject)
        if self.source == SOURCE_REAUTH:
            self._abort_if_unique_id_mismatch(reason="wrong_account")
            entry = self._get_reauth_entry()
            # The home keeps its connection and what agents may do there. Only a refused one is given up for a new one.
            try:
                disconnected = await self._async_disconnected(entry)
            except KombifyError:
                # The old sign-in must not outlive the disconnect. Try again with the same new one.
                if entry.data.get(CONF_DEVICE_ID) or entry.data.get(CONF_CLIENT_ID, AUTH_CLIENT_ID) != AUTH_CLIENT_ID:
                    return await self.async_step_old_device_sign_in()
                return await self.async_step_old_sign_in()
            data = dict(entry.data)
            if data.pop(CONF_CONNECTION_REFUSED, None) or disconnected:
                # With the old secret the new setup would be the refused one again.
                if not await SetupSecret(self.hass, entry.entry_id).async_forget():
                    return await self.async_step_setup_not_removed()
                data.pop(CONF_CONNECTION_ID, None)
            if self._sign_in.client_id != AUTH_CLIENT_ID and self._bound_device_id is None:
                outcome = await self._async_enroll_and_bind()
                if outcome == "reauth":
                    return await self.async_step_reauth_confirm()
                if outcome != "ok":
                    return self.async_abort(reason="kombify_unreachable")
            if self._sign_in.client_id != AUTH_CLIENT_ID and self._bound_device_id is None:
                return self.async_abort(reason="kombify_unreachable")
            try:
                old_device_id = entry.data.get(CONF_DEVICE_ID)
                if old_device_id and old_device_id != self._bound_device_id:
                    try:
                        old_keys = device_keys(self.hass)
                        old_key = await old_keys.async_get(old_device_id)
                        if old_key is not None:
                            await DeviceSignInTransport(
                                async_get_clientsession(self.hass), old_key
                            ).async_revoke_self(old_device_id, key_store=old_keys)
                            await old_keys.async_forget(old_device_id)
                    except KombifyError as err:
                        _LOGGER.error("Previous kombify device family revocation could not be proved (%s)", err.code)
            except BaseException:
                if self._bound_device_id is not None:
                    device_keys(self.hass).end_flow(self._bound_device_id)
                raise
            updated: dict[str, Any] = {**data, CONF_REFRESH_TOKEN: self._sign_in.refresh_token}
            if self._bound_device_id is not None:
                updated[CONF_CLIENT_ID] = self._sign_in.client_id
                updated[CONF_DEVICE_ID] = self._bound_device_id
            return self.async_update_reload_and_abort(entry, data=updated)
        if self._has_account():
            return self.async_abort(reason="already_configured")
        self._abort_if_unique_id_configured()
        if self._assistant in (ASSISTANT_EVERYWHERE, ASSISTANT_SELECTABLE):
            assistant, self._assistant = self._assistant, None
            return await self._async_finish(assistant)
        return self.async_show_menu(step_id="signed_in", menu_options=[ASSISTANT_EVERYWHERE, ASSISTANT_SELECTABLE])

    async def _async_enroll_and_bind(self) -> Literal["ok", "reauth", "failed"]:
        """Enroll a fresh installation-local key and bind an exact rotating family; compensate on any failure."""
        if time.monotonic() - self._signed_in_at >= _ENROLLMENT_FRESHNESS_SECONDS:
            return "reauth"
        session = async_get_clientsession(self.hass)
        keys = device_keys(self.hass)
        client_id = self._sign_in.client_id
        bootstrap_access = self._sign_in.access_token
        key = DeviceKey.generate()
        transport = DeviceSignInTransport(session, key)
        enrolled_device_id: str | None = None
        key_saved = False

        try:
            if not bootstrap_access:
                raise KombifyError("device_sign_in_access_token_missing")
            enrolled_device_id = await transport.async_enroll(
                bootstrap_access,
                display_name=self.hass.config.location_name,
            )
            # Persist the key right after enrollment so a crash or restart mid-pairing can still self-revoke it.
            keys.begin_flow(enrolled_device_id)
            await keys.async_put(enrolled_device_id, key)
            key_saved = True
            bound = await transport.async_sign_in_and_bind(
                enrolled_device_id,
                expected_client_id=client_id,
                expected_subject=self._sign_in.subject,
                key_store=keys,
            )
        except (KombifyError, HomeAssistantError, OSError, ValueError) as err:
            if enrolled_device_id is None and isinstance(err, KombifySignInNeeded):
                return "reauth"
            _LOGGER.warning("Dedicated Home Assistant device sign-in did not bind (%s)", type(err).__name__)
            # Never call /oauth/revoke here: grant-level revocation could end sibling installations.
            # The bootstrap flow requested no offline_access, and any unbound exchanged token stays unstored.
            if enrolled_device_id is not None:
                revoked = False
                try:
                    await transport.async_revoke_self(enrolled_device_id, key_store=keys)
                    revoked = True
                except KombifyError as revoke_err:
                    _LOGGER.error("Aborted kombify device record could not be revoked (%s)", revoke_err.code)
                if key_saved and revoked:
                    await keys.async_forget(enrolled_device_id)
                keys.end_flow(enrolled_device_id)
            return "failed"
        except BaseException:
            if enrolled_device_id is not None:
                keys.end_flow(enrolled_device_id)
            raise

        self._sign_in = replace(
            self._sign_in,
            refresh_token=bound.refresh_token,
            access_token=bound.access_token,
            expires_in=bound.expires_in,
        )
        self._bound_device_id = enrolled_device_id
        return "ok"

    async def _async_disconnected(self, entry: ConfigEntry) -> bool:
        """Answer whether the person disconnected this home, also if it was away and does not know yet.

        Asked with the new sign-in: otherwise connecting would tell, and end the sign-in the person has just made.
        """
        if refused := entry.data.get(CONF_CONNECTION_REFUSED):
            if refused == CONNECTION_DISCONNECTED:
                await async_end_disconnected(self.hass, entry, token_keeper(self.hass, entry))
            return False

        def renewed(_previous: str, token: str) -> None:
            self._sign_in = replace(self._sign_in, refresh_token=token)

        connection_id = entry.data.get(CONF_CONNECTION_ID)
        session = async_get_clientsession(self.hass)
        client = KombifyClient(
            session,
            KombifyAuth(
                session,
                self._sign_in.refresh_token,
                renewed,
                client_id=self._sign_in.client_id,
                access_token=self._sign_in.access_token,
                expires_in=self._sign_in.expires_in,
            ),
        )
        try:
            secret = await SetupSecret(self.hass, entry.entry_id).async_get() if connection_id else None
            if secret is None or not await client.async_home_disconnected(connection_id, secret):
                return False
        except KombifyError as err:
            _LOGGER.info("kombify could not be asked about this home's connection (%s), so it is kept", err.code)
            return False
        with contextlib.suppress(KombifyError):
            await client.async_disconnect_home(connection_id, secret)
        return True

    async def async_step_old_sign_in(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The old sign-in has not ended yet: try again and keep the one the person has just made."""
        if user_input is None:
            return self.async_show_form(step_id="old_sign_in")
        return await self.async_step_signed_in()

    async def async_step_old_device_sign_in(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The old dedicated sign-in has not ended yet: try again or remove it in Cloud, keeping the new sign-in."""
        if user_input is None:
            return self.async_show_form(step_id="old_device_sign_in")
        return await self.async_step_signed_in()

    async def async_step_setup_not_removed(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The old connection's file cannot be removed: change nothing, and try again with the same sign-in."""
        if user_input is None:
            return self.async_show_form(step_id="setup_not_removed")
        return await self.async_step_signed_in()

    async def async_step_everywhere(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The Companion answers on every voice device that follows the home's assistant."""
        return await self._async_finish(ASSISTANT_EVERYWHERE)

    async def async_step_selectable(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The home keeps its assistant; the Companion can be chosen per device."""
        return await self._async_finish(ASSISTANT_SELECTABLE)

    async def _async_finish(self, assistant: str) -> ConfigFlowResult:
        # Another sign-in can have finished while this one was open.
        if self._has_account():
            return self.async_abort(reason="already_configured")
        if self._sign_in.client_id != AUTH_CLIENT_ID and self._bound_device_id is None:
            outcome = await self._async_enroll_and_bind()
            if outcome == "reauth":
                self._assistant = assistant
                return await self.async_step_reauth_confirm()
            if outcome != "ok":
                return self.async_abort(reason="kombify_unreachable")
        if self._sign_in.client_id != AUTH_CLIENT_ID and self._bound_device_id is None:
            return self.async_abort(reason="kombify_unreachable")
        if self._has_account():
            if self._bound_device_id is not None:
                device_id = self._bound_device_id
                self._bound_device_id = None
                session = async_get_clientsession(self.hass)
                keys = device_keys(self.hass)
                try:
                    try:
                        key = await keys.async_get(device_id)
                        if key is not None:
                            await DeviceSignInTransport(session, key).async_revoke_self(device_id, key_store=keys)
                            await keys.async_forget(device_id)
                    except KombifyError as err:
                        _LOGGER.error(
                            "Raced kombify device family revocation could not be proved (%s)", err.code
                        )
                finally:
                    keys.end_flow(device_id)
            return self.async_abort(reason="already_configured")
        data: dict[str, Any] = {CONF_REFRESH_TOKEN: self._sign_in.refresh_token, CONF_ASSISTANT: assistant}
        if self._bound_device_id is not None:
            data[CONF_CLIENT_ID] = self._sign_in.client_id
            data[CONF_DEVICE_ID] = self._bound_device_id
        return self.async_create_entry(title="kombify", data=data)

    async def async_step_local_read(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Choose what a Homelab may ask about: one automation, what starts it and the device it moves."""
        if not reviewed_version():
            return self.async_abort(reason="version_unknown", description_placeholders={"version": __version__})
        if (installation := await async_installation(self.hass)) is None:
            # Without a name of its own this home could be taken for another one.
            return self.async_abort(reason="home_identity_unavailable")
        errors: dict[str, str] = {}
        if user_input is not None:
            chosen = {name: user_input[name] for name in (CONF_TRIGGER, CONF_AUTOMATION, CONF_DEVICE)}
            if self._parts_allowed(**chosen):
                try:
                    homelab = read_offer(user_input["offer"])
                except Refused as err:
                    errors["offer"] = str(err)
                else:
                    await self.async_set_unique_id(homelab)
                    self._abort_if_unique_id_configured()
                    self._read = {
                        CONF_KIND: KIND_LOCAL_READ,
                        CONF_HOMELAB: homelab,
                        CONF_INSTALLATION: installation,
                        **chosen,
                    }
                    return await self.async_step_local_read_target()
            else:
                errors["base"] = "local_read_parts"

        def one(**wanted: Any) -> selector.EntitySelector:
            return selector.EntitySelector(selector.EntitySelectorConfig(**wanted))

        fields = {
            vol.Required("offer"): selector.TextSelector(selector.TextSelectorConfig(multiline=True)),
            vol.Required(CONF_TRIGGER): one(),
            vol.Required(CONF_AUTOMATION): one(domain="automation"),
            vol.Required(CONF_DEVICE): one(domain=list(DEVICES)),
        }
        return self.async_show_form(
            step_id="local_read",
            data_schema=self.add_suggested_values_to_schema(vol.Schema(fields), user_input),
            errors=errors,
        )

    def _parts_allowed(self, trigger: str, automation: str, device: str) -> bool:
        """The three exist, are of the right kind, and the device does not start its own automation."""
        return (
            all(self.hass.states.get(entity) for entity in (trigger, automation, device))
            and automation.startswith("automation.")
            and not trigger.startswith("automation.")
            and device.partition(".")[0] in DEVICES
            and trigger != device
        )

    async def async_step_local_read_target(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Choose the one value the device has to reach. Homelab cannot ask for another one."""
        device = self._read[CONF_DEVICE]
        _, number, low, high = DEVICES[device.partition(".")[0]]
        errors: dict[str, str] = {}
        if user_input is not None:
            target = {CONF_STATE: user_input[CONF_STATE], CONF_AMOUNT: user_input.get(CONF_AMOUNT)}
            if target_allowed(device, target[CONF_STATE], target[CONF_AMOUNT]):
                self._read |= target
                return await self.async_step_local_read_confirm()
            errors["base"] = "local_read_target"
        fields: dict[vol.Marker, Any] = {
            vol.Required(CONF_STATE): selector.StateSelector(
                selector.StateSelectorConfig(entity_id=device, hide_states=["unavailable", "unknown"])
            )
        }
        if number is not None:
            limits = selector.NumberSelectorConfig(min=low, max=high, step="any", mode=selector.NumberSelectorMode.BOX)
            fields[vol.Optional(CONF_AMOUNT)] = selector.NumberSelector(limits)
        return self.async_show_form(
            step_id="local_read_target",
            data_schema=self.add_suggested_values_to_schema(vol.Schema(fields), user_input),
            errors=errors,
            description_placeholders=self._read_names(),
        )

    async def async_step_local_read_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Show all of it once more. Continuing is the owner's consent."""
        if user_input is None:
            return self.async_show_form(step_id="local_read_confirm", description_placeholders=self._read_names())
        return await self.async_step_local_read_code()

    async def async_step_local_read_again(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Confirm the same read anew: after a restored backup, a copy or a new installation. Homelab needs a new code too."""
        if not reviewed_version():
            return self.async_abort(reason="version_unknown", description_placeholders={"version": __version__})
        entry = self._get_reauth_entry()
        if (installation := await async_installation(self.hass)) is None:
            return self.async_abort(reason="home_identity_unavailable")
        errors: dict[str, str] = {}
        self._read = {**entry.data, CONF_INSTALLATION: installation}
        if user_input is not None:
            try:
                homelab = read_offer(user_input["offer"])
                if any(homelab == other.unique_id for other in self._async_current_entries()):
                    # The old key can be in a copy of Homelab.
                    raise Refused("offer_used")
            except Refused as err:
                errors["offer"] = str(err)
            else:
                self._read[CONF_HOMELAB] = homelab
                return await self.async_step_local_read_code()
        offer = selector.TextSelector(selector.TextSelectorConfig(multiline=True))
        return self.async_show_form(
            step_id="local_read_again",
            data_schema=vol.Schema({vol.Required("offer"): offer}),
            errors=errors,
            description_placeholders=self._read_names(),
        )

    async def async_step_local_read_code(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Show the code for Homelab. The read is allowed when the owner goes on from here."""
        errors: dict[str, str] = {}
        if user_input is None:
            self._read_key = Ed25519PrivateKey.generate()
            self._read[CONF_GRANT] = secrets.token_urlsafe(16)
            self._read_code = grant_code(self._read, self._read_key)
        else:
            try:
                await local_read(self.hass).async_allow(self._read[CONF_GRANT], self._read_key)
            except (HomeAssistantError, OSError):
                errors["base"] = "local_read_storage"
            else:
                return await self._async_read_allowed()
        return self.async_show_form(
            step_id="local_read_code", description_placeholders={"code": self._read_code}, errors=errors
        )

    async def _async_read_allowed(self) -> ConfigFlowResult:
        if self.source != SOURCE_REAUTH:
            return self.async_create_entry(title=f"Homelab ({self._name(self._read[CONF_DEVICE])})", data=self._read)
        entry = self._get_reauth_entry()
        await async_remove_local_read(self.hass, entry)
        return self.async_update_reload_and_abort(
            entry, unique_id=self._read[CONF_HOMELAB], data=self._read, reason="local_read_confirmed"
        )

    def _name(self, entity: str) -> str:
        """The name the owner knows, or the id of an entity that is not there now."""
        state = self.hass.states.get(entity)
        return state.name if state else entity

    def _read_names(self) -> dict[str, str]:
        """What a read is about, in the words of this home."""
        names = {name: self._name(self._read[name]) for name in (CONF_TRIGGER, CONF_AUTOMATION, CONF_DEVICE)}
        if target := self._read.get(CONF_STATE):
            device = self._read[CONF_DEVICE].partition(".")[0]
            names["target"] = async_translate_state(self.hass, target, device, None, None, None)
            if (amount := self._read[CONF_AMOUNT]) is not None:
                names["target"] += f" ({amount:g})"
        return names
