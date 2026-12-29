package engine

// homeAssistantRestoreGuard keeps the image's launcher and its environment.
// A native backup can be unpacked in an isolated writable config directory.
// In the managed container, use the node's stopped-volume recovery instead.
const homeAssistantRestoreGuard = `# Home Assistant restarts Core inside the container (exit 100). Cover the
# first launch and every restart, including recovery and onboarding.
svc=/etc/services.d/home-assistant
test -d "$svc" && test ! -L "$svc" || exit 1
test -f "$svc/run" && test -x "$svc/run" && test ! -L "$svc/run" || exit 1
upstream="$svc/run.stackkits-original"
test ! -L "$upstream" || exit 1
if ! test -e "$upstream"; then
  grep -Fq -- '-m homeassistant' "$svc/run" || exit 1
  saved=$(mktemp "$svc/original.XXXXXXXX")
  cp -p "$svc/run" "$saved"
  mv -f "$saved" "$upstream"
fi
test -f "$upstream" && test -x "$upstream" || exit 1
guard=$(mktemp "$svc/guard.XXXXXXXX")
cat > "$guard" <<'STACKKITS_HA_RUN'
#!/bin/sh
set -eu
# Core reads the restore request before loading any integration. A full
# restore removes the registries before it reaches the first read-only
# mount. Report refusal using Core's own result without reading the request,
# which can contain a recovery password or a path to someone else's file.
PATH="/usr/local/bin:/usr/bin:/bin${PATH:+:$PATH}" python3 -I -S - <<'STACKKITS_HA_GUARD'
import json
import os
import tempfile

request = "/config/.HA_RESTORE"
try:
    os.lstat(request)
except FileNotFoundError:
    pass
else:
    result = {
        "success": False,
        "error_type": "StackKitsManagedRestore",
        "error": "In-place restore is unavailable in this managed container. Use StackKits recovery.",
    }
    with tempfile.NamedTemporaryFile(mode="w", dir="/config", delete=False) as out:
        json.dump(result, out)
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name, "/config/.HA_RESTORE_RESULT")
    os.unlink(request)
STACKKITS_HA_GUARD
exec /etc/services.d/home-assistant/run.stackkits-original "$@"
STACKKITS_HA_RUN
chmod 0755 "$guard"
mv -f "$guard" "$svc/run"
`
