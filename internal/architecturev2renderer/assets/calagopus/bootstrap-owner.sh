#!/bin/sh
set -eu
. /stackkit/credentials.sh
owner_password="$(cat "$STACKKIT_OWNER_PASSWORD_FILE")"
deadline=$(( $(date +%s) + 900 ))
while :; do
  if output="$(calagopus-panel users create --username owner --email "$STACKKIT_OWNER_EMAIL" \
      --name-first Home --name-last Owner --password "$owner_password" --admin true --json 2>&1)"; then
    break
  fi
  case "$output" in *"duplicate key"*) break ;; esac
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "stackkit: the Calagopus owner could not be created" >&2
    exit 3
  fi
  sleep 3
done
unset owner_password output
calagopus-panel oobe finish >/dev/null
echo "Calagopus owner converged"
