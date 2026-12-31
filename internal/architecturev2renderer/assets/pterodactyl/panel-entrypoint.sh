#!/bin/ash
set -eu
. /stackkit/credentials.sh
# Without /app/var/.env the upstream entrypoint writes APP_KEY and
# HASHIDS_SALT into it, in the persistent var volume. The governed
# environment always carries both (artisan.sh for docker exec), so they
# never belong there: the file is created empty, and an earlier install's
# copies are removed. Every other line stays.
touch /app/var/.env
sed -i -e '/^APP_KEY=/d' -e '/^HASHIDS_SALT=/d' /app/var/.env
mkdir -p /stackkit-local/tls
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=${STACKKIT_ROUTE_HOST}" \
  -addext "subjectAltName=DNS:${STACKKIT_ROUTE_HOST}" \
  -keyout /stackkit-local/tls/node.key -out /stackkit-local/tls/node.crt >/dev/null 2>&1
cat /etc/ssl/certs/ca-certificates.crt /stackkit-local/tls/node.crt > /stackkit-local/ca-bundle.pem
printf 'curl.cainfo=/stackkit-local/ca-bundle.pem\nopenssl.cafile=/stackkit-local/ca-bundle.pem\n' > /usr/local/etc/php/conf.d/zz-stackkit.ini
cp /stackkit/nginx-panel.conf /etc/nginx/http.d/panel.conf
# The upstream entrypoint removes the stock site only when it writes its own
# config; with ours in place the stock default server would answer port 80
# and hide the node proxy (and the live console) from the router.
rm -f /etc/nginx/http.d/default.conf
# Panel 2 no longer migrates on start. This home runs one Panel, so it waits
# for the database and migrates (seeding the default Eggs) as 1.x did,
# through the upstream entrypoint that prepares /app/var/.env first.
until nc -z -w 5 "$DB_HOST" "$DB_PORT"; do sleep 2; done
/bin/ash .github/docker/entrypoint.sh php artisan migrate --seed --force --no-interaction
exec /bin/ash .github/docker/entrypoint.sh "$@"
