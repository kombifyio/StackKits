package architecturev2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	verifiedApplyResultAPIVersion = "stackkit.apply-result/v1"
	verifiedApplyResultKind       = "VerifiedApplyResult"
)

var applyObservationRefPatterns = map[string]*regexp.Regexp{
	"runtime": regexp.MustCompile(`^(?:apply|runtime)-observation://[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._/-]*$`),
	"health":  regexp.MustCompile(`^(?:apply|health)-observation://[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._/-]*$`),
}

type applyRuntimeCapability struct {
	OwnerKind            string
	OwnerRef             string
	OwnerContractHash    string
	ProviderRef          string
	ProviderContractHash string
	ModuleRef            string
	ModuleContractHash   string
	UnitRef              string
	UnitContractHash     string
	RuntimeKind          string
	RuntimeDelivery      string
	RuntimeEngine        string
}

type applyArtifactCapability struct {
	OwnerKind            string
	OwnerContractHash    string
	ProviderRef          string
	ProviderContractHash string
	ModuleRef            string
	ModuleContractHash   string
	UnitRef              string
	UnitContractHash     string
	Kind                 string
	Format               string
	Mode                 string
}

// applyAccessCapability is an explicit adapter declaration that it consumes
// one exact Home access capability for one exact governed runtime authority.
// Registrations without this declaration fail closed for non-empty access
// bindings; shared common validates shape while the Home adapter remains the
// trusted custody/attestation authority for external fabric existence.
type applyAccessCapability struct {
	OwnerKind              string
	OwnerRef               string
	OwnerContractHash      string
	ProviderRef            string
	ProviderContractHash   string
	ModuleRef              string
	ModuleContractHash     string
	UnitRef                string
	UnitContractHash       string
	CapabilityRef          string
	CapabilityContractHash string
}

type applyExecutorRegistration struct {
	Adapter                  runtimeexecutor.Executor
	Capabilities             []applyRuntimeCapability
	AccessCapabilities       []applyAccessCapability
	BackupTargetCapabilities []applyAccessCapability
	ArtifactContracts        []applyArtifactCapability
	TrustedProducers         map[string]generationartifact.ApplyEvidenceProducerTrust
}

type applyRuntimeExecutor interface {
	Identity() generationartifact.ApplyExecutorIdentity
	Execute(context.Context, applyRuntimeExecutionRequest) (applyRuntimeExecutionResult, error)
}

type applyExecutorEntry struct {
	identity                 generationartifact.ApplyExecutorIdentity
	adapter                  applyRuntimeExecutor
	capabilities             map[applyRuntimeCapability]struct{}
	accessCapabilities       map[applyAccessCapability]struct{}
	backupTargetCapabilities map[applyAccessCapability]struct{}
	artifactContracts        map[applyArtifactCapability]struct{}
	trustedProducers         map[string]generationartifact.ApplyEvidenceProducerTrust
}

// applyExecutorRegistry is package-private until a product registry can bind
// concrete runtime adapters. It is the sole future owner of executor identity
// and evidence trust; neither is request data.
type applyExecutorRegistry struct {
	entry applyExecutorEntry
}

func (r *applyExecutorRegistry) authorizer(service *Service) (*applyAuthorizer, error) {
	if r == nil || r.entry.adapter == nil {
		return nil, applyExecutorError(generationartifact.ErrExecutorMissing, "apply.executor", "runtime executor registry is not initialized", nil)
	}
	return service.newApplyAuthorizer(applyAuthorizationPolicy{
		Executor: r.entry.identity, TrustedProducers: r.entry.trustedProducers,
	})
}

type applyRuntimeExecutionRequest struct {
	Binding               generationartifact.PlanBinding           `json:"binding"`
	ManifestHash          string                                   `json:"manifest_hash"`
	GenerationReceiptHash string                                   `json:"generation_receipt_hash"`
	RequirementsHash      string                                   `json:"requirements_hash"`
	EvidenceBundleHash    string                                   `json:"evidence_bundle_hash"`
	EvidenceBundle        []byte                                   `json:"evidence_bundle"`
	ArtifactSetHash       string                                   `json:"artifact_set_hash"`
	Executor              generationartifact.ApplyExecutorIdentity `json:"executor"`
	Requirements          generationartifact.ApplyRequirements     `json:"requirements"`
	Artifacts             []applyArtifactSnapshot                  `json:"artifacts"`
	ExecutionAt           time.Time                                `json:"execution_at"`
}

type applyRuntimeRequestDigester interface {
	runtimeRequestDigest(applyRuntimeExecutionRequest) (string, error)
}

type applyRuntimeObservation struct {
	RequirementID     string `json:"requirementId"`
	InstanceRef       string `json:"instanceRef"`
	Status            string `json:"status"`
	ObservationRef    string `json:"observationRef"`
	ObservationDigest string `json:"observationDigest"`
}

type applyHealthObservation struct {
	RequirementID     string `json:"requirementId"`
	TargetRef         string `json:"targetRef"`
	Status            string `json:"status"`
	ObservationRef    string `json:"observationRef"`
	ObservationDigest string `json:"observationDigest"`
}

type applyRuntimeExecutionResult struct {
	Runtime               []applyRuntimeObservation
	Health                []applyHealthObservation
	SharedArtifactSetHash string
	SharedRequestDigest   string
	SharedResultDigest    string
}

type verifiedApplyResultEnvelope struct {
	Program               *ApplyProgramIdentity                    `json:"program,omitempty"`
	APIVersion            string                                   `json:"apiVersion"`
	Kind                  string                                   `json:"kind"`
	Binding               generationartifact.PlanBinding           `json:"binding"`
	ManifestHash          string                                   `json:"manifestHash"`
	GenerationReceiptHash string                                   `json:"generationReceiptHash"`
	RequirementsHash      string                                   `json:"requirementsHash"`
	EvidenceBundleHash    string                                   `json:"evidenceBundleHash"`
	ApplyEvidence         json.RawMessage                          `json:"applyEvidence"`
	ArtifactSetHash       string                                   `json:"artifactSetHash"`
	SharedArtifactSetHash string                                   `json:"sharedArtifactSetHash,omitempty"`
	SharedRequestDigest   string                                   `json:"sharedRequestDigest,omitempty"`
	SharedResultDigest    string                                   `json:"sharedResultDigest,omitempty"`
	Executor              generationartifact.ApplyExecutorIdentity `json:"executor"`
	AppliedAt             string                                   `json:"appliedAt"`
	Runtime               []applyRuntimeObservation                `json:"runtime"`
	Health                []applyHealthObservation                 `json:"health"`
	AppliedWorkloads      []AppliedWorkloadIdentity                `json:"appliedWorkloads,omitempty"`
}

// VerifiedApplyResult is a defensive, hash-bound post-Apply projection. It is
// not a provider lifecycle receipt and contains no provider-native handles.
type VerifiedApplyResult struct {
	envelope   verifiedApplyResultEnvelope
	resultHash string
}

func (r VerifiedApplyResult) ResultHash() string { return r.resultHash }

// Canonical returns the immutable, hash-bound result envelope. The result hash
// is intentionally the content address and is not embedded recursively.
func (r VerifiedApplyResult) Canonical() ([]byte, error) {
	if r.resultHash == "" {
		return nil, applyExecutorError(generationartifact.ErrInvalidContract, "apply.result", "verified Apply result is empty", nil)
	}
	canonical, err := resolvedplan.CanonicalJSON(r.envelope)
	if err != nil {
		return nil, applyExecutorError(generationartifact.ErrInvalidContract, "apply.result", "canonicalize verified Apply result", err)
	}
	digest := sha256.Sum256(canonical)
	if "sha256:"+hex.EncodeToString(digest[:]) != r.resultHash {
		return nil, applyExecutorError(generationartifact.ErrBindingMismatch, "apply.result", "verified Apply result hash no longer matches its envelope", nil)
	}
	return canonical, nil
}

func (r *applyExecutorRegistry) execute(ctx context.Context, authorization VerifiedApplyAuthorization) (VerifiedApplyResult, error) {
	return r.executeWithClock(ctx, authorization, nil)
}

func (r *applyExecutorRegistry) executeAt(ctx context.Context, authorization VerifiedApplyAuthorization, at time.Time) (VerifiedApplyResult, error) {
	return r.executeWithClock(ctx, authorization, func() time.Time { return at })
}

func (r *applyExecutorRegistry) executeWithClock(ctx context.Context, authorization VerifiedApplyAuthorization, clock func() time.Time) (VerifiedApplyResult, error) {
	if ctx == nil {
		return VerifiedApplyResult{}, applyExecutorError(generationartifact.ErrInvalidContract, "apply.executor.context", "non-nil execution context is required", nil)
	}
	grant, err := consumeApplyAuthorization(authorization, clock)
	if err != nil {
		return VerifiedApplyResult{}, err
	}
	defer grant.release()
	if err := r.revalidateIdentity(grant.executor); err != nil {
		return VerifiedApplyResult{}, err
	}
	requirements := grant.plan.ApplyRequirements()
	if err := validateApplyExecutionSupport(r.entry, requirements, grant.artifacts); err != nil {
		return VerifiedApplyResult{}, err
	}
	artifactSetHash, err := hashApplyArtifactSet(grant.artifacts)
	if err != nil {
		return VerifiedApplyResult{}, err
	}
	request := applyRuntimeExecutionRequest{
		Binding: grant.plan.Binding(), ManifestHash: grant.manifestHash, GenerationReceiptHash: grant.receiptHash, RequirementsHash: grant.requirementsHash,
		EvidenceBundleHash: grant.bundleHash, EvidenceBundle: append([]byte(nil), grant.evidenceBundle...),
		ArtifactSetHash: artifactSetHash, Executor: grant.executor,
		Requirements: requirements, Artifacts: cloneApplyArtifactSnapshots(grant.artifacts), ExecutionAt: grant.evaluatedAt,
	}
	if err := prepareApplyRuntimeRecovery(ctx, r.entry.adapter, request, grant); err != nil {
		return VerifiedApplyResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return VerifiedApplyResult{}, applyExecutorError(generationartifact.ErrExecutorFailed, "apply.executor.context", "execution context is already cancelled", err)
	}
	adapterRequest := request
	adapterRequest.Requirements = grant.plan.ApplyRequirements()
	adapterRequest.Artifacts = cloneApplyArtifactSnapshots(grant.artifacts)
	result, err := callApplyRuntimeExecutor(ctx, r.entry.adapter, adapterRequest)
	if err != nil {
		return VerifiedApplyResult{}, applyRuntimeExecutionFailure(r.entry.adapter, request, err)
	}
	if err := ctx.Err(); err != nil {
		return VerifiedApplyResult{}, applyExecutorError(generationartifact.ErrExecutorFailed, "apply.executor.context", "execution context was cancelled during the adapter call", err)
	}
	provider, _ := r.entry.adapter.(applyRuntimeSharedRequestProvider)
	return verifyApplyRuntimeExecutionResult(request, result, provider)
}

func consumeApplyAuthorization(authorization VerifiedApplyAuthorization, clock func() time.Time) (applyExecutionGrant, error) {
	if clock == nil {
		return authorization.consume()
	}
	return authorization.consumeWithClock(clock)
}

// revalidateIdentity requires that the registered adapter is still the exact
// executor the authorization was granted to.
func (r *applyExecutorRegistry) revalidateIdentity(granted generationartifact.ApplyExecutorIdentity) error {
	if r == nil || r.entry.adapter == nil || r.entry.identity != granted {
		return applyExecutorError(generationartifact.ErrExecutorMissing, "apply.executor.identity", "authorization has no exact registered executor", nil)
	}
	currentIdentity, err := callApplyRuntimeExecutorIdentity(r.entry.adapter)
	if err != nil {
		return applyExecutorError(generationartifact.ErrExecutorFailed, "apply.executor.identity", "registered executor identity could not be revalidated", err)
	}
	if currentIdentity != r.entry.identity {
		return applyExecutorError(generationartifact.ErrBindingMismatch, "apply.executor.identity", "registered executor identity changed after registry construction", nil)
	}
	return nil
}

func prepareApplyRuntimeRecovery(ctx context.Context, adapter applyRuntimeExecutor, request applyRuntimeExecutionRequest, grant applyExecutionGrant) error {
	preparer, ok := adapter.(applyRuntimeRecoveryPreparer)
	if !ok {
		return nil
	}
	recoveryRequest := request
	recoveryRequest.Requirements = grant.plan.ApplyRequirements()
	recoveryRequest.Artifacts = cloneApplyArtifactSnapshots(grant.artifacts)
	if err := preparer.PrepareProductApplyRecovery(ctx, recoveryRequest, grant.plan.OutputRoot(), grant.expiresAt); err != nil {
		return applyExecutorError(generationartifact.ErrExecutorFailed, "apply.executor.recovery", "persist exact Product Apply recovery authority", err)
	}
	return nil
}

// applyRuntimeExecutionFailure reports a failed adapter call, as a reconcile
// requirement when the adapter left a dispatched operation behind.
func applyRuntimeExecutionFailure(adapter applyRuntimeExecutor, request applyRuntimeExecutionRequest, err error) error {
	cause := applyExecutorError(generationartifact.ErrExecutorFailed, "apply.executor", "runtime executor failed", err)
	requestDigest := ""
	if digester, ok := adapter.(applyRuntimeRequestDigester); ok {
		requestDigest, _ = digester.runtimeRequestDigest(request)
	} else if shared, sealErr := sharedExecutionRequest(request); sealErr == nil {
		requestDigest = shared.RequestDigest
	}
	if reconcile := newProductApplyReconcileRequiredError(cause, requestDigest); reconcile != nil {
		return reconcile
	}
	return cause
}

func validateApplyExecutionSupport(entry applyExecutorEntry, requirements generationartifact.ApplyRequirements, artifacts []applyArtifactSnapshot) error {
	runtimeByID := make(map[string]generationartifact.ApplyRuntimeRequirement, len(requirements.RuntimeInstances))
	for _, runtime := range requirements.RuntimeInstances {
		runtimeByID[runtime.ID] = runtime
		capability := applyRuntimeCapability{
			OwnerKind: runtime.OwnerKind, OwnerRef: runtime.OwnerRef, OwnerContractHash: runtime.OwnerContractHash, ProviderRef: runtime.ProviderRef, ProviderContractHash: runtime.ProviderContractHash,
			ModuleRef: runtime.ModuleRef, ModuleContractHash: runtime.ModuleContractHash, UnitRef: runtime.UnitRef, UnitContractHash: runtime.UnitContractHash,
			RuntimeKind: runtime.RuntimeKind, RuntimeDelivery: runtime.RuntimeDelivery, RuntimeEngine: runtime.RuntimeEngine,
		}
		if _, supported := entry.capabilities[capability]; !supported {
			return applyExecutorError(generationartifact.ErrExecutorMissing, "apply.executor.capabilities", "no registered adapter supports runtime %q with delivery %q and engine %q", nil, runtime.RuntimeKind, runtime.RuntimeDelivery, runtime.RuntimeEngine)
		}
	}
	if err := validateApplyAccessSupport(entry, requirements.AccessBindings, runtimeByID); err != nil {
		return err
	}
	if err := validateApplyBackupTargetSupport(entry, requirements.BackupTargetBindings, runtimeByID); err != nil {
		return err
	}
	return validateApplyArtifactSupport(entry, artifacts)
}

func validateApplyAccessSupport(entry applyExecutorEntry, bindings []generationartifact.ApplyAccessBindingRequirement, runtimeByID map[string]generationartifact.ApplyRuntimeRequirement) error {
	for _, binding := range bindings {
		runtime, exists := runtimeByID[binding.RuntimeRequirementID]
		bound := exists && containsApplyString(runtime.AccessBindingRefs, binding.ID) && binding.ContractOwnerRef == runtime.ProviderRef
		if !bound {
			return homeApplyAccess.unboundError(binding.ID)
		}
		if err := homeApplyAccess.requireSupport(entry.accessCapabilities, runtime, binding.CapabilityRef, binding.CapabilityContractHash); err != nil {
			return err
		}
	}
	return nil
}

func validateApplyBackupTargetSupport(entry applyExecutorEntry, bindings []generationartifact.ApplyBackupTargetBindingRequirement, runtimeByID map[string]generationartifact.ApplyRuntimeRequirement) error {
	for _, binding := range bindings {
		runtime, exists := runtimeByID[binding.RuntimeRequirementID]
		bound := exists && containsApplyString(runtime.BackupTargetBindingRefs, binding.ID) && binding.ContractOwnerRef == runtime.ProviderRef
		if !bound {
			return backupTargetApplyAccess.unboundError(binding.ID)
		}
		if err := backupTargetApplyAccess.requireSupport(entry.backupTargetCapabilities, runtime, binding.CapabilityRef, binding.CapabilityContractHash); err != nil {
			return err
		}
	}
	return nil
}

func validateApplyArtifactSupport(entry applyExecutorEntry, artifacts []applyArtifactSnapshot) error {
	for _, artifact := range artifacts {
		contract := applyArtifactCapability{
			OwnerKind: artifact.OwnerKind, OwnerContractHash: artifact.OwnerContractHash,
			ProviderRef: artifact.ProviderRef, ProviderContractHash: artifact.ProviderContractHash,
			ModuleRef: artifact.ModuleRef, ModuleContractHash: artifact.ModuleContractHash,
			UnitRef: artifact.UnitRef, UnitContractHash: artifact.UnitContractHash,
			Kind: artifact.Kind, Format: artifact.Format, Mode: artifact.Mode,
		}
		if artifact.OwnerKind == "plan" {
			// The exact plan hash remains in the immutable artifact snapshot and
			// artifact-set hash. Static capability registration authorizes only
			// the closed plan-metadata shape, never one dynamic plan identity.
			contract.OwnerContractHash = ""
		}
		if _, supported := entry.artifactContracts[contract]; !supported {
			return applyExecutorError(generationartifact.ErrExecutorMissing, "apply.executor.artifactContracts", "no registered adapter supports artifact kind %q with format %q", nil, artifact.Kind, artifact.Format)
		}
	}
	return nil
}

func containsApplyString(values []string, candidate string) bool {
	for _, value := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func verifyApplyRuntimeExecutionResult(
	request applyRuntimeExecutionRequest,
	result applyRuntimeExecutionResult,
	providers ...applyRuntimeSharedRequestProvider,
) (VerifiedApplyResult, error) {
	if err := verifySharedRuntimeExecutionBinding(request, result, providers...); err != nil {
		return VerifiedApplyResult{}, err
	}
	if err := verifyApplyRuntimeObservations(request.Requirements.RuntimeInstances, result.Runtime); err != nil {
		return VerifiedApplyResult{}, err
	}
	if err := verifyApplyHealthObservations(request.Requirements.HealthRequirements, result.Health); err != nil {
		return VerifiedApplyResult{}, err
	}
	appliedWorkloads, err := projectAppliedWorkloadIdentities(request.Requirements, snapshotArtifactDigests(request.Artifacts))
	if err != nil {
		return VerifiedApplyResult{}, applyExecutorError(generationartifact.ErrInvalidContract, "apply.result.appliedWorkloads", "project verified applied workload identities", err)
	}
	envelope := verifiedApplyResultEnvelope{
		APIVersion: verifiedApplyResultAPIVersion, Kind: verifiedApplyResultKind, Binding: request.Binding,
		ManifestHash: request.ManifestHash, GenerationReceiptHash: request.GenerationReceiptHash, RequirementsHash: request.RequirementsHash,
		EvidenceBundleHash:    request.EvidenceBundleHash,
		ApplyEvidence:         append(json.RawMessage(nil), request.EvidenceBundle...),
		ArtifactSetHash:       request.ArtifactSetHash,
		SharedArtifactSetHash: result.SharedArtifactSetHash, SharedRequestDigest: result.SharedRequestDigest,
		SharedResultDigest: result.SharedResultDigest,
		Executor:           request.Executor, AppliedAt: request.ExecutionAt.Format(time.RFC3339Nano),
		Runtime:          append([]applyRuntimeObservation(nil), result.Runtime...),
		Health:           append([]applyHealthObservation(nil), result.Health...),
		AppliedWorkloads: appliedWorkloads,
	}
	canonical, err := resolvedplan.CanonicalJSON(envelope)
	if err != nil {
		return VerifiedApplyResult{}, applyExecutorError(generationartifact.ErrInvalidContract, "apply.result", "canonicalize verified Apply result", err)
	}
	digest := sha256.Sum256(canonical)
	return VerifiedApplyResult{envelope: envelope, resultHash: "sha256:" + hex.EncodeToString(digest[:])}, nil
}

func callApplyRuntimeExecutor(ctx context.Context, adapter applyRuntimeExecutor, request applyRuntimeExecutionRequest) (result applyRuntimeExecutionResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("runtime executor panic: %v", recovered)
		}
	}()
	return adapter.Execute(ctx, request)
}

func callApplyRuntimeExecutorIdentity(adapter applyRuntimeExecutor) (identity generationartifact.ApplyExecutorIdentity, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("runtime executor identity panic: %v", recovered)
		}
	}()
	return adapter.Identity(), nil
}

func verifyApplyRuntimeObservations(requirements []generationartifact.ApplyRuntimeRequirement, observations []applyRuntimeObservation) error {
	if len(observations) != len(requirements) {
		return applyExecutorError(generationartifact.ErrEvidenceSetMismatch, "apply.result.runtime", "got %d runtime observations, require exact set of %d", nil, len(observations), len(requirements))
	}
	for index, requirement := range requirements {
		observation := observations[index]
		if observation.RequirementID != requirement.ID || observation.InstanceRef != requirement.InstanceRef {
			return applyExecutorError(generationartifact.ErrBindingMismatch, fmt.Sprintf("apply.result.runtime[%d]", index), "runtime observation does not match exact requirement and instance", nil)
		}
		if observation.Status != "applied" {
			return applyExecutorError(generationartifact.ErrExecutorFailed, fmt.Sprintf("apply.result.runtime[%d].status", index), "runtime requirement was not applied", nil)
		}
		if err := validateApplyObservationIdentity(observation.ObservationRef, observation.ObservationDigest, fmt.Sprintf("apply.result.runtime[%d]", index), "runtime"); err != nil {
			return err
		}
	}
	return nil
}

func verifyApplyHealthObservations(requirements []generationartifact.ApplyHealthRequirement, observations []applyHealthObservation) error {
	if len(observations) != len(requirements) {
		return applyExecutorError(generationartifact.ErrEvidenceSetMismatch, "apply.result.health", "got %d health observations, require exact set of %d", nil, len(observations), len(requirements))
	}
	for index, requirement := range requirements {
		observation := observations[index]
		if observation.RequirementID != requirement.ID || observation.TargetRef != requirement.TargetRef {
			return applyExecutorError(generationartifact.ErrBindingMismatch, fmt.Sprintf("apply.result.health[%d]", index), "health observation %q/%q does not match exact requirement and target %q/%q", nil,
				observation.RequirementID, observation.TargetRef, requirement.ID, requirement.TargetRef)
		}
		if observation.Status != "healthy" {
			return applyExecutorError(generationartifact.ErrExecutorFailed, fmt.Sprintf("apply.result.health[%d].status", index), "health requirement is not healthy", nil)
		}
		if err := validateApplyObservationIdentity(observation.ObservationRef, observation.ObservationDigest, fmt.Sprintf("apply.result.health[%d]", index), "health"); err != nil {
			return err
		}
	}
	return nil
}

func validateApplyObservationIdentity(ref, digest, path, observationKind string) error {
	pattern, exists := applyObservationRefPatterns[observationKind]
	if !exists || !pattern.MatchString(ref) || !validApplySHA256(digest) {
		return applyExecutorError(generationartifact.ErrInvalidContract, path, "observation requires a safe opaque ref and canonical SHA-256 digest", nil)
	}
	return nil
}

func hashApplyArtifactSet(artifacts []applyArtifactSnapshot) (string, error) {
	type artifactIdentity struct {
		ID, Path, Kind, Format, Mode, ExecutionClass, OwnerKind, OwnerRef, OwnerContractHash string
		ProviderRef, ProviderContractHash, ModuleRef, ModuleContractHash                     string
		UnitRef, UnitContractHash, InstanceRef, OutputRef, SHA256                            string
		SiteRefs, NodeRefs                                                                   []string
	}
	identities := make([]artifactIdentity, 0, len(artifacts))
	for _, artifact := range artifacts {
		digest := sha256.Sum256(artifact.Content)
		if "sha256:"+hex.EncodeToString(digest[:]) != artifact.SHA256 {
			return "", applyExecutorError(generationartifact.ErrArtifactChanged, artifact.Path, "immutable artifact snapshot digest changed", nil)
		}
		identities = append(identities, artifactIdentity{
			ID: artifact.ID, Path: artifact.Path, Kind: artifact.Kind, Format: artifact.Format, Mode: artifact.Mode,
			ExecutionClass: artifact.ExecutionClass,
			OwnerKind:      artifact.OwnerKind, OwnerRef: artifact.OwnerRef, OwnerContractHash: artifact.OwnerContractHash,
			ProviderRef: artifact.ProviderRef, ProviderContractHash: artifact.ProviderContractHash,
			ModuleRef: artifact.ModuleRef, ModuleContractHash: artifact.ModuleContractHash, UnitRef: artifact.UnitRef, UnitContractHash: artifact.UnitContractHash,
			InstanceRef: artifact.InstanceRef, OutputRef: artifact.OutputRef, SiteRefs: append([]string(nil), artifact.SiteRefs...), NodeRefs: append([]string(nil), artifact.NodeRefs...), SHA256: artifact.SHA256,
		})
	}
	// Artifact requirements are a contract set. Wrap the projection under its
	// canonical field name so declaration/readback order cannot change the
	// identity across recovery-capsule canonicalization.
	canonical, err := resolvedplan.CanonicalJSON(map[string]any{"artifacts": identities})
	if err != nil {
		return "", applyExecutorError(generationartifact.ErrInvalidContract, "apply.executor.artifacts", "canonicalize immutable artifact set", err)
	}
	digest := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func cloneApplyArtifactSnapshots(input []applyArtifactSnapshot) []applyArtifactSnapshot {
	result := append([]applyArtifactSnapshot(nil), input...)
	for index := range result {
		result[index].Content = append([]byte(nil), input[index].Content...)
		result[index].SiteRefs = append([]string(nil), input[index].SiteRefs...)
		result[index].NodeRefs = append([]string(nil), input[index].NodeRefs...)
	}
	return result
}

func validApplySHA256(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil && value == strings.ToLower(value)
}

func applyExecutorError(code generationartifact.ErrorCode, path, message string, err error, args ...any) error {
	if len(args) != 0 {
		message = fmt.Sprintf(message, args...)
	}
	return &generationartifact.Error{Code: code, Path: path, Message: message, Err: err}
}
