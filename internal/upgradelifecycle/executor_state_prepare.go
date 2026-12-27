package upgradelifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

type executorStatePayload struct {
	identity ExecutorStateBlob
	data     []byte
}

func prepareExecutorStateSnapshot(
	ownerRef string,
	release ExecutorStateRelease,
	input executorStateCaptureInput,
) (ExecutorStateSnapshot, []executorStatePayload, error) {
	if !executorStateOperationPattern.MatchString(input.OperationID) {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: operation ID must be 1-128 portable characters")
	}
	openTofu := executorStateTargetExecutesOpenTofu(input.GenerationTarget)
	if input.GenerationTarget != executorStateTargetCompose && !openTofu {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: unsupported_state_snapshot: only the Compose and OpenTofu executors are supported")
	}
	if openTofu != (len(input.RuntimeOpenTofu) > 0) ||
		(openTofu && (input.RuntimeCompose.ID != "" || input.RuntimeCompose.Path != "" || len(input.RuntimeCompose.Data) != 0)) {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: runtime custody differs from the generation target executor")
	}
	if err := validateExecutorStateRelease(release); err != nil {
		return ExecutorStateSnapshot{}, nil, err
	}
	if err := validateExecutorStateLineage(input.Lineage); err != nil {
		return ExecutorStateSnapshot{}, nil, err
	}
	profile, err := currentStateCoreProfileForCapture(input)
	if err != nil {
		return ExecutorStateSnapshot{}, nil, err
	}
	payloadInputs := []ExecutorStateBlobInput{input.Executable.Blob, input.StackSpec}
	if input.Executable.Server != nil {
		payloadInputs = append(payloadInputs, *input.Executable.Server)
	}
	if input.Inventory != nil {
		payloadInputs = append(payloadInputs, *input.Inventory)
	}
	payloadInputs = append(payloadInputs, input.Artifacts...)
	if openTofu {
		payloadInputs = append(payloadInputs, executorStateOpenTofuBlobInputs(input.RuntimeOpenTofu)...)
	} else {
		payloadInputs = append(payloadInputs, input.RuntimeCompose)
	}
	if len(payloadInputs) > defaultMaxFiles {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: recovery closure contains too many blobs")
	}
	payloads := make([]executorStatePayload, 0, len(payloadInputs))
	seenIDs := make(map[string]struct{}, len(payloadInputs))
	seenPaths := make(map[string]struct{}, len(payloadInputs))
	var totalBytes int64
	for _, candidate := range payloadInputs {
		payload, err := prepareExecutorStateBlob(candidate)
		if err != nil {
			return ExecutorStateSnapshot{}, nil, err
		}
		if _, duplicate := seenIDs[payload.identity.ID]; duplicate {
			return ExecutorStateSnapshot{}, nil, errors.New("executor state: duplicate blob ID")
		}
		seenIDs[payload.identity.ID] = struct{}{}
		pathKey := strings.ToLower(payload.identity.Path)
		for existing := range seenPaths {
			if executorStatePathsCollide(existing, pathKey) {
				return ExecutorStateSnapshot{}, nil, errors.New("executor state: case-folded blob path hierarchy collision")
			}
		}
		seenPaths[pathKey] = struct{}{}
		totalBytes += int64(len(payload.data))
		if totalBytes > defaultMaxExtractBytes {
			return ExecutorStateSnapshot{}, nil, errors.New("executor state: recovery closure exceeds the bounded byte budget")
		}
		payloads = append(payloads, payload)
	}
	executable := payloads[0].identity
	if executable.Path != executorStateExecutablePath(release.Platform) || executable.Mode != "0755" {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: recovery executable path or mode differs from its release platform")
	}
	stackSpec := payloads[1].identity
	index := 2
	var server *ExecutorStateBlob
	if input.Executable.Server != nil {
		value := payloads[index].identity
		if value.Path != executorStateServerExecutablePath(release.Platform) || value.Mode != "0755" {
			return ExecutorStateSnapshot{}, nil, errors.New("executor state: recovery stackkit-server path or mode differs from its release platform")
		}
		server = &value
		index++
	}
	var inventory *ExecutorStateBlob
	if input.Inventory != nil {
		value := payloads[index].identity
		inventory = &value
		index++
	}
	artifacts := make([]ExecutorStateBlob, len(input.Artifacts))
	for artifactIndex := range input.Artifacts {
		artifacts[artifactIndex] = payloads[index+artifactIndex].identity
	}
	if openTofu {
		roots, err := executorStateOpenTofuRootsFromPayloads(input.RuntimeOpenTofu, payloads, index+len(input.Artifacts))
		if err != nil {
			return ExecutorStateSnapshot{}, nil, err
		}
		if err := validateExecutorStateOpenTofuRoots(roots, artifacts, profile, true); err != nil {
			return ExecutorStateSnapshot{}, nil, err
		}
		if err := requireExecutorStatePolicyArtifact(artifacts, profile); err != nil {
			return ExecutorStateSnapshot{}, nil, err
		}
		sortExecutorStateArtifacts(artifacts)
		sort.Slice(roots, func(left, right int) bool { return roots[left].Root < roots[right].Root })
		return ExecutorStateSnapshot{
			APIVersion: ExecutorStateSnapshotAPIVersion,
			OwnerRef:   ownerRef, OperationID: input.OperationID,
			GenerationTarget: input.GenerationTarget, Release: release,
			CoreModuleRef:         strings.TrimSpace(input.CoreModuleRef),
			CoreComposeArtifactID: strings.TrimSpace(input.CoreComposeArtifactID),
			CorePolicyArtifactID:  strings.TrimSpace(input.CorePolicyArtifactID),
			Executable: ExecutorStateExecutable{
				Version: release.Version, Blob: executable, Server: server,
			},
			Lineage: input.Lineage, StackSpec: stackSpec, Inventory: inventory,
			Artifacts: artifacts, RuntimeOpenTofu: roots, OpenTofuLockVersion: 1,
			KopiaSnapshotAnchor: input.KopiaSnapshotAnchor,
		}, payloads, nil
	}
	runtimeCompose := payloads[len(payloads)-1].identity
	if runtimeCompose.Path != profile.RuntimeComposePath {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: runtime Compose path is not the governed Core runtime path")
	}
	sourceMatches := 0
	policyMatches := 0
	for _, artifact := range artifacts {
		if artifact.Path == profile.ComposeOutputRef &&
			(profile.ComposeArtifactID == "" || artifact.ID == profile.ComposeArtifactID) {
			sourceMatches++
			if artifact.SHA256 != runtimeCompose.SHA256 {
				return ExecutorStateSnapshot{}, nil, errors.New("executor state: runtime Compose differs from the governed generation artifact")
			}
		}
		if profile.PolicyArtifactID != "" && artifact.ID == profile.PolicyArtifactID {
			policyMatches++
		}
	}
	if sourceMatches != 1 {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: runtime Compose requires exactly one governed source artifact")
	}
	if profile.PolicyArtifactID != "" && policyMatches != 1 {
		return ExecutorStateSnapshot{}, nil, errors.New("executor state: selected Core source-policy artifact is missing or ambiguous")
	}
	sort.Slice(artifacts, func(left, right int) bool {
		if artifacts[left].ID == artifacts[right].ID {
			return artifacts[left].Path < artifacts[right].Path
		}
		return artifacts[left].ID < artifacts[right].ID
	})
	return ExecutorStateSnapshot{
		APIVersion: ExecutorStateSnapshotAPIVersion,
		OwnerRef:   ownerRef, OperationID: input.OperationID,
		GenerationTarget: input.GenerationTarget, Release: release,
		CoreModuleRef:         strings.TrimSpace(input.CoreModuleRef),
		CoreComposeArtifactID: strings.TrimSpace(input.CoreComposeArtifactID),
		CorePolicyArtifactID:  strings.TrimSpace(input.CorePolicyArtifactID),
		Executable: ExecutorStateExecutable{
			Version: release.Version, Blob: executable, Server: server,
		},
		Lineage: input.Lineage, StackSpec: stackSpec, Inventory: inventory,
		Artifacts: artifacts, RuntimeCompose: runtimeCompose,
		KopiaSnapshotAnchor: input.KopiaSnapshotAnchor,
	}, payloads, nil
}

func prepareExecutorStateBlob(input ExecutorStateBlobInput) (executorStatePayload, error) {
	if !executorStateIDPattern.MatchString(input.ID) {
		return executorStatePayload{}, errors.New("executor state: blob ID must be portable")
	}
	canonicalPath, err := confinedfs.ValidatePortablePath(filepathToSlash(input.Path))
	if err != nil {
		return executorStatePayload{}, fmt.Errorf("executor state: blob path: %w", err)
	}
	if !executorStateModePattern.MatchString(input.Mode) {
		return executorStatePayload{}, errors.New("executor state: blob mode must be a four-digit portable mode")
	}
	if (len(input.Data) == 0 && !executorStateStandaloneEnvironmentBlob(input.ID, canonicalPath, input.Mode)) || len(input.Data) > executorStateMaxBlobBytes {
		return executorStatePayload{}, errors.New("executor state: blob bytes must be non-empty and bounded")
	}
	sum := sha256.Sum256(input.Data)
	return executorStatePayload{
		identity: ExecutorStateBlob{
			ID: input.ID, Path: canonicalPath, Mode: input.Mode,
			SHA256: "sha256:" + hex.EncodeToString(sum[:]),
		},
		data: append([]byte(nil), input.Data...),
	}, nil
}

func executorStatePathsCollide(left, right string) bool {
	return left == right ||
		strings.HasPrefix(left, right+"/") ||
		strings.HasPrefix(right, left+"/")
}

func requireExecutorStatePolicyArtifact(artifacts []ExecutorStateBlob, profile CurrentStateCoreProfile) error {
	if profile.PolicyArtifactID == "" {
		return nil
	}
	matches := 0
	for _, artifact := range artifacts {
		if artifact.ID == profile.PolicyArtifactID {
			matches++
		}
	}
	if matches != 1 {
		return errors.New("executor state: selected Core source-policy artifact is missing or ambiguous")
	}
	return nil
}

func sortExecutorStateArtifacts(artifacts []ExecutorStateBlob) {
	sort.Slice(artifacts, func(left, right int) bool {
		if artifacts[left].ID == artifacts[right].ID {
			return artifacts[left].Path < artifacts[right].Path
		}
		return artifacts[left].ID < artifacts[right].ID
	})
}
