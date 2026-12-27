// Package applicationlifecycle persists the resumable state of every selected
// Application Kit. The state is bound to the exact ResolvedPlan and lifecycle
// contract; StackSpec and caller-supplied package identities are never read.
package applicationlifecycle

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

const (
	APIVersion = "stackkit.application-lifecycle-state/v1"
	stateRoot  = ".stackkit/lifecycle/applications"

	StatusRunning             = "running"
	StatusSucceeded           = "succeeded"
	StatusFailed              = "failed"
	StatusBootstrapDegraded   = "bootstrap_degraded"
	StatusSkippedCleanRollout = "skipped-clean-rollout"
	StatusRecoveryRequired    = "recovery-required"
	StatusRecovered           = "recovered"
)

var (
	contractIDPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	operationIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{7,127}$`)
	digestPattern      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	requiredStages     = map[string]struct{}{
		"install": {}, "manage": {}, "backup": {}, "upgrade": {},
		"restore": {}, "drift": {}, "remove": {},
	}
	optionalStages = map[string]struct{}{"setup": {}, "adopt": {}}
)

type StageContract struct {
	Name          string
	Operations    []string
	Phases        []string
	Evidence      []string
	Mutation      bool
	Destructive   bool
	OwnerApproval bool
}

// DeliveryCapabilities is the compiler-bound support row for the exact
// runtime adapter selected by one Application workload. It is catalog
// authority, not live evidence. Backup/restore remains false until that
// adapter owns a complete executable lifecycle.
type DeliveryCapabilities struct {
	Deployment     bool
	RouteTLS       bool
	StatusEvidence bool
	BackupRestore  bool
}

type DeliveryContract struct {
	Kind         string
	AdapterRef   string
	Capabilities *DeliveryCapabilities
}

type Contract struct {
	WorkloadRef              string
	PackageRef               string
	Version                  string
	ContractHash             string
	PlanHash                 string
	Delivery                 DeliveryContract
	Stages                   map[string]StageContract
	Adoption                 *AdoptionContract
	AdoptionBaselinePlanHash string
}

type Authority struct {
	PlanHash              string `json:"planHash"`
	LifecycleContractHash string `json:"lifecycleContractHash"`
	LifecycleVersion      string `json:"lifecycleVersion"`
	PackageRef            string `json:"packageRef"`
}

// Evidence is an immutable content-addressed proof produced by the operation
// named in the ResolvedPlan lifecycle contract. Ref is a local owner-custody
// path or another stable identifier; Digest always identifies its exact bytes.
type Evidence struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}

type Operation struct {
	ID             string     `json:"id"`
	Stage          string     `json:"stage"`
	OperationRef   string     `json:"operationRef"`
	Status         string     `json:"status"`
	Attempt        uint64     `json:"attempt"`
	StartedAt      time.Time  `json:"startedAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	CompletedAt    time.Time  `json:"completedAt,omitempty"`
	Authority      Authority  `json:"authority"`
	Evidence       []Evidence `json:"evidence"`
	LastError      string     `json:"lastError,omitempty"`
	RecoveryRef    string     `json:"recoveryRef,omitempty"`
	PreviousDigest string     `json:"previousDigest,omitempty"`
	Digest         string     `json:"digest"`
	IntentDigest   string     `json:"intentDigest,omitempty"`
	Dispatched     bool       `json:"dispatched,omitempty"`
	DataDeleted    bool       `json:"dataDeleted,omitempty"`
}

type State struct {
	APIVersion       string      `json:"apiVersion"`
	WorkloadRef      string      `json:"workloadRef"`
	Authority        Authority   `json:"authority"`
	CurrentOperation string      `json:"currentOperation,omitempty"`
	Operations       []Operation `json:"operations"`
	UpdatedAt        time.Time   `json:"updatedAt"`
	StateDigest      string      `json:"stateDigest"`
}

type BeginRequest struct {
	IntentDigest string
	ID           string
	Stage        string
	OperationRef string
	Now          time.Time
	// ExclusiveApplyHeld is set only by an Apply that holds, right now, the
	// workspace's exclusive lifecycle-mutation lock and the exact output-root
	// lock. Both are operating-system advisory locks owned by the open file
	// description, so the kernel releases them when their holder dies, SIGKILL
	// included. While the caller holds them no other Apply can be running in
	// this workspace, and a still-running Apply operation in the state can only
	// belong to a process that is gone. Begin then records that operation as
	// abandoned and admits the new Apply. It has no effect on any other
	// operation kind.
	ExclusiveApplyHeld bool
	// ConfirmManualRecovery is set only when the operator explicitly confirms
	// manual recovery (--confirm-manual-recovery). It allows a new stackkit.setup
	// operation to supersede a prior recovery-required stackkit.setup operation
	// (for example after a re-apply changed the plan hash); leaving it false
	// keeps Begin fail-closed.
	ConfirmManualRecovery bool
}

type TransitionRequest struct {
	// DataDeleted records the disposition of a verified terminal removal result.
	DataDeleted bool
	// ConfirmManualRecovery is set only when the operator explicitly confirms
	// manual recovery (--confirm-manual-recovery). It allows reopening a
	// recovery-required stackkit.setup operation back into StatusRunning so
	// setup dispatch, result sealing, and terminal journaling can complete;
	// leaving it false keeps Transition fail-closed.
	ConfirmManualRecovery bool
	ID                    string
	Status                string
	Evidence              []Evidence
	LastError             string
	RecoveryRef           string
	Now                   time.Time
}

type Store struct {
	Workspace string
}

func newState(contract Contract) State {
	return State{
		APIVersion: APIVersion, WorkloadRef: contract.WorkloadRef,
		Authority:  authorityFromContract(contract),
		Operations: []Operation{},
	}
}

func authorityFromContract(contract Contract) Authority {
	return Authority{
		PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash,
		LifecycleVersion: contract.Version, PackageRef: contract.PackageRef,
	}
}

func validateAuthority(authority Authority) error {
	if !digestPattern.MatchString(authority.PlanHash) ||
		!digestPattern.MatchString(authority.LifecycleContractHash) ||
		!contractIDPattern.MatchString(authority.PackageRef) ||
		strings.TrimSpace(authority.LifecycleVersion) == "" {
		return errors.New("application lifecycle authority is invalid")
	}
	return nil
}

func currentOperation(state State) *Operation {
	if len(state.Operations) == 0 {
		return nil
	}
	return &state.Operations[len(state.Operations)-1]
}
