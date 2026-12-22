#!/bin/sh
set -eu
export PGPASSWORD="$(cat "$STACKKIT_DB_PASSWORD_FILE")"
until pg_isready -q; do sleep 2; done
psql -v ON_ERROR_STOP=1 -q -v email="$STACKKIT_OWNER_EMAIL" -f /stackkit/keys.sql
echo "Calagopus custody keys converged"
