package nativehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

type standaloneComposeVolumeCustody struct {
	APIVersion           string                                `json:"apiVersion"`
	AppliedRequestDigest string                                `json:"appliedRequestDigest"`
	WorkloadRef          string                                `json:"workloadRef"`
	InstanceRef          string                                `json:"instanceRef"`
	Project              string                                `json:"project"`
	WorkingDir           string                                `json:"workingDir"`
	EntryContainerID     string                                `json:"entryContainerId"`
	Volumes              []standaloneComposeVolumeCustodyEntry `json:"volumes"`
}

type standaloneComposeVolumeCustodyEntry struct {
	Key        string            `json:"key"`
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	Target     string            `json:"target"`
	CreatedAt  string            `json:"createdAt"`
	Mountpoint string            `json:"mountpoint"`
	Scope      string            `json:"scope"`
	Options    map[string]string `json:"options"`
}

type standaloneComposeVolumeCustodyRecord struct {
	Custody   standaloneComposeVolumeCustody                `json:"custody"`
	Signature localevidence.OwnerLifecycleMutationSignature `json:"signature"`
}

func custodyEntryFromInspect(key, target string, inspected dockerVolumeInspect) standaloneComposeVolumeCustodyEntry {
	return standaloneComposeVolumeCustodyEntry{
		Key: key, Name: inspected.Name, Driver: inspected.Driver, Target: target,
		CreatedAt: inspected.CreatedAt, Mountpoint: inspected.Mountpoint, Scope: inspected.Scope,
		Options: normalizedVolumeOptions(inspected.Options),
	}
}

func (r standaloneComposeRemover) persistVolumeCustody(
	request workloadremoval.Request,
	project standaloneComposeProject,
	owned []standaloneComposeOwnedVolume,
	volumes map[string]dockerVolumeInspect,
	present []standaloneComposePresentContainer,
	replace bool,
) error {
	target := request.Applied.RuntimeTargets[0]
	custody := standaloneComposeVolumeCustody{
		APIVersion: volumeCustodyAPIVersion, AppliedRequestDigest: request.AppliedRequestDigest,
		WorkloadRef: request.WorkloadRef, InstanceRef: target.InstanceRef,
		Project: project.name, WorkingDir: project.directory,
	}
	for _, container := range present {
		if container.Service == project.bundle.EntryComponent {
			custody.EntryContainerID = container.ID
		}
	}
	if !validStandaloneComposeContainerID(custody.EntryContainerID) {
		return errors.New("initial removal custody requires the observed entry container")
	}
	for _, volume := range owned {
		custody.Volumes = append(custody.Volumes, custodyEntryFromInspect(volume.Key, volume.Target, volumes[volume.Key]))
	}
	sort.Slice(custody.Volumes, func(i, j int) bool { return custody.Volumes[i].Key < custody.Volumes[j].Key })
	canonical, err := resolvedplan.CanonicalJSON(custody)
	if err != nil {
		return fmt.Errorf("canonicalize volume custody: %w", err)
	}
	signature, err := localevidence.SignLocalLifecycleMutation(r.ops.workspaceRoot, canonical)
	if err != nil {
		return fmt.Errorf("sign volume custody: %w", err)
	}
	record, err := json.Marshal(standaloneComposeVolumeCustodyRecord{Custody: custody, Signature: signature})
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(r.ops.workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	rel := volumeCustodyPath(request.AppliedRequestDigest, request.WorkloadRef)
	if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(rel)), 0700); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	write := view.WriteAtomic0600NoReplace
	if replace {
		write = view.WriteAtomic0600
	}
	result, err := write(rel, record)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("standalone Compose volume custody write was not durable")
	}
	_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(rel)))
	return err
}

func (r standaloneComposeRemover) loadVolumeCustody(
	request workloadremoval.Request,
	project standaloneComposeProject,
) (standaloneComposeVolumeCustody, error) {
	custody, err := readVolumeCustody(r.ops.workspaceRoot, request.AppliedRequestDigest, request.WorkloadRef)
	if err != nil {
		return standaloneComposeVolumeCustody{}, err
	}
	target := request.Applied.RuntimeTargets[0]
	if custody.InstanceRef != target.InstanceRef ||
		custody.Project != project.name ||
		filepath.Clean(custody.WorkingDir) != filepath.Clean(project.directory) {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: record does not bind this applied workload", errVolumeCustodyInvalid)
	}
	return custody, nil
}

// readVolumeCustody returns the record this server signed when it removed the
// workload of one applied request.
func readVolumeCustody(workspaceRoot, appliedRequestDigest, workloadRef string) (standaloneComposeVolumeCustody, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return standaloneComposeVolumeCustody{}, err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return standaloneComposeVolumeCustody{}, err
	}
	defer func() { _ = tx.Close() }()
	rel := volumeCustodyPath(appliedRequestDigest, workloadRef)
	raw, info, err := tx.ReadStableBounded(rel, 1<<20)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return standaloneComposeVolumeCustody{}, errVolumeCustodyAbsent
		}
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: %v", errVolumeCustodyInvalid, err)
	}
	if info == nil || !info.Mode().IsRegular() {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: record is not a signed regular file", errVolumeCustodyInvalid)
	}
	var record standaloneComposeVolumeCustodyRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: record is unreadable", errVolumeCustodyInvalid)
	}
	canonical, err := resolvedplan.CanonicalJSON(record.Custody)
	if err != nil {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: %v", errVolumeCustodyInvalid, err)
	}
	if err := localevidence.VerifyLocalLifecycleMutation(workspaceRoot, canonical, record.Signature); err != nil {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: %v", errVolumeCustodyInvalid, err)
	}
	if record.Custody.APIVersion != volumeCustodyAPIVersion ||
		!validStandaloneComposeContainerID(record.Custody.EntryContainerID) ||
		record.Custody.AppliedRequestDigest != appliedRequestDigest ||
		record.Custody.WorkloadRef != workloadRef {
		return standaloneComposeVolumeCustody{}, fmt.Errorf("%w: record does not bind this applied workload", errVolumeCustodyInvalid)
	}
	return record.Custody, nil
}

// ReadRetiredApplicationRuntime returns what the removal of one applied
// workload left on this server: its Compose project and the exact identity of
// the data volumes it kept. It reports false when this server signed no such
// removal. The caller decides whether that removal belongs to a completed move.
func ReadRetiredApplicationRuntime(workspace, appliedRequestDigest, workloadRef string) (restoreactivation.RetiredApplicationRuntime, bool, error) {
	custody, err := readVolumeCustody(workspace, appliedRequestDigest, workloadRef)
	if errors.Is(err, errVolumeCustodyAbsent) {
		return restoreactivation.RetiredApplicationRuntime{}, false, nil
	}
	if err != nil {
		return restoreactivation.RetiredApplicationRuntime{}, false, err
	}
	retired := restoreactivation.RetiredApplicationRuntime{ComposeProject: custody.Project, WorkingDir: custody.WorkingDir}
	for _, volume := range custody.Volumes {
		retired.Volumes = append(retired.Volumes, restoreactivation.RetiredApplicationVolume{
			Name: volume.Name, LogicalName: volume.Key, Driver: volume.Driver, CreatedAt: volume.CreatedAt,
			Mountpoint: volume.Mountpoint, Scope: volume.Scope, Options: volume.Options,
		})
	}
	return retired, true, nil
}

func volumeCustodyPath(appliedDigest, workloadRef string) string {
	id := strings.TrimPrefix(appliedDigest, "sha256:")
	return filepath.ToSlash(filepath.Join(volumeCustodyRelDir, id, workloadRef+".json"))
}
