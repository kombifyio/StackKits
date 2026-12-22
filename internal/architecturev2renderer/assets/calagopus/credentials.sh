password="$(sed -e 's/%/%25/g' -e 's/+/%2B/g' -e 's#/#%2F#g' -e 's/=/%3D/g' "$STACKKIT_DB_PASSWORD_FILE")"
export DATABASE_URL="postgresql://panel:${password}@panel-database/panel"
export APP_ENCRYPTION_KEY="$(cat "$STACKKIT_ENCRYPTION_KEY_FILE")"
unset password
