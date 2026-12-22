#!/bin/sh
set -eu
key="c7sp_$(cat "$STACKKIT_APPLICATION_API_KEY_FILE")"
api=http://panel:8000
data=/stackkit/game-data
origin="${STACKKIT_PANEL_ORIGIN%/}"

call() {
  method="$1"; path="$2"; shift 2
  curl -fsS --retry 5 --retry-all-errors --retry-delay 3 -X "$method" -H "Authorization: Bearer $key" \
    -H "Content-Type: application/json" -H "Accept: application/json" "$@" "$api$path"
}
first_uuid() { grep -o '"uuid":"[0-9a-f-]\{36\}"' | head -n 1 | cut -d '"' -f 4; }

deadline=$(( $(date +%s) + 900 ))
until curl -fsS -o /dev/null -H "Authorization: Bearer $key" "$api/api/admin/locations"; do
  [ "$(date +%s)" -lt "$deadline" ] || { echo "stackkit: the Calagopus Panel did not answer" >&2; exit 3; }
  sleep 3
done

call PUT /api/admin/settings -d "{\"app\":{\"url\":\"$origin\"}}" >/dev/null

# The created identities live beside Wings' data, so a restored game node
# keeps the Panel rows its database snapshot holds.
state="$data/stackkit-panel.env"
location=""; node=""; nest_Minecraft=""; nest_Terraria=""; nest_Valheim=""
if [ -f "$state" ]; then . "$state"; fi
save_state() {
  printf 'location=%s\nnode=%s\nnest_Minecraft=%s\nnest_Terraria=%s\nnest_Valheim=%s\n' \
    "$location" "$node" "$nest_Minecraft" "$nest_Terraria" "$nest_Valheim" > "$state"
}
exists() { [ -n "$2" ] && curl -fsS -o /dev/null -H "Authorization: Bearer $key" "$api/api/admin/$1/$2"; }
if ! exists locations "$location"; then
  location="$(call POST /api/admin/locations -d '{"name":"stackkit-home","description":"StackKits game node"}' | first_uuid)"
  node=""
fi

memory=$(awk '/^MemTotal:/ { m = int($2 / 1024) - 3072; if (m < 2048) m = 2048; print m }' /proc/meminfo)
disk=$(df -Pm "$data" | awk 'NR == 2 { d = int($2 * 0.8); if (d < 10240) d = 10240; print d }')
if ! exists nodes "$node"; then
  node="$(call POST /api/admin/nodes -d "{\"location_uuid\":\"$location\",\"name\":\"stackkit-node\",\"description\":\"StackKits game node\",\"deployment_enabled\":true,\"maintenance_enabled\":false,\"url\":\"http://wings:8080\",\"sftp_port\":2022,\"memory\":$memory,\"disk\":$disk}" | first_uuid)"
fi
save_state
call PATCH "/api/admin/nodes/$node" -d "{\"public_url\":\"$origin/wings-proxy/$node\",\"memory\":$memory,\"disk\":$disk}" >/dev/null

# Minecraft Bedrock and Java, Terraria, and Valheim (game plus query port).
allocations="$(call GET "/api/admin/nodes/$node/allocations?per_page=100")"
missing=""
for port in 19132 25565 25566 25567 25568 25569 25570 7777 2456 2457; do
  case "$allocations" in *"\"port\":$port,"*) ;; *) missing="$missing${missing:+,}$port" ;; esac
done
if [ -n "$missing" ]; then
  call POST "/api/admin/nodes/$node/allocations" -d "{\"ip\":\"0.0.0.0\",\"ports\":[$missing]}" >/dev/null
fi

for egg in /stackkit/eggs/*.json; do
  case "$(basename "$egg")" in
    minecraft-*) nest_name=Minecraft ;;
    terraria-*) nest_name=Terraria ;;
    valheim-*) nest_name=Valheim ;;
    *) echo "stackkit: Egg $egg has no curated nest" >&2; exit 1 ;;
  esac
  eval "nest=\${nest_$nest_name}"
  if ! exists nests "$nest"; then
    nest="$(call POST /api/admin/nests -d "{\"author\":\"stackkits@kombify.io\",\"name\":\"$nest_name\",\"description\":\"Curated by StackKits\"}" | first_uuid)"
    eval "nest_$nest_name=\$nest"
    save_state
  fi
  egg_name="$(grep -o '"name": *"[^"]*"' "$egg" | head -n 1 | sed 's/^"name": *"\(.*\)"$/\1/')"
  case "$(call GET "/api/admin/nests/$nest/eggs?per_page=100")" in
    *"\"name\":\"$egg_name\""*) ;;
    *) call POST "/api/admin/nests/$nest/eggs/import" --data-binary "@$egg" >/dev/null ;;
  esac
done

config="$data/config.yml"
if ! grep -q "^uuid: $node\$" "$config" 2>/dev/null; then
  umask 077
  code="$(call POST "/api/admin/nodes/$node/enrollment" -d '{"remote":"http://panel:8000"}' | sed -n 's/.*"code":"\([^"]*\)".*/\1/p')"
  calagopus-wings --config "$config" configure --enroll "$code" --panel-url "$api" --override >/dev/null
fi
chmod 600 "$config"
echo "Calagopus node converged"
