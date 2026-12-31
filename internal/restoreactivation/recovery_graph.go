package restoreactivation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// runtimeRecoveryGraphDerivation retains the result of the shared CUE-owned
// extraction used by current restore activation and historical graph custody.
type runtimeRecoveryGraphDerivation struct {
	graph RuntimeRecoveryGraph
}

const nativeDockerExecution = "native-docker"

func deriveRuntimeRecoveryGraph(
	workspaceRoot string,
	plan recoveryPlanData,
	manifest generationartifact.ArtifactManifest,
	operationID string,
) (runtimeRecoveryGraphDerivation, error) {
	if !activationOperationPattern.MatchString(operationID) {
		return runtimeRecoveryGraphDerivation{}, errors.New("restoreactivation: operation ID must match [A-Za-z0-9][A-Za-z0-9._-]{0,127}")
	}
	if manifest.Binding != plan.Binding() {
		return runtimeRecoveryGraphDerivation{}, errors.New("restoreactivation: generation manifest does not bind the verified plan")
	}
	manifestHash, err := manifest.Hash()
	if err != nil {
		return runtimeRecoveryGraphDerivation{}, fmt.Errorf("restoreactivation: hash generation manifest: %w", err)
	}
	var planDocument map[string]any
	if err := json.Unmarshal(plan.Canonical(), &planDocument); err != nil {
		return runtimeRecoveryGraphDerivation{}, fmt.Errorf("restoreactivation: decode verified plan for Application restore authority: %w", err)
	}
	applicationRuntimes, applicationVolumes, err := deriveStandaloneComposeApplications(
		workspaceRoot, planDocument, operationID,
	)
	if err != nil {
		return runtimeRecoveryGraphDerivation{}, err
	}
	marketplace, err := deriveMarketplaceRuntimeCustody(workspaceRoot, planDocument, plan.OutputRoot(), manifest, operationID)
	if err != nil {
		return runtimeRecoveryGraphDerivation{}, err
	}
	if marketplace != nil {
		applicationRuntimes = append(applicationRuntimes, marketplace.Runtime)
		applicationVolumes = append(applicationVolumes, marketplace.Volumes...)
	}
	derived, err := derivePlanAuthority(plan.Canonical(), manifest, operationID, applicationVolumes)
	if err != nil {
		return runtimeRecoveryGraphDerivation{}, err
	}

	volumeDetails := append([]Volume(nil), derived.volumes...)
	volumeDetails = append(volumeDetails, applicationVolumes...)
	// The graph carries the operation-derived identity and no restore staging
	// result. A real RestoreResult supplies the concrete staging path later.
	for index := range volumeDetails {
		volumeDetails[index].StagingPath = ""
	}
	// Keep this ordering identical to the existing Authority projection. The
	// canonical graph parser rejects reordering instead of silently normalizing
	// an owner-signed record.
	sortVolumesByLiveName(volumeDetails)
	liveNames := make([]string, len(volumeDetails))
	for index := range volumeDetails {
		liveNames[index] = volumeDetails[index].LiveName
	}
	volumeSetHash, err := resolvedplan.CanonicalSHA256(liveNames)
	if err != nil {
		return runtimeRecoveryGraphDerivation{}, fmt.Errorf("restoreactivation: hash managed volume set: %w", err)
	}
	coreRuntime := ComposeRuntime{
		Project: derived.composeProject,
		Path:    derived.composeArtifact.Path,
		Digest:  derived.composeArtifact.SHA256,
	}
	renderTarget := ""
	if derived.renderTarget != renderTargetCompose {
		renderTarget = derived.renderTarget
		if coreRuntime, applicationRuntimes, err = bindOpenTofuRuntimes(
			workspaceRoot, derived, applicationRuntimes,
		); err != nil {
			return runtimeRecoveryGraphDerivation{}, err
		}
	}
	composeRuntimes := []ComposeRuntime{coreRuntime}
	composeRuntimes = append(composeRuntimes, applicationRuntimes...)
	sortComposeRuntimes(composeRuntimes)
	backupPolicyDigest, ownApplicationVolumes := ownApplicationPolicy(workspaceRoot, derived.policyArtifact)
	graph := RuntimeRecoveryGraph{
		APIVersion:            RuntimeRecoveryGraphAPIVersion,
		Kind:                  RuntimeRecoveryGraphKind,
		OperationID:           operationID,
		RenderTarget:          renderTarget,
		PlanBinding:           plan.Binding(),
		PlanHash:              plan.Binding().PlanHash,
		ManifestHash:          manifestHash,
		ManagedVolumeSetHash:  volumeSetHash,
		StackID:               derived.stackID,
		ComposeProject:        derived.composeProject,
		ComposePath:           coreRuntime.Path,
		ComposeDigest:         coreRuntime.Digest,
		ComposeRuntimes:       composeRuntimes,
		CorePolicyArtifactID:  derived.policyArtifact.ID,
		CorePolicyPath:        derived.policyArtifact.Path,
		CorePolicyDigest:      derived.policyArtifact.SHA256,
		BackupPolicyDigest:    backupPolicyDigest,
		OwnApplicationVolumes: ownApplicationVolumes,
		KopiaHelperImage:      derived.kopiaImage,
		StagingVolume:         derived.stagingVolume,
		StagingRoot:           derived.stagingRoot,
		Volumes:               liveNames,
		VolumeDetails:         volumeDetails,
	}
	if err := graph.validate(); err != nil {
		return runtimeRecoveryGraphDerivation{}, err
	}
	return runtimeRecoveryGraphDerivation{graph: graph}, nil
}

// bindOpenTofuRuntimes projects the Core and standalone Application runtimes
// of an opentofu or terramate install. The Core Compose payload is extracted
// from the governed Core root main.tf (whose manifest digest is rechecked) and
// is exactly the runtime Compose file that root writes. Every runtime binds
// the current state of its OpenTofu root.
func bindOpenTofuRuntimes(
	workspaceRoot string,
	derived planAuthority,
	applications []ComposeRuntime,
) (ComposeRuntime, []ComposeRuntime, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return ComposeRuntime{}, nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return ComposeRuntime{}, nil, err
	}
	defer func() { _ = transaction.Close() }()
	mainTF, err := readStandaloneComposeCustodyFile(transaction, derived.composeArtifact.Path, false)
	if err != nil || runtimeFileDigest(mainTF) != derived.composeArtifact.SHA256 {
		return ComposeRuntime{}, nil, errors.New("restoreactivation: Core OpenTofu root artifact differs from the verified manifest")
	}
	payload, err := architecturev2renderer.ExtractComposePayload(mainTF)
	if err != nil {
		return ComposeRuntime{}, nil, fmt.Errorf("restoreactivation: derive the Core Compose payload: %w", err)
	}
	core := ComposeRuntime{
		Project: derived.composeProject,
		Path:    path.Join(derived.coreRuntimeDir, "compose.yaml"),
		Digest:  runtimeFileDigest(payload),
	}
	if err := bindOpenTofuRuntime(transaction, &core); err != nil {
		return ComposeRuntime{}, nil, err
	}
	bound := cloneComposeRuntimes(applications)
	for index := range bound {
		if err := bindOpenTofuRuntime(transaction, &bound[index]); err != nil {
			return ComposeRuntime{}, nil, err
		}
	}
	return core, bound, nil
}

// Bind the execution before this graph enters owner-signed recovery custody.
// State is encrypted, so its bytes are bound without inspecting secret values;
// the owning configuration and identified root supply its execution kind.
func bindOpenTofuRuntime(transaction *confinedfs.Transaction, runtime *ComposeRuntime) error {
	statePath := openTofuStatePath(runtime.Path)
	state, err := readStandaloneComposeCustodyFile(transaction, statePath, false)
	if err != nil {
		return fmt.Errorf("restoreactivation: OpenTofu state of Compose project %q is not a bounded plain file", runtime.Project)
	}
	configPath := path.Join(path.Dir(statePath), openTofuConfigFile)
	config, err := readStandaloneComposeCustodyFile(transaction, configPath, false)
	if err != nil {
		return fmt.Errorf("restoreactivation: OpenTofu configuration of project %q is not a bounded plain file", runtime.Project)
	}
	native, err := nativeRuntimeConfiguration(config, runtime.Digest)
	if err != nil {
		return fmt.Errorf("restoreactivation: identify OpenTofu execution of project %q: %w", runtime.Project, err)
	}
	execution := ""
	if native {
		// The executor owns this marker schema. Read only its identity through
		// confined custody: importing the executor would form a lifecycle cycle.
		markerBytes, err := readStandaloneComposeCustodyFile(transaction, path.Join(path.Dir(statePath), "stackkit-root.json"), false)
		if err != nil {
			return fmt.Errorf("restoreactivation: native root of project %q has no bounded identity", runtime.Project)
		}
		var marker struct {
			SchemaVersion  string `json:"schemaVersion"`
			ModuleRef      string `json:"moduleRef"`
			InstanceRef    string `json:"instanceRef"`
			RuntimeDir     string `json:"runtimeDir"`
			ComposeProject string `json:"composeProject"`
			Kind           string `json:"kind"`
			Execution      string `json:"execution"`
		}
		if err := json.Unmarshal(markerBytes, &marker); err != nil ||
			marker.SchemaVersion != "stackkit.opentofu-root/v1" || marker.Kind != "workload" ||
			marker.ModuleRef == "" || marker.InstanceRef == "" || marker.RuntimeDir != runtime.Project ||
			marker.ComposeProject != runtime.Project || marker.Execution != nativeDockerExecution ||
			runtime.Path != path.Join(".stackkit/runtime/applications", runtime.Project, "compose.yaml") {
			return fmt.Errorf("restoreactivation: native root identity does not bind project %q", runtime.Project)
		}
		execution = nativeDockerExecution
	}
	runtime.StatePath, runtime.StateDigest = statePath, runtimeFileDigest(state)
	runtime.Execution, runtime.RootConfigDigest = execution, runtimeFileDigest(config)
	return nil
}

// A state-bearing root must positively identify its execution. False from
// NativeDockerRootConfig alone also admits unrelated HCL, which must never
// select a Compose mutation. Both historic Core and workload wrappers carry
// a create-time terraform_data/local-exec trigger and the bound payload.
func nativeRuntimeConfiguration(config []byte, composeDigest string) (bool, error) {
	native, err := architecturev2renderer.NativeDockerRootConfig(config)
	if err != nil || native {
		return native, err
	}
	payload, err := architecturev2renderer.ExtractComposePayload(config)
	if err != nil || runtimeFileDigest(payload) != composeDigest {
		return false, errors.New("restoreactivation: OpenTofu root has no recognized wrapper bound to the Compose payload")
	}
	file, diagnostics := hclsyntax.ParseConfig(config, "main.tf", hcl.InitialPos)
	if diagnostics.HasErrors() {
		return false, errors.New("restoreactivation: OpenTofu wrapper configuration is invalid")
	}
	body := file.Body.(*hclsyntax.Body)
	for _, resource := range body.Blocks {
		if resource.Type != "resource" || len(resource.Labels) != 2 || resource.Labels[0] != "terraform_data" || resource.Body.Attributes["triggers_replace"] == nil {
			continue
		}
		for _, provisioner := range resource.Body.Blocks {
			if provisioner.Type == "provisioner" && len(provisioner.Labels) == 1 && provisioner.Labels[0] == "local-exec" &&
				provisioner.Body.Attributes["when"] == nil && provisioner.Body.Attributes["command"] != nil {
				return false, nil
			}
		}
	}
	return false, errors.New("restoreactivation: OpenTofu root has no recognized Compose wrapper trigger")
}

// ReconcileRuntimeExecution derives execution only from configuration bytes
// the lifecycle caller has authenticated in the same retained checkpoint as
// the graph's state. It does not read live files or rewrite signed history.
func ReconcileRuntimeExecution(graph RuntimeRecoveryGraph, configurations map[string][]byte) (RuntimeRecoveryGraph, error) {
	if err := graph.validate(); err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	graph = cloneRuntimeRecoveryGraph(graph)
	for index := range graph.ComposeRuntimes {
		runtime := &graph.ComposeRuntimes[index]
		if runtime.StatePath == "" {
			continue
		}
		configPath := path.Join(path.Dir(runtime.StatePath), openTofuConfigFile)
		config, ok := configurations[configPath]
		if !ok || len(config) == 0 || len(config) > 1<<20 {
			return RuntimeRecoveryGraph{}, fmt.Errorf("restoreactivation: retained OpenTofu configuration is missing for project %q", runtime.Project)
		}
		native, err := nativeRuntimeConfiguration(config, runtime.Digest)
		if err != nil {
			return RuntimeRecoveryGraph{}, err
		}
		execution := ""
		if native {
			execution = nativeDockerExecution
		}
		digest := runtimeFileDigest(config)
		if runtime.RootConfigDigest != "" && (runtime.RootConfigDigest != digest || runtime.Execution != execution) {
			return RuntimeRecoveryGraph{}, errors.New("restoreactivation: retained configuration differs from signed execution")
		}
		runtime.Execution, runtime.RootConfigDigest = execution, digest
	}
	if err := graph.validate(); err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	return graph, nil
}

func validateRuntimeExecution(runtime ComposeRuntime, allowLegacyGraph bool) error {
	if runtime.Execution != "" && runtime.Execution != nativeDockerExecution {
		return errors.New("restoreactivation: runtime execution is unsupported")
	}
	if runtime.RootConfigDigest != "" || runtime.Execution != "" {
		if runtime.StatePath != openTofuStatePath(runtime.Path) || !digestPattern.MatchString(runtime.StateDigest) ||
			!digestPattern.MatchString(runtime.RootConfigDigest) {
			return errors.New("restoreactivation: runtime execution has no bound OpenTofu state and configuration")
		}
	}
	if !allowLegacyGraph && (runtime.StatePath != "" || runtime.StateDigest != "") && runtime.RootConfigDigest == "" {
		return errors.New("restoreactivation: legacy OpenTofu recovery lacks authenticated execution; reconstruct it from the signed checkpoint before mutation")
	}
	return nil
}

// openTofuStatePath is the state file of the OpenTofu root beside a runtime
// Compose file: <runtime>/opentofu/terraform.tfstate.
func openTofuStatePath(composePath string) string {
	return path.Join(path.Dir(composePath), openTofuRootDirName, openTofuStateFile)
}

func runtimeFileDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func sortVolumesByLiveName(volumes []Volume) {
	sort.Slice(volumes, func(left, right int) bool { return volumes[left].LiveName < volumes[right].LiveName })
}

func sortComposeRuntimes(runtimes []ComposeRuntime) {
	sort.Slice(runtimes, func(left, right int) bool { return runtimes[left].Project < runtimes[right].Project })
}

func cloneRuntimeRecoveryGraph(graph RuntimeRecoveryGraph) RuntimeRecoveryGraph {
	graph.ComposeRuntimes = cloneComposeRuntimes(graph.ComposeRuntimes)
	graph.Volumes = append([]string(nil), graph.Volumes...)
	graph.VolumeDetails = append([]Volume(nil), graph.VolumeDetails...)
	graph.OwnApplicationVolumes = append([]string(nil), graph.OwnApplicationVolumes...)
	return graph
}

// SnapshotPolicyDigest is the digest of the backup policy that snapshots and
// restores of this home carry.
func (graph RuntimeRecoveryGraph) SnapshotPolicyDigest() string {
	if graph.BackupPolicyDigest != "" {
		return graph.BackupPolicyDigest
	}
	return graph.CorePolicyDigest
}

// ownApplicationPolicy reads what own applications add to the core policy of
// the verified manifest. It returns nothing when they add nothing.
func ownApplicationPolicy(workspaceRoot string, core generationartifact.RenderedArtifact) (string, []string) {
	rendered, err := os.ReadFile(filepath.Join(workspaceRoot, filepath.FromSlash(core.Path))) // #nosec G304 -- The verified manifest names the path, and its digest is checked next.
	if err != nil || runtimeFileDigest(rendered) != core.SHA256 {
		return "", nil
	}
	return backuplifecycle.OwnApplicationPolicyExtension(workspaceRoot, rendered)
}

// Validate checks the closed, portable shape and internal bindings of a
// graph. It validates graph data only; it does not re-resolve CUE or authorize
// a mutation.
func (graph RuntimeRecoveryGraph) Validate() error {
	return graph.validate()
}

func (graph RuntimeRecoveryGraph) validate() error {
	if graph.APIVersion != RuntimeRecoveryGraphAPIVersion || graph.Kind != RuntimeRecoveryGraphKind {
		return errors.New("restoreactivation: runtime recovery graph has an unsupported contract identity")
	}
	if !activationOperationPattern.MatchString(graph.OperationID) {
		return errors.New("restoreactivation: runtime recovery graph operation ID is invalid")
	}
	openTofu := graph.RenderTarget != ""
	if openTofu && graph.RenderTarget != renderTargetOpenTofu && graph.RenderTarget != renderTargetTerramate {
		return errors.New("restoreactivation: runtime recovery graph render target is unsupported")
	}
	coreSource, knownCore := coreBackupSourceForProject(graph.ComposeProject)
	if !knownCore {
		return errors.New("restoreactivation: runtime recovery graph core Compose project owns no local backup source")
	}
	if openTofu && graph.ComposePath != path.Join(coreSource.runtimeDir, "compose.yaml") {
		return errors.New("restoreactivation: runtime recovery graph OpenTofu Core Compose is not the runtime Compose file")
	}
	if err := validateGraphPlanBinding(graph.PlanBinding); err != nil {
		return err
	}
	if graph.PlanHash != graph.PlanBinding.PlanHash || !digestPattern.MatchString(graph.PlanHash) ||
		!digestPattern.MatchString(graph.ManifestHash) || !digestPattern.MatchString(graph.ManagedVolumeSetHash) {
		return errors.New("restoreactivation: runtime recovery graph provenance hashes are invalid")
	}
	if !portableNamePattern.MatchString(graph.StackID) || !portableNamePattern.MatchString(graph.ComposeProject) {
		return errors.New("restoreactivation: runtime recovery graph identity is invalid")
	}
	if err := validateGraphPath(graph.ComposePath, "Compose artifact"); err != nil {
		return err
	}
	if !digestPattern.MatchString(graph.ComposeDigest) {
		return errors.New("restoreactivation: runtime recovery graph Compose digest is invalid")
	}
	if !validGraphArtifactID(graph.CorePolicyArtifactID) {
		return errors.New("restoreactivation: runtime recovery graph source-policy artifact ID is absent")
	}
	if err := validateGraphPath(graph.CorePolicyPath, "source-policy artifact"); err != nil {
		return err
	}
	if graph.CorePolicyPath == graph.ComposePath {
		return errors.New("restoreactivation: runtime recovery graph source-policy path collides with Compose")
	}
	if !digestPattern.MatchString(graph.CorePolicyDigest) {
		return errors.New("restoreactivation: runtime recovery graph source-policy digest is invalid")
	}
	if (graph.BackupPolicyDigest == "") != (len(graph.OwnApplicationVolumes) == 0) ||
		(graph.BackupPolicyDigest != "" && (!digestPattern.MatchString(graph.BackupPolicyDigest) || graph.BackupPolicyDigest == graph.CorePolicyDigest)) {
		return errors.New("restoreactivation: runtime recovery graph own-application policy is incomplete")
	}
	for index, name := range graph.OwnApplicationVolumes {
		if !portableNamePattern.MatchString(name) || (index > 0 && name <= graph.OwnApplicationVolumes[index-1]) ||
			slices.Contains(graph.Volumes, name) || name == graph.StagingVolume {
			return errors.New("restoreactivation: runtime recovery graph own-application volumes are not a separate canonical set")
		}
	}
	if err := validateKopiaHelperImage(graph.KopiaHelperImage); err != nil {
		return err
	}
	if !portableNamePattern.MatchString(graph.StagingVolume) ||
		!strings.HasPrefix(graph.StagingVolume, graph.ComposeProject+"_") ||
		graph.StagingRoot != "/restore-staging" {
		return errors.New("restoreactivation: runtime recovery graph staging authority is invalid")
	}
	if len(graph.ComposeRuntimes) == 0 {
		return errors.New("restoreactivation: runtime recovery graph has no Compose runtime")
	}
	runtimeProjects := make(map[string]struct{}, len(graph.ComposeRuntimes))
	runtimePaths := make(map[string]struct{}, len(graph.ComposeRuntimes)*2)
	var previousProject string
	coreFound := false
	for index, runtime := range graph.ComposeRuntimes {
		if !portableNamePattern.MatchString(runtime.Project) || runtime.Project == "" {
			return fmt.Errorf("restoreactivation: runtime recovery graph Compose project %d is invalid", index)
		}
		if index > 0 && runtime.Project <= previousProject {
			return errors.New("restoreactivation: runtime recovery graph Compose projects are not a unique canonical order")
		}
		previousProject = runtime.Project
		if _, duplicate := runtimeProjects[runtime.Project]; duplicate {
			return errors.New("restoreactivation: runtime recovery graph contains a duplicate Compose project")
		}
		runtimeProjects[runtime.Project] = struct{}{}
		if err := validateGraphPath(runtime.Path, "Compose runtime"); err != nil {
			return err
		}
		if runtime.Path == graph.CorePolicyPath {
			return errors.New("restoreactivation: runtime recovery graph Compose path collides with source policy")
		}
		if !digestPattern.MatchString(runtime.Digest) {
			return errors.New("restoreactivation: runtime recovery graph Compose runtime digest is invalid")
		}
		if _, duplicate := runtimePaths[runtime.Path]; duplicate {
			return errors.New("restoreactivation: runtime recovery graph contains a duplicate runtime path")
		}
		runtimePaths[runtime.Path] = struct{}{}
		if (runtime.EnvironmentPath == "") != (runtime.EnvironmentDigest == "") {
			return errors.New("restoreactivation: runtime recovery graph environment identity is incomplete")
		}
		if runtime.EnvironmentPath != "" {
			if err := validateGraphPath(runtime.EnvironmentPath, "Compose environment"); err != nil {
				return err
			}
			if runtime.EnvironmentPath == graph.CorePolicyPath {
				return errors.New("restoreactivation: runtime recovery graph environment path collides with source policy")
			}
			if !digestPattern.MatchString(runtime.EnvironmentDigest) {
				return errors.New("restoreactivation: runtime recovery graph environment digest is invalid")
			}
			if _, duplicate := runtimePaths[runtime.EnvironmentPath]; duplicate {
				return errors.New("restoreactivation: runtime recovery graph contains a duplicate environment path")
			}
			runtimePaths[runtime.EnvironmentPath] = struct{}{}
		}
		if openTofu {
			if err := validateRuntimeExecution(runtime, true); err != nil {
				return err
			}
			if runtime.Execution == nativeDockerExecution && runtime.Path != path.Join(".stackkit/runtime/applications", runtime.Project, "compose.yaml") {
				return errors.New("restoreactivation: native execution is not a standalone workload root")
			}
			if runtime.StatePath != openTofuStatePath(runtime.Path) || !digestPattern.MatchString(runtime.StateDigest) {
				return errors.New("restoreactivation: runtime recovery graph OpenTofu state binding is invalid")
			}
			if _, duplicate := runtimePaths[runtime.StatePath]; duplicate {
				return errors.New("restoreactivation: runtime recovery graph contains a duplicate state path")
			}
			runtimePaths[runtime.StatePath] = struct{}{}
		} else if runtime.StatePath != "" || runtime.StateDigest != "" || runtime.Execution != "" || runtime.RootConfigDigest != "" {
			return errors.New("restoreactivation: runtime recovery graph binds OpenTofu state for the compose target")
		}
		if runtime.Project == graph.ComposeProject {
			if coreFound || runtime.Path != graph.ComposePath || runtime.Digest != graph.ComposeDigest ||
				runtime.EnvironmentPath != "" || runtime.EnvironmentDigest != "" || len(runtime.Readiness) != 0 || runtime.Execution != "" {
				return errors.New("restoreactivation: runtime recovery graph core Compose binding is ambiguous")
			}
			coreFound = true
		}
		var previousComponent string
		for readinessIndex, component := range runtime.Readiness {
			if !portableNamePattern.MatchString(component.ComponentRef) ||
				(readinessIndex > 0 && component.ComponentRef <= previousComponent) ||
				(component.Lifecycle != "daemon" && component.Lifecycle != "one-shot") ||
				(component.HealthFailure != "blocking" && component.HealthFailure != "degraded") {
				return errors.New("restoreactivation: runtime recovery graph readiness is invalid")
			}
			previousComponent = component.ComponentRef
		}
	}
	if !coreFound {
		return errors.New("restoreactivation: runtime recovery graph core Compose runtime is absent")
	}
	if len(graph.Volumes) == 0 || len(graph.VolumeDetails) != len(graph.Volumes) {
		return errors.New("restoreactivation: runtime recovery graph volume set is incomplete")
	}
	previousLive := ""
	seenLive := make(map[string]struct{}, len(graph.Volumes))
	allLiveNames := make(map[string]struct{}, len(graph.Volumes))
	for _, liveName := range graph.Volumes {
		allLiveNames[liveName] = struct{}{}
	}
	seenRollback := make(map[string]struct{}, len(graph.VolumeDetails))
	for index, liveName := range graph.Volumes {
		if !portableNamePattern.MatchString(liveName) || (index > 0 && liveName <= previousLive) {
			return errors.New("restoreactivation: runtime recovery graph live volumes are not a canonical portable set")
		}
		previousLive = liveName
		if _, duplicate := seenLive[liveName]; duplicate {
			return errors.New("restoreactivation: runtime recovery graph contains a duplicate live volume")
		}
		seenLive[liveName] = struct{}{}
		if liveName == graph.StagingVolume {
			return errors.New("restoreactivation: runtime recovery graph staging volume collides with a live volume")
		}
		volume := graph.VolumeDetails[index]
		if volume.LiveName != liveName || volume.StagingPath != "" ||
			!portableNamePattern.MatchString(volume.ComponentRef) ||
			!portableNamePattern.MatchString(volume.LogicalName) ||
			!portableNamePattern.MatchString(volume.ComposeProject) ||
			volume.LiveName != volume.ComposeProject+"_"+volume.LogicalName {
			return errors.New("restoreactivation: runtime recovery graph volume identity is invalid")
		}
		if _, knownProject := runtimeProjects[volume.ComposeProject]; !knownProject {
			return errors.New("restoreactivation: runtime recovery graph volume has no bound Compose project")
		}
		expectedRollback := liveName + "-rollback-" + rollbackSuffixForOperation(graph.OperationID)
		if volume.RollbackName != expectedRollback {
			return errors.New("restoreactivation: runtime recovery graph rollback volume is not operation-derived")
		}
		if _, liveCollision := allLiveNames[volume.RollbackName]; liveCollision {
			return errors.New("restoreactivation: runtime recovery graph rollback volume collides with a live volume")
		}
		if _, duplicate := seenRollback[volume.RollbackName]; duplicate || volume.RollbackName == graph.StagingVolume {
			return errors.New("restoreactivation: runtime recovery graph rollback volume collides with governed volumes")
		}
		seenRollback[volume.RollbackName] = struct{}{}
	}
	setHash, err := resolvedplan.CanonicalSHA256(graph.Volumes)
	if err != nil || setHash != graph.ManagedVolumeSetHash {
		return errors.New("restoreactivation: runtime recovery graph managed volume set hash is invalid")
	}
	return nil
}

func validateGraphPlanBinding(binding generationartifact.PlanBinding) error {
	for _, value := range []string{binding.PlanHash, binding.SpecHash, binding.InventoryHash, binding.DefinitionHash, binding.Authority.CatalogHash} {
		if !digestPattern.MatchString(value) {
			return errors.New("restoreactivation: runtime recovery graph plan binding hash is invalid")
		}
	}
	if binding.CompilerVersion != strings.TrimSpace(binding.CompilerVersion) ||
		binding.Renderer.ID != strings.TrimSpace(binding.Renderer.ID) ||
		binding.Renderer.Version != strings.TrimSpace(binding.Renderer.Version) ||
		strings.TrimSpace(binding.CompilerVersion) == "" || strings.TrimSpace(binding.Renderer.ID) == "" || strings.TrimSpace(binding.Renderer.Version) == "" {
		return errors.New("restoreactivation: runtime recovery graph plan binding identity is incomplete")
	}
	// Semantic class/document/issuer policy belongs to generationartifact's
	// VerifiedPlan/ArtifactManifest validation. A parsed recovery graph is
	// historical derived custody data, so it only checks the provenance shape
	// here and never creates a second authority policy.
	authority := binding.Authority
	if authority.Class != strings.TrimSpace(authority.Class) || strings.TrimSpace(authority.Class) == "" ||
		authority.Document != strings.TrimSpace(authority.Document) || strings.TrimSpace(authority.Document) == "" ||
		authority.Issuer != strings.TrimSpace(authority.Issuer) || strings.TrimSpace(authority.Issuer) == "" {
		return errors.New("restoreactivation: runtime recovery graph plan authority identity is incomplete")
	}
	if authority.AuthorityFingerprint != "" && !digestPattern.MatchString(authority.AuthorityFingerprint) {
		return errors.New("restoreactivation: runtime recovery graph plan authority fingerprint is invalid")
	}
	return nil
}

func validateGraphPath(value, identity string) error {
	canonical, err := confinedfs.ValidatePortablePath(value)
	if err != nil || canonical != value {
		return fmt.Errorf("restoreactivation: runtime recovery graph %s path is not portable", identity)
	}
	return nil
}

func validateKopiaHelperImage(value string) error {
	parts := strings.Split(value, "@")
	if len(parts) != 2 || parts[0] != strings.TrimSpace(parts[0]) || strings.TrimSpace(parts[0]) == "" ||
		strings.IndexFunc(parts[0], func(r rune) bool { return r < 0x20 || r == 0x7f || r == ' ' || r == '\t' }) >= 0 ||
		!digestPattern.MatchString(parts[1]) {
		return errors.New("restoreactivation: runtime recovery graph Kopia helper image is not digest pinned")
	}
	return nil
}

func validGraphArtifactID(value string) bool {
	return len(value) <= 256 && value != "" && value == strings.TrimSpace(value) &&
		strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

func rollbackSuffixForOperation(operationID string) string {
	sum := sha256.Sum256([]byte(operationID))
	return hex.EncodeToString(sum[:8])
}

// ParseRuntimeRecoveryGraph accepts only the exact canonical JSON emitted by
// MarshalCanonical and never turns the result into a verified plan.
func ParseRuntimeRecoveryGraph(data []byte) (RuntimeRecoveryGraph, error) {
	var graph RuntimeRecoveryGraph
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&graph); err != nil {
		return RuntimeRecoveryGraph{}, fmt.Errorf("restoreactivation: decode runtime recovery graph: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return RuntimeRecoveryGraph{}, errors.New("restoreactivation: runtime recovery graph contains multiple JSON values")
	} else if !errors.Is(err, io.EOF) {
		return RuntimeRecoveryGraph{}, fmt.Errorf("restoreactivation: runtime recovery graph has invalid trailing data: %w", err)
	}
	if err := graph.validate(); err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	canonical, err := graph.MarshalCanonical()
	if err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	if !bytes.Equal(canonical, data) {
		return RuntimeRecoveryGraph{}, errors.New("restoreactivation: runtime recovery graph is not byte-for-byte canonical JSON")
	}
	return cloneRuntimeRecoveryGraph(graph), nil
}

// MarshalCanonical emits the one stable JSON representation used by signed
// recovery custody. It does not add CUE or runtime authorization semantics.
func (graph RuntimeRecoveryGraph) MarshalCanonical() ([]byte, error) {
	if err := graph.validate(); err != nil {
		return nil, err
	}
	return resolvedplan.CanonicalJSON(graph)
}
