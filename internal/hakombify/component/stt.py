"""Speech recognition by SpeechKit."""

from collections.abc import AsyncIterable
import io
import logging
import wave

from homeassistant.components import stt
from homeassistant.config_entries import SOURCE_REAUTH
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import chat_session
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from . import KombifyConfigEntry
from .auth import KombifyError, KombifySignInNeeded
from .const import VOICE_LANGUAGES
from .entity import KombifyEntity

_LOGGER = logging.getLogger(__name__)

# Five minutes of speech; Assist ends a request long before.
_MAX_AUDIO_BYTES = 5 * 60 * 16000 * 2


async def async_setup_entry(
    hass: HomeAssistant, entry: KombifyConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    """Add speech recognition."""
    async_add_entities([KombifySpeechToText(entry)])


class KombifySpeechToText(KombifyEntity, stt.SpeechToTextEntity):
    """Turns what a voice device heard into text. The audio is kept in memory for this one request only."""

    _attr_translation_key = "speech_recognition"

    @property
    def supported_languages(self) -> list[str]:
        """Return the languages SpeechKit is offered in."""
        return VOICE_LANGUAGES

    @property
    def supported_formats(self) -> list[stt.AudioFormats]:
        """Return the only format Assist sends."""
        return [stt.AudioFormats.WAV]

    @property
    def supported_codecs(self) -> list[stt.AudioCodecs]:
        """Return uncompressed audio."""
        return [stt.AudioCodecs.PCM]

    @property
    def supported_bit_rates(self) -> list[stt.AudioBitRates]:
        """Return 16 bit."""
        return [stt.AudioBitRates.BITRATE_16]

    @property
    def supported_sample_rates(self) -> list[stt.AudioSampleRates]:
        """Return 16 kHz."""
        return [stt.AudioSampleRates.SAMPLERATE_16000]

    @property
    def supported_channels(self) -> list[stt.AudioChannels]:
        """Return mono."""
        return [stt.AudioChannels.CHANNEL_MONO]

    async def async_process_audio_stream(
        self, metadata: stt.SpeechMetadata, stream: AsyncIterable[bytes]
    ) -> stt.SpeechResult:
        """Recognize one spoken request."""
        self._async_warm_up()
        audio = bytearray()
        async for chunk in stream:
            audio += chunk
            if len(audio) > _MAX_AUDIO_BYTES:
                _LOGGER.warning("A spoken request was longer than five minutes")
                return stt.SpeechResult(None, stt.SpeechResultState.ERROR)
        try:
            text = await self._entry.runtime_data.client.async_transcribe(_wav(bytes(audio)), metadata.language)
        except KombifyError as err:
            if isinstance(err, KombifySignInNeeded):
                self._entry.async_start_reauth(self.hass)
            _LOGGER.warning("Speech recognition failed: %s", err.code)
            return stt.SpeechResult(None, stt.SpeechResultState.ERROR)
        return stt.SpeechResult(text, stt.SpeechResultState.SUCCESS)

    @callback
    def _async_warm_up(self) -> None:
        """Get the Companion ready beside the recording. Nothing waits for it.

        Outside an Assist conversation nobody asks the Companion, and without a sign-in it could not answer.
        """
        conversation = chat_session.current_session.get()
        if conversation is None or any(self._entry.async_get_active_flows(self.hass, {SOURCE_REAUTH})):
            return
        self._entry.async_create_background_task(
            self.hass,
            self._entry.runtime_data.client.async_warm_up(conversation.conversation_id),
            "kombify Companion warm-up",
        )


def _wav(pcm: bytes) -> bytes:
    with io.BytesIO() as buffer:
        with wave.open(buffer, "wb") as audio:
            audio.setnchannels(1)
            audio.setsampwidth(2)
            audio.setframerate(16000)
            audio.writeframes(pcm)
        return buffer.getvalue()
