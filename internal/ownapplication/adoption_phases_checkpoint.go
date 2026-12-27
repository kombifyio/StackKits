package ownapplication

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

func checkpointRetainedVolumeNotice(checkpoint AdoptionCheckpoint) string {
	origs := checkpoint.originals()
	if len(origs) <= 1 {
		vol := checkpoint.DataVolume
		if vol == "" && len(origs) == 1 {
			vol = origs[0].DataVolume
		}
		return "its named volume " + vol + " is retained"
	}
	var vols []string
	for _, orig := range origs {
		if orig.DataVolume != "" {
			vols = append(vols, orig.DataVolume)
		}
	}
	switch len(vols) {
	case 0:
		return "its named volumes are retained"
	case 1:
		return "its named volume " + vols[0] + " is retained"
	default:
		return "its named volumes (" + strings.Join(vols, ", ") + ") are retained"
	}
}

func checkpointDataSourceNotice(checkpoint AdoptionCheckpoint) string {
	origs := checkpoint.originals()
	if len(origs) <= 1 {
		src := checkpoint.DataSource
		if src == "" && len(origs) == 1 {
			src = origs[0].DataSource
		}
		return "The original container is removed. Its data source (" + src + ") is kept; delete it yourself when you no longer need it."
	}
	var srcs []string
	for _, orig := range origs {
		if orig.DataSource != "" {
			srcs = append(srcs, orig.DataSource)
		}
	}
	if len(srcs) == 0 {
		return "The original containers are removed. Their data sources are kept; delete them yourself when you no longer need them."
	}
	return "The original containers are removed. Their data sources (" + strings.Join(srcs, ", ") + ") are kept; delete them yourself when you no longer need them."
}

func emptyAdoptionResult(phase string) AdoptionResult {
	return AdoptionResult{APIVersion: AdoptionResultVersion, Phase: phase, Rows: []AdoptionRow{}, HiddenKeys: []string{}, SecretKeys: []string{}, PublishedPorts: []contract.PublishedPort{}}
}

func checkpointForContainer(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (AdoptionCheckpoint, error) {
	if req.Name != "" {
		checkpoint, found, err := loadCheckpoint(workspace, req.Name)
		if err != nil {
			return checkpoint, err
		}
		if !found {
			return checkpoint, errors.New("no adoption is recorded for this name")
		}
		if req.Container != "" && !matchesCheckpointContainer(ctx, docker, req.Container, checkpoint) {
			return checkpoint, errors.New("the container differs from the recorded adoption")
		}
		return checkpoint, nil
	}
	checkpoints, err := listCheckpoints(workspace)
	if err != nil {
		return AdoptionCheckpoint{}, err
	}
	for _, checkpoint := range checkpoints {
		if matchesCheckpointContainer(ctx, docker, req.Container, checkpoint) {
			return checkpoint, nil
		}
	}
	return AdoptionCheckpoint{}, errors.New("no adoption is recorded for this container; pass --name")
}

func matchesCheckpointContainer(ctx context.Context, docker nativehost.OwnAdoptionDocker, ref string, checkpoint AdoptionCheckpoint) bool {
	if matchesContainer(ctx, docker, ref, checkpoint.ContainerID) {
		return true
	}
	for _, orig := range checkpoint.OriginalContainers {
		if matchesContainer(ctx, docker, ref, orig.ContainerID) {
			return true
		}
	}
	return false
}

func originalsState(ctx context.Context, docker nativehost.OwnAdoptionDocker, checkpoint AdoptionCheckpoint) string {
	origs := checkpoint.originals()
	if len(origs) == 1 {
		return originalState(ctx, docker, origs[0].ContainerID)
	}
	states := make([]string, 0, len(origs))
	uniform := ""
	allSame := true
	for i, orig := range origs {
		st := originalState(ctx, docker, orig.ContainerID)
		if i == 0 {
			uniform = st
		} else if st != uniform {
			allSame = false
		}
		label := orig.Service
		if label == "" {
			label = orig.ContainerID[:min(12, len(orig.ContainerID))]
		}
		states = append(states, label+":"+st)
	}
	if allSame {
		return uniform
	}
	return strings.Join(states, ", ")
}

// matchesContainer reports whether ref (ID, unique ID prefix or name) selects
// the recorded container. A released original no longer exists, so its full
// or prefix ID still matches without Docker.
func matchesContainer(ctx context.Context, docker nativehost.OwnAdoptionDocker, ref, id string) bool {
	if ref == id || (len(ref) >= 12 && strings.HasPrefix(id, ref)) {
		return true
	}
	raw, err := docker.InspectContainer(ctx, ref)
	if err != nil {
		return false
	}
	var containers []observedContainer
	return json.Unmarshal(raw, &containers) == nil && len(containers) == 1 && containers[0].ID == id
}

func originalState(ctx context.Context, docker nativehost.OwnAdoptionDocker, id string) string {
	raw, err := docker.InspectContainer(ctx, id)
	if err != nil {
		return "absent"
	}
	var containers []observedContainer
	if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 || containers[0].ID != id {
		return "unknown"
	}
	return containers[0].State.Status
}
