package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownernotify"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

const (
	ownerApplyResultReceiptAPIVersion = "stackkit.apply-result-receipt/v1"
	ownerApplyResultReceiptKind       = "OwnerSignedApplyResultReceipt"
	architectureV2ApplyEvidenceRoot   = ".stackkit/evidence/apply"
)

type ownerApplyResultReceipt struct {
	APIVersion string                                  `json:"apiVersion"`
	Kind       string                                  `json:"kind"`
	ResultHash string                                  `json:"resultHash"`
	Signature  localevidence.OwnerApplyResultSignature `json:"signature"`
}

func newOwnerApplyResultReceipt(workspaceRoot string, result architecturev2.VerifiedApplyResult) (ownerApplyResultReceipt, []byte, error) {
	canonicalResult, err := result.Canonical()
	if err != nil {
		return ownerApplyResultReceipt{}, nil, err
	}
	return newOwnerApplyResultReceiptForCanonical(workspaceRoot, canonicalResult, result.ResultHash())
}

func newOwnerApplyResultReceiptForCanonical(workspaceRoot string, canonicalResult []byte, resultHash string) (ownerApplyResultReceipt, []byte, error) {
	signature, err := localevidence.SignOwnerApplyResult(workspaceRoot, canonicalResult)
	if err != nil {
		return ownerApplyResultReceipt{}, nil, fmt.Errorf("sign canonical Architecture v2 Apply result: %w", err)
	}
	receipt := ownerApplyResultReceipt{
		APIVersion: ownerApplyResultReceiptAPIVersion, Kind: ownerApplyResultReceiptKind,
		ResultHash: resultHash, Signature: signature,
	}
	canonicalReceipt, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil {
		return ownerApplyResultReceipt{}, nil, err
	}
	return receipt, canonicalReceipt, nil
}

const (
	memberApplyResultReceiptAPIVersion = "stackkit.member-apply-result-receipt/v1"
	memberApplyResultReceiptKind       = "MemberSignedApplyResultReceipt"
)

// memberApplyResultReceipt authenticates an Apply result produced on a Fleet
// member with its Home-certified member evidence key.
type memberApplyResultReceipt struct {
	APIVersion string                                `json:"apiVersion"`
	Kind       string                                `json:"kind"`
	ResultHash string                                `json:"resultHash"`
	Signature  localevidence.MemberEvidenceSignature `json:"signature"`
}

func newMemberApplyResultReceipt(key localevidence.MemberEvidenceKey, canonicalResult []byte, resultHash string) ([]byte, error) {
	signature, err := localevidence.SignMemberApplyResult(key, canonicalResult)
	if err != nil {
		return nil, fmt.Errorf("sign canonical Architecture v2 Apply result with the member evidence key: %w", err)
	}
	return resolvedplan.CanonicalJSON(memberApplyResultReceipt{
		APIVersion: memberApplyResultReceiptAPIVersion, Kind: memberApplyResultReceiptKind,
		ResultHash: resultHash, Signature: signature,
	})
}

// verifyMemberApplyResultReceipt accepts a member-signed result only under a
// valid Home-issued certificate for this member's exact tuple and plan.
func verifyMemberApplyResultReceipt(workspaceRoot string, canonicalResult, canonicalReceipt []byte, resultHash string) error {
	var receipt memberApplyResultReceipt
	decoder := json.NewDecoder(bytes.NewReader(canonicalReceipt))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return fmt.Errorf("decode member-signed Apply result receipt: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("member-signed Apply result receipt contains multiple JSON values")
	}
	want, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil || !bytes.Equal(want, canonicalReceipt) || receipt.ResultHash != resultHash {
		return errors.New("member-signed Apply result receipt is malformed or not canonical")
	}
	evidence, err := fleetmember.LoadMemberEvidence(workspaceRoot, time.Now())
	if err != nil {
		return fmt.Errorf("verify member-signed Apply result receipt: %w", err)
	}
	if err := localevidence.VerifyMemberApplyResult(canonicalResult, receipt.Signature, evidence.Public); err != nil {
		return fmt.Errorf("verify member-signed Apply result receipt: %w", err)
	}
	return nil
}

func verifyOwnerApplyResultReceipt(workspaceRoot string, canonicalResult, canonicalReceipt []byte, resultHash string) error {
	var kind struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(canonicalReceipt, &kind); err == nil && kind.Kind == memberApplyResultReceiptKind {
		return verifyMemberApplyResultReceipt(workspaceRoot, canonicalResult, canonicalReceipt, resultHash)
	}
	var receipt ownerApplyResultReceipt
	decoder := json.NewDecoder(bytes.NewReader(canonicalReceipt))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return fmt.Errorf("decode owner-signed Apply result receipt: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("owner-signed Apply result receipt contains multiple JSON values")
	}
	want, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil || !bytes.Equal(want, canonicalReceipt) ||
		receipt.APIVersion != ownerApplyResultReceiptAPIVersion ||
		receipt.Kind != ownerApplyResultReceiptKind || receipt.ResultHash != resultHash {
		return errors.New("owner-signed Apply result receipt is malformed or not canonical")
	}
	if err := localevidence.VerifyOwnerApplyResult(workspaceRoot, canonicalResult, receipt.Signature); err != nil {
		return fmt.Errorf("verify owner-signed Apply result receipt: %w", err)
	}
	return nil
}

type architectureV2VerifyReport struct {
	SchemaVersion string                              `json:"schemaVersion"`
	Offline       bool                                `json:"offline"`
	PlanHash      string                              `json:"planHash"`
	Apply         architecturev2.ApplyResultSummary   `json:"apply"`
	Owner         architectureV2OwnerVerifySummary    `json:"owner"`
	Runtime       *architectureV2RuntimeVerifySummary `json:"runtime,omitempty"`
	OpenTofuState []opentofu.StateInspection          `json:"openTofuState,omitempty"`
	Observations  []runtimeobservation.Observation    `json:"observations"`
	Releases      []releaseindex.Receipt              `json:"releases"`
	// OwnerNotifications is set only by `verify --notify`: the delivery check
	// of every declared owner channel, or "not-configured".
	OwnerNotifications *architectureV2OwnerNotificationCheck `json:"ownerNotifications,omitempty"`
}

type architectureV2OwnerNotificationCheck struct {
	Status   string                `json:"status"`
	Receipts []ownernotify.Receipt `json:"receipts,omitempty"`
}

type architectureV2OwnerVerifySummary struct {
	OwnerRef           string `json:"ownerRef"`
	KeyID              string `json:"keyId"`
	PocketIDSubject    string `json:"pocketIdSubject"`
	OwnerBindingDigest string `json:"ownerBindingDigest"`
	// Member is set on a Fleet member host: the Apply result was signed by
	// its Home-certified member evidence key for this exact tuple.
	Member *architectureV2MemberVerifySummary `json:"member,omitempty"`
}

type architectureV2MemberVerifySummary struct {
	Binding               localevidence.LocalBinding `json:"localBinding"`
	EvidenceKeyID         string                     `json:"evidenceKeyId"`
	CertificateValidUntil string                     `json:"certificateValidUntil"`
	// Identity is set on the Cloud member of a Modern Homelab.
	Identity *architectureV2MemberIdentitySummary `json:"identity,omitempty"`
}

// architectureV2RuntimeVerifySummary counts the core project and every
// applied standalone Compose workload of the local host together; ProjectRef
// names the core project and Workloads carry the add-on projects.
type architectureV2RuntimeVerifySummary struct {
	ExecutionMode string                                `json:"executionMode"`
	Live          bool                                  `json:"live"`
	ProjectRef    string                                `json:"projectRef,omitempty"`
	Status        string                                `json:"status"`
	ServiceCount  int                                   `json:"serviceCount"`
	ProbeCount    int                                   `json:"probeCount"`
	Workloads     []architectureV2WorkloadVerifySummary `json:"workloads,omitempty"`
	// FederationLink is set by the live Verify of a Modern Homelab node.
	FederationLink *nativehost.FederationLinkVerification `json:"federationLink,omitempty"`
	// FederationContracts lists the federation policy, cross-site backup and
	// bridge observability owners of every node: this node's as checked, the
	// other server's as its responsibility.
	FederationContracts []nativehost.FederationContractObservation `json:"federationContracts,omitempty"`
	// ModernOwners lists the control agent, private remote access and
	// publication of a Modern Homelab per node.
	ModernOwners []architectureV2ModernOwnerSummary `json:"modernOwners,omitempty"`
	cloud        *nativehost.CloudCoreVerifyObservation
}

// architectureV2WorkloadVerifySummary is one applied add-on workload running
// as its own Compose project beside the core. Its one probe is the entry
// component's route health check.
type architectureV2WorkloadVerifySummary struct {
	WorkloadRef  string                                        `json:"workloadRef"`
	ProjectRef   string                                        `json:"projectRef"`
	Status       string                                        `json:"status"`
	ServiceCount int                                           `json:"serviceCount"`
	ProbeCount   int                                           `json:"probeCount"`
	Components   []nativehost.SelectedPaaSComponentObservation `json:"components"`
}

// verifyArchitectureV2AppliedWorkloads observes every standalone Compose
// workload the applied request placed on this host and folds it into the
// runtime summary. A workload whose container is missing, stopped or unhealthy
// fails the verification naming the workload, project and component.
func verifyArchitectureV2AppliedWorkloads(
	ctx context.Context,
	workspaceRoot string,
	appliedRequest runtimeexecutor.ExecutionRequest,
	localBinding localevidence.LocalBinding,
	runtime *architectureV2RuntimeVerifySummary,
) error {
	if len(appliedRequest.RuntimeTargets) == 0 {
		return nil
	}
	binding := nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	}
	// The same standalone Compose owner Apply used observes the projects.
	operations, err := nativehost.NewOSStandaloneComposeWorkloadOperations(workspaceRoot)
	if err != nil {
		return err
	}
	observations, err := nativehost.VerifyAppliedStandaloneComposeWorkloads(ctx, appliedRequest, binding, operations)
	if err != nil {
		return err
	}
	// Coolify API workloads have no OpenTofu root; the Coolify owner observes
	// their containers, images and route the same way.
	coolifyOperations, err := nativehost.NewOSCoolifyWorkloadOperations(workspaceRoot)
	if err != nil {
		return err
	}
	coolifyObservations, err := nativehost.VerifyAppliedCoolifyWorkloads(ctx, appliedRequest, binding, coolifyOperations)
	if err != nil {
		return err
	}
	observations = append(observations, coolifyObservations...)
	for _, observation := range observations {
		runtime.Workloads = append(runtime.Workloads, architectureV2WorkloadVerifySummary{
			WorkloadRef: observation.WorkloadRef, ProjectRef: observation.ProjectRef, Status: observation.Status,
			ServiceCount: len(observation.Components), ProbeCount: 1,
			Components: append([]nativehost.SelectedPaaSComponentObservation(nil), observation.Components...),
		})
		runtime.ServiceCount += len(observation.Components)
		runtime.ProbeCount++
	}
	return nil
}

func verifyArchitectureV2OpenTofuState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	runtime *architectureV2RuntimeVerifySummary,
	offline bool,
) ([]opentofu.StateInspection, error) {
	if offline || runtime == nil || !runtime.Live {
		return nil, nil
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return nil, fmt.Errorf("select OpenTofu state verification target: %w", err)
	}
	owner := opentofu.Runtime{WorkspaceRoot: workspaceRoot}
	expected, err := owner.AdoptedStateRoots()
	if err != nil {
		return nil, err
	}
	if target == opentofu.UnitRef || target == opentofu.TerramateUnitRef {
		planned, err := expectedArchitectureV2OpenTofuStateRoots(workspaceRoot, plan, target)
		if err != nil {
			return nil, fmt.Errorf("bind live OpenTofu state roots: %w", err)
		}
		expected = append(expected, planned...)
	} else if len(expected) == 0 {
		return nil, nil
	}
	states, err := owner.InspectStates(ctx, expected)
	if err != nil {
		return nil, fmt.Errorf("verify live OpenTofu state: %w", err)
	}
	return states, nil
}

// coolifyAPIManagedWorkload reports a Coolify workload its platform API owns
// without an OpenTofu root, proven by its owner-signed node deployment record
// (manager equal to the adapter, no provider recipe). Owner observation verifies
// its runtime. A missing or unreadable record keeps the OpenTofu root expectation.
func coolifyAPIManagedWorkload(workspaceRoot string, adapter *generationartifact.ApplyRuntimeAdapterRequirement, project string) bool {
	if workspaceRoot == "" || adapter == nil || adapter.ID != "coolify" {
		return false
	}
	state, err := deploymentcontract.LoadOwnerHostDeployment(workspaceRoot, project)
	return err == nil && state.Manager == adapter.ID && state.RecipeDigest == ""
}

// nativeMarketplaceRequirement names the natively executed Marketplace unit,
// which the native owner installs without an OpenTofu state root.
func nativeMarketplaceRequirement(moduleRef, unitRef string) bool {
	return moduleRef == architecturev2renderer.MarketplaceCoolifyModuleRef && unitRef == architecturev2renderer.MarketplaceCoolifyUnitRef
}

func expectedArchitectureV2OpenTofuStateRoots(workspaceRoot string, plan generationartifact.VerifiedPlan, target string) ([]opentofu.ExpectedStateRoot, error) {
	coreRuntimeDirs := make(map[string]string)
	for _, binding := range opentofu.DefaultModuleBindings() {
		coreRuntimeDirs[binding.ModuleRef] = binding.RuntimeDir
	}
	contractRoots := map[string]struct{}{
		string(architecturev2.ProductRuntimeOwnerBridgeOriginMTLS):       {},
		string(architecturev2.ProductRuntimeOwnerFederationLink):         {},
		string(architecturev2.ProductRuntimeOwnerFederationControlAgent): {},
		string(architecturev2.ProductRuntimeOwnerBridgePublication):      {},
	}
	byRoot := make(map[string]opentofu.ExpectedStateRoot)
	add := func(root, moduleRef, instanceRef string) error {
		item := opentofu.ExpectedStateRoot{Root: root, ModuleRef: moduleRef, InstanceRef: instanceRef}
		if prior, exists := byRoot[root]; exists {
			if prior != item {
				return fmt.Errorf("OpenTofu root %s has multiple planned owners", root)
			}
			return nil
		}
		byRoot[root] = item
		return nil
	}
	for _, requirement := range plan.ApplyRequirements().RuntimeInstances {
		if runtimeDir, core := coreRuntimeDirs[requirement.ModuleRef]; core && requirement.UnitRef == target {
			root, err := opentofu.RootRelativePath(runtimeDir)
			if err != nil {
				return nil, err
			}
			if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
				return nil, err
			}
			continue
		}
		if _, wrapped := contractRoots[requirement.ModuleRef]; wrapped {
			root, err := opentofu.ModuleRootRelativePath(requirement.ModuleRef)
			if err != nil {
				return nil, err
			}
			if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
				return nil, err
			}
			continue
		}
		// Only the natively executed Marketplace installation owns no OpenTofu
		// root; its owner observation verifies it. Every other workload unit
		// keeps its stackkit-<workload>-<node> state-root verification.
		if requirement.WorkloadRef != "" && !nativeMarketplaceRequirement(requirement.ModuleRef, requirement.UnitRef) {
			if len(requirement.NodeRefs) == 0 {
				return nil, fmt.Errorf("workload %s has no planned node root", requirement.WorkloadRef)
			}
			for _, nodeRef := range requirement.NodeRefs {
				project := "stackkit-" + requirement.WorkloadRef + "-" + nodeRef
				if coolifyAPIManagedWorkload(workspaceRoot, requirement.RuntimeAdapter, project) {
					continue
				}
				root, err := opentofu.WorkloadRootRelativePath(project)
				if err != nil {
					return nil, err
				}
				if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
					return nil, err
				}
			}
		}
	}
	result := make([]opentofu.ExpectedStateRoot, 0, len(byRoot))
	for _, item := range byRoot {
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b opentofu.ExpectedStateRoot) int { return strings.Compare(a.Root, b.Root) })
	return result, nil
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

// verifyArchitectureV2LocalBasementState verifies the Basement core and the
// applications of the node that holds the Homelab owner: the one node of a
// Basement Kit, or the Home node of a Modern Homelab.
func verifyArchitectureV2LocalBasementState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	appliedRequest runtimeexecutor.ExecutionRequest,
	ownerSummary architectureV2OwnerVerifySummary,
	localBinding localevidence.LocalBinding,
	offline bool,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	if _, err := localevidence.LoadBasementRuntimeCustody(workspaceRoot); err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify local Basement runtime custody: %w", err)
	}
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify PocketID/step-ca owner binding: %w", err)
	}
	ownerSummary.PocketIDSubject = binding.PocketIDSubject
	ownerSummary.OwnerBindingDigest = localevidence.OwnerRuntimeBindingDigest(binding)
	if ownerSummary.OwnerRef != binding.OwnerRef {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("PocketID owner binding differs from local owner custody")
	}
	if offline {
		return ownerSummary, nil, nil
	}
	observation, err := verifyBasementCoreWorkspace(ctx, workspaceRoot, plan, manifest, localBinding)
	if err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Basement core: %w", err)
	}
	if observation.OwnerRef != ownerSummary.OwnerRef ||
		observation.PocketIDSubject != ownerSummary.PocketIDSubject ||
		observation.OwnerBindingDigest != ownerSummary.OwnerBindingDigest {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("live Basement owner observation differs from signed local binding")
	}
	runtime := &architectureV2RuntimeVerifySummary{
		ExecutionMode: "local-runtime", Live: true,
		ProjectRef: observation.ProjectRef, Status: observation.Status,
		ServiceCount: len(observation.Services), ProbeCount: len(observation.Probes),
	}
	if err := verifyArchitectureV2AppliedWorkloads(ctx, workspaceRoot, appliedRequest, localBinding, runtime); err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Basement workloads: %w", err)
	}
	return ownerSummary, runtime, nil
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

// verifyArchitectureV2CloudCoreOpenTofuRoot checks the installed Core
// OpenTofu root of a Cloud core applied under the opentofu or terramate unit;
// a Cloud core applied under the compose unit has no root.
func verifyArchitectureV2CloudCoreOpenTofuRoot(workspaceRoot string, appliedRequest runtimeexecutor.ExecutionRequest) error {
	for _, target := range appliedRequest.RuntimeTargets {
		if target.OwnerKind != "module" || target.ProviderRef != "stackkits-cloud-core" ||
			(target.UnitRef != opentofu.UnitRef && target.UnitRef != opentofu.TerramateUnitRef) {
			continue
		}
		var mainTF []byte
		roots := 0
		for _, artifact := range appliedRequest.Artifacts {
			if slices.Contains(target.ArtifactRefs, artifact.ID) && path.Base(artifact.OutputRef) == opentofu.ConfigFile {
				mainTF = artifact.Content
				roots++
			}
		}
		if roots != 1 {
			return errors.New("applied Cloud core target does not own exactly one OpenTofu root")
		}
		if _, err := verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, target.ModuleRef, mainTF); err != nil {
			return fmt.Errorf("verify the Cloud core OpenTofu root: %w", err)
		}
	}
	return nil
}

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

func verifyBasementCoreWorkspace(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	localBinding localevidence.LocalBinding,
) (nativehost.BasementCoreVerifyObservation, error) {
	if ctx == nil {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement workspace verification requires a context")
	}
	requirements := plan.ApplyRequirements()
	unitRef, err := architectureV2CoreRuntimeUnitRef(plan)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	var target generationartifact.ApplyRuntimeRequirement
	var profile nativehost.BasementCoreRuntimeProfile
	targets := 0
	for _, candidate := range requirements.RuntimeInstances {
		candidateProfile, supported := nativehost.BasementCoreRuntimeProfileForModule(candidate.ModuleRef)
		if supported && candidate.OwnerKind == "module" &&
			candidate.OwnerRef == candidateProfile.ModuleRef &&
			candidate.ProviderRef == candidateProfile.ProviderRef &&
			candidate.UnitRef == unitRef &&
			candidate.WorkloadRef == candidateProfile.WorkloadRef {
			target = candidate
			profile = candidateProfile
			targets++
		}
	}
	if targets != 1 {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified plan requires exactly one Basement core runtime")
	}
	coreArtifact := architectureV2CoreArtifactShape(target.UnitRef, profile.OutputRef, profile.MaxArtifactBytes)
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || len(target.ArtifactRefs) != coreArtifact.artifactRefs ||
		target.RuntimeKind != "container" || target.RuntimeDelivery != "stackkit" ||
		target.RuntimeEngine != "docker" {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified Basement runtime is not the closed single-node Compose contract")
	}
	channelRef, err := verifiedLocalBasementExecutionChannel(requirements, target, localBinding)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	// The Core artifact is the Compose artifact under the compose target and
	// the Core OpenTofu root main.tf, which embeds the same Compose payload,
	// under the opentofu and terramate targets.
	var (
		artifactRequirement generationartifact.ApplyArtifactRequirement
		rendered            generationartifact.RenderedArtifact
		requirementCount    int
		renderedCount       int
	)
	for _, candidate := range requirements.Artifacts {
		if slices.Contains(target.ArtifactRefs, candidate.ID) && candidate.OutputRef == coreArtifact.outputRef {
			artifactRequirement = candidate
			requirementCount++
		}
	}
	for _, candidate := range manifest.Artifacts {
		if requirementCount == 1 && candidate.ID == artifactRequirement.ID {
			rendered = candidate
			renderedCount++
		}
	}
	if requirementCount != 1 || renderedCount != 1 ||
		artifactRequirement.Kind != coreArtifact.kind || artifactRequirement.Format != coreArtifact.format ||
		artifactRequirement.ExecutionClass != generationartifact.ApplyExecutionClassExecutable ||
		artifactRequirement.UnitRef != target.UnitRef || artifactRequirement.InstanceRef != target.InstanceRef ||
		rendered.Kind != artifactRequirement.Kind || rendered.Format != artifactRequirement.Format ||
		rendered.Mode != artifactRequirement.Mode {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified generation lacks the exact executable Basement Compose artifact")
	}
	artifactPath := filepath.Join(workspaceRoot, filepath.FromSlash(rendered.Path))
	info, err := os.Lstat(artifactPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > int64(coreArtifact.maxBytes) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact is not a bounded plain file")
	}
	content, err := os.ReadFile(artifactPath) // #nosec G304 -- The generation gate has already verified these exact workspace artifact paths.
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, fmt.Errorf("read Basement Compose artifact: %w", err)
	}
	digest := sha256.Sum256(content)
	if "sha256:"+hex.EncodeToString(digest[:]) != rendered.SHA256 {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact differs from the CUE-owned standard")
	}
	definition := content
	if coreArtifact.openTofu {
		definition, err = verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, profile.ModuleRef, content)
		if err != nil {
			return nativehost.BasementCoreVerifyObservation{}, fmt.Errorf("verify the Basement core OpenTofu root: %w", err)
		}
	}
	if !profile.ValidateComposeArtifact(definition) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact differs from the CUE-owned standard")
	}
	services := append([]nativehost.BasementCoreServiceExpectation(nil), profile.Services...)
	health, err := verifiedBasementCoreHealth(requirements, target)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	project := nativehost.BasementCoreProject{
		ModuleRef: profile.ModuleRef, ProjectRef: target.InstanceRef, SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0],
		ExecutionChannelRef: channelRef, ArtifactID: rendered.ID, ArtifactDigest: rendered.SHA256,
		Definition: definition, Services: services, Health: health,
	}
	operations, err := newArchitectureV2BasementCoreVerifyOperations(workspaceRoot)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	observation, err := operations.VerifyProject(ctx, project)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	if observation.ProjectRef != project.ProjectRef || observation.ArtifactDigest != project.ArtifactDigest ||
		observation.Status != "ready" || len(observation.Services) != len(observation.ExpectedServices(project)) ||
		len(observation.Probes) != len(project.Health) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("live Basement observation does not prove the exact ready project")
	}
	return observation, nil
}

// newArchitectureV2BasementCoreVerifyOperations is the host observation owner
// of the live Basement core check; tests substitute it.
var newArchitectureV2BasementCoreVerifyOperations = nativehost.NewOSBasementCoreOperations

// architectureV2CoreRuntimeUnitRef returns the render unit of the Core
// runtime, which is named after the plan generation target: compose,
// opentofu, or terramate.
func architectureV2CoreRuntimeUnitRef(plan generationartifact.VerifiedPlan) (string, error) {
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return "", fmt.Errorf("select the Core runtime unit: %w", err)
	}
	return target, nil
}

// architectureV2CoreArtifact is the governed Core artifact of one runtime
// unit: the Compose artifact, or the Core OpenTofu root main.tf that embeds
// it (plus, under terramate, the stack file beside it).
type architectureV2CoreArtifact struct {
	kind, format, outputRef string
	artifactRefs, maxBytes  int
	openTofu                bool
}

func architectureV2CoreArtifactShape(unitRef, composeOutputRef string, maxComposeBytes int) architectureV2CoreArtifact {
	switch unitRef {
	case opentofu.UnitRef, opentofu.TerramateUnitRef:
		refs := 1
		if unitRef == opentofu.TerramateUnitRef {
			refs = 2
		}
		return architectureV2CoreArtifact{
			kind: unitRef, format: opentofu.ArtifactFormat,
			outputRef:    path.Join(path.Dir(composeOutputRef), opentofu.ConfigFile),
			artifactRefs: refs, maxBytes: 1 << 20, openTofu: true,
		}
	default:
		return architectureV2CoreArtifact{
			kind: "compose", format: "yaml", outputRef: composeOutputRef, artifactRefs: 1, maxBytes: maxComposeBytes,
		}
	}
}

// verifyArchitectureV2CoreOpenTofuRoot binds the installed Core OpenTofu root
// of an opentofu or terramate install to the governed root artifact with the
// rules the executor-state capture uses: the root configuration is the
// artifact, the runtime compose.yaml is the payload it embeds, and the root
// holds applied state. It returns the Compose payload.
func verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, moduleRef string, mainTF []byte) ([]byte, error) {
	payload, err := architecturev2renderer.ExtractComposePayload(mainTF)
	if err != nil {
		return nil, fmt.Errorf("derive the Compose payload: %w", err)
	}
	runtimeDir, _, ok := nativehost.NativeComposeProject(moduleRef)
	if !ok {
		return nil, errors.New("the Core module has no native runtime directory")
	}
	rootPath, err := opentofu.RootRelativePath(runtimeDir)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(workspaceRoot, filepath.FromSlash(rootPath))
	readPlain := func(name string) ([]byte, error) {
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a plain file", filepath.Base(name))
		}
		return os.ReadFile(name) // #nosec G304 -- The generation gate has already verified these exact workspace artifact paths.
	}
	config, err := readPlain(filepath.Join(root, opentofu.ConfigFile))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(config, mainTF) {
		return nil, errors.New("the installed root configuration differs from the governed Core root artifact")
	}
	compose, err := readPlain(filepath.Join(filepath.Dir(root), opentofu.ComposeFile))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(compose, payload) {
		return nil, errors.New("the runtime compose.yaml differs from the Compose payload of the governed Core root")
	}
	state, err := readPlain(filepath.Join(root, opentofu.StateFile))
	if err != nil || len(state) == 0 {
		return nil, errors.New("the Core OpenTofu root holds no applied state")
	}
	return payload, nil
}

func verifiedLocalBasementExecutionChannel(
	requirements generationartifact.ApplyRequirements,
	target generationartifact.ApplyRuntimeRequirement,
	localBinding localevidence.LocalBinding,
) (string, error) {
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		localBinding.SiteRef != target.SiteRefs[0] || localBinding.NodeRef != target.NodeRefs[0] ||
		strings.TrimSpace(localBinding.ChannelRef) == "" {
		return "", errors.New("local owner custody does not bind the exact Basement Site/node/channel")
	}
	matches := 0
	for _, host := range requirements.Hosts {
		if host.SiteRef != target.SiteRefs[0] || host.NodeRef != target.NodeRefs[0] {
			continue
		}
		matches++
		if host.External {
			return "", errors.New("verified Basement host is external and cannot use local owner custody")
		}
		if host.ExecutionChannelRef != "" && host.ExecutionChannelRef != localBinding.ChannelRef {
			return "", errors.New("verified Basement host conflicts with the local owner execution channel")
		}
	}
	if matches != 1 {
		return "", errors.New("verified plan has no unique local Basement host")
	}
	return localBinding.ChannelRef, nil
}

func verifiedBasementCoreHealth(
	requirements generationartifact.ApplyRequirements,
	target generationartifact.ApplyRuntimeRequirement,
) ([]nativehost.BasementCoreHealthExpectation, error) {
	profile, ok := nativehost.BasementCoreRuntimeProfileForModule(target.ModuleRef)
	if !ok {
		return nil, errors.New("verified Basement runtime has an unsupported local profile")
	}
	bySource := make(map[string]generationartifact.ApplyHealthRequirement, len(profile.Health))
	for _, item := range requirements.HealthRequirements {
		for _, want := range profile.Health {
			if item.SourceRef != want.SourceRef || item.Kind != want.Kind ||
				item.TargetKind != want.TargetKind || item.TargetRef != want.TargetRef {
				continue
			}
			if _, duplicate := bySource[item.SourceRef]; duplicate {
				return nil, errors.New("verified Basement health requirements contain a duplicate source")
			}
			bySource[item.SourceRef] = item
		}
	}
	health := make([]nativehost.BasementCoreHealthExpectation, 0, len(profile.Health))
	for _, want := range profile.Health {
		item, ok := bySource[want.SourceRef]
		if !ok {
			return nil, errors.New("verified Basement runtime lacks one of its exact profile postconditions")
		}
		expectation := nativehost.BasementCoreHealthExpectation{
			RequirementID: item.ID, SourceRef: item.SourceRef, Kind: item.Kind,
			Port: want.Port, Path: want.Path,
			ExpectedStatuses: append([]int(nil), want.ExpectedStatuses...),
		}
		health = append(health, expectation)
	}
	return health, nil
}

func printArchitectureV2VerifyReport(w io.Writer, report architectureV2VerifyReport) error {
	status := "success"
	if architectureV2HTTPProbeFailed(report.Observations) || architectureV2ModernVerifyFailure(report) != nil {
		status = "failed"
	}
	if _, err := fmt.Fprintf(w, "Architecture v2 verify: %s\nPlan: %s\nApply result: %s\nApply evidence: %s\nOwner: %s (%s)\n",
		status,
		report.PlanHash, report.Apply.ResultHash, report.Apply.EvidenceBundleHash,
		report.Owner.OwnerRef, report.Owner.PocketIDSubject); err != nil {
		return err
	}
	for _, receipt := range report.Releases {
		if _, err := fmt.Fprintf(w, "Release: %s %s (%s, %s/%s)\n",
			receipt.Kit, receipt.Version, receipt.Channel, receipt.Platform.OS, receipt.Platform.Arch); err != nil {
			return err
		}
	}
	if check := report.OwnerNotifications; check != nil {
		if _, err := fmt.Fprintf(w, "Owner notifications: %s\n", check.Status); err != nil {
			return err
		}
		for _, receipt := range check.Receipts {
			if _, err := fmt.Fprintf(w, "  %s (%s): %s\n", receipt.Channel, receipt.Type, receipt.Result); err != nil {
				return err
			}
		}
	}
	if member := report.Owner.Member; member != nil && member.Identity != nil {
		if _, err := fmt.Fprintf(w, "Sign-in from Home: %s\n", member.Identity.describe()); err != nil {
			return err
		}
	}
	if report.Offline {
		_, err := fmt.Fprintln(w, "Runtime probes: skipped (offline)")
		return err
	}
	if report.Runtime == nil {
		return nil
	}
	if _, err := fmt.Fprintf(w, "Runtime: %s (%d services, %d probes)\n",
		report.Runtime.Status, report.Runtime.ServiceCount, report.Runtime.ProbeCount); err != nil {
		return err
	}
	for _, workload := range report.Runtime.Workloads {
		if _, err := fmt.Fprintf(w, "Workload %s: %s (%s, %d services, %d probes)\n",
			workload.WorkloadRef, workload.Status, workload.ProjectRef, workload.ServiceCount, workload.ProbeCount); err != nil {
			return err
		}
		for _, component := range workload.Components {
			if component.Reason == "" {
				continue
			}
			if _, err := fmt.Fprintf(w, "  %s: %s (%s)\n", component.ID, component.Status, component.Reason); err != nil {
				return err
			}
		}
	}
	if link := report.Runtime.FederationLink; link != nil {
		if _, err := fmt.Fprintf(w, "Inter-site link: %s (configuration %s, handshake %s, relay %s)\n",
			link.Status, link.Configuration, link.Handshake, link.Relay); err != nil {
			return err
		}
		if link.Message != "" {
			if _, err := fmt.Fprintf(w, "  %s\n", link.Message); err != nil {
				return err
			}
		}
	}
	for _, contract := range report.Runtime.FederationContracts {
		if _, err := fmt.Fprintf(w, "Federation %s on %s/%s: %s (%s)\n",
			contract.Owner, contract.SiteRef, contract.NodeRef, contract.Status, contract.Message); err != nil {
			return err
		}
	}
	for _, owner := range report.Runtime.ModernOwners {
		if _, err := fmt.Fprintf(w, "Modern %s on %s/%s: %s (%s)\n",
			owner.Owner, owner.SiteRef, owner.NodeRef, owner.Status, owner.Message); err != nil {
			return err
		}
	}
	return nil
}

// loadArchitectureV2AppliedRuntimeRequest reads the sealed runtime request of
// the current verified Product Apply result from the read-only verify authority.
func loadArchitectureV2AppliedRuntimeRequest(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
) (runtimeexecutor.ExecutionRequest, error) {
	_, _, receiptPath := plan.MetadataPaths(workspaceRoot)
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	gate := newArchitectureV2ExecutionGate()
	raw, err := gate.newVerifyAuthority(workspaceRoot, architectureV2ExecutionCLIOptions{})
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	if closer, ok := raw.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	verifyAuthority, verifies := raw.(architectureV2ProductVerifyAuthority)
	custody, holdsCustody := raw.(architectureV2AppliedRuntimeCustody)
	if !verifies || !holdsCustody {
		return runtimeexecutor.ExecutionRequest{}, errors.New("Architecture v2 verify authority has no applied runtime request custody")
	}
	result, err := readCurrentArchitectureV2ApplyResult(workspaceRoot, plan.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
		return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
			Plan: plan, Manifest: manifest, Receipt: receipt, Versions: gate.versions, Result: data,
		})
	})
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	requestDigest, err := architectureV2SharedRequestDigest(result)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	if requestDigest == "" {
		return runtimeexecutor.ExecutionRequest{}, errors.New("verified Product Apply result has no applied runtime request custody")
	}
	return custody.LoadAppliedRuntimeRequest(ctx, requestDigest)
}

func readCurrentArchitectureV2ApplyResult(
	workspaceRoot string,
	binding generationartifact.PlanBinding,
	verify func([]byte) (architecturev2.VerifiedApplyResult, error),
) (architecturev2.VerifiedApplyResult, error) {
	if verify == nil {
		return architecturev2.VerifiedApplyResult{}, errors.New("Architecture v2 Apply result verifier is required")
	}
	return readCurrentArchitectureV2ApplyEvidence(workspaceRoot, binding, func(raw []byte) (architecturev2.VerifiedApplyResult, currentApplyEvidenceIdentity, error) {
		verified, err := verify(raw)
		if err != nil {
			return architecturev2.VerifiedApplyResult{}, currentApplyEvidenceIdentity{}, err
		}
		summary := verified.Summary()
		return verified, currentApplyEvidenceIdentity{ResultHash: verified.ResultHash(), AppliedAt: summary.AppliedAt}, nil
	})
}

type currentApplyEvidenceIdentity struct {
	ResultHash string
	AppliedAt  time.Time
}

var errApplyEvidenceOtherGeneration = errors.New("Apply evidence belongs to another generation")

// Both current execution verification and original-program history use the
// same content-addressed store, Owner/member receipt gate and latest-time rule.
// The visitor's result cannot escape this function before receipt verification.
func readCurrentArchitectureV2ApplyEvidence[T any](
	workspaceRoot string,
	binding generationartifact.PlanBinding,
	inspect func([]byte) (T, currentApplyEvidenceIdentity, error),
) (result T, returnErr error) {
	var zero T

	if inspect == nil {
		return zero, errors.New("Architecture v2 Apply result verifier is required")
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return zero, fmt.Errorf("open workspace for Apply result verification: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return zero, fmt.Errorf("begin Apply result verification transaction: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()

	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	entries, err := transaction.Walk(directory)
	if err != nil {
		return zero, fmt.Errorf("read Architecture v2 Apply results: %w", err)
	}
	if len(entries) < 2 {
		return zero, errors.New("Architecture v2 verification requires at least one persisted Apply result")
	}
	// Retained results are authoritative lifecycle/checkpoint evidence. Selection
	// scans that history linearly rather than rejecting a long-lived workspace.
	var (
		selected     T
		selectedAt   time.Time
		selectedHash string
		found        int
	)
	for _, entry := range entries[1:] {
		if !entry.Info.Mode().IsRegular() || path.Dir(entry.Path) != directory ||
			!strings.HasSuffix(path.Base(entry.Path), ".json") {
			return zero, fmt.Errorf("Architecture v2 Apply result directory contains an unsupported entry %q", entry.Path)
		}
		raw, _, err := transaction.ReadStable(entry.Path)
		if err != nil {
			return zero, err
		}
		var probe struct {
			Binding generationartifact.PlanBinding `json:"binding"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return zero, fmt.Errorf("decode Apply result binding %q: %w", entry.Path, err)
		}
		if probe.Binding != binding {
			continue
		}
		verified, metadata, err := inspect(raw)
		if architecturev2.IsOtherGenerationApplyResult(err) || errors.Is(err, errApplyEvidenceOtherGeneration) {
			// Recorded for an earlier generation of this plan: regenerating
			// it (a coordinated rollback to a checkpoint regenerates the
			// checkpoint plan) wrote a new receipt, and the Apply that
			// followed recorded the result that binds to it.
			continue
		}
		if err != nil {
			return zero, fmt.Errorf("verify current Apply result %q: %w", entry.Path, err)
		}
		wantName := strings.TrimPrefix(metadata.ResultHash, "sha256:") + ".json"
		if path.Base(entry.Path) != wantName {
			return zero, fmt.Errorf("Apply result %q is not stored at its content address", entry.Path)
		}
		receiptPath := path.Join(architectureV2ApplyEvidenceRoot, "receipts", wantName)
		canonicalReceipt, receiptInfo, err := transaction.ReadStable(receiptPath)
		if err != nil {
			return zero, fmt.Errorf("read owner-signed Apply result receipt %q: %w", receiptPath, err)
		}
		if !receiptInfo.Mode().IsRegular() {
			return zero, fmt.Errorf("owner-signed Apply result receipt %q is not a regular file", receiptPath)
		}
		if err := verifyOwnerApplyResultReceipt(workspaceRoot, raw, canonicalReceipt, metadata.ResultHash); err != nil {
			return zero, fmt.Errorf("verify Apply result receipt %q: %w", receiptPath, err)
		}
		if metadata.AppliedAt.IsZero() {
			return zero, fmt.Errorf("Apply result %q has no verified Apply time", entry.Path)
		}
		found++
		if selectedAt.IsZero() || metadata.AppliedAt.After(selectedAt) {
			selected, selectedAt, selectedHash = verified, metadata.AppliedAt, metadata.ResultHash
		} else if metadata.AppliedAt.Equal(selectedAt) && metadata.ResultHash != selectedHash {
			return zero, fmt.Errorf("multiple current Apply results share the latest Apply time")
		}
	}
	if found == 0 {
		return zero, errors.New("no persisted Apply result matches the current ResolvedPlan and generation; run `stackkit apply` first")
	}
	return selected, nil
}
