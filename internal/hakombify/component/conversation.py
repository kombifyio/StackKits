"""The kombify Companion as a conversation agent."""

from collections.abc import AsyncIterator
import logging
from typing import Literal

from homeassistant.components import conversation
from homeassistant.const import MATCH_ALL
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from . import KombifyConfigEntry
from .auth import KombifyError, KombifySignInNeeded
from .const import DOMAIN
from .entity import KombifyEntity

_LOGGER = logging.getLogger(__name__)


async def async_setup_entry(
    hass: HomeAssistant, entry: KombifyConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    """Add the Companion."""
    async_add_entities([KombifyConversation(entry)])


class KombifyConversation(KombifyEntity, conversation.ConversationEntity):
    """Hands what a person says to the Companion and streams its answer back.

    It is an agent of its own, not a language model behind Home Assistant's: it declares no control feature, is offered
    none of Home Assistant's tools and never starts another Assist run. What the Companion can do in this home goes
    through the home's own connection (home_link.py), with the same refusals as everywhere in kombify.
    """

    _attr_name = None
    _attr_supports_streaming = True

    @property
    def supported_languages(self) -> list[str] | Literal["*"]:
        """The Companion answers in any language."""
        return MATCH_ALL

    async def _async_handle_message(
        self, user_input: conversation.ConversationInput, chat_log: conversation.ChatLog
    ) -> conversation.ConversationResult:
        client = self._entry.runtime_data.client

        async def deltas() -> AsyncIterator[conversation.AssistantContentDeltaDict]:
            answered = False
            yield {"role": "assistant"}
            try:
                async for text in client.async_converse(user_input.text, chat_log.conversation_id, user_input.language):
                    answered = True
                    yield {"content": text}
            except KombifyError as err:
                if isinstance(err, KombifySignInNeeded):
                    self._entry.async_start_reauth(self.hass)
                if not answered:
                    raise
                # What was already said stands; the rest is missing and the log says why.
                _LOGGER.warning("The Companion's answer ended early: %s", err.code)

        try:
            async for _ in chat_log.async_add_delta_content_stream(user_input.agent_id, deltas()):
                pass
        except KombifyError as err:
            _LOGGER.warning("The Companion did not answer: %s", err.code)
            raise HomeAssistantError(
                translation_domain=DOMAIN,
                translation_key="sign_in_needed" if isinstance(err, KombifySignInNeeded) else "companion_unavailable",
            ) from err
        return conversation.async_get_result_from_chat_log(user_input, chat_log)
