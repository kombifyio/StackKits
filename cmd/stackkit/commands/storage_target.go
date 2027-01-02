package commands

// Where data may be put is decided once, by internal/storagequalify. This is
// where the commands that choose a place ask it: a folder for an application, a
// store or a drive for the copies of the backup.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/storagequalify"
	"github.com/spf13/cobra"
)

const (
	placeLiveData    = "live data"
	placeLocalBackup = "local backup"
	placeDrive       = "backup drive"
	placeStore       = "off-site store"

	dockerData = "/var/lib/docker"
)

// requirePlacement applies the matrix of applications, data and targets.
func requirePlacement(request storagequalify.PlacementRequest) error {
	if decision := storagequalify.EvaluatePlacement(request); !decision.Allowed {
		return fmt.Errorf("%s (%s)", decision.Detail, decision.Reason)
	}
	return nil
}

func driveTarget(drive hostdrive.Drive) storagequalify.TargetType {
	switch drive.Physical.Kind {
	case hostdrive.KindNVMe, hostdrive.KindSATASSD, hostdrive.KindUSBSSD, hostdrive.KindUSBFlash, hostdrive.KindSDCard:
		return storagequalify.TargetLocalSSD
	default:
		return storagequalify.TargetLocalHDD
	}
}

// prepareNASBinding gives an application a folder on a share. The pair is
// checked before the share is touched, and nothing is written for the
// application before the share passed every check.
func prepareNASBinding(cmd *cobra.Command, point string, request hostdrive.BindingRequest) (hostdrive.BindingRecord, error) {
	var zero hostdrive.BindingRecord
	ctx, workspace, host := cmd.Context(), getWorkDir(), hostdrive.BindingHost{}
	share, err := hostdrive.FindNAS(ctx, point)
	if err != nil {
		return zero, err
	}
	placement := storagequalify.PlacementRequest{App: request.App, Class: storagequalify.DataClass(request.Class), Target: share.Protocol}
	if decision := storagequalify.EvaluatePlacement(placement); decision.Reason != storagequalify.ReasonMountNotQualified {
		return zero, fmt.Errorf("%s (%s)", decision.Detail, decision.Reason)
	}
	if selection, err := hostdrive.LoadSelection(workspace); err == nil && selection.UUID == share.VolumeID() {
		return zero, errors.New("this share is in use for backups; use a separate share for application data")
	}
	records, err := hostdrive.LoadBindings(workspace)
	if err != nil {
		return zero, err
	}
	for _, record := range records {
		if record.App != request.App || record.Component != request.Component || record.Class != request.Class {
			continue
		}
		if record.VolumeID != share.VolumeID() || record.MountPoint != share.MountPoint || record.NAS == nil {
			return zero, errors.New("this application already has a different destination and its data was not moved")
		}
		return record, host.Require(workspace, record.Binding) // in use: not cut off again
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Checking %s: it is unmounted, cut off from this server and mounted again. This can take a few minutes.\n", share.Source)
	qualified := share.Qualify(ctx, storagequalify.NeededAccess(placement.Class))
	if !qualified.Qualified() {
		return zero, nasRefusal(share, qualified)
	}
	placement.NAS = &qualified
	if err := requirePlacement(placement); err != nil {
		return zero, err
	}
	volume, err := share.Volume(qualified)
	if err != nil {
		return zero, err
	}
	if request.Class == hostdrive.ClassMovies && !volume.ReadOnly {
		return zero, errors.New("movies need a library that is mounted read-only; add ro to the mount options")
	}
	request.Chosen = volume.ID
	binding := hostdrive.ResolveBindings([]hostdrive.BindingRequest{request}, []hostdrive.Volume{volume})[0]
	if binding.State == hostdrive.BindingRefused {
		return zero, errors.New(binding.Reason)
	}
	return host.PrepareNASBinding(workspace, binding, share, qualified)
}

func nasRefusal(share hostdrive.NASShare, q storagequalify.NASQualification) error {
	if q.Reason == storagequalify.ReasonNASAuthUnknown && share.AuthNote != "" {
		return fmt.Errorf("%s is not used: %s (%s)", share.Source, share.AuthNote, q.Reason)
	}
	hint := ""
	switch q.Reason {
	case storagequalify.ReasonNASAuthContradiction, storagequalify.ReasonNASAnonymousWrite:
		hint = share.AuthNote
	case storagequalify.ReasonNASOutage:
		hint = "mount NFS with soft,timeo=100,retrans=2 and SMB with soft,echo_interval=10, so that a NAS that is off is reported instead of waited for"
	}
	if hint != "" {
		hint = "; " + hint
	}
	return fmt.Errorf("%s is not used: %s (%s)%s", share.Source, q.Detail, q.Reason, hint)
}

// storeQualification is what may be printed about a store: what was checked,
// but not where it is. Import prints opaque references only.
type storeQualification struct {
	Qualified bool                      `json:"qualified"`
	CheckedAt time.Time                 `json:"checkedAt"`
	Reason    storagequalify.ReasonCode `json:"reason"`
	Checks    []storagequalify.Check    `json:"checks"`
}

// qualifyOwnerStore tries a store the owner chose before its keys are kept.
// inUse is a store this server copies to already: it keeps the whole bucket it
// was attached with.
func qualifyOwnerStore(ctx context.Context, material backupcustody.S3TargetMaterial, inUse bool) (storeQualification, error) {
	material, err := backupcustody.CanonicalS3Target(material)
	if err != nil {
		return storeQualification{}, err
	}
	// Kopia encrypts on this server with the passphrase the owner typed or with
	// a key of this server. A provider's key comes in a sealed delivery only.
	result := storagequalify.QualifyS3HTTP(ctx, storagequalify.S3TargetConfig{
		Endpoint: "https://" + material.Endpoint, Region: material.Region, Bucket: material.Bucket, Prefix: material.Prefix,
		Encryption: storagequalify.S3EncryptionOwnerClientSide, WholeBucket: inUse,
	}, storagequalify.S3Credentials{AccessKeyID: material.AccessKeyID, SecretAccessKey: material.SecretAccessKey}, nil)
	kept := storeQualification{Qualified: result.Qualified(), CheckedAt: time.Now().UTC().Truncate(time.Second), Reason: result.Reason, Checks: result.Checks}
	if !kept.Qualified {
		return kept, fmt.Errorf("the store is not used for the backup: %s (%s)", result.Detail, result.Reason)
	}
	return kept, requirePlacement(storagequalify.PlacementRequest{
		App: storagequalify.AppBackup, Class: storagequalify.ClassBackup, Target: storagequalify.TargetS3Backup, S3: &result})
}

// attachedStoreIs reports whether this server copies to exactly this store.
func attachedStoreIs(workspace string, material backupcustody.S3TargetMaterial) bool {
	attached, err := backupcustody.LoadAttachedS3Target(workspace)
	defer backupcustody.Clear(attached.Material.Passphrase)
	checked, checkErr := backupcustody.CanonicalS3Target(material)
	return err == nil && checkErr == nil && attached.Material.Endpoint == checked.Endpoint &&
		attached.Material.Bucket == checked.Bucket && attached.Material.Prefix == checked.Prefix
}

// boundStoreIs is attachedStoreIs for the store a Plan binds.
func boundStoreIs(workspace string, material backupcustody.S3TargetMaterial) bool {
	stored, err := backupcustody.StoredS3TargetAuthority(workspace)
	if err != nil {
		return false
	}
	reference, _, err := backupcustody.S3TargetReferences(workspace, material)
	return err == nil && stored.Binding.BackupTargetRef == reference
}

// serverPlaces are the live data and the local backup with what each lies on.
// On a virtual machine, or where a disk states no identity, the server as a
// whole stands in for its disks.
func serverPlaces(ctx context.Context, repository string) []storagequalify.CopyTarget {
	var places []storagequalify.CopyTarget
	for _, place := range []struct{ name, folder string }{{placeLiveData, dockerData}, {placeLocalBackup, repository}} {
		target := storagequalify.CopyTarget{Name: place.name, Type: storagequalify.TargetLocalSSD}
		backing, err := hostdrive.BackingOf(ctx, place.folder)
		if err == nil {
			target.BackingID, target.Members, target.RAID = backing.ID, backing.Disks, backing.RAID
		}
		if target.BackingID == "" {
			if id, err := os.ReadFile("/etc/machine-id"); err == nil && len(strings.TrimSpace(string(id))) != 0 {
				sum := sha256.Sum256([]byte("stackkit.backup-place/v1\x00" + strings.TrimSpace(string(id)))) // the id itself stays private
				target.BackingID = "server:" + hex.EncodeToString(sum[:8])
			}
		}
		places = append(places, target)
	}
	return places
}

func drivePlace(drive hostdrive.Drive) storagequalify.CopyTarget {
	target := storagequalify.CopyTarget{Name: placeDrive, Type: driveTarget(drive)}
	if drive.Physical.IndependenceProven {
		target.BackingID = drive.Physical.ID
	}
	return target
}

// storePlace places a store by where its address leads. One on this server is
// lost with it. One in the home network of a virtual machine may be another
// guest on the same disks, so nothing is claimed about it.
func storePlace(ctx context.Context, endpoint, reference string, server []storagequalify.CopyTarget) storagequalify.CopyTarget {
	target := storagequalify.CopyTarget{Name: placeStore, Type: storagequalify.TargetS3Backup}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return target
	}
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(lookup, "ip", parsed.Hostname())
	if err != nil || len(addresses) == 0 {
		return target
	}
	if slices.ContainsFunc(addresses, hostdrive.OwnAddress) {
		target.BackingID = reference
		for _, place := range server {
			target.Members = append(append(target.Members, place.BackingID), place.Members...)
		}
		return target
	}
	home := slices.ContainsFunc(addresses, func(a netip.Addr) bool { a = a.Unmap(); return a.IsPrivate() || a.IsLinkLocalUnicast() })
	if !home || !hostdrive.VirtualMachine() {
		target.BackingID = reference
	}
	return target
}

// qualifyNASBackupTarget checks that an SMB or NFS share is admitted,
// qualified, separate from live application bindings and independent of this
// server's own disks before storing backup copies on it.
func qualifyNASBackupTarget(cmd *cobra.Command, workspace, point, repository string) (hostdrive.NASShare, storagequalify.NASQualification, string, error) {
	var zero hostdrive.NASShare
	var zeroQ storagequalify.NASQualification
	ctx := cmd.Context()
	share, err := hostdrive.FindNAS(ctx, point)
	if err != nil {
		return zero, zeroQ, "", err
	}
	if records, err := hostdrive.LoadBindings(workspace); err != nil {
		return zero, zeroQ, "", err
	} else {
		for _, record := range records {
			if record.VolumeID == share.VolumeID() || record.MountPoint == share.MountPoint {
				return zero, zeroQ, "", errors.New("this share is already in use for application data; use a separate share or drive for backups")
			}
		}
	}
	placement := storagequalify.PlacementRequest{
		App:    storagequalify.AppBackup,
		Class:  storagequalify.ClassBackup,
		Target: share.Protocol,
	}
	if decision := storagequalify.EvaluatePlacement(placement); decision.Reason != storagequalify.ReasonMountNotQualified {
		return zero, zeroQ, "", fmt.Errorf("%s (%s)", decision.Detail, decision.Reason)
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Checking %s: it is unmounted, cut off from this server and mounted again. This can take a few minutes.\n", share.Source)
	qualified := share.Qualify(ctx, storagequalify.NeededAccess(placement.Class))
	if !qualified.Qualified() {
		return zero, qualified, "", nasRefusal(share, qualified)
	}
	placement.NAS = &qualified
	if err := requirePlacement(placement); err != nil {
		return zero, qualified, "", err
	}
	server := serverPlaces(ctx, repository)
	place := nasAddressesPlace(share.Protocol, share.VolumeID(), share.Addresses, server)
	if err := requireOwnPlace(share.Source, place, server); err != nil {
		return zero, qualified, "", err
	}
	return share, qualified, place.BackingID, nil
}

func nasAddressesPlace(protocol storagequalify.TargetType, volumeID string, addresses []netip.Addr, server []storagequalify.CopyTarget) storagequalify.CopyTarget {
	target := storagequalify.CopyTarget{Name: placeDrive, Type: protocol}
	if len(addresses) == 0 {
		return target
	}
	if slices.ContainsFunc(addresses, hostdrive.OwnAddress) {
		target.BackingID = volumeID
		for _, place := range server {
			target.Members = append(append(target.Members, place.BackingID), place.Members...)
		}
		return target
	}
	home := slices.ContainsFunc(addresses, func(a netip.Addr) bool { a = a.Unmap(); return a.IsPrivate() || a.IsLinkLocalUnicast() })
	if !home || !hostdrive.VirtualMachine() {
		target.BackingID = volumeID
	}
	return target
}

func nasSelectionPlace(ctx context.Context, selection hostdrive.Selection, server []storagequalify.CopyTarget) storagequalify.CopyTarget {
	target := storagequalify.CopyTarget{Name: placeDrive, Type: selection.NAS.Protocol}
	if selection.NAS.Host != "" {
		lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if addresses, err := net.DefaultResolver.LookupNetIP(lookup, "ip", selection.NAS.Host); err == nil && len(addresses) != 0 {
			return nasAddressesPlace(selection.NAS.Protocol, selection.UUID, addresses, server)
		}
	}
	if selection.BackingID != "" {
		target.BackingID = selection.BackingID
	}
	return target
}

func requireOwnPlace(name string, place storagequalify.CopyTarget, server []storagequalify.CopyTarget) error {
	report := storagequalify.EvaluateIndependence(append(slices.Clone(server), place))
	for _, reason := range report.NotIndependentReasons {
		if reason.Code == storagequalify.ReasonSharedBacking && slices.Contains(reason.Targets, placeDrive) {
			return fmt.Errorf("%s holds no second copy: %s (%s)", name, reason.Detail, reason.Code)
		}
	}
	return nil
}

// backupPlaces says how many of the places chosen for this server's data and
// its copies are lost one without the other. It says nothing about whether a
// copy is current: each copy has a state of its own.
func backupPlaces(ctx context.Context, workspace, repository string) *storagequalify.IndependenceReport {
	places := serverPlaces(ctx, repository)
	server := slices.Clone(places)
	if selection, err := hostdrive.LoadSelection(workspace); err == nil {
		var place storagequalify.CopyTarget
		if selection.IsNAS() {
			place = nasSelectionPlace(ctx, selection, server)
		} else {
			place = storagequalify.CopyTarget{Name: placeDrive, Type: storagequalify.TargetLocalHDD, BackingID: selection.BackingID}
			if drives, err := connectedDrives(ctx); err == nil {
				if drive, err := hostdrive.Find(drives, selection.UUID); err == nil {
					place = drivePlace(drive)
				}
			}
		}
		places = append(places, place)
	}
	attached, err := backupcustody.LoadAttachedS3Target(workspace)
	backupcustody.Clear(attached.Material.Passphrase)
	if err == nil {
		places = append(places, storePlace(ctx, attached.Material.Endpoint, attached.BackupTargetRef, server))
	} else if !errors.Is(err, backupcustody.ErrMissing) {
		places = append(places, storagequalify.CopyTarget{Name: placeStore, Type: storagequalify.TargetS3Backup})
	}
	report := storagequalify.EvaluateIndependence(places)
	return &report
}

// requireOwnDisk refuses a backup drive that is known to fail together with
// what it is to protect. One of unknown backing is used and not counted.
func requireOwnDisk(ctx context.Context, drive hostdrive.Drive, repository string) error {
	report := storagequalify.EvaluateIndependence(append(serverPlaces(ctx, repository), drivePlace(drive)))
	for _, reason := range report.NotIndependentReasons {
		if reason.Code == storagequalify.ReasonSharedBacking && slices.Contains(reason.Targets, placeDrive) {
			return fmt.Errorf("%s holds no second copy: %s (%s)", drive.Name, reason.Detail, reason.Code)
		}
	}
	return nil
}
