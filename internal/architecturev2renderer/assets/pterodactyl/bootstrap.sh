#!/bin/ash
set -eu
cd /app
. /stackkit/credentials.sh
export STACKKIT_OWNER_PASSWORD="$(cat "$STACKKIT_OWNER_PASSWORD_FILE")"
export STACKKIT_APPLICATION_API_KEY="$(cat "$STACKKIT_APPLICATION_API_KEY_FILE")"
export STACKKIT_CLIENT_API_KEY="$(cat "$STACKKIT_CLIENT_API_KEY_FILE")"
exec php /stackkit/bootstrap.php
