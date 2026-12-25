package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// nativeRemovalLocalBinding is the placement this workspace owns: its Owner
// custody, or on a Modern Homelab Cloud member, its member custody.
func nativeRemovalLocalBinding(workspace string) (localevidence.LocalBinding, error) {
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err == nil {
		return owner.Binding, nil
	}
	var denial *localevidence.MemberSigningDenial
	if !errors.As(err, &denial) {
		return localevidence.LocalBinding{}, err
	}
	custody, custodyErr := fleetmember.LoadCustody(workspace)
	if custodyErr != nil {
		return localevidence.LocalBinding{}, custodyErr
	}
	return custody.Binding, nil
}

// verifyMemberRemovalGrant runs on a Cloud member before any removal work:
// the Home-signed grant for exactly this workload and data choice, the plan
// the member holds, signed after its held admission and its last Apply
// (appliedAt). A workspace with Owner custody refuses a grant: it authorizes
// its own removals. It reports whether the workspace is a member.
func verifyMemberRemovalGrant(workspace string, options architectureV2ExecutionCLIOptions, appliedAt, now time.Time) (bool, error) {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return false, err
	}
	if !member {
		if options.homeGrantPath != "" {
			return false, errors.New("--home-authorization is for a Cloud member; this workspace holds its own Owner custody")
		}
		return false, nil
	}
	if options.homeGrantPath == "" {
		return true, fleetmember.ErrWorkloadRemovalRequired
	}
	if len(options.workloadRefs) > 1 || strings.TrimSpace(options.workloadRef) == "" {
		return true, errors.New("a Cloud member removes one workload per Home grant")
	}
	path := options.homeGrantPath
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspace, path)
	}
	file, err := os.Open(path) // #nosec G304 -- the operator or the Homelab agent names the relayed public grant
	if err != nil {
		return true, fmt.Errorf("read the Home removal grant: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil {
		return true, fmt.Errorf("read the Home removal grant: %w", err)
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if err != nil {
		return true, err
	}
	disposition := strings.TrimSpace(options.dataDisposition)
	if disposition == "" {
		disposition = fleetmember.DataDispositionRetain
	}
	_, err = fleetmember.VerifyWorkloadRemoval(custody, raw, strings.TrimSpace(options.workloadRef), disposition, appliedAt, now)
	return true, err
}

// errNoLocalWorkloadPlacement: the current Apply placed the workload on
// another node or not at all. noLocalWorkloadPlacement keeps the refusal's
// text unchanged for every workspace that is not a member.
var errNoLocalWorkloadPlacement = errors.New("workload has no local placement")

type noLocalWorkloadPlacement struct{ text string }

func (e noLocalWorkloadPlacement) Error() string        { return e.text }
func (e noLocalWorkloadPlacement) Is(target error) bool { return target == errNoLocalWorkloadPlacement }

const memberWorkloadAbsentSchema = "stackkit.member-workload-removal-result/v1"

// reportMemberWorkloadAbsent ends a Cloud member's removal of a workload its
// current Apply does not run here as absent, so a repeated or interrupted
// removal ends in the same state. Other workspaces keep the refusal.
func reportMemberWorkloadAbsent(workspace string, options architectureV2ExecutionCLIOptions) (bool, error) {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil || !member {
		return false, err
	}
	if options.removalJSON {
		document, err := json.Marshal(map[string]string{"apiVersion": memberWorkloadAbsentSchema, "workloadRef": options.workloadRef, "status": "absent"})
		if err != nil {
			return true, err
		}
		output := options.removalOutput
		if output == nil {
			output = os.Stdout
		}
		_, err = fmt.Fprintln(output, string(document))
		return true, err
	}
	printSuccess("Workload %s is not applied on this member; nothing to remove", options.workloadRef)
	return true, nil
}

// defaultMemberRemovalPlacement prepares a Cloud member's removal: its
// evidence key must be certified for the plan it holds, and its own Site,
// node and execution channel come from its member custody when none were
// given: a member removes only what runs on itself.
func defaultMemberRemovalPlacement(workspace string, options *architectureV2ExecutionCLIOptions) error {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil || !member {
		return err
	}
	// The member evidence key certificate names the plan the member holds.
	// Between `fleet update-plan` and `fleet import-member-key` it names the
	// previous one and nothing the member records verifies.
	// An expired certificate still names the plan. Home cannot renew it once it
	// ended the member's access, and Home's grant is what allows the removal.
	if _, err := fleetmember.LoadIssuedMemberEvidence(workspace); err != nil {
		return fmt.Errorf("member_removal_key_not_imported: this member holds no Home-certified evidence key for the plan it holds; run `stackkit fleet import-member-key` with Home's certificate for the updated plan first: %w", err)
	}
	if options.localSiteRef != "" || options.localNodeRef != "" || options.localChannelRef != "" {
		return nil
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if err != nil {
		return err
	}
	options.localSiteRef, options.localNodeRef, options.localChannelRef = custody.Binding.SiteRef, custody.Binding.NodeRef, custody.Binding.ChannelRef
	return nil
}

// defaultOwnerRemovalPlacement names the server the homelab's Owner custody
// belongs to when the person named none, the way Apply does: an application is
// removed on the server the command runs on.
func defaultOwnerRemovalPlacement(workspace string, options *architectureV2ExecutionCLIOptions) error {
	if options.localSiteRef != "" || options.localNodeRef != "" || options.localChannelRef != "" {
		return nil
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return err
	}
	options.localSiteRef, options.localNodeRef, options.localChannelRef = owner.Binding.SiteRef, owner.Binding.NodeRef, owner.Binding.ChannelRef
	return nil
}
