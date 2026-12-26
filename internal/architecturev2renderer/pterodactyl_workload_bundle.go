package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"

const (
	pterodactylWorkloadModuleID = "stackkits-pterodactyl-runtime"
	pterodactylPanelPort        = 80

	// PterodactylGameDataTarget is where Wings and the bootstrap see the game
	// data volume; the executor additionally mounts it at its own host path.
	PterodactylGameDataTarget = GameDataTarget
	// PterodactylBedrockEggSHA256 pins the imported official Bedrock Egg
	// (pterodactyl/game-eggs 342628869f5e145b4e99691a6bedacfc06d3ec02).
	PterodactylBedrockEggSHA256 = "7723befb387894afeccc042f25560550a22785bc867e12a2d0254f0259f75e6b"
	// PterodactylTerrariaEggSHA256 and PterodactylValheimEggSHA256 pin the
	// official vanilla Eggs (pterodactyl/game-eggs c637a6d1e0449b167efeff81bb9a0177aa3df6c2).
	PterodactylTerrariaEggSHA256 = "977a25b86d7613b62ca00403528ee41ecd131fee4fe75f99543393b558047ac4"
	PterodactylValheimEggSHA256  = "6b027d661b24523a67630d5f96482eaaa83897af7c446fbb17eb8bf270d10ed7"
)

// pterodactylEggs are the imported Eggs beyond the Panel's seeded catalog,
// each pinned by content digest.
var pterodactylEggs = []struct{ Path, Body, SHA256 string }{
	{Path: "/stackkit/eggs/minecraft-bedrock.json", Body: assets.Read("pterodactyl/egg-minecraft-bedrock.json"), SHA256: PterodactylBedrockEggSHA256},
	{Path: "/stackkit/eggs/terraria-vanilla.json", Body: assets.Read("pterodactyl/egg-terraria-vanilla.json"), SHA256: PterodactylTerrariaEggSHA256},
	{Path: "/stackkit/eggs/valheim-vanilla.json", Body: assets.Read("pterodactyl/egg-valheim-vanilla.json"), SHA256: PterodactylValheimEggSHA256},
}

var pterodactylSecretSlots = []string{"database-password", "database-root-password", "app-key", "hashids-salt", "owner-password", "application-api-key", "client-api-key"}

const pterodactylWorkloadRendererSchema = `stackkit.workload-bundle/v2|PterodactylWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:panel,panel-database,panel-cache,panel-bootstrap,wings|wings:docker-socket-direct-v1/lifecycle-owner|game-data:self-path|panel:route-host-loopback,node-tls-local,nginx-node-proxy|egg:minecraft-bedrock/` + PterodactylBedrockEggSHA256 + `,terraria-vanilla/` + PterodactylTerrariaEggSHA256 + `,valheim-vanilla/` + PterodactylValheimEggSHA256 + `|release:` + pterodactylPanelRelease + `+wings-` + pterodactylWingsRelease + `|secret-material:not-included`

// PterodactylWorkloadBundleDescriptor is the closed runtime artifact accepted
// by the standalone application adapter for the Game workload (ADR-0043).
type PterodactylWorkloadBundleDescriptor = WorkloadBundleDescriptor

var pterodactylPlatform = gamePlatform{
	name: "Pterodactyl", alternative: "pterodactyl", moduleID: pterodactylWorkloadModuleID, unitID: "pterodactyl",
	providerRef: "stackkits-pterodactyl", kind: "PterodactylWorkloadBundle",
	templateRef: "builtin://workloads/pterodactyl/bundle/v1.json", outputRef: "workloads/pterodactyl/bundle.json",
	healthRef: "pterodactyl-panel-http", approvalID: "approve-pterodactyl-wings-lifecycle-owner",
	approvalEvidence: "pterodactyl-wings-lifecycle-owner-governance",
	release:          pterodactylPanelRelease, schema: pterodactylWorkloadRendererSchema, routePort: pterodactylPanelPort,
	entryImage:  selectedPaaSRuntimeImage{Ref: pterodactylPanelImageRef, Digest: pterodactylPanelImageDigest},
	secretSlots: pterodactylSecretSlots, components: pterodactylComponents, configFiles: pterodactylConfigFiles,
	routeEnv: pterodactylRouteEnvironment, allowAnyResources: true,
}

func PterodactylWorkloadBundleRendererContract() RendererContract {
	return pterodactylPlatform.rendererContract()
}

// ParsePterodactylWorkloadBundle validates the closed artifact before a
// runtime owner may consume it.
func ParsePterodactylWorkloadBundle(data []byte) (PterodactylWorkloadBundleDescriptor, error) {
	return pterodactylPlatform.parse(data)
}

// pterodactylRouteEnvironment is the route-derived configuration the renderer
// adds; validators compare it against the same function.
func pterodactylRouteEnvironment(componentID, origin string) map[string]string {
	if origin == "" {
		return nil
	}
	origin = gameOrigin(origin)
	host := gameRouteHost(origin)
	switch componentID {
	case "panel":
		return map[string]string{"APP_URL": origin, "STACKKIT_ROUTE_HOST": host}
	case "panel-bootstrap":
		return map[string]string{"APP_URL": origin, "STACKKIT_ROUTE_HOST": host, "STACKKIT_PANEL_ORIGIN": origin}
	}
	return nil
}

var pterodactylPanelEnvironment = map[string]string{
	"APP_ENV": "production", "APP_ENVIRONMENT_ONLY": "false", "APP_TIMEZONE": "UTC",
	"CACHE_DRIVER": "redis", "SESSION_DRIVER": "redis", "QUEUE_DRIVER": "redis",
	"REDIS_HOST": "panel-cache", "DB_HOST": "panel-database", "DB_PORT": "3306",
	"DB_DATABASE": "panel", "DB_USERNAME": "pterodactyl", "MAIL_DRIVER": "log",
	"TRUSTED_PROXIES": "*", "PTERODACTYL_TELEMETRY_ENABLED": "false",
	// No third-party CAPTCHA on the owner login: it calls Google and blocks
	// offline home networks; the Panel throttles failed logins itself.
	"RECAPTCHA_ENABLED": "false",
}

func pterodactylComponents(origin string) []selectedPaaSRuntimeComponent {
	panelImage := selectedPaaSRuntimeImage{Ref: pterodactylPanelImageRef, Digest: pterodactylPanelImageDigest}
	network := []string{gamePlatformNetwork}
	return []selectedPaaSRuntimeComponent{
		{
			ID: "panel", Role: "application", Lifecycle: "daemon", Image: panelImage,
			DependsOn: []string{"panel-cache", "panel-database"}, NetworkRefs: network,
			Entrypoint:        []string{"/bin/ash", "/stackkit/panel-entrypoint.sh"},
			Command:           []string{"supervisord", "-n", "-c", "/etc/supervisord.conf"},
			Environment:       withGameEnvironment(pterodactylPanelEnvironment, pterodactylRouteEnvironment("panel", origin)),
			OwnerEnvironment:  map[string]string{"APP_SERVICE_AUTHOR": "email"},
			SecretFiles:       pterodactylPanelSecretFiles,
			RouteHostLoopback: true,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("var", "/app/var", true),
				gameVolume("nginx", "/etc/nginx/http.d", false),
				gameVolume("stackkit", "/stackkit", false),
			},
			Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/auth/login", Port: pterodactylPanelPort},
		},
		governedMariaDBComponent("panel-database", gamePlatformNetwork, pterodactylDatabaseImageRef, pterodactylDatabaseImageDigest, "panel", "pterodactyl", nil),
		governedValkeyComponent("panel-cache", gamePlatformNetwork, pterodactylCacheImageRef, pterodactylCacheImageDigest, nil),
		{
			ID: "panel-bootstrap", Role: "database-init", Lifecycle: "one-shot", Image: panelImage,
			DependsOn: []string{"panel"}, NetworkRefs: network,
			Entrypoint:       []string{"/bin/ash"},
			Command:          []string{"/stackkit/bootstrap.sh"},
			Environment:      withGameEnvironment(pterodactylPanelEnvironment, pterodactylRouteEnvironment("panel-bootstrap", origin)),
			OwnerEnvironment: map[string]string{"STACKKIT_OWNER_EMAIL": "email"},
			SecretFiles:      pterodactylBootstrapSecretFiles,
			Volumes: []selectedPaaSRuntimeVolume{
				gameVolume("stackkit", "/stackkit", false),
				{ID: "data", Target: PterodactylGameDataTarget, Class: "persistent", Backup: true, SharedFrom: &selectedPaaSVolumeSource{ComponentRef: "wings", VolumeRef: "data"}},
			},
			Health: selectedPaaSRuntimeHealth{Kind: "completion"},
		},
		{
			ID: "wings", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: pterodactylWingsImageRef, Digest: pterodactylWingsImageDigest},
			DependsOn: []string{"panel-bootstrap"}, NetworkRefs: network,
			Command:              []string{"--config", PterodactylGameDataTarget + "/config.yml"},
			Environment:          map[string]string{"TZ": "UTC", "WINGS_UID": "988", "WINGS_GID": "988", "WINGS_USERNAME": "pterodactyl"},
			DockerLifecycleOwner: &selectedPaaSDockerLifecycleOwner{DaemonRef: gamePlatformDaemonRef, PolicyProfile: gamePlatformPolicyProfile},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "data", Target: PterodactylGameDataTarget, Class: "persistent", Backup: true, SelfPath: true},
				gameVolume("logs", "/var/log/pterodactyl", false),
			},
			Health: selectedPaaSRuntimeHealth{Kind: "image"},
		},
	}
}

// pterodactylConfigFiles are the governed startup files. They carry no secret
// material; custody values reach the containers only as custody files.
func pterodactylConfigFiles() []selectedPaaSConfigFile {
	files := []selectedPaaSConfigFile{
		// Sourced by every governed Panel script: the
		// credentials come from their custody files (root, 0400) into the process
		// environment; none is in the container configuration.
		{Path: "/stackkit/credentials.sh", Body: assets.Read("pterodactyl/credentials.sh")},
		// Runs php artisan with the governed credentials:
		// a plain docker exec gets only the container configuration, which holds
		// none of them, so operators run
		// docker exec <panel> ash /stackkit/artisan.sh <command>.
		{Path: "/stackkit/artisan.sh", Body: assets.Read("pterodactyl/artisan.sh")},
		// The Panel derives Laravel's key from custody material, serves its node paths
		// to Wings, and trusts a node certificate that exists only inside the Panel.
		{Path: "/stackkit/panel-entrypoint.sh", Body: assets.Read("pterodactyl/panel-entrypoint.sh")},
		{Path: "/stackkit/nginx-panel.conf", Body: assets.Read("pterodactyl/nginx-panel.conf")},
		{Path: "/stackkit/bootstrap.sh", Body: assets.Read("pterodactyl/bootstrap.sh")},
		// The bootstrap is idempotent: every run converges the owner, location, node,
		// API keys, allocations, curated Eggs and the Wings configuration.
		{Path: "/stackkit/bootstrap.php", Body: assets.Read("pterodactyl/bootstrap.php")},
	}
	for _, egg := range pterodactylEggs {
		files = append(files, selectedPaaSConfigFile{Path: egg.Path, Body: egg.Body})
	}
	return files
}

func init() {
	registerGamePlatformApplication("pterodactyl", "Pterodactyl", pterodactylPlatform, ParsePterodactylWorkloadBundle)
}
