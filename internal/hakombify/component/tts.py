"""The voice of SpeechKit."""

from collections.abc import AsyncGenerator, AsyncIterator
import logging
import re
from typing import Any

from homeassistant.components import tts
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.util import language as language_util

from . import KombifyConfigEntry
from .auth import KombifyError, KombifySignInNeeded
from .const import DOMAIN, VOICE_LANGUAGES
from .entity import KombifyEntity

_LOGGER = logging.getLogger(__name__)

# A piece is spoken as soon as it ends with a sentence, so a long answer starts before it is complete.
_SENTENCE_END = re.compile(r"(?<=[.!?…])\s+|(?<=[。！？؟।])\s*|\n+")
_MIN_PIECE = 40
_MAX_PIECE = 3000


async def async_setup_entry(
    hass: HomeAssistant, entry: KombifyConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    """Add the voice."""
    async_add_entities([KombifyTextToSpeech(hass, entry)])


class KombifyTextToSpeech(KombifyEntity, tts.TextToSpeechEntity):
    """Speaks answers and announcements."""

    _attr_translation_key = "voice"
    _attr_supported_languages = VOICE_LANGUAGES

    def __init__(self, hass: HomeAssistant, entry: KombifyConfigEntry) -> None:
        """Default to the home's own language where kombify speaks it."""
        super().__init__(entry)
        matches = language_util.matches(hass.config.language, VOICE_LANGUAGES, country=hass.config.country)
        self._attr_default_language = matches[0] if matches else "en"

    async def _async_speak_piece(self, text: str, language: str) -> tuple[str, bytes]:
        try:
            return await self._entry.runtime_data.client.async_synthesize(text, language)
        except KombifyError as err:
            if isinstance(err, KombifySignInNeeded):
                self._entry.async_start_reauth(self.hass)
            _LOGGER.warning("The voice failed: %s", err.code)
            raise HomeAssistantError(translation_domain=DOMAIN, translation_key="voice_unavailable") from err

    async def async_get_tts_audio(self, message: str, language: str, options: dict[str, Any]) -> tts.TtsAudioType:
        """Speak a complete message."""
        pieces = [piece async for piece in _async_pieces(_async_once(message))]
        spoken = [await self._async_speak_piece(piece, language) for piece in pieces]
        if not spoken:
            return None, None
        return spoken[0][0], b"".join(audio for _, audio in spoken)

    async def async_stream_tts_audio(self, request: tts.TTSAudioRequest) -> tts.TTSAudioResponse:
        """Speak an answer while it is still being written."""
        pieces = _async_pieces(request.message_gen)
        first = await anext(pieces, None)
        if first is None:
            raise HomeAssistantError(translation_domain=DOMAIN, translation_key="voice_unavailable")
        extension, audio = await self._async_speak_piece(first, request.language)

        async def data_gen() -> AsyncGenerator[bytes]:
            yield audio
            async for piece in pieces:
                # MP3 is a sequence of independent frames, so the pieces follow each other as one stream.
                yield (await self._async_speak_piece(piece, request.language))[1]

        return tts.TTSAudioResponse(extension, data_gen())


async def _async_once(message: str) -> AsyncIterator[str]:
    yield message


async def _async_pieces(text: AsyncIterator[str]) -> AsyncIterator[str]:
    """Cut text into pieces that end with a sentence."""
    waiting = ""
    async for part in text:
        waiting += part
        while cut := _cut(waiting):
            piece, waiting = waiting[:cut].strip(), waiting[cut:]
            if piece:
                yield piece
    if waiting := waiting.strip():
        yield waiting


def _cut(text: str) -> int:
    for match in _SENTENCE_END.finditer(text):
        # The last sentence stays until more text shows that it is complete.
        if match.end() >= _MIN_PIECE and match.end() < len(text):
            return match.end()
        if match.end() > _MAX_PIECE:
            break
    return _MAX_PIECE if len(text) > _MAX_PIECE else 0
