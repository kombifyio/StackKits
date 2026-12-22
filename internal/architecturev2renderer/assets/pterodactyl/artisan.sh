#!/bin/ash
set -eu
cd /app
. /stackkit/credentials.sh
exec php artisan "$@"
