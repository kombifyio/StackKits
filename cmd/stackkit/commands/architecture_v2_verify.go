package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// architectureV2AppliedRequestError carries a failure to load the applied
// runtime request custody, which Verify reports before any observation.
type architectureV2AppliedRequestError struct{ err error }

func (e *architectureV2AppliedRequestError) Error() string { return e.err.Error() }

// verifyArchitectureV2HostState observes the owner and runtime Verify
// reports. A host whose Inventory declares execution channels proves only its
// Apply evidence, except two hybrid cases whose channel dispatches only the
// remote owners: a managed Cloud Kit host, whose Cloud core and PocketID owner
// run under local owner custody, and a node of a Modern Homelab, whose core,
// applications and inter-site link run under its own custody. Verify observes
// those live. localOwners reports them.
func verifyArchitectureV2HostState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	offline, processRuntime bool,
	applied architecturev2.ApplyResultSummary,
	loadAppliedRequest func() (runtimeexecutor.ExecutionRequest, error),
) (owner architectureV2OwnerVerifySummary, runtime *architectureV2RuntimeVerifySummary, localOwners bool, err error) {
	modern := architectureV2ModernPlan(plan)
	localOwners = modern || processRuntime && architectureV2LocalCloudCoreOwner(workspaceRoot, plan)
	if processRuntime && !localOwners {
		owner, _, err = verifyArchitectureV2OwnerCustody(workspaceRoot)
		return owner, &architectureV2RuntimeVerifySummary{
			ExecutionMode: "standard-process", Live: false, Status: "verified-apply-evidence",
			ServiceCount: applied.RuntimeCount, ProbeCount: applied.HealthCount,
		}, false, err
	}
	var appliedRequest runtimeexecutor.ExecutionRequest
	if !offline {
		if appliedRequest, err = loadAppliedRequest(); err != nil {
			return architectureV2OwnerVerifySummary{}, nil, localOwners, &architectureV2AppliedRequestError{err: err}
		}
	}
	if modern {
		owner, runtime, err = verifyArchitectureV2ModernState(ctx, workspaceRoot, plan, manifest, offline, appliedRequest)
		return owner, runtime, localOwners, err
	}
	owner, runtime, err = verifyArchitectureV2LocalState(ctx, workspaceRoot, plan, manifest, offline, appliedRequest)
	return owner, runtime, localOwners, err
}

// architectureV2LocalCloudCoreOwner reports whether a Cloud Kit plan runs its
// Cloud core under this host's own local owner custody. A Fleet member, or a
// workspace without owner custody, never qualifies.
func architectureV2LocalCloudCoreOwner(workspaceRoot string, plan generationartifact.VerifiedPlan) bool {
	kitSlug, _, err := architectureV2LocalVerifyIdentity(plan)
	if err != nil || kitSlug != "cloud-kit" {
		return false
	}
	_, err = localevidence.LoadOwnerCustody(workspaceRoot)
	return err == nil
}

func verifyArchitectureV2OwnerCustody(workspaceRoot string) (architectureV2OwnerVerifySummary, localevidence.LocalBinding, error) {
	owner, err := localevidence.LoadOwnerCustody(workspaceRoot)
	var memberDenial *localevidence.MemberSigningDenial
	if errors.As(err, &memberDenial) {
		// A member verifies under the Home owner it joined and its own
		// Home-certified evidence key.
		evidence, evidenceErr := fleetmember.LoadMemberEvidence(workspaceRoot, time.Now())
		if evidenceErr != nil {
			return architectureV2OwnerVerifySummary{}, localevidence.LocalBinding{}, fmt.Errorf("verify member evidence custody: %w", evidenceErr)
		}
		digest, digestOK := localevidence.MemberEvidenceDigest(evidence.Key.KeyID)
		if !digestOK {
			return architectureV2OwnerVerifySummary{}, localevidence.LocalBinding{}, errors.New("verify member evidence custody: the member key is not a sha256 fingerprint")
		}
		return architectureV2OwnerVerifySummary{
			OwnerRef: evidence.Custody.Verifier.OwnerRef, KeyID: evidence.Custody.Verifier.KeyID,
			// The backup of this server is bound to its member key. It has no
			// sign-in account of its own.
			OwnerBindingDigest: digest,
			Member: &architectureV2MemberVerifySummary{
				Binding: evidence.Custody.Binding, EvidenceKeyID: evidence.Key.KeyID,
				CertificateValidUntil: evidence.Certificate.ValidUntil.Format(time.RFC3339),
			},
		}, evidence.Custody.Binding, nil
	}
	if err != nil {
		return architectureV2OwnerVerifySummary{}, localevidence.LocalBinding{}, fmt.Errorf("verify local owner custody: %w", err)
	}
	return architectureV2OwnerVerifySummary{OwnerRef: owner.OwnerRef, KeyID: owner.KeyID}, owner.Binding, nil
}

func verifyArchitectureV2LocalState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	offline bool,
	appliedRequests ...runtimeexecutor.ExecutionRequest,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	if len(appliedRequests) > 1 {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("local Architecture v2 Verify accepts at most one applied runtime request")
	}
	var appliedRequest runtimeexecutor.ExecutionRequest
	if len(appliedRequests) == 1 {
		appliedRequest = appliedRequests[0]
	}
	// The owner-bound Verify never runs for a plan with the joined core, which
	// has no local owner binding (brief M2b G29): the lifecycle commands that
	// build on it stay refused on a Modern Homelab. Its nodes are verified by
	// verifyArchitectureV2ModernState, and the backup of its Home node by
	// verifyArchitectureV2LocalBackupState (brief B1a). Offline callers load
	// no applied request, so the plan's own runtime instances decide before
	// any custody read.
	joined := "stackkits-cloud-core-joined-runtime"
	for _, target := range appliedRequest.RuntimeTargets {
		if target.ModuleRef == joined {
			return architectureV2OwnerVerifySummary{}, nil, modernLocalLifecycleRefusal(workspaceRoot)
		}
	}
	if len(appliedRequest.RuntimeTargets) == 0 {
		for _, instance := range plan.ApplyRequirements().RuntimeInstances {
			if instance.ModuleRef == joined {
				return architectureV2OwnerVerifySummary{}, nil, modernLocalLifecycleRefusal(workspaceRoot)
			}
		}
	}
	ownerSummary, localBinding, err := verifyArchitectureV2OwnerCustody(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	kitSlug, address, err := architectureV2LocalVerifyIdentity(plan)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, err
	}
	if kitSlug == "cloud-kit" {
		return verifyArchitectureV2LocalCloudState(ctx, workspaceRoot, appliedRequest, ownerSummary, localBinding, address, offline)
	}
	if kitSlug != "basement-kit" {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("local Architecture v2 Verify is not implemented for kit %q", kitSlug)
	}
	return verifyArchitectureV2LocalBasementState(ctx, workspaceRoot, plan, manifest, appliedRequest, ownerSummary, localBinding, offline)
}

func architectureV2LocalVerifyIdentity(plan generationartifact.VerifiedPlan) (string, localevidence.IdentityRuntimeAddress, error) {
	var projection struct {
		Kit struct {
			Slug string `json:"slug"`
		} `json:"kit"`
		Network struct {
			Configuration struct {
				Domain struct {
					Base            string `json:"base"`
					SubdomainPrefix string `json:"subdomainPrefix"`
				} `json:"domain"`
			} `json:"configuration"`
		} `json:"network"`
	}
	if err := json.Unmarshal(plan.Canonical(), &projection); err != nil {
		return "", localevidence.IdentityRuntimeAddress{}, fmt.Errorf("decode verified Architecture v2 local Verify identity: %w", err)
	}
	kitSlug := strings.TrimSpace(projection.Kit.Slug)
	domain := strings.TrimSpace(strings.ToLower(projection.Network.Configuration.Domain.Base))
	if kitSlug == "" || domain == "" {
		return "", localevidence.IdentityRuntimeAddress{}, errors.New("verified Architecture v2 plan lacks its local Verify kit or domain identity")
	}
	return kitSlug, localevidence.IdentityRuntimeAddress{
		Domain: domain, SubdomainPrefix: strings.TrimSpace(projection.Network.Configuration.Domain.SubdomainPrefix),
	}, nil
}

func verifyArchitectureV2LocalCloudState(
	ctx context.Context,
	workspaceRoot string,
	appliedRequest runtimeexecutor.ExecutionRequest,
	ownerSummary architectureV2OwnerVerifySummary,
	localBinding localevidence.LocalBinding,
	address localevidence.IdentityRuntimeAddress,
	offline bool,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	custody, err := localevidence.LoadCloudRuntimeCustody(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify local Cloud runtime custody: %w", err)
	}
	if custody.OwnerRef != ownerSummary.OwnerRef || custody.KeyID != ownerSummary.KeyID || custody.IdentityAddress() != address {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("Cloud runtime custody differs from the verified plan or local owner")
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(workspaceRoot)
	if errors.Is(err, localevidence.ErrOwnerRuntimeBindingMissing) {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("verify PocketID/step-ca owner binding: the Cloud PocketID owner is not bound yet; run stackkit apply to bind it")
	}
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify PocketID/step-ca owner binding: %w", err)
	}
	if binding.OwnerRef != ownerSummary.OwnerRef {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("PocketID owner binding differs from local owner custody")
	}
	ownerSummary.PocketIDSubject = binding.PocketIDSubject
	ownerSummary.OwnerBindingDigest = localevidence.OwnerRuntimeBindingDigest(binding)
	if offline {
		return ownerSummary, nil, nil
	}
	if err := verifyArchitectureV2CloudCoreOpenTofuRoot(workspaceRoot, appliedRequest); err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Cloud core: %w", err)
	}
	operations, err := nativehost.NewOSCloudCoreOperations(workspaceRoot)
	if err != nil {
		return ownerSummary, nil, err
	}
	observation, err := nativehost.VerifyAppliedCloudCore(ctx, appliedRequest, nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	}, operations)
	if err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Cloud core: %w", err)
	}
	if observation.OwnerRef != ownerSummary.OwnerRef ||
		observation.PocketIDSubject != ownerSummary.PocketIDSubject ||
		observation.OwnerBindingDigest != ownerSummary.OwnerBindingDigest {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("live Cloud owner observation differs from signed local binding")
	}
	runtime := &architectureV2RuntimeVerifySummary{
		ExecutionMode: "local-runtime", Live: true,
		ProjectRef: observation.ProjectRef, Status: observation.Status,
		ServiceCount: len(observation.Services), ProbeCount: len(observation.Probes),
		cloud: &observation,
	}
	if err := verifyArchitectureV2AppliedWorkloads(ctx, workspaceRoot, appliedRequest, localBinding, runtime); err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Cloud workloads: %w", err)
	}
	return ownerSummary, runtime, nil
}
