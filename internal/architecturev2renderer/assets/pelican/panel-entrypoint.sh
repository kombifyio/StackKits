#!/bin/ash
set -eu
. /stackkit/credentials.sh
touch /pelican-data/.env
sed -i -e '/^APP_KEY=/d' -e '/^APP_INSTALLED=/d' /pelican-data/.env
mkdir -p /tmp/stackkit/tls /tmp/stackkit/php
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=${STACKKIT_ROUTE_HOST}" \
  -addext "subjectAltName=DNS:${STACKKIT_ROUTE_HOST}" \
  -keyout /tmp/stackkit/tls/node.key -out /tmp/stackkit/tls/node.crt >/dev/null 2>&1
cat /etc/ssl/certs/ca-certificates.crt /tmp/stackkit/tls/node.crt > /tmp/stackkit/ca-bundle.pem
printf 'curl.cainfo=/tmp/stackkit/ca-bundle.pem\nopenssl.cafile=/tmp/stackkit/ca-bundle.pem\n' > /tmp/stackkit/php/zz-stackkit.ini
exec /bin/ash /entrypoint.sh "$@"
