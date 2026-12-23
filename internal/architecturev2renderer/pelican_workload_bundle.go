package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"

const (
	pelicanWorkloadModuleID = "stackkits-pelican-runtime"
	pelicanPanelPort        = 80
)

var pelicanSecretSlots = []string{"app-key", "owner-password", "application-api-key", "client-api-key"}

// The Pelican Panel image runs as www-data (uid 82); its bootstrap runs as
// root because it writes Wings' configuration (ADR-0048).
var (
	pelicanPanelSecretFiles = []selectedPaaSSecretFile{
		{Slot: "app-key", Target: "/run/secrets/app-key", PathEnvironment: "STACKKIT_APP_KEY_FILE", UID: 82, GID: 82},
	}
	pelicanBootstrapSecretFiles = []selectedPaaSSecretFile{
		custodyFile("app-key", "STACKKIT_APP_KEY_FILE"),
		custodyFile("owner-password", "STACKKIT_OWNER_PASSWORD_FILE"),
		custodyFile("application-api-key", "STACKKIT_APPLICATION_API_KEY_FILE"),
		custodyFile("client-api-key", "STACKKIT_CLIENT_API_KEY_FILE"),
	}
)

const pelicanWorkloadRendererSchema = `stackkit.workload-bundle/v2|PelicanWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:panel,panel-bootstrap,wings|database:sqlite|wings:docker-socket-direct-v1/lifecycle-owner|game-data:self-path|panel:route-host-loopback,node-tls-local,caddy-node-proxy|bootstrap:root|eggs:` + GameVanillaMinecraftEggSHA256 + `,` + GamePaperEggSHA256 + `,` + PterodactylBedrockEggSHA256 + `,` + PterodactylTerrariaEggSHA256 + `,` + PterodactylValheimEggSHA256 + `|release:` + pelicanPanelRelease + `+wings-` + pelicanWingsRelease + `|secret-material:not-included`

var pelicanPlatform = gamePlatform{
	name: "Pelican", alternative: "pelican", moduleID: pelicanWorkloadModuleID, unitID: "pelican",
	providerRef: "stackkits-pelican", kind: "PelicanWorkloadBundle",
	templateRef: "builtin://workloads/pelican/bundle/v1.json", outputRef: "workloads/pelican/bundle.json",
	healthRef: "pelican-panel-http", approvalID: "approve-pelican-wings-lifecycle-owner",
	approvalEvidence: "pelican-wings-lifecycle-owner-governance",
	release:          pelicanPanelRelease, schema: pelicanWorkloadRendererSchema, routePort: pelicanPanelPort,
	entryImage:  selectedPaaSRuntimeImage{Ref: pelicanPanelImageRef, Digest: pelicanPanelImageDigest},
	secretSlots: pelicanSecretSlots, components: pelicanComponents, configFiles: pelicanConfigFiles,
}

// PelicanWorkloadBundleRendererContract is the registered renderer identity.
func PelicanWorkloadBundleRendererContract() RendererContract {
	return pelicanPlatform.rendererContract()
}

// ParsePelicanWorkloadBundle validates the closed Pelican artifact.
func ParsePelicanWorkloadBundle(data []byte) (GamePlatformWorkloadBundleDescriptor, error) {
	return pelicanPlatform.parse(data)
}

// APP_INSTALLED skips the web installer; the Panel keeps its SQLite database
// in its data volume. PHP_INI_SCAN_DIR adds the governed CA bundle with which
// the Panel trusts its own node certificate.
var pelicanPanelEnvironment = map[string]string{
	"APP_ENV": "production", "APP_DEBUG": "false", "APP_INSTALLED": "true", "APP_TIMEZONE": "UTC",
	"DB_CONNECTION": "sqlite", "CACHE_STORE": "file", "SESSION_DRIVER": "file", "QUEUE_CONNECTION": "database",
	"MAIL_MAILER": "log", "BEHIND_PROXY": "true", "TRUSTED_PROXIES": "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16",
	"PHP_INI_SCAN_DIR": ":/tmp/stackkit/php",
}

func pelicanComponents(origin string) []selectedPaaSRuntimeComponent {
	panelImage := selectedPaaSRuntimeImage{Ref: pelicanPanelImageRef, Digest: pelicanPanelImageDigest}
	network := []string{gamePlatformNetwork}
	panelEnvironment, bootstrapEnvironment := pelicanPanelEnvironment, pelicanPanelEnvironment
	if origin != "" {
		origin = gameOrigin(origin)
		route := map[string]string{"APP_URL": origin, "STACKKIT_ROUTE_HOST": gameRouteHost(origin)}
		panelEnvironment = withGameEnvironment(pelicanPanelEnvironment, route)
		bootstrapEnvironment = withGameEnvironment(panelEnvironment, map[string]string{"STACKKIT_PANEL_ORIGIN": origin})
	}
	return []selectedPaaSRuntimeComponent{
		{
			ID: "panel", Role: "application", Lifecycle: "daemon", Image: panelImage, NetworkRefs: network,
			Entrypoint: []string{"/bin/ash", "/stackkit/panel-entrypoint.sh"},
			Command:    []string{"supervisord", "-n", "-c", "/etc/supervisord.conf"}, Environment: panelEnvironment,
			SecretFiles: pelicanPanelSecretFiles,
			// The Panel reaches its node under its own route host on
			// loopback, so console and API calls never cross the router.
			RouteHostLoopback: true,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("data", "/pelican-data", true), gameVolume("caddy", "/etc/caddy", false), gameVolume("stackkit", "/stackkit", false),
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/up", Port: pelicanPanelPort},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "1g", MemoryReservation: "256m"},
		},
		{
			ID: "panel-bootstrap", Role: "database-init", Lifecycle: "one-shot", Image: panelImage,
			DependsOn: []string{"panel"}, NetworkRefs: network,
			Entrypoint: []string{"/bin/ash"}, Command: []string{"/stackkit/bootstrap.sh"}, Environment: bootstrapEnvironment,
			OwnerEnvironment: map[string]string{"STACKKIT_OWNER_EMAIL": "email"}, SecretFiles: pelicanBootstrapSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("stackkit", "/stackkit", false),
				{ID: "panel-data", Target: "/pelican-data", Class: "persistent", Backup: true, SharedFrom: &selectedPaaSVolumeSource{ComponentRef: "panel", VolumeRef: "data"}},
				{ID: "data", Target: GameDataTarget, Class: "persistent", Backup: true, SharedFrom: &selectedPaaSVolumeSource{ComponentRef: "wings", VolumeRef: "data"}},
			},
			Health: selectedPaaSRuntimeHealth{Kind: "completion"},
		},
		{
			ID: "wings", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: pelicanWingsImageRef, Digest: pelicanWingsImageDigest},
			DependsOn: []string{"panel-bootstrap"}, NetworkRefs: network,
			Command:              []string{"/usr/bin/wings", "--config", GameDataTarget + "/config.yml"},
			Environment:          map[string]string{"TZ": "UTC", "WINGS_UID": "988", "WINGS_GID": "988", "WINGS_USERNAME": "pelican"},
			DockerLifecycleOwner: &selectedPaaSDockerLifecycleOwner{DaemonRef: gamePlatformDaemonRef, PolicyProfile: gamePlatformPolicyProfile},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "data", Target: GameDataTarget, Class: "persistent", Backup: true, SelfPath: true},
				gameVolume("logs", "/var/log/pelican", false),
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "image"},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
	}
}

func pelicanConfigFiles() []selectedPaaSConfigFile {
	return append([]selectedPaaSConfigFile{
		{Path: "/stackkit/credentials.sh", Body: assets.Read("pelican/credentials.sh")},
		// The Panel keeps its key out of the persistent .env: with an existing .env
		// the upstream entrypoint never writes it there, and an earlier copy is
		// removed. The Panel trusts a node certificate that exists only inside it.
		{Path: "/stackkit/panel-entrypoint.sh", Body: assets.Read("pelican/panel-entrypoint.sh")},
		// The Panel's own Caddy serves the router on 80 and its node origin on 443;
		// both forward the Wings node paths to Wings on the internal network.
		{Path: "/etc/caddy/Caddyfile", Body: assets.Read("pelican/Caddyfile")},
		// The bootstrap runs as root; the SQLite files stay owned by the Panel user.
		{Path: "/stackkit/bootstrap.sh", Body: assets.Read("pelican/bootstrap.sh")},
		// The bootstrap is idempotent: every run converges the owner, node, API
		// keys, allocations, curated Eggs and the Wings configuration.
		{Path: "/stackkit/bootstrap.php", Body: assets.Read("pelican/bootstrap.php")},
	}, gameEggFiles()...)
}

func init() {
	registerGamePlatformApplication("pelican", "Pelican", pelicanPlatform, ParsePelicanWorkloadBundle)
}
