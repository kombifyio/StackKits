package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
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
		return execute()
	})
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
