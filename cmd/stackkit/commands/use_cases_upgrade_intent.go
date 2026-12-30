package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// requireApplicationReleaseSpecHash refuses when the StackSpec no longer has
// the canonical hash a release change was admitted on.
func requireApplicationReleaseSpecHash(service *architecturev2.Service, specPath, hash string) error {
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	if current.SpecHash != hash {
		return fmt.Errorf("intent changed after the release change was admitted (spec hash %s); nothing was accepted", current.SpecHash)
	}
	return nil
}

// replaceableApplicationRelease returns the open release operation of the
// workload that a new forward change accepts: a completed checkpoint whose
// target release is applied. Any other open operation refuses the change and
// is named in the refusal. A moved database is accepted only by its owner or by
// a further move of that same component: neither an update of the application,
// which may run on its own, nor a move of another component removes the prior
// database.
func replaceableApplicationRelease(wd, workload, component string) (string, error) {
	open, found, err := applicationrelease.OpenFor(wd, workload)
	if err != nil || !found {
		return "", err
	}
	applied, err := applicationReleaseTargetApplied(wd, open)
	if err != nil {
		return "", err
	}
	if !applied || open.ComponentRef != "" && component != open.ComponentRef {
		return "", &applicationUpdateRefusal{reason: updateRefusedOperationOpen, open: &open, err: fmt.Errorf("release operation %s still governs %s (%s); roll it back or finalize it first", open.OperationID, workload, open.State)}
	}
	return open.OperationID, nil
}

// applicationReleaseTargetApplied reports whether a completed checkpoint's
// target release is the one this node's runtime custody starts.
func applicationReleaseTargetApplied(wd string, record applicationrelease.Record) (bool, error) {
	if record.State != applicationrelease.StateCheckpointed {
		return false, nil
	}
	image, applied, err := nativehost.PersistedApplicationEntryImage(wd, record.ComposeProject, record.ReleasedComponent())
	if err != nil {
		return false, err
	}
	return applied && image == record.TargetImage.Ref+"@"+record.TargetImage.Digest, nil
}

// acceptReplacedApplicationRelease finalizes the open operation a new forward
// change replaces. The caller holds the lifecycle lock; the operation is
// checked again under it.
func acceptReplacedApplicationRelease(ctx context.Context, wd string, open applicationrelease.Record) error {
	applied, err := applicationReleaseTargetApplied(wd, open)
	if err != nil {
		return err
	}
	if !applied {
		return fmt.Errorf("release operation %s changed to %s before it was accepted", open.OperationID, open.State)
	}
	runtime, err := restoreactivation.NewDockerRuntime(wd)
	if err != nil {
		return err
	}
	_, _, err = finalizeApplicationReleaseLocked(ctx, wd, runtime, open.OperationID)
	return err
}

// persistApplicationReleaseIntent switches the StackSpec from one exact
// release intent to the other; an already switched spec is left as it is.
func persistApplicationReleaseIntent(wd string, service *architecturev2.Service, specPath, fromHash string, to []byte) error {
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	candidate, err := service.ValidateStackSpec(to)
	if err != nil {
		return err
	}
	if current.SpecHash == candidate.SpecHash {
		return nil
	}
	if current.SpecHash != fromHash {
		return fmt.Errorf("intent changed after the release checkpoint (spec hash %s); restore it before continuing", current.SpecHash)
	}
	_, err = stackspecintent.Persist(stackspecintent.Request{WorkspaceRoot: wd, SpecPath: specPath, Candidate: candidate.CanonicalStackSpec, ExpectedSpecHash: fromHash, BuildVersion: version, Authority: service})
	return err
}

// admitApplicationReleaseIntent admits the intent change of one scoped release
// change. A Standard single-node installation needs only the Owner's approval.
// A node Homelab manages changes its intent only under the exact
// application-release.update capability Homelab issued for this use case,
// release, digest and release kind, verified offline against the
// Owner-approved trust, as the managed transfer steps are; the returned
// authority is kept in the owner-signed record. Both modes run on one node of
// one site: a multi-node intent changes through Advanced change sets.
func admitApplicationReleaseIntent(workspace string, canonical []byte, plan generationartifact.VerifiedPlan, slug string, target resolvedplan.ComponentReleaseOverride, o useCaseUpgradeOptions, resolveInstalled func() (string, error)) (*applicationrelease.ManagedAuthority, error) {
	var document struct {
		Nodes []json.RawMessage `json:"nodes"`
		Sites []json.RawMessage `json:"sites"`
	}
	if err := json.Unmarshal(canonical, &document); err != nil {
		return nil, err
	}
	managed, err := applicationReleaseIntentManaged(workspace, canonical)
	if err != nil {
		return nil, refuseUpdate(updateRefusedIntent, "%v", err)
	}
	if len(document.Nodes) != 1 || len(document.Sites) != 1 {
		return nil, refuseUpdate(updateRefusedIntent, "a scoped release change runs on a single-node installation; a multi-node intent changes through Homelab Advanced change sets")
	}
	if !managed {
		if o.automatic || strings.TrimSpace(o.capability) != "" {
			return nil, refuseUpdate(updateRefusedIntent, "a standalone installation updates without a Homelab capability; this node holds no Advanced trust")
		}
		return nil, nil
	}
	refuse := func(err error) error {
		if reason, ok := advancedcapability.Reason(err); ok {
			if o.automatic && reason == advancedcapability.ReasonCapabilityScopeMismatch {
				return refuseUpdate(string(reason), "%v. Check the current image and owner intent with stackkit use-cases inspect-update %s --json before requesting another grant", err, slug)
			}
			return refuseUpdate(string(reason), "%v", err)
		}
		return refuseUpdate(updateRefusedIntent, "%v", err)
	}
	if strings.TrimSpace(o.capability) == "" {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonCapabilityRequired, Field: "capability", Detail: "a release change on a Homelab-managed node requires its exact application-release.update capability; nothing was stopped"})
	}
	raw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, o.capability), maxAdvancedTrustBundleBytes, "Advanced capability")
	if err != nil {
		return nil, refuse(err)
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonCapabilityScopeMismatch, Field: "ownerRef", Detail: "verified local Owner custody is required"})
	}
	trusted, err := advancedtrust.Load(workspace)
	if err != nil {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonTrustBundleUnavailable, Field: "trustBundle", Detail: "verified Owner-approved local trust is required"})
	}
	var local struct {
		StackID string `json:"stackId"`
	}
	if err := json.Unmarshal(plan.Canonical(), &local); err != nil {
		return nil, refuse(err)
	}
	// The kind names what Homelab signed, not what this catalog lists: a
	// release accepted as untested stays one when a later catalog admits it.
	kind := "tested"
	if o.acceptUntested || !target.Tested {
		kind = "untested"
	}
	trust := trusted.TrustBundle()
	grant, err := advancedcapability.Verify(raw, advancedcapability.Request{
		Now: time.Now().UTC(), TrustBundle: &trust, StackID: local.StackID, OwnerRef: owner.OwnerRef,
		Operation:                              advancedcapability.OperationApplicationReleaseUpdate,
		ApplicationRelease:                     &advancedcapability.ApplicationRelease{ComponentRef: o.component, ReleaseKind: kind, TargetDigest: target.Digest, TargetRelease: target.Version, UseCaseRef: slug},
		AutomaticApplicationUpdate:             o.automatic,
		ResolveInstalledPlatformManifestDigest: resolveInstalled,
	})
	if err != nil {
		return nil, refuse(err)
	}
	if o.automatic {
		// Docker inspection runs after Verify takes its clock sample.
		// An expired grant cannot start a checkpoint after a slow read.
		now := time.Now().UTC()
		deadline, err := time.Parse(time.RFC3339, grant.ApplicationRelease.ExecuteBefore)
		if err != nil || !now.Before(deadline) || !now.Before(grant.ExpiresAt) {
			return nil, refuseUpdate(string(advancedcapability.ReasonCapabilityExpired), "automatic application update authorization expired during inspection")
		}
	}
	digest := sha256.Sum256(raw)
	authority := &applicationrelease.ManagedAuthority{CapabilityID: grant.CapabilityID, CapabilitySHA256: "sha256:" + hex.EncodeToString(digest[:]), IssuerID: grant.IssuerID, KeyID: grant.KeyID}
	// A fixture capability's forced failure is the issuer's signed choice; the
	// owner-signed record keeps it so a resumed update fails the same way.
	if grant.ApplicationRelease != nil && grant.ApplicationRelease.TestFault != nil {
		authority.TestFault = grant.ApplicationRelease.TestFault.Stage
	}
	return authority, nil
}

// applicationReleaseIntentManaged reports whether the intent is Homelab
// managed (Advanced): install.mode advanced or an imported Advanced trust.
func applicationReleaseIntentManaged(workspace string, canonical []byte) (bool, error) {
	var document struct {
		Install struct {
			Mode string `json:"mode"`
		} `json:"install"`
	}
	if err := json.Unmarshal(canonical, &document); err != nil {
		return false, err
	}
	return advancedManagedIntent(workspace, document.Install.Mode)
}
