package servicecontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

type DesiredService struct {
	State     string                 `json:"state"`
	ChangedAt time.Time              `json:"changedAt"`
	Binding   *DesiredServiceBinding `json:"binding,omitempty"`
}

// DesiredServiceBinding retains a stopped service's original signed authority
// when an unrelated service is controlled under a later plan.
type DesiredServiceBinding struct {
	PlanHash            string `json:"planHash"`
	ServiceContractHash string `json:"serviceContractHash"`
}

type DesiredState struct {
	APIVersion          string                                  `json:"apiVersion"`
	OwnerRef            string                                  `json:"ownerRef"`
	PlanHash            string                                  `json:"planHash"`
	ServiceContractHash string                                  `json:"serviceContractHash"`
	Revision            uint64                                  `json:"revision"`
	Services            map[string]DesiredService               `json:"services"`
	UpdatedAt           time.Time                               `json:"updatedAt"`
	Signature           localevidence.OwnerPolicyStateSignature `json:"signature"`
}

type signer interface {
	OwnerRef(string) (string, error)
	Sign(string, []byte) (localevidence.OwnerPolicyStateSignature, error)
	Verify(string, []byte, localevidence.OwnerPolicyStateSignature) error
}

// Read the signed intent under the same lifecycle lock as the adapter call.
// A restart admitted remotely can arrive after a local stop. Only an explicit
// start may change that intent back to running.
func (c *Controller) loadMutationState(authority runtimeAuthority, serviceKey, action string) (DesiredState, error) {
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil {
		return DesiredState{}, err
	}
	if exists {
		// Authenticate the whole ledger, but bind only the requested service.
		// Every retained legacy entry keeps the authority that signed it.
		for key, desired := range state.Services {
			if desired.Binding == nil {
				desired.Binding = &DesiredServiceBinding{PlanHash: state.PlanHash, ServiceContractHash: state.ServiceContractHash}
				state.Services[key] = desired
			}
		}
		if desired, found := state.Services[serviceKey]; found {
			if desired.State != DesiredRunning && desired.State != DesiredStopped {
				return DesiredState{}, &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
			}
			if err := requireDesiredServiceAuthority(state, desired, authority); err != nil {
				if desired.State == DesiredStopped {
					return DesiredState{}, err
				}
				delete(state.Services, serviceKey)
			}
			if action == ActionRestart && desired.State == DesiredStopped {
				return DesiredState{}, &Error{ReasonCode: ReasonServiceStopped, Message: "the owner stopped this service. Only an explicit start can resume it"}
			}
		}
		state.PlanHash, state.ServiceContractHash = authority.PlanHash, authority.ServiceContractHash
		return state, nil
	}
	ownerRef, err := c.signer.OwnerRef(c.workspace)
	if err != nil {
		return DesiredState{}, &Error{ReasonCode: "owner_custody_unavailable", Message: err.Error()}
	}
	return DesiredState{APIVersion: StateAPIVersion, OwnerRef: ownerRef, PlanHash: authority.PlanHash, ServiceContractHash: authority.ServiceContractHash, Services: map[string]DesiredService{}}, nil
}

func (c *Controller) loadSignedStateIfExists() (DesiredState, bool, error) {
	return readSignedStateIfExists(c.workspace, c.signer)
}

func readSignedStateIfExists(workspace string, verifier signer) (DesiredState, bool, error) {
	path := filepath.Join(workspace, filepath.FromSlash(stateRelativePath))
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DesiredState{}, false, nil
	}
	if err != nil {
		return DesiredState{}, false, err
	}
	var state DesiredState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		state.APIVersion != StateAPIVersion || state.Services == nil {
		return DesiredState{}, false, &Error{ReasonCode: reasonDesiredStateInvalid, Message: "desired service state is malformed"}
	}
	canonical, err := stateSigningBytes(state)
	if err != nil || verifier.Verify(workspace, canonical, state.Signature) != nil {
		return DesiredState{}, false, &Error{ReasonCode: "desired_state_signature_invalid", Message: "desired service state signature does not verify"}
	}
	return state, true, nil
}

func (c *Controller) persistState(state *DesiredState) error {
	canonical, err := stateSigningBytes(*state)
	if err != nil {
		return err
	}
	state.Signature, err = c.signer.Sign(c.workspace, canonical)
	if err != nil {
		return err
	}
	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateAtomic(c.workspace, stateRelativePath, append(payload, '\n'))
}

func (c *Controller) persistEvidence(value any) (string, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	relative := filepath.ToSlash(filepath.Join(evidenceRoot, digest+".json"))
	if err := writePrivateAtomic(c.workspace, relative, append(payload, '\n')); err != nil {
		return "", err
	}
	return "stackkit-evidence://service-control/sha256:" + digest, nil
}

func stateSigningBytes(state DesiredState) ([]byte, error) {
	state.Signature = localevidence.OwnerPolicyStateSignature{}
	return json.Marshal(state)
}

func writePrivateAtomic(workspace, relative string, payload []byte) error {
	directory := filepath.Dir(filepath.Join(workspace, filepath.FromSlash(relative)))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(filepath.ToSlash(relative), payload)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("service control evidence was not durably installed")
	}
	return root.VerifyPathIdentity()
}

type ownerSigner struct{}

func (ownerSigner) OwnerRef(workspace string) (string, error) {
	owner, err := localevidence.LoadOwnerCustody(workspace)
	return owner.OwnerRef, err
}
func (ownerSigner) Sign(workspace string, payload []byte) (localevidence.OwnerPolicyStateSignature, error) {
	return localevidence.SignOwnerPolicyState(workspace, payload)
}
func (ownerSigner) Verify(workspace string, payload []byte, signature localevidence.OwnerPolicyStateSignature) error {
	return localevidence.VerifyOwnerPolicyState(workspace, payload, signature)
}
