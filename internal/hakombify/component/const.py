"""Constants of the kombify integration."""

from typing import Final

DOMAIN: Final = "kombify"

AUTH_ORIGIN: Final = "https://login.kombify.io"
API_ORIGIN: Final = "https://api.kombify.io"
# A public OAuth client of the device grant (RFC 8628). It is an identifier, not a secret.
AUTH_CLIENT_ID: Final = "hnovzaA6thagsgOYb5P2HdJp3mzg6iNg"
AUTH_SCOPE: Final = "openid profile email offline_access"
# Dedicated enrollment requests no offline_access so no unattributed bootstrap refresh token is created.
AUTH_BOOTSTRAP_SCOPE: Final = "openid profile email"

CONF_REFRESH_TOKEN: Final = "refresh_token"
CONF_CLIENT_ID: Final = "client_id"
CONF_DEVICE_ID: Final = "device_id"
CONF_ASSISTANT: Final = "assistant"
CONF_CONNECTION_ID: Final = "connection_id"
# Why kombify refused this home's connection. While it is kept, only a new sign-in connects the home.
CONF_CONNECTION_REFUSED: Final = "connection_refused"
CONNECTION_REMOVED: Final = "removed"
# The same, and kombify confirmed with this home's own secret that it was this connection.
CONNECTION_DISCONNECTED: Final = "disconnected"
CONNECTION_TAKEN: Final = "taken"
# This home cannot prove that the connection it names is its own.
CONNECTION_UNPROVEN: Final = "unproven"
CONF_PIPELINE_ID: Final = "pipeline_id"
CONF_PREVIOUS_PIPELINE_ID: Final = "previous_pipeline_id"

ASSISTANT_EVERYWHERE: Final = "everywhere"
ASSISTANT_SELECTABLE: Final = "selectable"

# Languages kombify listens and speaks in. The conversation itself takes any language.
VOICE_LANGUAGES: Final = ["ar", "de", "en", "es", "fr", "hi", "zh-Hans"]

LAN_DISCOVERY_SOCKET: Final = "/run/kombify-lan-discovery/discovery.sock"
