"""Connecting kombify: one link with a code, or the same as a QR code. Nothing to type here."""

import asyncio
from collections.abc import Mapping
import contextlib
from dataclasses import replace
import logging
from typing import Any

from homeassistant.config_entries import SOURCE_REAUTH, ConfigEntry, ConfigFlow, ConfigFlowResult
from homeassistant.const import __version__
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .api import KombifyClient
from .auth import DeviceCode, KombifyAuth, KombifyError, SignIn, async_request_code, async_wait_for_approval
from .const import (
    ASSISTANT_EVERYWHERE,
    ASSISTANT_SELECTABLE,
    CONF_ASSISTANT,
    CONF_CONNECTION_ID,
    CONF_CONNECTION_REFUSED,
    CONF_REFRESH_TOKEN,
    CONNECTION_DISCONNECTED,
    DOMAIN,
)
from .home_link import SetupSecret, async_end_disconnected, token_keeper
from .support import Support, async_support

_LOGGER = logging.getLogger(__name__)

_QR_SCALE = 4
_QR_MARGIN = 4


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
    """Sign in and choose who answers."""

    VERSION = 1

    _code: DeviceCode
    _qr_code: str
    _sign_in: SignIn
    _approval: asyncio.Task[SignIn] | None = None

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Start from the link or from "Add integration"."""
        return await self.async_step_sign_in()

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
        """The sign-in ended, or the home was removed in kombify."""
        return await self.async_step_reauth_confirm()

    async def async_step_reauth_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Begin again once the person asks for it."""
        if user_input is None:
            return self.async_show_form(step_id="reauth_confirm")
        return await self.async_step_sign_in()

    async def async_step_sign_in(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Show link, code and QR code until the person has approved them on any device."""
        if self._approval is None:
            support = await async_support(self.hass)
            # A connected home keeps its states on a version nobody has reviewed, so its sign-in can be renewed there.
            if support is Support.NONE or (support is Support.STATES and self.source != SOURCE_REAUTH):
                return self.async_abort(reason="version_unknown", description_placeholders={"version": __version__})
            session = async_get_clientsession(self.hass)
            try:
                self._code = await async_request_code(session)
            except KombifyError:
                return self.async_abort(reason="kombify_unreachable")
            self._qr_code = await self.hass.async_add_executor_job(_qr, self._code.link_with_code)
            self._approval = self.hass.async_create_task(async_wait_for_approval(session, self._code))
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
                return await self.async_step_old_sign_in()
            data = dict(entry.data)
            if data.pop(CONF_CONNECTION_REFUSED, None) or disconnected:
                # With the old secret the new setup would be the refused one again.
                if not await SetupSecret(self.hass, entry.entry_id).async_forget():
                    return await self.async_step_setup_not_removed()
                data.pop(CONF_CONNECTION_ID, None)
            return self.async_update_reload_and_abort(
                entry, data={**data, CONF_REFRESH_TOKEN: self._sign_in.refresh_token}
            )
        self._abort_if_unique_id_configured()
        return self.async_show_menu(step_id="signed_in", menu_options=[ASSISTANT_EVERYWHERE, ASSISTANT_SELECTABLE])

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
        client = KombifyClient(session, KombifyAuth(session, self._sign_in.refresh_token, renewed))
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

    async def async_step_setup_not_removed(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The old connection's file cannot be removed: change nothing, and try again with the same sign-in."""
        if user_input is None:
            return self.async_show_form(step_id="setup_not_removed")
        return await self.async_step_signed_in()

    async def async_step_everywhere(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The Companion answers on every voice device that follows the home's assistant."""
        return self._finish(ASSISTANT_EVERYWHERE)

    async def async_step_selectable(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The home keeps its assistant; the Companion can be chosen per device."""
        return self._finish(ASSISTANT_SELECTABLE)

    def _finish(self, assistant: str) -> ConfigFlowResult:
        return self.async_create_entry(
            title="kombify", data={CONF_REFRESH_TOKEN: self._sign_in.refresh_token, CONF_ASSISTANT: assistant}
        )
