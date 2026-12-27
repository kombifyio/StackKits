package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

const (
	publicUpgradeTransactionAPIVersion = "stackkit.upgrade-transaction/v1"
	publicUpgradeEventAPIVersion       = "stackkit.upgrade-event/v1"
	publicUpgradeTransactionRoot       = ".stackkit/upgrades/transactions"

	publicUpgradeRollbackNotRequired = "not-required,dataStaged"
	publicUpgradeRollbackRestored    = "runtime-restored,dataStaged"
	// publicUpgradeRollbackDataRestored reports a return after target Apply: the
	// prior data was copied back and read back before the prior release started.
	publicUpgradeRollbackDataRestored   = "runtime-restored,data-restored"
	publicUpgradeRollbackFailed         = "rollback-failed,dataStaged"
	publicUpgradeRollbackDataRequired   = "data-activation-required,dataStaged"
	publicUpgradeRollbackCommitRequired = "commit-finalization-required"
	// publicUpgradeRollbackReleasedBeforeTarget reports an upgrade that stopped
	// at the prepared phase and was released without replaying the prior
	// release: nothing of the target ran, so nothing was restored or verified.
	publicUpgradeRollbackReleasedBeforeTarget = "released-before-target"
)

type publicUpgradeTransaction struct {
	APIVersion   string                         `json:"apiVersion"`
	OperationID  string                         `json:"operationId"`
	Status       string                         `json:"status"`
	FailedPhase  string                         `json:"failedPhase,omitempty"`
	Target       publicUpgradeExecution         `json:"target"`
	Rollback     publicUpgradeRollback          `json:"rollback"`
	CommittedAt  *time.Time                     `json:"committedAt,omitempty"`
	SuccessProof *publicUpgradeSuccessAuthority `json:"successProof,omitempty"`
}

type publicUpgradeExecution struct {
	ReleaseVersion     string `json:"releaseVersion"`
	PlanHash           string `json:"planHash,omitempty"`
	ManifestHash       string `json:"manifestHash,omitempty"`
	ApplyResultHash    string `json:"applyResultHash,omitempty"`
	EvidenceBundleHash string `json:"evidenceBundleHash,omitempty"`
	OwnerRef           string `json:"ownerRef,omitempty"`
	OwnerBindingHash   string `json:"ownerBindingHash,omitempty"`
	GenerateInvoked    bool   `json:"generateInvoked"`
	PlanVerified       bool   `json:"planVerified"`
	ApplyInvoked       bool   `json:"applyInvoked"`
	VerifyInvoked      bool   `json:"verifyInvoked"`
	Verified           bool   `json:"verified"`
}

type publicUpgradeRollback struct {
	Status     string `json:"status"`
	DataStaged bool   `json:"dataStaged"`
	// DataRestored is true once every volume of the restore point was copied
	// back and read back equal to it.
	DataRestored bool `json:"dataRestored,omitempty"`
	// ContainersNotRestarted names containers outside StackKits that the return
	// stopped, because they use the returned data, and that do not run again.
	ContainersNotRestarted []string `json:"containersNotRestarted,omitempty"`
	// RestorePointAt is when the data a return puts back was saved.
	RestorePointAt string `json:"restorePointAt,omitempty"`
	// begun is true once a return has written its first step.
	begun                 bool
	StagedRestoreResultID string `json:"stagedRestoreResultId,omitempty"`
	RecoverySnapshotID    string `json:"recoverySnapshotId"`
	PriorReleaseVersion   string `json:"priorReleaseVersion,omitempty"`
	PlanHash              string `json:"planHash,omitempty"`
	ApplyResultHash       string `json:"applyResultHash,omitempty"`
	Verified              bool   `json:"verified"`
}

type publicUpgradeEvent struct {
	SchemaVersion string    `json:"schemaVersion"`
	Time          time.Time `json:"time"`
	OperationID   string    `json:"operationId"`
	Phase         string    `json:"phase"`
	Status        string    `json:"status"`
}

type publicUpgradeRawCommandResult struct {
	SchemaVersion string          `json:"schemaVersion"`
	Command       string          `json:"command"`
	Status        string          `json:"status"`
	Data          json.RawMessage `json:"data"`
}

func emitPublicUpgradeTransactionEvent(operationID, phase, status string) {
	target := strings.TrimSpace(progressJSONL)
	if target == "" {
		return
	}
	event := publicUpgradeEvent{
		SchemaVersion: publicUpgradeEventAPIVersion,
		Time:          time.Now().UTC(),
		OperationID:   operationID,
		Phase:         phase,
		Status:        status,
	}
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	data = append(data, '\n')
	if target == "-" {
		_, _ = os.Stdout.Write(data)
		return
	}
	file, err := os.OpenFile(
		filepath.Clean(target),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND,
		0o600,
	)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.Write(data)
}

func publicUpgradeFailurePhase(current string) string {
	if current != "" {
		return current
	}
	return "target"
}

type publicUpgradePhaseError struct {
	phase string
	cause error
}

func (err *publicUpgradePhaseError) Error() string {
	return fmt.Sprintf("%s failed: %v", err.phase, err.cause)
}

func (err *publicUpgradePhaseError) Unwrap() error {
	return err.cause
}

// dataUntouched records a return that ended before it changed anything of the
// home, so the target can still be finished. A return that already started to
// copy keeps its failed status: only the return itself can be finished then.
func (rollback *publicUpgradeRollback) dataUntouched(record lifecyclemutation.Record) {
	if record.UpgradeDataActivation == nil {
		rollback.Status = publicUpgradeRollbackDataRequired
	}
}

// returned records a verified return to the prior release.
func (rollback *publicUpgradeRollback) returned() {
	rollback.Status = publicUpgradeRollbackRestored
	if rollback.DataRestored {
		rollback.Status = publicUpgradeRollbackDataRestored
	}
	rollback.Verified = true
}

type publicUpgradeRolledBackError struct {
	phase   string
	cause   error
	data    bool
	stopped []string
}

func (err *publicUpgradeRolledBackError) Error() string {
	outcome := "prior runtime was restored and verified while data remains staged"
	if err.data {
		outcome = "the previous release runs again and the data saved before the update was put back and checked"
	}
	if len(err.stopped) != 0 {
		outcome += "; " + notRestartedText(err.stopped)
	}
	return fmt.Sprintf("upgrade failed during %s; %s: %v", err.phase, outcome, err.cause)
}

func (err *publicUpgradeRolledBackError) Unwrap() error {
	return err.cause
}
