package commands

import (
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

// Removal keeps the last Compose recipe even after --delete-data. Only a
// completed deletion of the last Apply of this exact workload can turn its
// retained recipe into a fresh install. The adapter also checks live absence.
func applicationDataDeleted(workspace, workload, node string, volumes []string) (bool, error) {
	const directory = ".stackkit/evidence/removal/terminal"
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return false, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer tx.Close()
	exists, _, err := tx.Exists(directory)
	if err != nil || !exists {
		return false, err
	}
	last, _, _, err := readNewestSignedApplyWhere(workspace, root, func(record architecturev2.RetainedApplyRecord) bool {
		return record.PlacesWorkload(workload, node)
	})
	if errors.Is(err, errNoRetainedApply) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	local, err := nativeRemovalLocalBinding(workspace)
	if err != nil || local.NodeRef != node {
		return false, err
	}
	if !sha256DigestPattern.MatchString(last.RequestDigest()) {
		return false, errors.New("retained application has no applied request digest")
	}
	retired, found, err := nativehost.ReadRetiredApplicationRuntime(workspace, last.RequestDigest(), workload)
	if err != nil || !found {
		return false, err
	}
	project := localbackuppolicy.StandaloneComposeProjectName(workload, node)
	if retired.ComposeProject != project {
		return false, nil
	}
	names := make([]string, 0, len(volumes))
	for _, v := range retired.Volumes {
		if v.LogicalName == "" || v.Name != project+"_"+v.LogicalName {
			return false, nil
		}
		names = append(names, v.LogicalName)
	}
	slices.Sort(names)
	if !slices.Equal(names, volumes) {
		return false, nil
	}
	entries, err := tx.Walk(directory)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Path == directory && entry.Info.IsDir() {
			continue
		}
		if path.Dir(entry.Path) != directory || !entry.Info.Mode().IsRegular() {
			return false, errors.New("invalid application removal evidence path")
		}
		evidence, err := readTerminalRemoval(tx, entry.Path)
		if err != nil {
			return false, err
		}
		if evidence.Authority.WorkloadRef != workload || evidence.Authority.DataDisposition != workloadremoval.DataDispositionDelete ||
			!removesLastApply(evidence, last, local) {
			continue
		}
		if err := verifyLocalRemovalAuthorization(workspace, evidence); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func readTerminalRemoval(tx *confinedfs.Transaction, file string) (workloadremoval.Evidence, error) {
	raw, _, err := tx.ReadStableBounded(file, 1<<20)
	if err != nil {
		return workloadremoval.Evidence{}, err
	}
	evidence, err := workloadremoval.ParseEvidence(raw)
	if err != nil || path.Base(file) != strings.TrimPrefix(evidence.EvidenceDigest, "sha256:")+".json" {
		return workloadremoval.Evidence{}, errors.New("invalid application removal evidence")
	}
	return evidence, nil
}

// removesLastApply reports whether the evidence removed the exact placement of
// the newest Apply that ran its workload here. A later Apply, for example a
// rollback or a new installation, ends the validity of older evidence.
func removesLastApply(evidence workloadremoval.Evidence, last architecturev2.RetainedApplyRecord, local localevidence.LocalBinding) bool {
	a := evidence.Authority
	requested, err := time.Parse(time.RFC3339Nano, a.RequestedAt)
	return err == nil && requested.After(last.AppliedAt) &&
		a.AppliedRequestDigest == last.RequestDigest() && a.PlanHash == last.Binding.PlanHash &&
		a.SiteRef == local.SiteRef && a.NodeRef == local.NodeRef && a.ExecutionChannelRef == local.ChannelRef &&
		slices.ContainsFunc(last.Workloads, func(w architecturev2.AppliedWorkloadIdentity) bool {
			return w.WorkloadRef == a.WorkloadRef && w.InstanceRef == a.InstanceRef && w.RequirementID == a.RequirementID &&
				w.RuntimeOwnerRef == a.RuntimeOwnerRef && slices.ContainsFunc(w.Placements, func(p architecturev2.AppliedWorkloadPlacement) bool {
				return p.NodeRef == local.NodeRef && p.SiteRef == local.SiteRef && (p.ExecutionChannelRef == "" || p.ExecutionChannelRef == local.ChannelRef)
			})
		})
}

func verifyLocalRemovalAuthorization(workspace string, evidence workloadremoval.Evidence) error {
	payload, err := evidence.AuthorizationBytes()
	if err != nil {
		return err
	}
	signature := evidence.Authority.Authorization
	return localevidence.VerifyLocalLifecycleMutation(workspace, payload, localevidence.OwnerLifecycleMutationSignature{
		OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value,
	})
}
