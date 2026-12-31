package nativehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

type standaloneComposeOwnedVolume struct {
	Key         string
	ComponentID string
	VolumeID    string
	Target      string
	HostPath    string
}

type dockerVolumeInspect struct {
	CreatedAt  string            `json:"CreatedAt"`
	Driver     string            `json:"Driver"`
	Labels     map[string]string `json:"Labels"`
	Mountpoint string            `json:"Mountpoint"`
	Name       string            `json:"Name"`
	Options    map[string]string `json:"Options"`
	Scope      string            `json:"Scope"`
}

func standaloneComposeVolumeDeclarations(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) (named []standaloneComposeOwnedVolume, hostPaths []standaloneComposeOwnedVolume) {
	for _, component := range bundle.Components {
		for _, volume := range component.Volumes {
			if volume.SharedFromComponent != "" {
				// The component that owns the volume declares it.
				continue
			}
			declared := standaloneComposeOwnedVolume{
				Key: volume.ComposeName(component.ID), ComponentID: component.ID, VolumeID: volume.ID,
				Target: volume.Target, HostPath: volume.HostPath,
			}
			if volume.HostPath != "" {
				hostPaths = append(hostPaths, declared)
				continue
			}
			if strings.TrimSpace(volume.ID) == "" || strings.TrimSpace(volume.Target) == "" {
				continue
			}
			named = append(named, declared)
		}
	}
	return named, hostPaths
}

func (r standaloneComposeRemover) admitOwnedVolumes(
	ctx context.Context,
	request workloadremoval.Request,
	project standaloneComposeProject,
	owned []standaloneComposeOwnedVolume,
	present []standaloneComposePresentContainer,
) (map[string]dockerVolumeInspect, error) {
	existing, err := r.loadVolumeCustody(request, project)
	if err != nil && !errors.Is(err, errVolumeCustodyAbsent) {
		return nil, err
	}
	if err == nil {
		replaced := false
		for _, container := range present {
			if container.Service == project.bundle.EntryComponent && container.ID != existing.EntryContainerID {
				if replaced, err = r.ownContainerReplaced(ctx, project, existing.EntryContainerID); err != nil {
					return nil, err
				}
				if !replaced {
					return nil, errors.New("entry container differs from the original removal custody")
				}
			}
		}
		if err := volumeCustodyMatchesDeclared(existing, owned); err != nil {
			return nil, err
		}
		live, err := r.inspectCustodyIdentities(ctx, project, existing, request.DataDisposition == workloadremoval.DataDispositionDelete)
		if err != nil {
			return nil, err
		}
		if len(present) != 0 {
			mounted, mountErr := r.volumesFromContainerMounts(ctx, project, owned, present)
			if mountErr != nil {
				return nil, mountErr
			}
			if err := mountedMatchesCustody(mounted, existing); err != nil {
				return nil, err
			}
			if replaced {
				if err := mountedMatchesDeclared(mounted, owned); err != nil {
					return nil, err
				}
				if err := r.persistVolumeCustody(request, project, owned, mounted, present, true); err != nil {
					return nil, err
				}
			}
		}
		return live, nil
	}
	if len(present) == 0 {
		return nil, errVolumeCustodyAbsent
	}
	mounted, err := r.volumesFromContainerMounts(ctx, project, owned, present)
	if err != nil {
		return nil, err
	}
	if err := mountedMatchesDeclared(mounted, owned); err != nil {
		return nil, err
	}
	if err := r.persistVolumeCustody(request, project, owned, mounted, present, false); err != nil {
		return nil, err
	}
	return mounted, nil
}

// declaredVolumesPresent observes those declared volumes of the project this
// server has, and refuses one that is not the project's own.
func (r standaloneComposeRemover) declaredVolumesPresent(ctx context.Context, project standaloneComposeProject, owned []standaloneComposeOwnedVolume) (map[string]dockerVolumeInspect, error) {
	found := map[string]dockerVolumeInspect{}
	for _, volume := range owned {
		name := project.name + "_" + volume.Key
		present, err := r.volumeNamePresent(ctx, name)
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		observed, err := r.inspectVolume(ctx, name)
		if err != nil {
			return nil, err
		}
		if err = verifyAdmittedLocalVolume(project, volume.Key, observed); err != nil {
			return nil, err
		}
		found[volume.Key] = observed
	}
	return found, nil
}

// ownContainerReplaced reports that the container a custody record names is
// gone because its own application runs in a later one. An update that changes
// the network removes the container and starts another over the same volumes,
// within one generation of the application, so the record follows it.
func (r standaloneComposeRemover) ownContainerReplaced(ctx context.Context, project standaloneComposeProject, recorded string) (bool, error) {
	if !project.bundle.OwnApplication {
		return false, nil
	}
	return r.containerIDAbsent(ctx, recorded)
}

func (r standaloneComposeRemover) volumesFromContainerMounts(
	ctx context.Context,
	project standaloneComposeProject,
	owned []standaloneComposeOwnedVolume,
	present []standaloneComposePresentContainer,
) (map[string]dockerVolumeInspect, error) {
	declared := map[string]standaloneComposeOwnedVolume{}
	for _, volume := range owned {
		declared[volume.ComponentID+"\x00"+volume.Target] = volume
	}
	found := map[string]dockerVolumeInspect{}
	for _, container := range present {
		for _, mount := range container.Mounts {
			if mount.Type != "volume" {
				continue
			}
			volume, ok := declared[container.Service+"\x00"+mount.Destination]
			if !ok {
				continue
			}
			if mount.Name == "" || mount.Driver != "" && mount.Driver != "local" {
				return nil, fmt.Errorf("standalone Compose volume %q is not a local named volume", volume.Key)
			}
			inspected, err := r.inspectVolume(ctx, mount.Name)
			if err != nil {
				return nil, fmt.Errorf("inspect mounted standalone Compose volume %q: %w", volume.Key, err)
			}
			if err := verifyAdmittedLocalVolume(project, volume.Key, inspected); err != nil {
				return nil, err
			}
			if existing, duplicate := found[volume.Key]; duplicate && existing.Name != inspected.Name {
				return nil, fmt.Errorf("standalone Compose volume %q is attached to more than one named volume", volume.Key)
			}
			found[volume.Key] = inspected
		}
	}
	return found, nil
}

func verifyAdmittedLocalVolume(project standaloneComposeProject, key string, inspected dockerVolumeInspect) error {
	if inspected.Name == "" || !validStandaloneComposeVolumeName(inspected.Name) {
		return fmt.Errorf("standalone Compose volume %q has an invalid daemon name", key)
	}
	if inspected.Driver != "local" || inspected.Scope != "local" {
		return fmt.Errorf("standalone Compose volume %q is not a local named volume", key)
	}
	if len(inspected.Options) != 0 {
		return fmt.Errorf("standalone Compose volume %q has unsupported driver options", key)
	}
	if strings.TrimSpace(inspected.Mountpoint) == "" {
		return fmt.Errorf("standalone Compose volume %q is missing its mountpoint observation", key)
	}
	if err := requireParseableVolumeCreatedAt(inspected.CreatedAt); err != nil {
		return fmt.Errorf("standalone Compose volume %q: %w", key, err)
	}
	if inspected.Labels[composeProjectLabel] != project.name || inspected.Labels[composeVolumeLabel] != key {
		return errors.New("standalone Compose volume is not the declared project volume")
	}
	return nil
}

func requireParseableVolumeCreatedAt(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("creation identity is absent")
	}
	if _, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, value); err == nil {
		return nil
	}
	return errors.New("creation identity is unparseable")
}

func volumeCustodyMatchesDeclared(custody standaloneComposeVolumeCustody, owned []standaloneComposeOwnedVolume) error {
	if len(custody.Volumes) != len(owned) {
		return errors.New("standalone Compose volume custody does not cover the exact declared volume set")
	}
	declared := map[string]standaloneComposeOwnedVolume{}
	for _, volume := range owned {
		declared[volume.Key] = volume
	}
	seen := map[string]struct{}{}
	for _, entry := range custody.Volumes {
		volume, ok := declared[entry.Key]
		if !ok || volume.Target != entry.Target {
			return errors.New("standalone Compose volume custody has an undeclared or retargeted volume")
		}
		if _, dup := seen[entry.Key]; dup {
			return errors.New("standalone Compose volume custody contains duplicate volume keys")
		}
		seen[entry.Key] = struct{}{}
	}
	return nil
}

func mountedMatchesDeclared(mounted map[string]dockerVolumeInspect, owned []standaloneComposeOwnedVolume) error {
	if len(mounted) != len(owned) {
		return errors.New("standalone Compose declared data volumes are not all mounted on the inspected containers")
	}
	for _, volume := range owned {
		if _, ok := mounted[volume.Key]; !ok {
			return errors.New("standalone Compose declared data volumes are not all mounted on the inspected containers")
		}
	}
	return nil
}
