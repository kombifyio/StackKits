package restoreactivation

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	renderTargetCompose     = "compose"
	renderTargetOpenTofu    = "opentofu"
	renderTargetTerramate   = "terramate"
	openTofuRootDirName     = "opentofu"
	openTofuConfigFile      = "main.tf"
	openTofuStateFile       = "terraform.tfstate"
	terramateStackFile      = "stack.tm.hcl"
	restoreResultAPIVersion = "stackkit.local-backup-restore-result/v1"
	restoreRecoveryAPI      = "stackkit.local-backup-restore-recovery-anchor/v1"
	repositoryRestoreAPI    = "stackkit.local-backup-repository-restore/v1"
	restoreVerificationAPI  = "stackkit.local-backup-restore-verification/v1"
)

// ErrCoreBackupSourceAbsent reports a verified plan whose kit core declares no
// local Kopia backup source this package can restore. It fails closed: such a
// kit (for example the Coolify Cloud core, whose recovery is the offsite
// backup owner) has no staged restore, drill or activation here.
var ErrCoreBackupSourceAbsent = errors.New("restoreactivation: the kit core declares no local Kopia backup source")

// coreBackupSource is one kit core runtime that owns a local Kopia source
// policy. The Compose project comes from the governed source profile, so the
// restore authority and the backup runtime cannot disagree about it.
type coreBackupSource struct {
	kitSlug          string
	moduleID         string
	composeOutputRef string
	policyOutputRef  string
	runtimeDir       string
}

var coreBackupSources = []coreBackupSource{{
	kitSlug: "basement-kit", moduleID: localbackuppolicy.CoreModuleRef,
	composeOutputRef: "platform/basement-core-lite/compose.yaml",
	policyOutputRef:  "home/backup/kopia-source-policy-lite.json",
	runtimeDir:       ".stackkit/runtime/basement-core",
}, {
	kitSlug: "cloud-kit", moduleID: localbackuppolicy.CloudCoreModuleRef,
	composeOutputRef: "platform/cloud-core-standalone/compose.yaml",
	policyOutputRef:  "cloud/backup/kopia-source-policy.json",
	runtimeDir:       ".stackkit/runtime/cloud-core-standalone",
}, {
	kitSlug: joinedCloudNodeScope, moduleID: localbackuppolicy.JoinedCloudCoreModuleRef,
	composeOutputRef: "platform/cloud-core-joined/compose.yaml",
	policyOutputRef:  "cloud/backup/kopia-source-policy-joined.json",
	runtimeDir:       ".stackkit/runtime/cloud-core-joined",
}}

func coreBackupSourceForModule(moduleID string) (coreBackupSource, bool) {
	for _, source := range coreBackupSources {
		if source.moduleID == moduleID {
			return source, true
		}
	}
	return coreBackupSource{}, false
}

// coreBackupSourceForProject returns the source that owns a core Compose
// project.
func coreBackupSourceForProject(project string) (coreBackupSource, bool) {
	for _, source := range coreBackupSources {
		if source.composeProject() == project {
			return source, true
		}
	}
	return coreBackupSource{}, false
}

func (source coreBackupSource) composeProject() string {
	return localbackuppolicy.Source{CoreModuleRef: source.moduleID}.ComposeProject()
}

// coreHoldsNoData is the joined Cloud core: it keeps no identity or other
// persistent state of its own, only the applications placed on its server do.
func (source coreBackupSource) coreHoldsNoData() bool {
	return source.moduleID == localbackuppolicy.JoinedCloudCoreModuleRef
}

var (
	activationOperationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	digestPattern              = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	portableNamePattern        = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	stagingLeafPattern         = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type planAuthority struct {
	renderTarget    string
	stackID         string
	composeProject  string
	coreRuntimeDir  string
	composeArtifact generationartifact.RenderedArtifact
	policyArtifact  generationartifact.RenderedArtifact
	kopiaImage      string
	stagingVolume   string
	stagingRoot     string
	volumes         []Volume
	liveNames       []string
}

func deriveAuthority(
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	restoreResult backuplifecycle.RestoreResult,
	operationID string,
) (Authority, error) {
	derived, err := deriveRuntimeRecoveryGraph(workspaceRoot, plan, manifest, operationID)
	if err != nil {
		return Authority{}, err
	}
	return BindRuntimeRecoveryGraph(derived.graph, restoreResult)
}

// BindRuntimeRecoveryGraph binds historical graph data to the exact staged
// restore result. The lifecycle owner must verify custody of both inputs before
// using the returned projection; this function grants no mutation permission.
func BindRuntimeRecoveryGraph(graph RuntimeRecoveryGraph, restoreResult backuplifecycle.RestoreResult) (Authority, error) {
	if err := graph.Validate(); err != nil {
		return Authority{}, err
	}
	if err := bindRestoreResult(graph, restoreResult); err != nil {
		return Authority{}, err
	}
	volumeDetails, volumes, volumeSetHash, err := stagedVolumeSet(graph, restoreResult)
	if err != nil {
		return Authority{}, err
	}
	for index := range volumeDetails {
		volumeDetails[index].StagingPath = path.Join(
			restoreResult.Request.StagingPath,
			volumeDetails[index].LiveName,
			"_data",
		)
	}
	return Authority{
		OperationID:          graph.OperationID,
		RenderTarget:         graph.RenderTarget,
		OwnerRef:             restoreResult.OwnerRef,
		RestoreResultID:      restoreResult.ID,
		PlanHash:             graph.PlanHash,
		ManifestHash:         graph.ManifestHash,
		ApplyResultHash:      restoreResult.AuthorizationLineage.ApplyResultHash,
		ManagedVolumeSetHash: volumeSetHash,
		StackID:              graph.StackID,
		ComposeProject:       graph.ComposeProject,
		ComposePath:          graph.ComposePath,
		ComposeDigest:        graph.ComposeDigest,
		ComposeRuntimes:      cloneComposeRuntimes(graph.ComposeRuntimes),
		KopiaHelperImage:     graph.KopiaHelperImage,
		StagingVolume:        graph.StagingVolume,
		StagingPath:          restoreResult.Request.StagingPath,
		Volumes:              volumes,
		VolumeDetails:        volumeDetails,
	}, nil
}

// stagedVolumeSet narrows the complete runtime graph to the volumes the
// restore result actually staged. A class-based snapshot captures only the
// classes its coverage selects: under the default content coverage a Photos
// library (class photos) is never captured, so it is never staged and must
// stay live instead of failing activation. A whole-root snapshot (no class
// sources) stages the full graph. A staged source outside the graph fails
// closed, so a non-empty source list always selects at least one volume.
// Staged data of own applications stays unused: it is no part of the kit. The
// set hash covers exactly the activated volumes, as the selected-workload
// authority does.
func stagedVolumeSet(graph RuntimeRecoveryGraph, result backuplifecycle.RestoreResult) ([]Volume, []string, string, error) {
	sources := result.Request.SnapshotRequest.Sources
	if len(sources) == 0 {
		return append([]Volume(nil), graph.VolumeDetails...), append([]string(nil), graph.Volumes...), graph.ManagedVolumeSetHash, nil
	}
	staged := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if !slices.Contains(graph.OwnApplicationVolumes, source.VolumeName) {
			staged[source.VolumeName] = struct{}{}
		}
	}
	if len(staged) == 0 {
		return nil, nil, "", errors.New("restoreactivation: restore result staged only own applications, which this activation leaves as they are")
	}
	selected := make([]Volume, 0, len(graph.VolumeDetails))
	for _, volume := range graph.VolumeDetails {
		if _, ok := staged[volume.LiveName]; ok {
			selected = append(selected, volume)
			delete(staged, volume.LiveName)
		}
	}
	if len(staged) != 0 {
		return nil, nil, "", errors.New("restoreactivation: restore result staged a volume outside the runtime recovery graph")
	}
	names := make([]string, len(selected))
	for index := range selected {
		names[index] = selected[index].LiveName
	}
	if len(selected) == len(graph.VolumeDetails) {
		return selected, names, graph.ManagedVolumeSetHash, nil
	}
	hash, err := resolvedplan.CanonicalSHA256(names)
	if err != nil {
		return nil, nil, "", fmt.Errorf("restoreactivation: hash staged volume set: %w", err)
	}
	return selected, names, hash, nil
}

func bindRestoreResult(
	graph RuntimeRecoveryGraph,
	result backuplifecycle.RestoreResult,
) error {
	binding, manifestHash := graph.PlanBinding, graph.ManifestHash
	if result.APIVersion != restoreResultAPIVersion ||
		result.RecoveryAnchor.APIVersion != restoreRecoveryAPI ||
		result.Receipt.APIVersion != repositoryRestoreAPI ||
		result.Verification.APIVersion != restoreVerificationAPI ||
		!digestPattern.MatchString(result.ID) || result.OwnerRef == "" ||
		!activationOperationPattern.MatchString(result.OperationID) ||
		result.AuthorizationLineage.Binding != binding ||
		result.AuthorizationLineage.ManifestHash != manifestHash ||
		!digestPattern.MatchString(result.AuthorizationLineage.ApplyResultHash) {
		return errors.New("restoreactivation: restore result does not bind the current verified plan, manifest, and Apply result")
	}
	if result.Request.OwnerRef != result.OwnerRef ||
		result.Request.AuthorityRef != result.AuthorityRef ||
		result.Request.OperationID != result.OperationID ||
		result.Request.AuthorizationLineage != result.AuthorizationLineage ||
		result.RecoveryAnchor.OwnerRef != result.OwnerRef ||
		result.RecoveryAnchor.AuthorityRef != result.AuthorityRef ||
		result.RecoveryAnchor.OperationID != result.OperationID ||
		result.Receipt.OperationID != result.OperationID ||
		result.Receipt.SnapshotID != result.Request.SnapshotReceipt.SnapshotID ||
		result.Request.StagingPath != result.Receipt.StagingPath ||
		result.Request.StagingPath != result.RecoveryAnchor.StagingPath ||
		result.Verification.OwnerRef != result.OwnerRef ||
		result.Verification.PlanHash != binding.PlanHash ||
		!result.Verification.ServicesVerified ||
		!result.Receipt.RepositoryContentVerified {
		return errors.New("restoreactivation: restore result lacks one exact repository-verified staging result")
	}
	expectedPrefix := graph.StagingRoot + "/"
	stagingLeaf := strings.TrimPrefix(result.Request.StagingPath, expectedPrefix)
	if !strings.HasPrefix(result.Request.StagingPath, expectedPrefix) || !stagingLeafPattern.MatchString(stagingLeaf) {
		return errors.New("restoreactivation: restore staging path is not the governed content-addressed path")
	}
	expectedLeaf := sha256.Sum256([]byte(result.OperationID))
	if stagingLeaf != hex.EncodeToString(expectedLeaf[:]) {
		return errors.New("restoreactivation: restore staging path does not derive from the signed restore operation")
	}
	if result.Request.PolicyArtifactDigest != graph.SnapshotPolicyDigest() ||
		result.Request.PolicyArtifactDigest != result.RecoveryAnchor.PolicyArtifactDigest {
		return errors.New("restoreactivation: restore result policy binding is incomplete")
	}
	return nil
}

func object(parent map[string]any, key string) (map[string]any, error) {
	value, ok := parent[key].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is not an object", key)
	}
	return value, nil
}

func array(parent map[string]any, key string) ([]any, error) {
	value, ok := parent[key].([]any)
	if !ok {
		return nil, fmt.Errorf("%s is not an array", key)
	}
	return value, nil
}

func stringArray(parent map[string]any, key string) ([]string, error) {
	values, err := array(parent, key)
	if err != nil {
		return nil, err
	}
	result := make([]string, len(values))
	for index, value := range values {
		item, ok := value.(string)
		if !ok || item == "" {
			return nil, fmt.Errorf("%s[%d] is not a non-empty string", key, index)
		}
		result[index] = item
	}
	return result, nil
}

func text(parent map[string]any, key string) string {
	value, _ := parent[key].(string)
	return value
}
