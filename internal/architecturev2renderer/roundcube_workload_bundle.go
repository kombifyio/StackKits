package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"
)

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

// roundcubeAssetsDigest binds the renderer contract to the exact governed
// files, so any edit to them changes the CUE-declared contract hash.
func roundcubeAssetsDigest() string {
	digest := sha256.New()
	for _, file := range roundcubeConfigFiles() {
		digest.Write([]byte(file.Path + "\x00" + file.Body + "\x00"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func roundcubeWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|RoundcubeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:roundcube|egress:external-mailbox|volumes:database,mailbox,config,temp|governed-files:sha256:` + roundcubeAssetsDigest() + `|health:http-root-80|release:` + roundcubeRelease + `|secret-material:not-included`
}

var roundcubeEnvironment = map[string]string{
	"ROUNDCUBEMAIL_DB_TYPE":      "sqlite",
	"ROUNDCUBEMAIL_DB_DIR":       "/var/roundcube/db",
	"ROUNDCUBEMAIL_SKIN":         "elastic",
	"ROUNDCUBEMAIL_PLUGINS":      "archive,zipdownload",
	"ROUNDCUBEMAIL_TEMP_DIR":     "/tmp/roundcube-temp",
	"ROUNDCUBEMAIL_REQUEST_PATH": "/",
}

var roundcubeVolumes = map[string]selectedPaaSRuntimeVolume{
	"database": {ID: "database", Target: "/var/roundcube/db", Class: "persistent", Backup: true},
	"mailbox":  {ID: "mailbox", Target: "/var/roundcube/mailbox", Class: "persistent", Backup: true},
	"config":   {ID: "config", Target: "/var/roundcube/config", Class: "cache"},
	"temp":     {ID: "temp", Target: "/tmp/roundcube-temp", Class: "cache"},
}

func validateRoundcubeRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "requires exactly the Roundcube component")
	}
	c := components[0]
	if c.ID != "roundcube" || c.Role != "application" || c.Lifecycle != "daemon" || c.HealthFailure != "" ||
		c.Image.Ref != roundcubeImageRef || c.Image.Digest != roundcubeImageDigest || len(c.DependsOn) != 0 ||
		!exactStringList(c.NetworkRefs, []string{"mail-internal"}) || !c.Egress || !exactStringList(c.Entrypoint, []string{"/bin/sh", roundcubeInitScriptPath}) ||
		!exactStringList(c.Command, []string{"apache2-foreground"}) ||
		c.RouteHostLoopback || c.DockerLifecycleOwner != nil || len(c.OwnerEnvironment) != 0 ||
		!reflect.DeepEqual(c.Environment, roundcubeEnvironment) ||
		!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"ROUNDCUBEMAIL_DES_KEY": "session-key"}) ||
		c.Health.Kind != "http" || c.Health.Path != "/" || c.Health.Port != 80 || len(c.Health.Command) != 0 {
		return fail(ErrInvalidPlan, path, "Roundcube image, egress, environment, key binding or health differs from the closed contract")
	}
	if len(c.Volumes) != len(roundcubeVolumes) {
		return fail(ErrInvalidPlan, path+".volumes", "Roundcube requires its database, mailbox, config and temp volumes")
	}
	for _, volume := range c.Volumes {
		if want, ok := roundcubeVolumes[volume.ID]; !ok || !reflect.DeepEqual(volume, want) {
			return fail(ErrInvalidPlan, path+".volumes", "Roundcube volume %q differs from the closed contract", volume.ID)
		}
	}
	return nil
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
