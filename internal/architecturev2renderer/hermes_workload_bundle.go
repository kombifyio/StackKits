package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"
)

// Private AI personal assistant (docs/use-case-expansion/ai-agents.md): Hermes
// Agent on the node's Ollama model, selected with the assistant capability
// module. Experimental and owner-only. StackKits installs its policy as Hermes
// managed scope at every start (local inference, local terminal backend,
// dangerous commands ask, no anonymous web endpoints) and seeds the owner's
// settings once with every grant off; messaging, web, schedules and external
// writes are toolsets the owner adds. The dashboard is reached only behind
// the kit's login on a private route and asks for its own password.
const (
	hermesWorkloadModuleID = "stackkits-hermes-runtime"
	hermesDashboardPort    = 9119

	// hermesPolicyDir is the read-only volume that carries the governed
	// files; the start script installs the policy from there.
	hermesPolicyDir = "/opt/stackkit"
)

var (
	hermesStartScript   = assets.Read("hermes/start.sh")
	hermesManagedConfig = assets.Read("hermes/managed-config.yaml")
	hermesSeedConfig    = assets.Read("hermes/seed-config.yaml")

	hermesSecretSlots = []string{"dashboard-password", "dashboard-session-secret"}
)

// hermesConfigFiles are the governed read-only files: the start script, the
// managed-scope policy and the owner's seed settings. None carries a secret.
func hermesConfigFiles() []selectedPaaSConfigFile {
	return []selectedPaaSConfigFile{
		{Path: hermesPolicyDir + "/start.sh", Body: hermesStartScript},
		{Path: hermesPolicyDir + "/managed/config.yaml", Body: hermesManagedConfig},
		{Path: hermesPolicyDir + "/seed/config.yaml", Body: hermesSeedConfig},
	}
}

// hermesAssetsDigest binds the renderer contract to the exact governed files,
// so any edit to them changes the CUE-declared contract hash.
func hermesAssetsDigest() string {
	digest := sha256.New()
	for _, file := range hermesConfigFiles() {
		digest.Write([]byte(file.Path + "\x00" + file.Body + "\x00"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func hermesWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|HermesWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:hermes|egress:owner-grants|volumes:data,policy|managed-scope:stackkit|governed-files:sha256:` +
		hermesAssetsDigest() + `|release:` + hermesRelease + `|secret-material:references-only|peer:ai/private-ai-internal`
}

// hermesComponent is the one governed component. The container starts as root
// only for the governed start script and the upstream s6 bootstrap; Hermes
// itself runs as UID 10000. HERMES_HOME (memory, skills, sessions, schedules,
// the owner's settings) is the backup source; the policy volume is not.
func hermesComponent() selectedPaaSRuntimeComponent {
	return selectedPaaSRuntimeComponent{
		ID: "hermes", Role: "application", Lifecycle: "daemon", Egress: true,
		Image:     selectedPaaSRuntimeImage{Ref: hermesImageRef, Digest: hermesImageDigest},
		DependsOn: []string{}, NetworkRefs: []string{"hermes-internal"},
		Entrypoint: []string{"/bin/sh", hermesPolicyDir + "/start.sh"},
		Command:    []string{"gateway", "run"},
		Environment: map[string]string{
			"HERMES_DASHBOARD":                     "1",
			"HERMES_DASHBOARD_HOST":                "0.0.0.0",
			"HERMES_DASHBOARD_PORT":                "9119",
			"HERMES_DASHBOARD_BASIC_AUTH_USERNAME": "owner",
			"SEARXNG_URL":                          "http://searxng:8080",
		},
		// start.sh reads both into HERMES_DASHBOARD_BASIC_AUTH_PASSWORD and
		// HERMES_DASHBOARD_BASIC_AUTH_SECRET of the Hermes process.
		SecretFiles:                  slices.Clone(hermesSecretFiles),
		RestoreActivationEnvironment: maps.Clone(hermesRestoreActivationEnvironment),
		Volumes: []selectedPaaSRuntimeVolume{
			{ID: "data", Target: "/opt/data", Class: "persistent", Backup: true},
			{ID: "policy", Target: hermesPolicyDir, Class: "cache"},
		},
		Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/status", Port: hermesDashboardPort},
		Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "3g", MemoryReservation: "512m"},
		PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
	}
}

// hermesRestoreActivationEnvironment keeps a restored Hermes from resuming
// its gateway schedules until the owner has checked the restored state.
var hermesRestoreActivationEnvironment = map[string]string{"STACKKIT_HERMES_RESTORE_ACTIVATION": "restore-activation"}

func init() {
	governedCustodyNodeRights[hermesWorkloadModuleID] = parseHermesNodeFields
}

// parseHermesNodeFields admits the restore-activation variable and the
// dashboard custody files only for the governed Hermes component.
func parseHermesNodeFields(component selectedPaaSRuntimeComponent, secretRefs map[string]string, path string) ([]ApplicationDeliverySecretFile, []string, error) {
	if component.ID != "hermes" || !slices.Equal(component.SecretFiles, hermesSecretFiles) ||
		!reflect.DeepEqual(component.RestoreActivationEnvironment, hermesRestoreActivationEnvironment) {
		return nil, nil, fail(ErrInvalidPlan, path, "custody files and a restore activation variable are admitted only for the governed Hermes component")
	}
	files, _, err := governedSecretFileDescriptors(hermesSecretFiles, secretRefs, path)
	if err != nil {
		return nil, nil, err
	}
	return files, slices.Sorted(maps.Keys(hermesRestoreActivationEnvironment)), nil
}

// validateHermesRuntimeComponents admits exactly the governed component:
// nothing else reaches the container, no accelerator, no host rights.
func validateHermesRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "Hermes runtime graph differs from the closed "+hermesRelease+" contract")
	}
	actual, expected := components[0], hermesComponent()
	if actual.Accelerator != nil {
		return fail(ErrInvalidPlan, path+".accelerator", "Hermes runs no model of its own and admits no accelerator grant")
	}
	if err := validatePeerNetworks(hermesWorkloadModuleID, actual, path); err != nil {
		return err
	}
	if !sameEnvironment(actual.Environment, expected.Environment) || !sameEnvironment(actual.SecretEnvironment, expected.SecretEnvironment) ||
		!sameEnvironment(actual.RestoreActivationEnvironment, expected.RestoreActivationEnvironment) {
		return fail(ErrInvalidPlan, path, "Hermes environment differs from the closed "+hermesRelease+" contract")
	}
	actual.Environment, actual.SecretEnvironment = maps.Clone(expected.Environment), maps.Clone(expected.SecretEnvironment)
	actual.RestoreActivationEnvironment = maps.Clone(expected.RestoreActivationEnvironment)
	// The plan orders volumes by its own rule; the set is what is governed.
	byID := func(a, b selectedPaaSRuntimeVolume) int { return strings.Compare(a.ID, b.ID) }
	actual.Volumes = slices.SortedFunc(slices.Values(actual.Volumes), byID)
	expected.Volumes = slices.SortedFunc(slices.Values(expected.Volumes), byID)
	if !reflect.DeepEqual(actual, expected) {
		return fail(ErrInvalidPlan, path, "Hermes runtime graph differs from the closed "+hermesRelease+" contract")
	}
	return nil
}

func hermesWorkload() governedWorkload {
	return governedWorkload{
		kind: "HermesWorkloadBundle", name: "Hermes", slug: "hermes", workloadRef: "ai-assistant",
		release: hermesRelease, imageRef: hermesImageRef, imageDigest: hermesImageDigest, schema: hermesWorkloadRendererSchema(),
		endpoint:    governedWorkloadEndpoint{port: hermesDashboardPort, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: hermesSecretSlots,
		private:     true,
		configFiles: hermesConfigFiles,
		components:  validateHermesRuntimeComponents,
	}.closed()
}

func init() { registerGovernedApplication(hermesWorkload) }
