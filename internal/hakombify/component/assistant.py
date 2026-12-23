"""The Assist pipeline that makes kombify the assistant of the home's voice devices."""

import logging

from homeassistant.components.assist_pipeline import pipeline as assist
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers import entity_registry as er

from .const import ASSISTANT_EVERYWHERE, CONF_ASSISTANT, CONF_PIPELINE_ID, CONF_PREVIOUS_PIPELINE_ID, DOMAIN

_LOGGER = logging.getLogger(__name__)


async def async_add_assistant(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Create the kombify assistant once. Afterwards it is the person's to change or delete."""
    if CONF_PIPELINE_ID in entry.data:
        return
    registry = er.async_get(hass)
    recognition, voice, companion = (
        registry.async_get_entity_id(domain, DOMAIN, entry.entry_id) for domain in ("stt", "tts", "conversation")
    )
    if not recognition or not voice or not companion:
        _LOGGER.error("The kombify assistant was not created: an entity is missing")
        return
    created = await assist.async_create_default_pipeline(hass, recognition, voice, "kombify")
    if created is None:
        _LOGGER.error("The kombify assistant was not created: its language is not available")
        return
    # Everything goes to the Companion: Home Assistant's own sentences would switch what kombify refuses to.
    await assist.async_update_pipeline(hass, created, conversation_engine=companion, prefer_local_intents=False)
    added = {CONF_PIPELINE_ID: created.id}
    if entry.data.get(CONF_ASSISTANT) == ASSISTANT_EVERYWHERE:
        store = hass.data[assist.KEY_ASSIST_PIPELINE].pipeline_store
        added[CONF_PREVIOUS_PIPELINE_ID] = store.async_get_preferred_item()
        store.async_set_preferred_item(created.id)
    hass.config_entries.async_update_entry(entry, data={**entry.data, **added})


async def async_remove_assistant(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Remove the kombify assistant and give the home back the one it had before."""
    pipelines = {pipeline.id for pipeline in assist.async_get_pipelines(hass)}
    ours = entry.data.get(CONF_PIPELINE_ID)
    if ours not in pipelines:
        return
    store = hass.data[assist.KEY_ASSIST_PIPELINE].pipeline_store
    if store.async_get_preferred_item() == ours:
        previous = entry.data.get(CONF_PREVIOUS_PIPELINE_ID)
        others = pipelines - {ours}
        if not others:
            return
        store.async_set_preferred_item(previous if previous in others else min(others))
    await store.async_delete_item(ours)
