package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"

const (
	calagopusWorkloadModuleID = "stackkits-calagopus-runtime"
	calagopusPanelPort        = 8000
)

var calagopusSecretSlots = []string{"database-password", "encryption-key", "owner-password", "application-api-key", "client-api-key"}

// Custody files of the governed Calagopus entrypoints and bootstrap steps.
var (
	calagopusPanelSecretFiles = []selectedPaaSSecretFile{
		custodyFile("database-password", "STACKKIT_DB_PASSWORD_FILE"),
		custodyFile("encryption-key", "STACKKIT_ENCRYPTION_KEY_FILE"),
	}
	calagopusOwnerSecretFiles = append(append([]selectedPaaSSecretFile{}, calagopusPanelSecretFiles...),
		custodyFile("owner-password", "STACKKIT_OWNER_PASSWORD_FILE"))
	calagopusKeysSecretFiles = []selectedPaaSSecretFile{
		custodyFile("database-password", "STACKKIT_DB_PASSWORD_FILE"),
		custodyFile("application-api-key", "STACKKIT_APPLICATION_API_KEY_FILE"),
		custodyFile("client-api-key", "STACKKIT_CLIENT_API_KEY_FILE"),
	}
	calagopusNodeSecretFiles = []selectedPaaSSecretFile{custodyFile("application-api-key", "STACKKIT_APPLICATION_API_KEY_FILE")}
)

const calagopusWorkloadRendererSchema = `stackkit.workload-bundle/v2|CalagopusWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:panel,panel-database,panel-cache,panel-bootstrap,panel-keys,wings-bootstrap,wings|wings:docker-socket-direct-v1/lifecycle-owner,firewall-disabled,panel-updates-ignored|game-data:self-path|panel:wings-proxy|eggs:` + GameVanillaMinecraftEggSHA256 + `,` + GamePaperEggSHA256 + `,` + PterodactylBedrockEggSHA256 + `,` + PterodactylTerrariaEggSHA256 + `,` + PterodactylValheimEggSHA256 + `|release:` + calagopusPanelRelease + `|secret-material:not-included`

var calagopusPlatform = gamePlatform{
	name: "Calagopus", alternative: "calagopus", moduleID: calagopusWorkloadModuleID, unitID: "calagopus",
	providerRef: "stackkits-calagopus", kind: "CalagopusWorkloadBundle",
	templateRef: "builtin://workloads/calagopus/bundle/v1.json", outputRef: "workloads/calagopus/bundle.json",
	healthRef: "calagopus-panel-http", approvalID: "approve-calagopus-wings-lifecycle-owner",
	approvalEvidence: "calagopus-wings-lifecycle-owner-governance",
	release:          calagopusPanelRelease, schema: calagopusWorkloadRendererSchema, routePort: calagopusPanelPort,
	entryImage:  selectedPaaSRuntimeImage{Ref: calagopusPanelImageRef, Digest: calagopusPanelImageDigest},
	secretSlots: calagopusSecretSlots, components: calagopusComponents, configFiles: calagopusConfigFiles,
}

// CalagopusWorkloadBundleRendererContract is the registered renderer identity.
func CalagopusWorkloadBundleRendererContract() RendererContract {
	return calagopusPlatform.rendererContract()
}

// ParseCalagopusWorkloadBundle validates the closed Calagopus artifact.
func ParseCalagopusWorkloadBundle(data []byte) (GamePlatformWorkloadBundleDescriptor, error) {
	return calagopusPlatform.parse(data)
}

var calagopusPanelEnvironment = map[string]string{
	"TZ": "UTC", "PORT": "8000", "REDIS_URL": "redis://panel-cache", "DATABASE_MIGRATE": "true",
	"APP_PRIMARY": "true", "APP_LOG_DIRECTORY": "/var/log/calagopus",
	// The Panel forwards the console WebSocket and file transfers to Wings
	// on the internal network, so Wings publishes no API port (ADR-0048).
	"APP_ENABLE_WINGS_PROXY": "true", "APP_USE_DECRYPTION_CACHE": "false", "APP_USE_INTERNAL_CACHE": "true",
}

// calagopusWingsEnvironment holds the governed Wings settings at every start,
// whatever the configuration file says: no host-network firewall helper, no
// Panel-pushed configuration or binary, a bridge name within 15 characters.
var calagopusWingsEnvironment = map[string]string{
	"TZ": "UTC", "WINGS_UID": "988", "WINGS_GID": "988", "WINGS_USERNAME": "calagopus",
	"CALAGOPUS_DOCKER_FIREWALL_BACKEND":              "disabled",
	"CALAGOPUS_SYSTEM_PASSWD_ENABLED":                "true",
	"CALAGOPUS_IGNORE_PANEL_CONFIG_UPDATES":          "true",
	"CALAGOPUS_IGNORE_PANEL_WINGS_UPGRADES":          "true",
	"CALAGOPUS_DOCKER_NETWORK_NAME":                  "sk_game_nw",
	"CALAGOPUS_DOCKER_NETWORK_MODE":                  "sk_game_nw",
	"CALAGOPUS_DOCKER_NETWORK_INTERFACE":             "10.213.0.1",
	"CALAGOPUS_DOCKER_NETWORK_INTERFACES_V4_SUBNET":  "10.213.0.0/24",
	"CALAGOPUS_DOCKER_NETWORK_INTERFACES_V4_GATEWAY": "10.213.0.1",
}

func calagopusComponents(origin string) []selectedPaaSRuntimeComponent {
	panelImage := selectedPaaSRuntimeImage{Ref: calagopusPanelImageRef, Digest: calagopusPanelImageDigest}
	databaseImage := selectedPaaSRuntimeImage{Ref: calagopusDatabaseImageRef, Digest: calagopusDatabaseImageDigest}
	wingsImage := selectedPaaSRuntimeImage{Ref: calagopusWingsImageRef, Digest: calagopusWingsImageDigest}
	network := []string{gamePlatformNetwork}
	nodeEnvironment, wingsEnvironment := map[string]string{}, calagopusWingsEnvironment
	if origin != "" {
		// Wings admits the console WebSocket only from the Panel origin.
		nodeEnvironment["STACKKIT_PANEL_ORIGIN"] = gameOrigin(origin)
		wingsEnvironment = withGameEnvironment(calagopusWingsEnvironment, map[string]string{"CALAGOPUS_ALLOWED_ORIGINS": `["` + gameOrigin(origin) + `"]`})
	}
	return []selectedPaaSRuntimeComponent{
		{
			ID: "panel", Role: "application", Lifecycle: "daemon", Image: panelImage,
			DependsOn: []string{"panel-cache", "panel-database"}, NetworkRefs: network,
			Entrypoint: []string{"/bin/sh", "/stackkit/panel-entrypoint.sh"}, Environment: calagopusPanelEnvironment,
			SecretFiles: calagopusPanelSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("data", "/var/lib/calagopus", true), gameVolume("logs", "/var/log/calagopus", false), gameVolume("stackkit", "/stackkit", false),
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: calagopusPanelPort},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
		{
			ID: "panel-database", Role: "database", Lifecycle: "daemon", Image: databaseImage, NetworkRefs: network,
			Environment:       map[string]string{"POSTGRES_DB": "panel", "POSTGRES_USER": "panel"},
			SecretEnvironment: map[string]string{"POSTGRES_PASSWORD": "database-password"},
			Volumes:           []selectedPaaSRuntimeVolume{gameVolume("database", "/var/lib/postgresql", true)},
			Health:            selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"pg_isready", "-U", "panel", "-d", "panel"}},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
		{
			ID: "panel-cache", Role: "cache", Lifecycle: "daemon",
			Image:       selectedPaaSRuntimeImage{Ref: calagopusCacheImageRef, Digest: calagopusCacheImageDigest},
			NetworkRefs: network, Command: []string{"valkey-server"},
			Volumes:   []selectedPaaSRuntimeVolume{gameVolume("cache", "/data", false)},
			Health:    selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"valkey-cli", "ping"}},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "256m", MemoryReservation: "64m"},
		},
		{
			ID: "panel-bootstrap", Role: "database-init", Lifecycle: "one-shot", Image: panelImage,
			DependsOn: []string{"panel"}, NetworkRefs: network,
			Entrypoint: []string{"/bin/sh"}, Command: []string{"/stackkit/bootstrap-owner.sh"}, Environment: calagopusPanelEnvironment,
			OwnerEnvironment: map[string]string{"STACKKIT_OWNER_EMAIL": "email"}, SecretFiles: calagopusOwnerSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{gameVolume("stackkit", "/stackkit", false)},
			Health:  selectedPaaSRuntimeHealth{Kind: "completion"},
		},
		{
			ID: "panel-keys", Role: "database-init", Lifecycle: "one-shot", Image: databaseImage,
			DependsOn: []string{"panel-bootstrap"}, NetworkRefs: network,
			Entrypoint: []string{"/bin/sh"}, Command: []string{"/stackkit/keys.sh"},
			Environment:      map[string]string{"PGHOST": "panel-database", "PGUSER": "panel", "PGDATABASE": "panel"},
			OwnerEnvironment: map[string]string{"STACKKIT_OWNER_EMAIL": "email"}, SecretFiles: calagopusKeysSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{gameVolume("stackkit", "/stackkit", false)},
			Health:  selectedPaaSRuntimeHealth{Kind: "completion"},
		},
		{
			ID: "wings-bootstrap", Role: "database-init", Lifecycle: "one-shot", Image: wingsImage,
			DependsOn: []string{"panel-keys"}, NetworkRefs: network,
			Entrypoint: []string{"/bin/sh"}, Command: []string{"/stackkit/node.sh"}, Environment: nodeEnvironment,
			SecretFiles: calagopusNodeSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("stackkit", "/stackkit", false),
				{ID: "data", Target: GameDataTarget, Class: "persistent", Backup: true, SharedFrom: &selectedPaaSVolumeSource{ComponentRef: "wings", VolumeRef: "data"}},
			},
			Health: selectedPaaSRuntimeHealth{Kind: "completion"},
		},
		{
			ID: "wings", Role: "application", Lifecycle: "daemon", Image: wingsImage,
			DependsOn: []string{"wings-bootstrap"}, NetworkRefs: network,
			// Wings hands its data path to the Docker daemon, so its root is
			// the host path the executor exports; it changes per install.
			Entrypoint: []string{"/bin/sh", "-c", calagopusWingsEntrypoint, "calagopus-wings"},
			Command:    []string{"--config", GameDataTarget + "/config.yml"}, Environment: wingsEnvironment,
			DockerLifecycleOwner: &selectedPaaSDockerLifecycleOwner{DaemonRef: gamePlatformDaemonRef, PolicyProfile: gamePlatformPolicyProfile},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "data", Target: GameDataTarget, Class: "persistent", Backup: true, SelfPath: true},
				gameVolume("logs", "/var/log/calagopus-wings", false),
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "image"},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
	}
}

func calagopusConfigFiles() []selectedPaaSConfigFile {
	return append([]selectedPaaSConfigFile{
		// Exports the Panel's database URL and encryption
		// key from their custody files; neither is in the container configuration.
		{Path: "/stackkit/credentials.sh", Body: assets.Read("calagopus/credentials.sh")},
		{Path: "/stackkit/panel-entrypoint.sh", Body: assets.Read("calagopus/panel-entrypoint.sh")},
		// The owner is created once; a later run finds it and only re-marks the
		// first-run wizard as finished. The Panel migrates while this step waits.
		{Path: "/stackkit/bootstrap-owner.sh", Body: assets.Read("calagopus/bootstrap-owner.sh")},
		// Calagopus stores an API key as the SHA-256 digest of the whole key and its
		// first 16 characters, so the custody material becomes the key itself.
		{Path: "/stackkit/keys.sh", Body: assets.Read("calagopus/keys.sh")},
		// The setup key carries only what the setup action and the node bootstrap
		// need; the owner's client key only server read, power, console and files.
		{Path: "/stackkit/keys.sql", Body: assets.Read("calagopus/keys.sql")},
		// The node bootstrap converges the Panel URL, location, node, allocations
		// and curated Eggs through the Admin API with the setup key, then enrolls
		// Wings once. Wings publishes no port: the Panel proxies the console.
		{Path: "/stackkit/node.sh", Body: assets.Read("calagopus/node.sh")},
	}, gameEggFiles()...)
}

// calagopusWingsEntrypoint points Wings' root and passwd directories at the
// game data's own host path before Wings starts.
const calagopusWingsEntrypoint = `export CALAGOPUS_SYSTEM_ROOT_DIRECTORY="$` + GameDataHostPathEnv + `" CALAGOPUS_SYSTEM_PASSWD_DIRECTORY="$` + GameDataHostPathEnv + `/passwd"; exec /usr/bin/calagopus-wings "$@"`

// gameOrigin is a route origin without its trailing slash; browsers send
// Origin without one and Wings compares exactly.
func gameOrigin(origin string) string {
	for len(origin) > 0 && origin[len(origin)-1] == '/' {
		origin = origin[:len(origin)-1]
	}
	return origin
}

func init() {
	registerGamePlatformApplication("calagopus", "Calagopus", calagopusPlatform, ParseCalagopusWorkloadBundle)
}
