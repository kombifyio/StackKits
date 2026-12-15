package servicecontrol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// UpdateIntent is a read-only projection of the verified owner intent.
type UpdateIntent struct {
	ServiceKey string
	State      string
	Revision   uint64
	Digest     string
}

// VerifyReleaseIntent verifies the unchanged owner-signed running ledger
// without consulting the generated plan, which may have changed during the
// release. The caller must hold lifecycle custody across verification and the
// effect it admits; this function does not acquire a lifecycle lock.
func VerifyReleaseIntent(workspace string, expected UpdateIntent) error {
	if !contractIDPattern.MatchString(expected.ServiceKey) || expected.State != DesiredRunning || expected.Revision == 0 || expected.Digest == "" {
		return fmt.Errorf("invalid expected release intent")
	}
	root, err := filepath.Abs(workspace)
	if err != nil || workspace == "" {
		return fmt.Errorf("invalid release intent workspace")
	}
	c := &Controller{workspace: filepath.Clean(root), signer: ownerSigner{}}
	owner, err := c.signer.OwnerRef(c.workspace)
	if err != nil || owner == "" {
		return fmt.Errorf("invalid owner identity")
	}
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil {
		return err
	}
	if !exists || state.OwnerRef != owner || state.Revision != expected.Revision {
		return fmt.Errorf("release intent ledger changed or is unavailable")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if fmt.Sprintf("sha256:%x", sum) != expected.Digest {
		return fmt.Errorf("release intent ledger digest changed")
	}
	for key, desired := range state.Services {
		if !contractIDPattern.MatchString(key) || desired.State != DesiredRunning {
			return fmt.Errorf("release intent has an invalid or stopped service")
		}
	}
	if desired, ok := state.Services[expected.ServiceKey]; !ok || desired.State != DesiredRunning {
		return fmt.Errorf("release intent does not name a running service")
	}
	return nil
}

// ObserveUpdateIntent resolves a single managed service and observes the whole
// signed ledger: an upgrade can also start a stopped dependency.
func (c *Controller) ObserveUpdateIntent(moduleID string) (UpdateIntent, error) {
	if c == nil || c.signer == nil || c.verifyPlan == nil || !contractIDPattern.MatchString(moduleID) {
		return UpdateIntent{}, fmt.Errorf("invalid update intent identity")
	}
	authority, err := c.authority()
	if err != nil {
		return UpdateIntent{}, err
	}
	var key string
	for _, definition := range authority.Services {
		if definition.ModuleID == moduleID {
			if key != "" {
				return UpdateIntent{}, fmt.Errorf("ambiguous managed service for module %s", moduleID)
			}
			key = definition.Key
		}
	}
	if key == "" {
		return UpdateIntent{}, fmt.Errorf("no managed service for module %s", moduleID)
	}
	owner, err := c.signer.OwnerRef(c.workspace)
	if err != nil || owner == "" {
		return UpdateIntent{}, fmt.Errorf("invalid owner identity")
	}
	result := UpdateIntent{ServiceKey: key, State: "plan_default"}
	state, exists, err := c.loadSignedStateIfExists()
	if err != nil || !exists {
		return result, err
	}
	if state.OwnerRef != owner || state.Revision == 0 {
		return UpdateIntent{}, fmt.Errorf("invalid signed desired-state identity")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return UpdateIntent{}, err
	}
	sum := sha256.Sum256(raw)
	result.Revision, result.Digest = state.Revision, fmt.Sprintf("sha256:%x", sum)
	for serviceKey, desired := range state.Services {
		if !contractIDPattern.MatchString(serviceKey) || (desired.State != DesiredRunning && desired.State != DesiredStopped) {
			return UpdateIntent{}, fmt.Errorf("invalid signed desired service")
		}
		if desired.State == DesiredStopped {
			result.State = DesiredStopped
		}
	}
	if result.State == DesiredStopped {
		return result, nil
	}
	if desired, found := state.Services[key]; found {
		if err := requireDesiredServiceAuthority(state, desired, authority); err != nil {
			return UpdateIntent{}, err
		}
		result.State = DesiredRunning
	}
	return result, nil
}
