package nativehost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

type standaloneComposeRemovalObservation struct {
	Project         string                                      `json:"project"`
	WorkingDir      string                                      `json:"workingDir"`
	DataDisposition string                                      `json:"dataDisposition"`
	Containers      []standaloneComposeRemovalContainerEvidence `json:"containers"`
	Volumes         []standaloneComposeRemovalVolumeEvidence    `json:"volumes"`
}

type standaloneComposeRemovalContainerEvidence struct {
	Service     string `json:"service"`
	ContainerID string `json:"containerId,omitempty"`
	State       string `json:"state"`
}

type standaloneComposeRemovalVolumeEvidence struct {
	Key    string `json:"key"`
	Name   string `json:"name,omitempty"`
	State  string `json:"state"`
	Driver string `json:"driver,omitempty"`
}

func mountedMatchesCustody(mounted map[string]dockerVolumeInspect, custody standaloneComposeVolumeCustody) error {
	byKey := map[string]standaloneComposeVolumeCustodyEntry{}
	for _, entry := range custody.Volumes {
		byKey[entry.Key] = entry
	}
	for key, inspected := range mounted {
		entry, ok := byKey[key]
		if !ok || !volumeObservationMatchesCustody(inspected, entry) {
			return errors.New("surviving container mounts differ from admitted volume custody")
		}
	}
	return nil
}

func volumeObservationMatchesCustody(inspected dockerVolumeInspect, entry standaloneComposeVolumeCustodyEntry) bool {
	return inspected.Name == entry.Name && inspected.Driver == entry.Driver &&
		inspected.CreatedAt == entry.CreatedAt && inspected.Mountpoint == entry.Mountpoint &&
		inspected.Scope == entry.Scope && maps.Equal(normalizedVolumeOptions(inspected.Options), normalizedVolumeOptions(entry.Options)) &&
		inspected.Labels[composeProjectLabel] != "" && inspected.Labels[composeVolumeLabel] == entry.Key
}

func normalizedVolumeOptions(values map[string]string) map[string]string {
	if len(values) == 0 {
		return map[string]string{}
	}
	return values
}

func (r standaloneComposeRemover) inspectCustodyIdentities(
	ctx context.Context,
	project standaloneComposeProject,
	custody standaloneComposeVolumeCustody,
	allowAbsent bool,
) (map[string]dockerVolumeInspect, error) {
	found := map[string]dockerVolumeInspect{}
	for _, entry := range custody.Volumes {
		inspected, err := r.inspectVolume(ctx, entry.Name)
		if err != nil {
			present, presentErr := r.volumeNamePresent(ctx, entry.Name)
			if presentErr != nil {
				return nil, fmt.Errorf("observe admitted standalone Compose volume %q: %w", entry.Key, presentErr)
			}
			if !present && allowAbsent {
				// Keep the original identity in the admitted set so a volume
				// reappearing later is checked before deletion and final proof.
				found[entry.Key] = dockerVolumeInspect{
					Name: entry.Name, Driver: entry.Driver, CreatedAt: entry.CreatedAt,
					Mountpoint: entry.Mountpoint, Scope: entry.Scope, Options: entry.Options,
					Labels: map[string]string{composeProjectLabel: project.name, composeVolumeLabel: entry.Key},
				}
				continue
			}
			if !present {
				return nil, fmt.Errorf("admitted standalone Compose volume %q is absent", entry.Key)
			}
			return nil, fmt.Errorf("inspect admitted standalone Compose volume %q: %w", entry.Key, err)
		}
		if err := verifyAdmittedLocalVolume(project, entry.Key, inspected); err != nil {
			return nil, err
		}
		if !volumeObservationMatchesCustody(inspected, entry) {
			return nil, errors.New("standalone Compose volume identity differs from admitted custody")
		}
		found[entry.Key] = inspected
	}
	return found, nil
}

func (r standaloneComposeRemover) observeAdmittedVolumes(
	ctx context.Context,
	project standaloneComposeProject,
	admitted map[string]dockerVolumeInspect,
	disposition string,
) (map[string]dockerVolumeInspect, error) {
	allowAbsent := disposition == workloadremoval.DataDispositionDelete
	found := map[string]dockerVolumeInspect{}
	keys := make([]string, 0, len(admitted))
	for key := range admitted {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		expected := admitted[key]
		inspected, err := r.inspectVolume(ctx, expected.Name)
		if err != nil {
			present, presentErr := r.volumeNamePresent(ctx, expected.Name)
			if presentErr != nil {
				return nil, fmt.Errorf("observe standalone Compose volume %q: %w", key, presentErr)
			}
			if present {
				return nil, fmt.Errorf("inspect standalone Compose volume %q: %w", key, err)
			}
			if !allowAbsent {
				return nil, fmt.Errorf("admitted standalone Compose volume %q is absent", key)
			}
			continue
		}
		if err := verifyAdmittedLocalVolume(project, key, inspected); err != nil {
			return nil, err
		}
		if inspected.Name != expected.Name || inspected.Driver != expected.Driver ||
			inspected.CreatedAt != expected.CreatedAt || inspected.Mountpoint != expected.Mountpoint ||
			inspected.Scope != expected.Scope || !maps.Equal(normalizedVolumeOptions(inspected.Options), normalizedVolumeOptions(expected.Options)) {
			return nil, errors.New("standalone Compose volume identity changed after admission")
		}
		found[key] = inspected
	}
	return found, nil
}

func observeStandaloneComposeRemoval(
	project standaloneComposeProject,
	disposition string,
	statuses map[string]standaloneComposePS,
	owned []standaloneComposeOwnedVolume,
	hostPaths []standaloneComposeOwnedVolume,
	volumes map[string]dockerVolumeInspect,
) (standaloneComposeRemovalObservation, error) {
	observation := standaloneComposeRemovalObservation{
		Project: project.name, WorkingDir: project.directory, DataDisposition: disposition,
	}
	for _, component := range project.bundle.Components {
		entry := standaloneComposeRemovalContainerEvidence{Service: component.ID, State: "absent"}
		if status, exists := statuses[component.ID]; exists {
			entry.ContainerID = strings.TrimPrefix(strings.TrimSpace(status.ID), "sha256:")
			entry.State = strings.TrimSpace(status.State)
			if entry.State == "" {
				entry.State = "present"
			}
		}
		observation.Containers = append(observation.Containers, entry)
	}
	sort.Slice(observation.Containers, func(i, j int) bool {
		return observation.Containers[i].Service < observation.Containers[j].Service
	})
	for _, volume := range owned {
		entry := standaloneComposeRemovalVolumeEvidence{Key: volume.Key, State: "absent"}
		if inspected, exists := volumes[volume.Key]; exists {
			entry.Name = inspected.Name
			entry.Driver = inspected.Driver
			entry.State = "present"
		}
		observation.Volumes = append(observation.Volumes, entry)
	}
	for _, volume := range hostPaths {
		observation.Volumes = append(observation.Volumes, standaloneComposeRemovalVolumeEvidence{
			Key: volume.Key, State: "host-path-retained",
		})
	}
	sort.Slice(observation.Volumes, func(i, j int) bool {
		return observation.Volumes[i].Key < observation.Volumes[j].Key
	})
	if len(statuses) != 0 {
		return standaloneComposeRemovalObservation{}, errors.New("standalone Compose removal observation still contains workload containers")
	}
	switch disposition {
	case workloadremoval.DataDispositionRetain:
		for _, volume := range owned {
			if _, exists := volumes[volume.Key]; !exists {
				return standaloneComposeRemovalObservation{}, errors.New("standalone Compose retain-data removal could not observe the declared data volumes")
			}
		}
	case workloadremoval.DataDispositionDelete:
		for _, volume := range owned {
			if _, exists := volumes[volume.Key]; exists {
				return standaloneComposeRemovalObservation{}, errors.New("standalone Compose delete-data removal did not prove owned volumes are absent")
			}
		}
	default:
		return standaloneComposeRemovalObservation{}, errors.New("standalone Compose removal observation has no data disposition")
	}
	return observation, nil
}
