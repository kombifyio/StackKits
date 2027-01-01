package engine

import (
	"path"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// ConfigRenderInput is everything a config renderer may read. It carries plan
// facts only: no workspace path, no custody and no clock, so every renderer
// in the registry is a pure function of its input.
type ConfigRenderInput struct {
	// RouteHost is the host of the entry component's delivery route, or "".
	RouteHost string
	// EnabledSettings are the owner-enabled workload settings.
	EnabledSettings map[string]bool
	// HomeKitBridgeIP is the validated private RFC 1918 LAN IPv4 address for
	// the opt-in HomeKit Bridge companion, or "".
	HomeKitBridgeIP string
	// LANDiscoveryHelper says whether Home Assistant's LAN discovery helper runs.
	LANDiscoveryHelper bool
}

// ConfigRenderer renders one generated configuration file.
type ConfigRenderer struct {
	Ref         string
	Description string
	// Static renderers need no plan-specific host or setting values.
	Static bool
	Render func(ConfigRenderInput) (string, error)
}

// configRenderers is the closed registry. A new entry must stay a pure,
// non-I/O function of ConfigRenderInput: anything that needs custody or host
// facts is a host-fact trait the node adapter binds at Apply.
var configRenderers = map[string]ConfigRenderer{
	"config/ente-photos-gateway-conf": {
		Ref:         "config/ente-photos-gateway-conf",
		Description: "Ente Photos gateway: one nginx server per derived photos, accounts, API and object host",
		Render: func(input ConfigRenderInput) (string, error) {
			origins, err := enteorigins.DeriveHosts(input.RouteHost)
			if err != nil {
				return "", err
			}
			return EntePhotosGatewayNginxConf(origins), nil
		},
	},
	"config/home-assistant-configuration-yaml": {
		Ref:         "config/home-assistant-configuration-yaml",
		Description: "StackKits-owned Home Assistant baseline: OIDC include, automation includes, external URL and trusted proxies",
		Render: func(input ConfigRenderInput) (string, error) {
			return HomeAssistantConfigurationYAML(input.RouteHost, input.EnabledSettings[HomeAssistantNotifySettingRef]), nil
		},
	},
	"config/home-assistant-init-script": {
		Ref:         "config/home-assistant-init-script",
		Description: "Home Assistant entrypoint that seeds missing user files, protects managed volumes from native restore and starts the image",
		Render: func(input ConfigRenderInput) (string, error) {
			return HomeAssistantInitScriptFor(
				input.EnabledSettings[HomeAssistantMatterServerSettingRef],
				ValidHomeKitLANIP(input.HomeKitBridgeIP),
				input.LANDiscoveryHelper,
			), nil
		},
	},
}

// governedConfigAssets are the fixed files of the registry by renderer name.
var governedConfigAssets = map[string]string{
	"config/hermes-start-script":             "hermes/start.sh",
	"config/hermes-managed-config":           "hermes/managed-config.yaml",
	"config/hermes-seed-config":              "hermes/seed-config.yaml",
	"config/roundcube-config":                "roundcube/config.php",
	"config/roundcube-init-script":           "roundcube/init.sh",
	"config/roundcube-mailbox-script":        "roundcube/mailbox.sh",
	"config/roundcube-devices":               "roundcube/devices.php",
	"config/roundcube-devices-conf":          "roundcube/devices.conf",
	"config/speechkit-server-profile":        "speechkit/server.toml",
	"config/comfyui-fetch-model":             "comfyui/fetch_model.py",
	"config/calagopus-credentials":           "calagopus/credentials.sh",
	"config/calagopus-panel-entrypoint":      "calagopus/panel-entrypoint.sh",
	"config/calagopus-bootstrap-owner":       "calagopus/bootstrap-owner.sh",
	"config/calagopus-keys-script":           "calagopus/keys.sh",
	"config/calagopus-keys-sql":              "calagopus/keys.sql",
	"config/calagopus-node-script":           "calagopus/node.sh",
	"config/pelican-credentials":             "pelican/credentials.sh",
	"config/pelican-panel-entrypoint":        "pelican/panel-entrypoint.sh",
	"config/pelican-caddyfile":               "pelican/Caddyfile",
	"config/pelican-bootstrap-script":        "pelican/bootstrap.sh",
	"config/pelican-bootstrap-php":           "pelican/bootstrap.php",
	"config/pterodactyl-credentials":         "pterodactyl/credentials.sh",
	"config/pterodactyl-artisan-script":      "pterodactyl/artisan.sh",
	"config/pterodactyl-panel-entrypoint":    "pterodactyl/panel-entrypoint.sh",
	"config/pterodactyl-nginx-conf":          "pterodactyl/nginx-panel.conf",
	"config/pterodactyl-bootstrap-script":    "pterodactyl/bootstrap.sh",
	"config/pterodactyl-bootstrap-php":       "pterodactyl/bootstrap.php",
	"config/game-egg-minecraft-java-vanilla": "game/egg-vanilla-minecraft.json",
	"config/game-egg-minecraft-java-paper":   "game/egg-paper.json",
	"config/game-egg-minecraft-bedrock":      "pterodactyl/egg-minecraft-bedrock.json",
	"config/game-egg-terraria-vanilla":       "pterodactyl/egg-terraria-vanilla.json",
	"config/game-egg-valheim-vanilla":        "pterodactyl/egg-valheim-vanilla.json",
}

func init() {
	for _, name := range assets.ComfyUIWorkflows() {
		governedConfigAssets["config/comfyui-"+strings.TrimSuffix(path.Base(name), ".json")] = name
	}
	for ref, name := range governedConfigAssets {
		configRenderers[ref] = ConfigRenderer{
			Ref: ref, Description: "Governed file " + name, Static: true,
			Render: func(ConfigRenderInput) (string, error) { return assets.Read(name), nil },
		}
	}
}

// LookupConfigRenderer returns the registered renderer for ref.
func LookupConfigRenderer(ref string) (ConfigRenderer, bool) {
	renderer, ok := configRenderers[ref]
	return renderer, ok
}

// ConfigRendererRefs lists the closed registry in order.
func ConfigRendererRefs() []string {
	refs := make([]string, 0, len(configRenderers))
	for ref := range configRenderers {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs
}

// HomeAssistantNotifySettingRef is the owner setting of the kombify notify
// right; HomeAssistantNotifyInclude is the one configuration line it adds.
const (
	HomeAssistantNotifySettingRef = "kombify-notify"
	HomeAssistantNotifyInclude    = "notify: !include stackkit-notify/notify.yaml"

	// HomeAssistantLANDiscoverySettingRef and HomeAssistantMatterServerSettingRef
	// are the explicit home-only boolean settings for LAN discovery and the
	// private Unix-socket-backed Matter.js Server companion.
	HomeAssistantLANDiscoverySettingRef = resolvedplan.HomeAssistantLANDiscoverySettingRef
	HomeAssistantMatterServerSettingRef = "matter-server"

	HomeAssistantMatterComponentID       = "matter-server"
	HomeAssistantMatterSocketInitID      = "matter-socket-init"
	HomeAssistantMatterSocketVolumeID    = "socket"
	HomeAssistantMatterSocketDir         = "/run/matter-server"
	HomeAssistantMatterSocketPath        = "/run/matter-server/ws.sock"
	HomeAssistantMatterLoopbackPort      = 5580
	HomeAssistantMatterProxyServiceDir   = "/etc/services.d/stackkit-matter-proxy"
	HomeAssistantMatterSocketInitShellOp = "test -d /run/matter-server && test ! -L /run/matter-server && chown 1000:1000 /run/matter-server && chmod 0700 /run/matter-server"
)

// HomeAssistantMatterSocketInitCommand initializes the private socket volume
// directory ownership for the unprivileged matterjs-server user (1000:1000)
// before either daemon starts.
var HomeAssistantMatterSocketInitCommand = []string{"/bin/sh", "-ec", HomeAssistantMatterSocketInitShellOp}

// HomeAssistantMatterProxyScript is the allowlisted container-local loopback
// adapter supervised by Home Assistant's S6 init only while matter-server is
// enabled. It listens strictly on container loopback (127.0.0.1:5580 and,
// where IPv6 loopback is enabled, [::1]:5580) and forwards streams exclusively
// to the private Unix socket shared with matter-server (/run/matter-server/ws.sock).
const HomeAssistantMatterProxyScript = `import asyncio
import signal

LISTEN_HOST = "127.0.0.1"
LISTEN_PORT = 5580
SOCKET_PATH = "/run/matter-server/ws.sock"
CONNECT_TIMEOUT = 5.0
CHUNK_SIZE = 65536


async def _pipe(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
    try:
        while True:
            chunk = await reader.read(CHUNK_SIZE)
            if not chunk:
                break
            writer.write(chunk)
            await writer.drain()
    except (OSError, asyncio.CancelledError):
        writer.close()
        return
    if writer.can_write_eof():
        try:
            writer.write_eof()
        except OSError:
            pass


async def _handle(client_reader: asyncio.StreamReader, client_writer: asyncio.StreamWriter) -> None:
    upstream_writer = None
    try:
        upstream_reader, upstream_writer = await asyncio.wait_for(
            asyncio.open_unix_connection(SOCKET_PATH),
            timeout=CONNECT_TIMEOUT,
        )
        await asyncio.gather(
            _pipe(client_reader, upstream_writer),
            _pipe(upstream_reader, client_writer),
            return_exceptions=True,
        )
    except (OSError, asyncio.TimeoutError):
        pass
    finally:
        for writer in (upstream_writer, client_writer):
            if writer is not None:
                writer.close()
                try:
                    await writer.wait_closed()
                except OSError:
                    pass


async def main() -> None:
    servers = [await asyncio.start_server(_handle, LISTEN_HOST, LISTEN_PORT, reuse_address=True)]
    try:
        servers.append(await asyncio.start_server(_handle, "::1", LISTEN_PORT, reuse_address=True))
    except OSError:
        pass
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(sig, stop.set)
        except NotImplementedError:
            pass
    try:
        await stop.wait()
    finally:
        for server in servers:
            server.close()
        await asyncio.gather(*(server.wait_closed() for server in servers), return_exceptions=True)


if __name__ == "__main__":
    asyncio.run(main())
`

// HomeAssistantInitScript seeds missing user files and guards the managed
// mounts on every Core start. Editable automations stay in the config volume.
const HomeAssistantInitScript = homeAssistantInitPrelude + homeAssistantRestoreGuard + "exec /init\n"

const homeAssistantInitPrelude = `#!/bin/sh
set -eu
for entry in 'automations.yaml:[]' 'scripts.yaml:{}' 'scenes.yaml:[]'; do
  file=/config/${entry%%:*}
  if test -e "$file" || test -L "$file"; then
    test -f "$file" && test ! -L "$file" || exit 1
  else
    (umask 077; set -C; printf '%s\n' "${entry#*:}" > "$file") || exit $?
  fi
done
`

// HomeAssistantInitScriptFor returns the default init script unchanged while
// Matter, HomeKit and the LAN discovery helper are off. Otherwise it installs
// the S6 Matter loopback adapter and HomeKit observer, and hands the discovery
// socket directory to its helper, before exec /init.
func HomeAssistantInitScriptFor(matter, homeKit, lanDiscovery bool) string {
	if !matter && !homeKit && !lanDiscovery {
		return HomeAssistantInitScript
	}
	var b strings.Builder
	b.WriteString(homeAssistantInitPrelude)
	if matter {
		b.WriteString(`svc=` + HomeAssistantMatterProxyServiceDir + `
test ! -L "$svc" || exit 1
mkdir -p "$svc"
chmod 0700 "$svc"
test ! -L "$svc/proxy.py" && test ! -L "$svc/run" || exit 1
(umask 077; cat <<'STACKKIT_MATTER_PROXY_EOF' > "$svc/proxy.py"
` + HomeAssistantMatterProxyScript + `STACKKIT_MATTER_PROXY_EOF
)
(umask 077; cat <<'STACKKIT_MATTER_RUN_EOF' > "$svc/run"
#!/usr/bin/with-contenv sh
PATH="/usr/local/bin:/usr/bin:/bin${PATH:+:$PATH}"
exec python3 -P -u ` + HomeAssistantMatterProxyServiceDir + `/proxy.py
STACKKIT_MATTER_RUN_EOF
)
chmod 0700 "$svc/run"
`)
	}
	if homeKit {
		b.WriteString(homeAssistantHomeKitInitSnippet())
	}
	if lanDiscovery {
		b.WriteString(homeAssistantLANDiscoveryInitSnippet())
	}
	b.WriteString(homeAssistantRestoreGuard)
	b.WriteString("exec /init\n")
	return b.String()
}

// HomeAssistantHomeNameEnvironment holds the name of the home; the setting
// home-name of the Smart Home module fills it.
const HomeAssistantHomeNameEnvironment = "STACKKIT_HOME_NAME"

// HomeAssistantConfigurationYAML renders the StackKits-owned Home Assistant
// baseline for a route host and the owner's notify choice.
func HomeAssistantConfigurationYAML(host string, notify bool) string {
	var body strings.Builder
	body.WriteString(`# StackKits-owned Home Assistant baseline. Regenerated by stackkit generate.
default_config:

auth_oidc: !include stackkit-oidc.yaml

frontend:
  themes: !include_dir_merge_named themes

automation: !include automations.yaml
script: !include scripts.yaml
scene: !include scenes.yaml

# Keeps the router of this home trusted (http: below) and gives voice devices an address they reach.
stackkits:

# The kombify integration StackKits mounts; Home Assistant offers its setup card.
kombify:
`)
	if notify {
		// Only the platform file goes here. Apply binds the private
		// header outside the configuration archive.
		body.WriteString(HomeAssistantNotifyInclude + "\n")
	}
	body.WriteString(`
homeassistant:
  name: !env_var ` + HomeAssistantHomeNameEnvironment + ` Homelab
`)
	if host = strings.TrimSpace(host); host != "" {
		body.WriteString("  external_url: https://")
		body.WriteString(host)
		body.WriteByte('\n')
	}
	body.WriteString(`
http:
  use_x_forwarded_for: true
  trusted_proxies:
    - 10.0.0.0/8
    - 172.16.0.0/12
    - 192.168.0.0/16
    - 127.0.0.1
    - ::1
    - fd00::/8
`)
	return body.String()
}
