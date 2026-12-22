export DB_PASSWORD="$(cat "$STACKKIT_DB_PASSWORD_FILE")"
export APP_KEY="base64:$(cat "$STACKKIT_APP_KEY_FILE")="
export HASHIDS_SALT="$(tr -dc 'A-Za-z0-9' < "$STACKKIT_HASHIDS_SALT_FILE" | cut -c1-20)"
