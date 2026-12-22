#!/bin/ash
set -eu
cd /var/www/html
. /stackkit/credentials.sh
export STACKKIT_OWNER_PASSWORD="$(cat "$STACKKIT_OWNER_PASSWORD_FILE")"
export STACKKIT_APPLICATION_API_KEY="$(cat "$STACKKIT_APPLICATION_API_KEY_FILE")"
export STACKKIT_CLIENT_API_KEY="$(cat "$STACKKIT_CLIENT_API_KEY_FILE")"
status=0
php /stackkit/bootstrap.php || status=$?
chown -R www-data:www-data /pelican-data
if [ "$status" -eq 0 ] && [ ! -s /stackkit/game-data/config.yml ]; then
  echo "stackkit: the Pelican bootstrap wrote no Wings configuration" >&2
  status=1
fi
exit "$status"
