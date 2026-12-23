package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// The Cloud side of an application relocation inside one Modern Homelab
// (kombify-StackKits-q9rr). A joined member holds no Owner key, no Advanced
// trust and no application secrets. It changes its StackSpec, its plan and
// its runtime only under documents Home signed; its own transfer documents
// carry its member key, which Home checks against its pin.

// inspectNativeV2TransferGeneratedAuthority is the generated authority of a
// transfer command. On a certified Cloud member it binds to the member's own
// local signer, as its backup commands do; every other server is unchanged.
func inspectNativeV2TransferGeneratedAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{backup: true})
}

// requireApplicationTransferPeer pins the other side of a transfer before a
// document it signed is trusted. A member accepts only the Home that admitted
// it. Home accepts a member only through its confirmed key pin. Between two
// servers that each hold Owner custody the independently passed Owner and key
// fingerprint stay the whole pin, as before.
func requireApplicationTransferPeer(workspace, stackID, ownerRef, fingerprint string) error {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if member {
		custody, err := fleetmember.LoadCustody(workspace)
		if err != nil {
			return err
		}
		return fleetmember.RequireHomeTransferPeer(custody, stackID, ownerRef, fingerprint)
	}
	if !localevidence.IsMemberLocalOwnerRef(ownerRef) {
		return nil
	}
	issuer, err := identityJoinMemberIssuer(workspace)
	if err != nil {
		return err
	}
	return fleetmember.RequirePinnedTransferMember(workspace, issuer, stackID, ownerRef, fingerprint, time.Now().UTC())
}

// requireRelocationInsideModern keeps a transfer between a Modern Homelab and
// another deployment closed, as before. Its applications move only between its
// Home and its joined Cloud server.
func requireRelocationInsideModern(workspace string, plan generationartifact.VerifiedPlan, peerRef string) error {
	if !architectureV2ModernPlan(plan) || localevidence.IsMemberLocalOwnerRef(peerRef) {
		return nil
	}
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if member {
		// requireApplicationTransferPeer bound the other side to Home already.
		return nil
	}
	return modernLocalLifecycleRefusal(workspace)
}

// applicationTransferAdvanced reports whether an intent change of a transfer
// needs a Homelab capability on this server. The shared StackSpec of a managed
// Modern Homelab says "advanced" on the Cloud member too, but a member holds
// no Advanced trust: Home's signed documents are its only authority.
func applicationTransferAdvanced(workspace, installMode string) (bool, error) {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil || member {
		return false, err
	}
	return advancedManagedIntent(workspace, installMode)
}

// requireSecretFreeGeneratedTransfer refuses a transfer to or from the joined
// Cloud server that carries application credentials, before anything stops.
func requireSecretFreeGeneratedTransfer(workspace, peerRef string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, workloads []string) error {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if !member && !localevidence.IsMemberLocalOwnerRef(peerRef) {
		return nil
	}
	bindings, err := restoreactivation.ApplicationTransferSecretBindings(workspace, plan, manifest, workloads)
	if err != nil {
		return err
	}
	return restoreactivation.RequireSecretFreeMemberTransfer(bindings)
}

// admitMemberRelocationCandidate is relocate-target on the Cloud member. Home
// already approved the candidate: the member adopted it with fleet update-plan
// from Home's signed admission and holds a certificate for that plan. This
// step proves the candidate is exactly the relocation of the StackSpec Home
// admitted before, onto this node, records that baseline for relocate-abort
// and generates the admitted plan. It writes no StackSpec.
func admitMemberRelocationCandidate(cmd *cobra.Command, workspace, candidatePath, sourceOwner, expectedSpec, portableDigest, nonce string) (string, error) {
	if path, _ := cmd.Flags().GetString("capability"); path != "" {
		return "", errors.New("a Cloud member receives an application under Home's signed admission, not under a Homelab capability")
	}
	if path, _ := cmd.Flags().GetString("inventory"); path != "" {
		return "", errors.New("a Cloud member compiles the Inventory of Home's admission; omit --inventory")
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if err != nil {
		return "", err
	}
	if err = requireCurrentMemberCertificate(workspace); err != nil {
		return "", err
	}
	if sourceOwner != custody.Verifier.OwnerRef {
		return "", fleetmember.ErrTransferPeerHome
	}
	candidateRaw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, candidatePath), maxAdvancedCandidateBytes, "receiving candidate StackSpec")
	if err != nil {
		return "", err
	}
	author, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return "", err
	}
	candidate, err := author.ValidateStackSpec(candidateRaw)
	if err != nil {
		return "", err
	}
	current, err := currentApplicationTransferIntent(workspace)
	if err != nil {
		return "", err
	}
	admittedRaw, err := custody.AdmittedStackSpec()
	if err != nil {
		return "", err
	}
	admitted, err := author.ValidateStackSpec(admittedRaw)
	if err != nil {
		return "", err
	}
	if candidate.SpecHash != admitted.SpecHash || candidate.SpecHash != current.SpecHash {
		return "", errors.New("this member does not hold Home's admission of the relocation candidate; run fleet admit-member --candidate-spec on Home, then fleet update-plan, certify-member-key and import-member-key")
	}
	previousRaw, err := fleetmember.PreviousStackSpec(workspace, custody)
	if err != nil {
		return "", err
	}
	baseline, err := author.ValidateStackSpec(previousRaw)
	if err != nil {
		return "", err
	}
	if baseline.SpecHash != expectedSpec {
		return "", errors.New("the StackSpec Home admitted before this candidate is not the one the candidate was authored from; nothing was received")
	}
	selected, err := proveApplicationRelocation(baseline.CanonicalStackSpec, candidate.CanonicalStackSpec, custody.Binding.NodeRef)
	if err != nil {
		return "", err
	}
	if err = requireRetiredApplicationsAtRest(cmd.Context(), workspace, custody.Binding.NodeRef, selected); err != nil {
		return "", err
	}
	if err = persistApplicationTransferAdmittedIntent(workspace, applicationTransferAdmittedIntent{Nonce: nonce, BaselineSpecHash: baseline.SpecHash, BaselineSpec: baseline.CanonicalStackSpec, CandidateSpecHash: candidate.SpecHash, SourceOwnerRef: sourceOwner}); err != nil {
		return "", err
	}
	if err = generateApplicationTransferIntent(cmd.Context(), workspace); err != nil {
		return "", err
	}
	generated, err := inspectNativeV2TransferGeneratedAuthority(cmd.Context(), workspace, specFile)
	if err != nil {
		return "", err
	}
	stackID, err := applicationTransferPlanStackID(generated.Plan.Canonical())
	if err != nil {
		return "", err
	}
	if stackID != custody.StackID || generated.Plan.Binding().PlanHash != custody.PlanHash || generated.Plan.Binding().SpecHash != candidate.SpecHash {
		return "", errors.New("the generated receiving plan differs from the plan Home admitted this member under")
	}
	if err = requireRelocationPortableDigest(generated, selected, portableDigest); err != nil {
		return "", err
	}
	if err = requireSecretFreeGeneratedTransfer(workspace, sourceOwner, generated.Plan, generated.Manifest, selected); err != nil {
		return "", err
	}
	return custody.PlanHash, nil
}

func requireRelocationPortableDigest(generated nativeV2AppliedAuthority, workloads []string, expected string) error {
	configuration, err := restoreactivation.ApplicationTransferConfiguration(generated.Plan, workloads)
	if err != nil {
		return err
	}
	digest, err := backuplifecycle.ApplicationTransferConfigurationDigest(configuration)
	if err != nil {
		return err
	}
	if digest != expected {
		return errors.New("the generated receiving plan's portable application configuration differs from the source configuration (a different pinned StackKits release or a source configuration changed since the candidate was authored); nothing was received")
	}
	return nil
}

// requireRelocationSourceMember checks a relocation that Home receives from its
// Cloud member: every moved application must leave exactly the member node the
// operator named as the source.
func requireRelocationSourceMember(baseline []byte, workloads []string, sourceOwner string) error {
	if !localevidence.IsMemberLocalOwnerRef(sourceOwner) {
		return nil
	}
	node, err := fleetmember.TransferMemberNode(sourceOwner)
	if err != nil {
		return err
	}
	placements, err := workloadPlacements(baseline)
	if err != nil {
		return err
	}
	for _, workload := range workloads {
		if refs := placements[workload]; len(refs) != 1 || refs[0] != node {
			return fmt.Errorf("application %s does not run on the Cloud server %s named as its source", workload, node)
		}
	}
	return nil
}

// relocationMemberPlan is Home's signed admission a Cloud member adopts when it
// finishes or unwinds a relocation. Its zero value is every other server.
type relocationMemberPlan struct {
	member bool
	// installed: a previous run of this command already installed it.
	installed bool
	update    fleetPlanUpdate
}

type relocationMemberResult struct {
	PlanHash               string
	EvidenceKeyRequestPath string
	EvidenceKeyID          string
}

// readRelocationMemberPlan verifies --member-admission. A member needs it: its
// StackSpec and its plan change only through an admission Home signed after the
// one it holds, for exactly the StackSpec this relocation ends in.
func readRelocationMemberPlan(cmd *cobra.Command, workspace string, service *architecturev2.Service, specHash string) (relocationMemberPlan, error) {
	path, _ := cmd.Flags().GetString("member-admission")
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return relocationMemberPlan{}, err
	}
	if !member {
		if path != "" {
			return relocationMemberPlan{}, errors.New("--member-admission is for a Cloud member; this workspace holds its own Owner custody")
		}
		return relocationMemberPlan{}, nil
	}
	if capability, _ := cmd.Flags().GetString("capability"); capability != "" {
		return relocationMemberPlan{}, errors.New("a Cloud member finishes or unwinds a relocation under Home's signed documents, not under a Homelab capability")
	}
	if path == "" {
		return relocationMemberPlan{}, errors.New("a Cloud member finishes or unwinds a relocation only with --member-admission, the admission Home signed with fleet admit-member for the resulting StackSpec")
	}
	raw, err := readFleetAdmission(workspace, path)
	if err != nil {
		return relocationMemberPlan{}, err
	}
	custody, err := fleetmember.LoadCustody(workspace)
	if err != nil {
		return relocationMemberPlan{}, err
	}
	if custody.HoldsAdmission(raw) {
		held, err := heldFleetSpecHash(service, custody)
		if err != nil {
			return relocationMemberPlan{}, err
		}
		if held != specHash {
			return relocationMemberPlan{}, errRelocationMemberAdmission
		}
		return relocationMemberPlan{member: true, installed: true}, nil
	}
	update, err := verifyFleetPlanUpdate(service, custody, raw, time.Now().UTC())
	if err != nil {
		return relocationMemberPlan{}, err
	}
	if update.specHash != specHash {
		return relocationMemberPlan{}, errRelocationMemberAdmission
	}
	return relocationMemberPlan{member: true, update: update}, nil
}

// readAbortMemberPlan reads the admission a Cloud member returns to when it
// unwinds a relocation: Home's, for exactly the StackSpec relocate-target
// recorded before the candidate. Every other server gets the zero plan.
func readAbortMemberPlan(cmd *cobra.Command, workspace, nonce string) (*architecturev2.Service, relocationMemberPlan, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return nil, relocationMemberPlan{}, err
	}
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return nil, relocationMemberPlan{}, err
	}
	baseline := ""
	if member {
		record, found, err := readApplicationTransferAdmittedIntent(workspace, nonce)
		if err != nil {
			return nil, relocationMemberPlan{}, err
		}
		if !found {
			return nil, relocationMemberPlan{}, errors.New("relocate-abort restores the placement this node recorded when it admitted the candidate")
		}
		baseline = record.BaselineSpecHash
	}
	plan, err := readRelocationMemberPlan(cmd, workspace, service, baseline)
	return service, plan, err
}

var errRelocationMemberAdmission = errors.New("the member admission carries another StackSpec than the one this relocation ends in; run fleet admit-member on Home again")

// install stores the admitted StackSpec and then the plan update beneath the
// held transfer lease, with the custody last. It is safe to run again.
func (p relocationMemberPlan) install(ctx context.Context, workspace, operation string, service *architecturev2.Service) (relocationMemberResult, error) {
	if !p.member {
		return relocationMemberResult{}, nil
	}
	if p.installed {
		custody, err := fleetmember.LoadCustody(workspace)
		if err != nil {
			return relocationMemberResult{}, err
		}
		return issueRelocationMemberKeyRequest(workspace, custody)
	}
	_, specPath, err := readFleetStackSpec(workspace)
	if err != nil {
		return relocationMemberResult{}, err
	}
	if _, err = stackspecintent.PersistWithSnapshotLease(ctx, operation, stackspecintent.Request{
		WorkspaceRoot: workspace, SpecPath: specPath, Candidate: p.update.stackSpec,
		ExpectedSpecHash: p.update.heldSpecHash, BuildVersion: version, Authority: service,
	}); err != nil {
		return relocationMemberResult{}, fmt.Errorf("persist the admitted StackSpec: %w", err)
	}
	custody, err := fleetmember.CommitPlanUpdate(workspace, p.update.raw, time.Now().UTC(), func(admitted fleetmember.Verified) error {
		return replaceFleetMemberInventory(workspace, admitted)
	})
	if err != nil {
		return relocationMemberResult{}, err
	}
	return issueRelocationMemberKeyRequest(workspace, custody)
}

func issueRelocationMemberKeyRequest(workspace string, custody fleetmember.Custody) (relocationMemberResult, error) {
	path, keyID, err := issueFleetMemberEvidenceKeyRequest(workspace, time.Now().UTC(), custody)
	return relocationMemberResult{PlanHash: custody.PlanHash, EvidenceKeyRequestPath: path, EvidenceKeyID: keyID}, err
}

func (r relocationMemberResult) describe(document map[string]any) {
	if r.PlanHash == "" {
		return
	}
	document["planHash"], document["evidenceKeyRequestPath"], document["evidenceKeyId"] = r.PlanHash, r.EvidenceKeyRequestPath, r.EvidenceKeyID
}

// readRelocationRemovalGrants maps each application that leaves a Cloud member
// to the Home removal grant that names it. Every application needs its own
// grant before the first one is touched; the grants themselves are verified by
// the ordinary member removal.
func readRelocationRemovalGrants(cmd *cobra.Command, workspace string, workloads []string) (map[string]string, error) {
	paths, _ := cmd.Flags().GetStringArray("home-authorization")
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return nil, err
	}
	if !member {
		if len(paths) != 0 {
			return nil, errors.New("--home-authorization is for a Cloud member; this workspace holds its own Owner custody")
		}
		return nil, nil
	}
	// The removal evidence is signed with the member key, so its certificate
	// has to be current before the first application is touched.
	if err = requireCurrentMemberCertificate(workspace); err != nil {
		return nil, err
	}
	grants := make(map[string]string, len(paths))
	for _, path := range paths {
		raw, err := fleetmember.ReadBounded(resolveFleetInputPath(workspace, path))
		if err != nil {
			return nil, fmt.Errorf("read the Home removal grant: %w", err)
		}
		var grant fleetmember.WorkloadRemoval
		if err := json.Unmarshal(raw, &grant); err != nil {
			return nil, fmt.Errorf("decode the Home removal grant: %w", err)
		}
		if _, repeated := grants[grant.WorkloadRef]; repeated || !slices.Contains(workloads, grant.WorkloadRef) {
			return nil, fmt.Errorf("the Home removal grant for %q does not match one application of this relocation", grant.WorkloadRef)
		}
		grants[grant.WorkloadRef] = path
	}
	if len(grants) != len(workloads) {
		return nil, fleetmember.ErrWorkloadRemovalRequired
	}
	return grants, nil
}

// requireAdoptableRelocation proves, before the runtime is removed, that this
// server can generate the plan it is about to adopt: a member's from the
// admission it just verified, Home's from the admission it signed for the
// destination or from its own Inventory.
func requireAdoptableRelocation(workspace, destinationNode string, member relocationMemberPlan, service *architecturev2.Service, candidate architecturev2.StackSpecValidation, inventory []byte) error {
	if member.member {
		return nil
	}
	admitted, found, err := admittedMemberPlan(workspace, destinationNode, service)
	if err != nil {
		return err
	}
	if found && admitted.specHash == candidate.SpecHash {
		return nil
	}
	_, err = inventoryForRelocation(service, candidate.CanonicalStackSpec, inventory)
	return err
}

// generateRelocatedIntent generates the plan a finished or unwound relocation
// ends in. When Home last admitted memberNode under exactly this StackSpec,
// Home generates from the Inventory of that admission. A new free-space sample
// would give Home another plan hash than the member holds, and force another
// admission for no change.
func generateRelocatedIntent(ctx context.Context, workspace, memberNode, specHash string, service *architecturev2.Service) error {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if member {
		return generateApplicationTransferIntent(ctx, workspace)
	}
	admitted, found, err := admittedMemberPlan(workspace, memberNode, service)
	if err != nil {
		return err
	}
	if !found || admitted.specHash != specHash {
		return generateWithRelocationBindings(ctx, workspace, service, nil)
	}
	if err = adoptRelocationBindings(service, workspace, admitted.stackSpec, admitted.inventory); err != nil {
		return err
	}
	path, cleanup, err := materializePlanInventory(admitted.result.CanonicalPlan)
	if err != nil {
		return err
	}
	defer cleanup()
	return generateApplicationTransferIntentFrom(ctx, workspace, path)
}

// generateWithRelocationBindings generates the current StackSpec after the
// workspace Inventory took the bindings of it.
func generateWithRelocationBindings(ctx context.Context, workspace string, service *architecturev2.Service, source []byte) error {
	current, err := currentApplicationTransferIntent(workspace)
	if err != nil {
		return err
	}
	if err = adoptRelocationBindings(service, workspace, current.Canonical, source); err != nil {
		return err
	}
	return generateApplicationTransferIntent(ctx, workspace)
}

// generateRestoredSourcePlan generates the StackSpec a stopped receiving side
// returns to. When the source is Home's own Cloud member, that member resumes
// under the plan Home admitted it under, so Home returns to exactly that plan.
func generateRestoredSourcePlan(ctx context.Context, workspace, sourceOwner, specHash string, service *architecturev2.Service) error {
	if !localevidence.IsMemberLocalOwnerRef(sourceOwner) {
		return generateApplicationTransferIntent(ctx, workspace)
	}
	node, err := fleetmember.TransferMemberNode(sourceOwner)
	if err != nil {
		return err
	}
	return generateRelocatedIntent(ctx, workspace, node, specHash, service)
}

// generateReceivingIntent generates the candidate a receiving node persisted.
// Home receiving from its Cloud member takes the bindings of the candidate: the
// carried-over ones, or those of the Inventory named with --inventory when the
// relocation changes the bridge and its authority issued a new link binding.
func generateReceivingIntent(cmd *cobra.Command, workspace, sourceOwner string, service *architecturev2.Service) error {
	path := ""
	if flag := cmd.Flags().Lookup("inventory"); flag != nil {
		path = flag.Value.String()
	}
	if !localevidence.IsMemberLocalOwnerRef(sourceOwner) {
		if path != "" {
			return errors.New("--inventory supplies the bindings of a relocation from the joined Cloud server only")
		}
		return generateApplicationTransferIntent(cmd.Context(), workspace)
	}
	var source []byte
	if path != "" {
		var err error
		if source, _, err = locateArchitectureV2Inventory(workspace, path); err != nil {
			return err
		}
	}
	return generateWithRelocationBindings(cmd.Context(), workspace, service, source)
}
