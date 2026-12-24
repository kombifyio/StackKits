// Package applicationrelease holds the owner-signed record of one scoped
// application release change: the retained copy of the application's prior
// data, the prior intent, and the release transition it authorizes.
//
// A forward change stops only the selected application, copies each of its
// governed volumes into an operation-bound retained volume, reads the copy
// back as a file-tree digest and then selects the target release in the
// StackSpec; normal generate and Apply run the change. A rollback stops the
// application again, copies the retained data back, proves the live tree
// equals the checkpoint digest and restores the prior intent; the next Apply
// may then start the earlier release on exactly that data. While a record is
// open, Apply starts only the release it expects; without one, Apply refuses
// every move to an earlier release.
package applicationrelease

import (
	"errors"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

const APIVersion = "stackkit.application-release/v1"

type State string

const (
	// StateCheckpointStarted: the application may be stopped and its
	// retained copies may be incomplete; live data is unchanged unless
	// LiveDataChanging says otherwise.
	StateCheckpointStarted State = "checkpoint-started"
	// StateCheckpointed: retained copies are complete and read back, the
	// target release is selected, and the application stays stopped until
	// Apply starts the target release.
	StateCheckpointed State = "checkpointed"
	// StateRollbackStarted: live data may be partly restored.
	StateRollbackStarted State = "rollback-started"
	// StateRolledBack: live data equals the checkpoint, the prior intent is
	// selected, and the next Apply may start the prior release.
	StateRolledBack State = "rolled-back"
	// StateAbandoned: a checkpoint that never completed was released; the
	// prior intent and runtime stay authoritative.
	StateAbandoned State = "abandoned"
	// StateFinalized: retained copies are removed; the record is history.
	StateFinalized State = "finalized"
)

var operationPattern = regexp.MustCompile(`^release\.[a-z0-9][a-z0-9-]{0,62}\.[0-9]{8}T[0-9]{6}Z$`)

var platformManifestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var releaseIntentServicePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)

// ReleaseIntent binds the exact signed running intent admitted before a
// release operation. Older records can omit it but cannot prove this binding.
type ReleaseIntent struct {
	ServiceKey string `json:"serviceKey"`
	Revision   uint64 `json:"revision"`
	Digest     string `json:"digest"`
}

type Image struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	// Automatic checkpoints retain both platform manifests in the owner's
	// signed record. Recovery never has to resolve the old image online.
	PlatformManifestDigest string `json:"platformManifestDigest,omitempty"`
}

type Readback struct {
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"digest"`
}

// ManagedAuthority is the Homelab authority of a release change on a
// managed node: the exact application-release.update capability the node
// verified against its Owner-approved trust before it stopped the
// application. A standalone record carries none.
type ManagedAuthority struct {
	CapabilityID     string `json:"capabilityId"`
	CapabilitySHA256 string `json:"capabilitySha256"`
	IssuerID         string `json:"issuerId"`
	KeyID            string `json:"keyId"`
	// TestFault is the stage (TestFaultVerify or TestFaultRollback) a fixture
	// capability named for a forced failure; empty for every real update.
	TestFault string `json:"testFault,omitempty"`
}

// Stages of a fixture capability's forced failure (the capability's
// applicationRelease.testFault.stage).
const (
	// TestFaultVerify fails the update after its live verify passed, so the
	// automatic rollback runs.
	TestFaultVerify = "verify"
	// TestFaultRollback also fails that rollback after the prior data is
	// restored and before the prior release is applied.
	TestFaultRollback = "rollback"
)

// Volume is one governed live volume of the application and its retained,
// operation-bound copy.
type Volume struct {
	ComponentRef   string    `json:"componentRef"`
	LogicalName    string    `json:"logicalName"`
	ComposeProject string    `json:"composeProject"`
	LiveName       string    `json:"liveName"`
	RollbackName   string    `json:"rollbackName"`
	Checkpoint     *Readback `json:"checkpoint,omitempty"`
}

// DatabaseVerification summarizes the comparison of the exported and the
// imported database: both sides named exactly these databases and tables with
// equal rows, objects and accounts.
type DatabaseVerification struct {
	Databases int64  `json:"databases"`
	Tables    int64  `json:"tables"`
	Rows      int64  `json:"rows"`
	Summary   string `json:"summary"`
}

type Record struct {
	APIVersion     string `json:"apiVersion"`
	OperationID    string `json:"operationId"`
	State          State  `json:"state"`
	UseCaseRef     string `json:"useCaseRef"`
	WorkloadRef    string `json:"workloadRef"`
	ModuleRef      string `json:"moduleRef"`
	NodeRef        string `json:"nodeRef"`
	ComposeProject string `json:"composeProject"`
	EntryComponent string `json:"entryComponent"`
	// ComponentRef names the companion database or cache a guided move takes
	// to another version. PriorRelease, PriorImage, TargetRelease and
	// TargetImage are then that component's; empty for a release of the
	// application itself.
	ComponentRef string `json:"componentRef,omitempty"`
	// DatabaseProduct is the product of that component.
	DatabaseProduct string `json:"databaseProduct,omitempty"`
	PriorRelease    string `json:"priorRelease"`
	PriorImage      Image  `json:"priorImage"`
	TargetRelease   string `json:"targetRelease"`
	TargetImage     Image  `json:"targetImage"`
	// TargetUntested marks a target outside the catalog's tested releases,
	// accepted explicitly by the owner.
	TargetUntested bool `json:"targetUntested,omitempty"`
	// Managed is set when Homelab manages the node; the intent change was
	// admitted by that capability, and resume and rollback stay bound to it.
	Managed       *ManagedAuthority `json:"managed,omitempty"`
	RunningIntent *ReleaseIntent    `json:"runningIntent,omitempty"`
	// The managed node's verified local Core or Marketplace placement survives generation
	// of a different plan and a supervisor restart. Older records omit it.
	RequiresLocalServer *bool  `json:"requiresLocalServer,omitempty"`
	PriorSpecHash       string `json:"priorSpecHash"`
	TargetSpecHash      string `json:"targetSpecHash"`
	// PriorSpec and TargetSpec are the exact canonical StackSpec bytes.
	PriorSpec        []byte   `json:"priorSpec"`
	TargetSpec       []byte   `json:"targetSpec"`
	PlanHash         string   `json:"planHash"`
	KopiaHelperImage string   `json:"kopiaHelperImage"`
	Volumes          []Volume `json:"volumes"`
	// LiveDataChanging is recorded before a guided move writes the new
	// database into the live volume. From then on an incomplete checkpoint is
	// never released: only its retained copies hold the prior data, so it is
	// rolled back.
	LiveDataChanging bool `json:"liveDataChanging,omitempty"`
	// DatabaseVerification is what the guided move compared between the prior
	// and the new database before it replaced the live volume.
	DatabaseVerification *DatabaseVerification `json:"databaseVerification,omitempty"`
	// RuntimeFiles are the private runtime files retained beside the volumes
	// and restored with them: those of a native installation (the Marketplace),
	// or the Compose file that starts the prior version of a moved component.
	RuntimeFiles []RuntimeFile `json:"runtimeFiles,omitempty"`
	CreatedAt    time.Time     `json:"createdAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`

	Signature localevidence.OwnerApplicationReleaseSignature `json:"signature"`
}

// Open reports whether the record still governs its application: retained
// data exists or a transition is incomplete.
func (record Record) Open() bool {
	return record.State != StateFinalized && record.State != StateAbandoned
}

// ValidOperationID reports whether id is a scoped release operation identity.
func ValidOperationID(id string) bool { return operationPattern.MatchString(id) }

var transitions = map[State][]State{
	StateCheckpointStarted: {StateCheckpointStarted, StateCheckpointed, StateAbandoned, StateRollbackStarted},
	StateCheckpointed:      {StateRollbackStarted, StateFinalized},
	StateRollbackStarted:   {StateRollbackStarted, StateRolledBack},
	StateRolledBack:        {StateFinalized},
}

// CanAdvance reports whether a record in state from may move to next.
func CanAdvance(from, next State) bool {
	for _, allowed := range transitions[from] {
		if allowed == next {
			return true
		}
	}
	return false
}

// CanAdvanceTo reports whether this record may move to next. A checkpoint whose
// guided move began to replace the live data can only complete or roll back;
// one that did not has nothing to roll back and is released.
func (record Record) CanAdvanceTo(next State) bool {
	if record.State == StateCheckpointStarted {
		if record.LiveDataChanging && (next == StateAbandoned || next == StateCheckpointStarted) {
			return false
		}
		if !record.LiveDataChanging && next == StateRollbackStarted {
			return false
		}
	}
	return CanAdvance(record.State, next)
}

// ReleasedComponent is the component whose image the operation changes.
func (record Record) ReleasedComponent() string {
	if record.ComponentRef != "" {
		return record.ComponentRef
	}
	return record.EntryComponent
}

var componentRefPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (record Record) validateDatabaseMove() error {
	if record.ComponentRef == "" {
		if record.DatabaseProduct != "" || record.LiveDataChanging || record.DatabaseVerification != nil {
			return errors.New("applicationrelease: only a companion move carries database facts")
		}
		return nil
	}
	if !componentRefPattern.MatchString(record.ComponentRef) || record.ComponentRef == record.EntryComponent || record.DatabaseProduct == "" ||
		!record.TargetUntested ||
		record.PriorImage.PlatformManifestDigest != "" || record.TargetImage.PlatformManifestDigest != "" {
		return errors.New("applicationrelease: companion move is incomplete")
	}
	if record.LiveDataChanging && record.DatabaseVerification == nil {
		return errors.New("applicationrelease: live data changes only after the new database was compared")
	}
	if verified := record.DatabaseVerification; verified != nil && (verified.Databases < 1 || verified.Tables < 0 || verified.Rows < 0 || verified.Summary == "") {
		return errors.New("applicationrelease: database verification is incomplete")
	}
	// Live data may change only while every retained copy is read back.
	for _, volume := range record.Volumes {
		if record.LiveDataChanging && volume.Checkpoint == nil {
			return errors.New("applicationrelease: live data changes only after its checkpoint was read back")
		}
	}
	return nil
}

func (record Record) validate() error {
	if err := record.validateDatabaseMove(); err != nil {
		return err
	}
	if record.RunningIntent != nil && (!releaseIntentServicePattern.MatchString(record.RunningIntent.ServiceKey) ||
		record.RunningIntent.Revision == 0 || !platformManifestPattern.MatchString(record.RunningIntent.Digest)) {
		return errors.New("applicationrelease: invalid running intent binding")
	}
	if record.APIVersion != APIVersion || !ValidOperationID(record.OperationID) ||
		record.UseCaseRef == "" || record.WorkloadRef == "" || record.ModuleRef == "" || record.NodeRef == "" || record.ComposeProject == "" || record.EntryComponent == "" ||
		record.PriorRelease == "" || record.TargetRelease == "" || record.PriorRelease == record.TargetRelease ||
		record.PriorImage.Ref == "" || record.PriorImage.Digest == "" || record.TargetImage.Ref == "" || record.TargetImage.Digest == "" ||
		record.PriorSpecHash == "" || record.TargetSpecHash == "" || record.PriorSpecHash == record.TargetSpecHash ||
		len(record.PriorSpec) == 0 || len(record.TargetSpec) == 0 || record.PlanHash == "" || record.KopiaHelperImage == "" ||
		len(record.Volumes) == 0 || record.CreatedAt.IsZero() || record.UpdatedAt.Before(record.CreatedAt) {
		return errors.New("applicationrelease: record is incomplete")
	}
	if record.PriorImage.PlatformManifestDigest != "" || record.TargetImage.PlatformManifestDigest != "" {
		if record.Managed == nil || record.Managed.TestFault != "" || record.TargetUntested ||
			!platformManifestPattern.MatchString(record.PriorImage.PlatformManifestDigest) ||
			!platformManifestPattern.MatchString(record.TargetImage.PlatformManifestDigest) {
			return errors.New("applicationrelease: invalid automatic platform manifests")
		}
	}
	if !validRuntimeFiles(record.RuntimeFiles) {
		return errors.New("applicationrelease: record runtime files are invalid")
	}
	if record.Managed != nil && (record.Managed.CapabilityID == "" || len(record.Managed.CapabilitySHA256) != len("sha256:")+64 || record.Managed.IssuerID == "" || record.Managed.KeyID == "") {
		return errors.New("applicationrelease: managed authority is incomplete")
	}
	if record.Managed != nil && record.Managed.TestFault != "" && record.Managed.TestFault != TestFaultVerify && record.Managed.TestFault != TestFaultRollback {
		return errors.New("applicationrelease: managed test fault is unknown")
	}
	if _, known := transitions[record.State]; !known && record.Open() {
		return errors.New("applicationrelease: record state is unknown")
	}
	complete := record.State != StateCheckpointStarted && record.State != StateAbandoned
	seen := map[string]bool{}
	for _, volume := range record.Volumes {
		if volume.LiveName == "" || volume.RollbackName == "" || volume.LiveName == volume.RollbackName ||
			volume.ComposeProject != record.ComposeProject || seen[volume.LiveName] || seen[volume.RollbackName] {
			return errors.New("applicationrelease: record volume is invalid")
		}
		seen[volume.LiveName], seen[volume.RollbackName] = true, true
		if complete && (volume.Checkpoint == nil || len(volume.Checkpoint.Digest) != 64) {
			return errors.New("applicationrelease: completed checkpoint lacks its data readback")
		}
	}
	return nil
}
