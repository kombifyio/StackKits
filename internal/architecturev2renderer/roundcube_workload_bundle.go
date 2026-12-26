package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"

const (
	roundcubeGovernedDir = "/var/roundcube/config/stackkit"
	// RoundcubeMailboxScriptPath is the governed script `stackkit setup mail`
	// runs through the fixed Compose exec contract to store the owner's
	// mailbox endpoints on the persistent mailbox volume.
	RoundcubeMailboxScriptPath = roundcubeGovernedDir + "/mailbox.sh"
	roundcubeInitScriptPath    = roundcubeGovernedDir + "/init.sh"
)

// The governed Roundcube files. None carries a secret: the 24-character key
// for the default DES-EDE3-CBC cipher is derived at runtime from the
// custody-backed ROUNDCUBEMAIL_DES_KEY environment (an absent key makes
// Roundcube refuse to encrypt), and the mailbox endpoints come from the owner
// file the setup action writes. Until that file exists imap_host points to an
// unresolvable placeholder, so the login form never offers a free-form server.
var (
	roundcubeConfig        = assets.Read("roundcube/config.php")
	roundcubeInitScript    = assets.Read("roundcube/init.sh")
	roundcubeMailboxScript = assets.Read("roundcube/mailbox.sh")
	roundcubeDevicesPHP    = assets.Read("roundcube/devices.php")
	roundcubeDevicesConf   = assets.Read("roundcube/devices.conf")
)

func roundcubeConfigFiles() []selectedPaaSConfigFile {
	return []selectedPaaSConfigFile{
		{Path: roundcubeGovernedDir + "/config.php", Body: roundcubeConfig},
		{Path: roundcubeInitScriptPath, Body: roundcubeInitScript},
		{Path: RoundcubeMailboxScriptPath, Body: roundcubeMailboxScript},
		{Path: roundcubeGovernedDir + "/devices.php", Body: roundcubeDevicesPHP},
		{Path: roundcubeGovernedDir + "/devices.conf", Body: roundcubeDevicesConf},
	}
}

func roundcubeWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|RoundcubeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:roundcube|egress:external-mailbox|volumes:database,mailbox,config,temp|governed-files:sha256:` + governedConfigFilesDigest(roundcubeConfigFiles()) + `|health:http-root-80|release:` + roundcubeRelease + `|secret-material:not-included`
}

var roundcubeEnvironment = map[string]string{
	"ROUNDCUBEMAIL_DB_TYPE":      "sqlite",
	"ROUNDCUBEMAIL_DB_DIR":       "/var/roundcube/db",
	"ROUNDCUBEMAIL_SKIN":         "elastic",
	"ROUNDCUBEMAIL_PLUGINS":      "archive,zipdownload",
	"ROUNDCUBEMAIL_TEMP_DIR":     "/tmp/roundcube-temp",
	"ROUNDCUBEMAIL_REQUEST_PATH": "/",
}

func validateRoundcubeRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	return governedComponentGraph{
		moduleID: "stackkits-roundcube-runtime", name: "Roundcube", release: roundcubeRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "roundcube", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:             selectedPaaSRuntimeImage{Ref: roundcubeImageRef, Digest: roundcubeImageDigest},
			NetworkRefs:       []string{"mail-internal"},
			Entrypoint:        []string{"/bin/sh", roundcubeInitScriptPath},
			Command:           []string{"apache2-foreground"},
			Environment:       roundcubeEnvironment,
			SecretEnvironment: map[string]string{"ROUNDCUBEMAIL_DES_KEY": "session-key"},
			Volumes: []selectedPaaSRuntimeVolume{
				governedVolume("database", "/var/roundcube/db", true),
				governedVolume("mailbox", "/var/roundcube/mailbox", true),
				governedCacheVolume("config", "/var/roundcube/config"),
				governedCacheVolume("temp", "/tmp/roundcube-temp"),
			},
			Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 80},
		}},
	}.validate(components, path)
}

func roundcubeWorkload() governedWorkload {
	return governedWorkload{
		kind: "RoundcubeWorkloadBundle", name: "Roundcube", slug: "roundcube", workloadRef: "mail",
		release: roundcubeRelease, imageRef: roundcubeImageRef, imageDigest: roundcubeImageDigest, schema: roundcubeWorkloadRendererSchema(),
		templateRef: "builtin://workloads/roundcube/bundle/v1.json", version: "1.0.0",
		endpoint:      governedWorkloadEndpoint{port: 80, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots:   []string{"session-key"},
		routeRequired: true,
		components:    validateRoundcubeRuntimeComponents,
		configFiles:   roundcubeConfigFiles,
		// The Roundcube descriptor carries no components.
		describe: func(_ selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.Components = nil
		},
	}.closed()
}

func ParseRoundcubeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return roundcubeWorkload().parse(data)
}

func init() { registerGovernedApplication(roundcubeWorkload) }
