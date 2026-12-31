// Package restoreactivation derives and executes the fail-closed authority for
// promoting an owner-verified staged restore into the live kit core runtime
// (the Basement core, or the Cloud standalone core).
package restoreactivation

import (
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

const (
	// RuntimeRecoveryGraphAPIVersion identifies the canonical derived runtime
	// graph that can later be placed in an owner-signed recovery snapshot.
	RuntimeRecoveryGraphAPIVersion = "stackkit.restoreactivation-runtime-recovery-graph/v1"
	RuntimeRecoveryGraphKind       = "RuntimeRecoveryGraph"
)

// Authority is the immutable, plan-derived boundary for one restore
// activation. Volumes is the canonical sorted LiveName set used by the shared
// lifecycle journal; VolumeDetails carries the corresponding cutover paths.
type Authority struct {
	OperationID          string           `json:"operationId"`
	RenderTarget         string           `json:"renderTarget,omitempty"`
	OwnerRef             string           `json:"ownerRef"`
	RestoreResultID      string           `json:"restoreResultId"`
	PlanHash             string           `json:"planHash"`
	ManifestHash         string           `json:"manifestHash"`
	ApplyResultHash      string           `json:"applyResultHash"`
	ManagedVolumeSetHash string           `json:"managedVolumeSetHash"`
	StackID              string           `json:"stackId"`
	ComposeProject       string           `json:"composeProject"`
	ComposePath          string           `json:"composePath"`
	ComposeDigest        string           `json:"composeDigest"`
	ComposeRuntimes      []ComposeRuntime `json:"composeRuntimes"`
	KopiaHelperImage     string           `json:"kopiaHelperImage"`
	StagingVolume        string           `json:"stagingVolume"`
	StagingPath          string           `json:"stagingPath"`
	Volumes              []string         `json:"volumes"`
	VolumeDetails        []Volume         `json:"volumeDetails"`
}

// RuntimeRecoveryGraph is canonical derived runtime custody data from a
// verified plan, its generation manifest, and one operation identity. Its
// future signed snapshot or opaque materialization handle supplies immutable
// authority; this caller-mutable value is never a VerifiedPlan or mutation
// authorization by itself. Staging paths are deliberately absent from
// VolumeDetails until a real, verified RestoreResult is bound.
//
// RenderTarget is empty for the compose generation target, which keeps the
// Compose graph byte-identical to graphs signed before OpenTofu targets. For
// the opentofu and terramate targets it names the target, every Compose
// runtime is the runtime Compose file its OpenTofu root writes, and every
// runtime carries the state of that root.
type RuntimeRecoveryGraph struct {
	APIVersion           string                         `json:"apiVersion"`
	Kind                 string                         `json:"kind"`
	OperationID          string                         `json:"operationId"`
	RenderTarget         string                         `json:"renderTarget,omitempty"`
	PlanBinding          generationartifact.PlanBinding `json:"planBinding"`
	PlanHash             string                         `json:"planHash"`
	ManifestHash         string                         `json:"manifestHash"`
	ManagedVolumeSetHash string                         `json:"managedVolumeSetHash"`
	StackID              string                         `json:"stackId"`
	ComposeProject       string                         `json:"composeProject"`
	ComposePath          string                         `json:"composePath"`
	ComposeDigest        string                         `json:"composeDigest"`
	ComposeRuntimes      []ComposeRuntime               `json:"composeRuntimes"`
	CorePolicyArtifactID string                         `json:"corePolicyArtifactId"`
	CorePolicyPath       string                         `json:"corePolicyPath"`
	CorePolicyDigest     string                         `json:"corePolicyDigest"`
	// BackupPolicyDigest and OwnApplicationVolumes are set only in a home with
	// own applications. The backup then follows the core policy plus the data of
	// those applications, so its snapshots name this digest. The kit does not
	// manage these volumes: a restore of this graph leaves them as they are.
	BackupPolicyDigest    string   `json:"backupPolicyDigest,omitempty"`
	OwnApplicationVolumes []string `json:"ownApplicationVolumes,omitempty"`
	KopiaHelperImage      string   `json:"kopiaHelperImage"`
	StagingVolume         string   `json:"stagingVolume"`
	StagingRoot           string   `json:"stagingRoot"`
	Volumes               []string `json:"volumes"`
	VolumeDetails         []Volume `json:"volumeDetails"`
}

// ComposeRuntime binds one local Compose project to the exact owner-custody
// bytes that were verified before restore mutation. The kit core runtime and
// every selected standalone-compose Application and native Marketplace
// installation are represented independently. PaaS-deployed applications and
// remote runtimes are outside this authority.
type ComposeRuntime struct {
	Project           string                    `json:"project"`
	Path              string                    `json:"path"`
	Digest            string                    `json:"digest"`
	EnvironmentPath   string                    `json:"environmentPath,omitempty"`
	EnvironmentDigest string                    `json:"environmentDigest,omitempty"`
	Readiness         []ComposeRuntimeReadiness `json:"readiness,omitempty"`
	// StatePath and StateDigest bind the OpenTofu state of the root that
	// applies this Compose project under the opentofu and terramate targets,
	// so the state is restored and verified alongside the project's data.
	StatePath   string `json:"statePath,omitempty"`
	StateDigest string `json:"stateDigest,omitempty"`
	// Execution and RootConfigDigest retain the execution owning that bound
	// state. Empty execution is the Compose wrapper; native-docker must restart
	// existing containers rather than replace OpenTofu's resources with Compose.
	Execution        string `json:"execution,omitempty"`
	RootConfigDigest string `json:"rootConfigDigest,omitempty"`
}

// ComposeRuntimeReadiness carries the CUE-owned component health impact into
// restore activation. It lets activation wait for every blocking component
// while retaining a degraded component's healthcheck and diagnostics.
type ComposeRuntimeReadiness struct {
	ComponentRef  string `json:"componentRef"`
	Lifecycle     string `json:"lifecycle"`
	HealthFailure string `json:"healthFailure"`
}

func cloneComposeRuntimes(runtimes []ComposeRuntime) []ComposeRuntime {
	if runtimes == nil {
		return nil
	}
	cloned := append([]ComposeRuntime(nil), runtimes...)
	for index := range cloned {
		if runtimes[index].Readiness != nil {
			cloned[index].Readiness = append([]ComposeRuntimeReadiness{}, runtimes[index].Readiness...)
		}
	}
	return cloned
}

// StandaloneComposeRuntimeFile is one owner-local runtime file that belongs
// to a selected standalone Compose application. The bytes are returned only
// to the caller that is building an owner-signed recovery closure.
type StandaloneComposeRuntimeFile struct {
	Path string
	Mode string
	Data []byte
}

// StandaloneComposeRuntimeCustody contains the generated runtime files that
// must travel with one standalone Compose application. Its contents are
// derived from the same CUE-owned runtime graph used by restore activation.
type StandaloneComposeRuntimeCustody struct {
	Project     string
	Runtime     ComposeRuntime
	Bundle      StandaloneComposeRuntimeFile
	Compose     StandaloneComposeRuntimeFile
	Environment StandaloneComposeRuntimeFile
	ConfigFiles []StandaloneComposeRuntimeFile
}

// Volume is one exact persistent backup volume selected by the kit core
// runtime. LogicalName comes from the component graph; LiveName is the
// Compose-qualified Docker volume name. RollbackName is deterministic for the
// activation operation and never caller supplied.
type Volume struct {
	MarketplaceService   string `json:"marketplaceService,omitempty"`
	MarketplaceComponent string `json:"marketplaceComponent,omitempty"`
	ComponentRef         string `json:"componentRef"`
	LogicalName          string `json:"logicalName"`
	ComposeProject       string `json:"composeProject"`
	LiveName             string `json:"liveName"`
	StagingPath          string `json:"stagingPath"`
	RollbackName         string `json:"rollbackName"`
}

// DeriveAuthority binds a staged, owner-verified restore to the exact kit
// core plan and generation manifest without consulting mutable policy defaults.
func DeriveAuthority(
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	restoreResult backuplifecycle.RestoreResult,
	operationID string,
) (Authority, error) {
	return deriveAuthority(workspaceRoot, plan, manifest, restoreResult, operationID)
}

// DeriveRuntimeRecoveryGraph derives the current CUE-owned runtime graph
// without manufacturing a restore result. The returned graph is suitable for
// later owner-signed custody, while parsed graph data remains non-authorizing.
func DeriveRuntimeRecoveryGraph(
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	operationID string,
) (RuntimeRecoveryGraph, error) {
	derived, err := deriveRuntimeRecoveryGraph(workspaceRoot, plan, manifest, operationID)
	if err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	return cloneRuntimeRecoveryGraph(derived.graph), nil
}

// DeriveStandaloneComposeRuntimeCustody reads and verifies the exact
// owner-local standalone Compose runtime files selected by a verified plan.
// It shares restore activation's CUE/runtime binding and is intended for
// inclusion in another owner-signed recovery closure.
func DeriveStandaloneComposeRuntimeCustody(
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	operationID string,
) ([]StandaloneComposeRuntimeCustody, error) {
	return deriveStandaloneComposeRuntimeCustody(workspaceRoot, plan, manifest, operationID)
}
