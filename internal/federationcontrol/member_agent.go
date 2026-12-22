package federationcontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	memberAgentPolicyPath   = ".stackkit/custody/federation-control/member-agent-policy.json"
	memberAgentPolicySchema = "stackkit.member-control-agent-policy/v1"
)

// memberAgentPolicyState is the Cloud member's record of the outbound control
// policy it holds, signed with its Home-certified member evidence key under
// the member control-agent domain. Like the Home record it carries digests
// and the closed action list only.
type memberAgentPolicyState struct {
	Schema    string                                `json:"schema"`
	StackID   string                                `json:"stackId"`
	Binding   localevidence.LocalBinding            `json:"binding"`
	Policy    agentPolicyRecord                     `json:"policy"`
	Signature localevidence.MemberEvidenceSignature `json:"signature"`
}

// holdMemberOutboundOnly is the control agent of a Modern Homelab's Cloud
// member. The member never receives control: it refuses an admitted
// receiver, a target that is not its own certified node or stack, and a
// member key Home has not certified or whose certificate is no longer valid.
// Bind records the policy, the removal step holds that no receiver appeared,
// and Verify reads the record back against the certified key.
func (o *agentOperations) holdMemberOutboundOnly(p nativehost.FederationControlAgentApplyPolicy, status string) error {
	evidence, err := fleetmember.LoadMemberEvidence(o.root, o.now().UTC())
	if err != nil {
		return fmt.Errorf("control agent: this member has no valid Home-certified key: %w", err)
	}
	binding := evidence.Custody.Binding
	if binding.SiteRef != p.SiteRef || binding.NodeRef != p.NodeRef || binding.ChannelRef != p.ExecutionChannelRef {
		return errors.New("control agent: target is not this member's certified node")
	}
	if evidence.Custody.StackID != p.StackID {
		return errors.New("control agent: target belongs to another stack than this member's")
	}
	if p.SiteKind != "cloud" {
		return errors.New("control agent: a Modern Homelab member is a Cloud server")
	}
	switch _, err := readPrivate(o.root, custodyPath, 2<<20); {
	case err == nil:
		return errors.New("control agent: a control receiver is admitted on this member; a Modern Homelab member accepts no control path")
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	want := memberAgentPolicyState{
		Schema: memberAgentPolicySchema, StackID: p.StackID, Binding: binding,
		Policy: newAgentPolicyRecord(p),
	}
	switch status {
	case "bound":
		unsigned, err := json.Marshal(want)
		if err != nil {
			return err
		}
		if want.Signature, err = localevidence.SignMemberControlAgentPolicy(evidence.Key, unsigned); err != nil {
			return err
		}
		raw, err := json.Marshal(want)
		if err != nil {
			return err
		}
		return writePrivate(o.root, memberAgentPolicyPath, raw)
	case "ready":
		got, err := readMemberAgentPolicy(o.root, evidence)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			return errors.New("control agent: the member policy record differs from the governed control policy")
		}
	}
	return nil
}

// readMemberAgentPolicy returns the member record after its signature
// verified against the certified member key and its binding and stack
// matched the member custody.
func readMemberAgentPolicy(root string, evidence fleetmember.MemberEvidence) (memberAgentPolicyState, error) {
	raw, err := readPrivate(root, memberAgentPolicyPath, 256<<10)
	if err != nil {
		return memberAgentPolicyState{}, fmt.Errorf("control agent: read the member policy record: %w", err)
	}
	var got memberAgentPolicyState
	if err := json.Unmarshal(raw, &got); err != nil {
		return memberAgentPolicyState{}, fmt.Errorf("control agent: decode the member policy record: %w", err)
	}
	signature := got.Signature
	got.Signature = localevidence.MemberEvidenceSignature{}
	unsigned, err := json.Marshal(got)
	if err != nil {
		return memberAgentPolicyState{}, err
	}
	if err := localevidence.VerifyMemberControlAgentPolicy(unsigned, signature, evidence.Public); err != nil {
		return memberAgentPolicyState{}, fmt.Errorf("control agent: member policy record: %w", err)
	}
	if got.Schema != memberAgentPolicySchema || got.Binding != evidence.Custody.Binding || got.StackID != evidence.Custody.StackID {
		return memberAgentPolicyState{}, errors.New("control agent: the member policy record belongs to another node or stack")
	}
	return got, nil
}

// VerifyAgentPolicyRecord reads this node's outbound control-agent record
// back, on Home against the Owner key and on a Cloud member against its
// Home-certified key, and requires it to hold exactly what this node applied:
// the stack, the applied artifact, the provider contract and the action list.
// A record of an older plan, an empty record or another signed custody state
// in its place fails. Either node must hold no admitted receiver.
func VerifyAgentPolicyRecord(root string, now time.Time, binding localevidence.LocalBinding, want nativehost.FederationControlAgentRecordExpectation) error {
	if want.StackID == "" || want.ArtifactDigest == "" || want.ContractHash == "" || len(want.Actions) == 0 {
		return errors.New("control agent: the applied control policy is incomplete")
	}
	switch _, err := readPrivate(root, custodyPath, 2<<20); {
	case err == nil:
		return errors.New("control agent: a control receiver is admitted on this node; a Modern Homelab node accepts no control path")
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	var record agentPolicyRecord
	owner, err := localevidence.LoadOwnerCustody(root)
	var member *localevidence.MemberSigningDenial
	switch {
	case errors.As(err, &member):
		evidence, err := fleetmember.LoadMemberEvidence(root, now)
		if err != nil {
			return fmt.Errorf("control agent: this member has no valid Home-certified key: %w", err)
		}
		if evidence.Custody.Binding != binding {
			return errors.New("control agent: this member is certified for another server")
		}
		state, err := readMemberAgentPolicy(root, evidence)
		if err != nil {
			return err
		}
		record = state.Policy
	case err != nil:
		return err
	default:
		if owner.Binding != binding {
			return errors.New("control agent: this workspace's custody belongs to another server")
		}
		if err := readState(root, agentPolicyPath, &record); err != nil {
			return fmt.Errorf("control agent: read the Home policy record: %w", err)
		}
	}
	if record.PolicyDigest == "" || record.StackID != want.StackID || record.ArtifactDigest != want.ArtifactDigest ||
		record.ContractHash != want.ContractHash || !reflect.DeepEqual(record.Actions, want.Actions) {
		return errors.New("control agent: the recorded control policy is not the one this server applied; run stackkit apply on this server")
	}
	return nil
}

// RemoveAgentPolicy deletes this node's outbound control-agent record, the
// Home Owner's or the Cloud member's, without following links, and makes the
// removal durable. Removing a record that is already gone succeeds and
// reports false.
func RemoveAgentPolicy(root string) (bool, error) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return false, err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer tx.Close()
	removed := false
	for _, path := range []string{agentPolicyPath, memberAgentPolicyPath} {
		exists, info, err := tx.Exists(path)
		if err != nil {
			return removed, fmt.Errorf("control agent: inspect %s: %w", path, err)
		}
		if !exists {
			continue
		}
		if info.IsDir() {
			return removed, fmt.Errorf("control agent: %s is not a record", path)
		}
		if err := tx.RemoveRegularFile(path, info); err != nil {
			return removed, fmt.Errorf("control agent: remove %s: %w", path, err)
		}
		removed = true
	}
	if removed {
		if _, err := tx.SyncDirectory(filepath.ToSlash(filepath.Dir(agentPolicyPath))); err != nil {
			return removed, fmt.Errorf("control agent: make the removal durable: %w", err)
		}
	}
	return removed, nil
}

func writePrivate(root, path string, raw []byte) error {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer fs.Close()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	dir := filepath.ToSlash(filepath.Dir(path))
	if err = tx.MkdirAll(dir, 0700); err != nil {
		return err
	}
	view, err := fs.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(path, raw)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("control: custody not durable")
	}
	_, err = tx.SyncDirectory(dir)
	return err
}
