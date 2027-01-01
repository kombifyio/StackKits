package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

type publicUpgradeLifecycleSession interface {
	BeginJoin(string, string, string, string, string) (string, error)
	Transition(string, string) error
	Complete(string) error
	Close() error
	Record() lifecyclemutation.Record
}

func currentLifecycleMutationJoin(command string) (lifecyclemutation.JoinRequest, error) {
	join := lifecyclemutation.JoinRequest{
		OperationID:   strings.TrimSpace(lifecycleJoinOperation),
		Phase:         strings.TrimSpace(lifecycleJoinPhase),
		BinaryVersion: version,
		Nonce:         strings.TrimSpace(lifecycleJoinNonce),
		Command:       command,
	}
	if join.OperationID == "" && join.Phase == "" && join.Nonce == "" {
		return join, nil
	}
	executableDigest, err := lifecyclemutation.CurrentExecutableSHA256()
	if err != nil {
		return lifecyclemutation.JoinRequest{}, err
	}
	join.ExecutableSHA256 = executableDigest
	return join, nil
}

func admitLifecycleMutationBeforeObservability(
	workspace, command string,
	mutating bool,
) error {
	if mutating && preservesAdoptedApplication(command) {
		if err := (applicationlifecycle.Store{Workspace: workspace}).RequireNoAdoption(); err != nil {
			return err
		}
	}
	join, err := currentLifecycleMutationJoin(command)
	if err != nil {
		return err
	}
	if join.OperationID != "" || join.Phase != "" {
		return lifecyclemutation.InspectJoin(workspace, join)
	}
	if mutating {
		return lifecyclemutation.RequireIdle(workspace)
	}
	return nil
}

func withLifecycleMutation(
	workspace, command string,
	execute func() error,
) error {
	if preservesAdoptedApplication(command) {
		if err := (applicationlifecycle.Store{Workspace: workspace}).RequireNoAdoption(); err != nil {
			return err
		}
	}
	join, err := currentLifecycleMutationJoin(command)
	if err != nil {
		return err
	}
	return lifecyclemutation.WithIdleMutation(workspace, join, func() error {
		if preservesAdoptedApplication(command) {
			if err := (applicationlifecycle.Store{Workspace: workspace}).RequireNoAdoption(); err != nil {
				return err
			}
		}
		if err := recoverInterruptedOutputs(workspace); err != nil {
			// Generate, Plan and Apply refuse until it is settled; nothing else needs it.
			printWarning("The interrupted generation of this homelab could not be settled: %v", err)
		}
		return execute()
	})
}

// recoverInterruptedOutputs runs under the lifecycle mutation, before anything
// reads the saved plan: a generation that was cut off can have left none.
func recoverInterruptedOutputs(workspace string) (returnErr error) {
	if !outputsInterrupted(workspace) {
		return nil
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	return architecturev2.RecoverInterruptedOutputs(transaction)
}

func outputsInterrupted(workspace string) bool {
	entries, err := os.ReadDir(filepath.Join(workspace, ".stackkits-control", "output-journals"))
	return err == nil && len(entries) != 0
}

// recoverBeforeInspection does the same for a command that only looks, or that
// looks before it changes something. While another command changes this homelab,
// or where this user may not write, the look says itself what is missing. The
// child of an upgrade does it once it holds its claim.
func recoverBeforeInspection(workspace string) {
	if strings.TrimSpace(lifecycleJoinOperation) == "" && outputsInterrupted(workspace) {
		_ = withLifecycleMutation(workspace, "recover interrupted output", func() error { return nil })
	}
}

func preservesAdoptedApplication(command string) bool {
	switch command {
	case "apply", "generate", "setup", "remove", "destroy", "upgrade":
		return true
	}
	return false
}

func withLifecycleJoinIfPresent(
	workspace, command string,
	execute func() error,
) error {
	join, err := currentLifecycleMutationJoin(command)
	if err != nil {
		return err
	}
	if join.OperationID == "" && join.Phase == "" && join.Nonce == "" {
		return execute()
	}
	return lifecyclemutation.WithIdleMutation(workspace, join, func() error {
		if preservesAdoptedApplication(command) {
			if err := (applicationlifecycle.Store{Workspace: workspace}).RequireNoAdoption(); err != nil {
				return err
			}
		}
		return execute()
	})
}

func lifecycleChildFlags(operationID, phase, nonce string) []string {
	return []string{
		"--internal-lifecycle-operation", operationID,
		"--internal-lifecycle-phase", phase,
		"--internal-lifecycle-nonce", nonce,
	}
}

func executableFileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- This hashes the current or verified local lifecycle executable.
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
