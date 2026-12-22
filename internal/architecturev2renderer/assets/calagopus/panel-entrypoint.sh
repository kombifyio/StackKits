#!/bin/sh
set -eu
. /stackkit/credentials.sh
exec /usr/bin/panel-rs "$@"
