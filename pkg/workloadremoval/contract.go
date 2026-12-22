// Package workloadremoval defines the provider-neutral, owner-approved
// removal contract for one exact workload from a previously applied
// Architecture v2 runtime request.
package workloadremoval

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	// APIVersion is the current owner-signed removal request. v1 remains the
	// published absence-only wire; this v2 admits an explicit data disposition
	// and must not be parsed as compatible with v1 canonical bytes.
	APIVersion          = "stackkit.workload-removal/v2"
	ResultAPIVersion    = "stackkit.workload-removal-result/v2"
	EvidenceAPIVersion  = "stackkit.workload-removal-evidence/v2"
	StatusRemoved       = "removed"
	ObservedStateAbsent = "absent"
	// DataDispositionRetain keeps declared application data volumes after the
	// workload containers are absent. It is the native default.
	DataDispositionRetain = "retain"
	// DataDispositionDelete removes only named volumes owned by this exact
	// applied workload after its containers are absent.
	DataDispositionDelete = "delete"
	maxValidity           = 5 * time.Minute
)

// OwnerAuthorization binds the destructive request to established local
// Owner custody. Signature is produced with localevidence's lifecycle
// mutation domain; the execution channel transports but never mints it.
type OwnerAuthorization struct {
	OwnerRef string `json:"ownerRef"`
	KeyID    string `json:"keyId"`
	Value    string `json:"value"`
}

// AuthorizationPayload is the exact canonical value signed by the Owner.
type AuthorizationPayload struct {
	APIVersion           string `json:"apiVersion"`
	AppliedRequestDigest string `json:"appliedRequestDigest"`
	PlanHash             string `json:"planHash"`
	WorkloadRef          string `json:"workloadRef"`
	RequirementID        string `json:"requirementId"`
	InstanceRef          string `json:"instanceRef"`
	DataDisposition      string `json:"dataDisposition"`
	RequestedAt          string `json:"requestedAt"`
	ValidUntil           string `json:"validUntil"`
}

// Request carries one closed child request recovered from successful Product
// Apply. It cannot select a provider, host, artifact, or execution channel that
// was absent from that applied authority.
type Request struct {
	APIVersion           string                           `json:"apiVersion"`
	AppliedRequestDigest string                           `json:"appliedRequestDigest"`
	Applied              runtimeexecutor.ExecutionRequest `json:"applied"`
	WorkloadRef          string                           `json:"workloadRef"`
	DataDisposition      string                           `json:"dataDisposition"`
	RequestedAt          string                           `json:"requestedAt"`
	ValidUntil           string                           `json:"validUntil"`
	Authorization        OwnerAuthorization               `json:"authorization"`
	RequestDigest        string                           `json:"requestDigest"`
}

type Outcome struct {
	RequirementID     string `json:"requirementId"`
	WorkloadRef       string `json:"workloadRef"`
	InstanceRef       string `json:"instanceRef"`
	RuntimeOwnerRef   string `json:"runtimeOwnerRef"`
	ArtifactDigest    string `json:"artifactDigest"`
	DataDisposition   string `json:"dataDisposition"`
	Status            string `json:"status"`
	ObservedState     string `json:"observedState"`
	ObservationRef    string `json:"observationRef"`
	ObservationDigest string `json:"observationDigest"`
}

type Result struct {
	APIVersion    string  `json:"apiVersion"`
	RequestDigest string  `json:"requestDigest"`
	RemovedAt     string  `json:"removedAt"`
	Outcome       Outcome `json:"outcome"`
	ResultDigest  string  `json:"resultDigest"`
}

// EvidenceAuthority is the minimal non-secret projection required to verify
// terminal absence without exporting the applied request's artifact content.
// It is derived only after the complete Request and Result have passed the
// StackKits-owned validators.
type EvidenceAuthority struct {
	AppliedRequestDigest string             `json:"appliedRequestDigest"`
	PlanHash             string             `json:"planHash"`
	WorkloadRef          string             `json:"workloadRef"`
	RequirementID        string             `json:"requirementId"`
	InstanceRef          string             `json:"instanceRef"`
	RuntimeOwnerRef      string             `json:"runtimeOwnerRef"`
	ArtifactDigest       string             `json:"artifactDigest"`
	DataDisposition      string             `json:"dataDisposition"`
	SiteRef              string             `json:"siteRef"`
	NodeRef              string             `json:"nodeRef"`
	ExecutionChannelRef  string             `json:"executionChannelRef"`
	RequestedAt          string             `json:"requestedAt"`
	ValidUntil           string             `json:"validUntil"`
	Authorization        OwnerAuthorization `json:"authorization"`
	RequestDigest        string             `json:"requestDigest"`
}

// Evidence is the transport-safe projection produced by the pinned StackKits
// process. Request remains the local Owner authority; this value preserves its
// exact successful outcome without reconstructing or exporting that authority.
type Evidence struct {
	APIVersion     string            `json:"apiVersion"`
	Authority      EvidenceAuthority `json:"authority"`
	Result         Result            `json:"result"`
	EvidenceDigest string            `json:"evidenceDigest"`
}

// AppliedPlacement is one exact workload placement recovered from a verified
// Product Apply result. It may narrow the sealed shared request but can never
// introduce a workload, requirement, instance, Site, or node outside it.
type AppliedPlacement struct {
	AppliedRequestDigest string `json:"appliedRequestDigest"`
	WorkloadRef          string `json:"workloadRef"`
	RequirementID        string `json:"requirementId"`
	InstanceRef          string `json:"instanceRef"`
	SiteRef              string `json:"siteRef"`
	NodeRef              string `json:"nodeRef"`
	ExecutionChannelRef  string `json:"executionChannelRef"`
}

// SelectAppliedWorkload reduces a sealed Product Apply request to the exact
// workload child and its referenced immutable artifacts.
func SelectAppliedWorkload(applied runtimeexecutor.ExecutionRequest, workloadRef string) (runtimeexecutor.ExecutionRequest, error) {
	if err := applied.Validate(); err != nil {
		return runtimeexecutor.ExecutionRequest{}, fmt.Errorf("validate applied runtime request: %w", err)
	}
	workloadRef = strings.TrimSpace(workloadRef)
	if workloadRef == "" || workloadRef != strings.ToLower(workloadRef) {
		return runtimeexecutor.ExecutionRequest{}, errors.New("workload removal requires one canonical workload ref")
	}
	var selected []runtimeexecutor.RuntimeTarget
	for _, target := range applied.RuntimeTargets {
		if target.WorkloadRef == workloadRef {
			selected = append(selected, target)
		}
	}
	if len(selected) != 1 {
		return runtimeexecutor.ExecutionRequest{}, fmt.Errorf("applied request contains %d runtime targets for workload %q; exactly one is required", len(selected), workloadRef)
	}
	target := selected[0]
	artifactRefs := map[string]struct{}{}
	for _, ref := range target.ArtifactRefs {
		artifactRefs[ref] = struct{}{}
	}
	if target.RuntimeAdapter != nil {
		for _, ref := range target.RuntimeAdapter.ArtifactRefs {
			artifactRefs[ref] = struct{}{}
		}
		for _, agent := range target.RuntimeAdapter.Agents {
			for _, ref := range agent.ArtifactRefs {
				artifactRefs[ref] = struct{}{}
			}
		}
	}
	artifacts := make([]runtimeexecutor.Artifact, 0, len(artifactRefs))
	for _, artifact := range applied.Artifacts {
		if _, keep := artifactRefs[artifact.ID]; keep {
			artifacts = append(artifacts, artifact)
		}
	}
	selectedRequest := runtimeexecutor.CloneExecutionRequest(applied)
	selectedRequest.RuntimeTargets = []runtimeexecutor.RuntimeTarget{target}
	selectedRequest.HealthTargets = nil
	selectedRequest.AccessBindings = selectAccessBindings(applied.AccessBindings, target.AccessBindingRefs)
	selectedRequest.BackupTargetBindings = selectBackupBindings(applied.BackupTargetBindings, target.BackupTargetBindingRefs)
	selectedRequest.Artifacts = artifacts
	if len(selectedRequest.AccessBindings) == 0 && len(selectedRequest.BackupTargetBindings) == 0 {
		selectedRequest.AuthorizationTime = ""
	}
	selectedRequest.RequestDigest = ""
	sealed, err := runtimeexecutor.SealRequest(selectedRequest)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, fmt.Errorf("seal applied workload authority: %w", err)
	}
	return sealed, nil
}

// SelectAppliedWorkloadPlacement closes a multi-node Apply target onto one
// exact placement from the verified Apply result. The placement carries the
// shared request digest and target identity so a caller cannot use the helper
// as an unbound host or channel selector.
func SelectAppliedWorkloadPlacement(applied runtimeexecutor.ExecutionRequest, placement AppliedPlacement) (runtimeexecutor.ExecutionRequest, error) {
	for _, value := range []string{
		placement.AppliedRequestDigest, placement.WorkloadRef, placement.RequirementID, placement.InstanceRef,
		placement.SiteRef, placement.NodeRef, placement.ExecutionChannelRef,
	} {
		if value == "" || value != strings.TrimSpace(value) {
			return runtimeexecutor.ExecutionRequest{}, errors.New("applied workload placement identity is incomplete")
		}
	}
	if placement.AppliedRequestDigest != applied.RequestDigest {
		return runtimeexecutor.ExecutionRequest{}, errors.New("applied workload placement does not match the sealed request")
	}
	selected, err := SelectAppliedWorkload(applied, placement.WorkloadRef)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	target := &selected.RuntimeTargets[0]
	if target.RequirementID != placement.RequirementID || target.InstanceRef != placement.InstanceRef ||
		!containsString(target.SiteRefs, placement.SiteRef) || !containsString(target.NodeRefs, placement.NodeRef) ||
		(target.ExecutionChannelRef != "" && target.ExecutionChannelRef != placement.ExecutionChannelRef) {
		return runtimeexecutor.ExecutionRequest{}, errors.New("applied workload placement widens the sealed target authority")
	}
	target.SiteRefs = []string{placement.SiteRef}
	target.NodeRefs = []string{placement.NodeRef}
	target.ExecutionChannelRef = placement.ExecutionChannelRef
	// A runtime adapter that runs on several nodes binds its handoff
	// artifact of each node; the removal on one node keeps only that node's.
	// The workload's own artifacts must all lie inside the placement.
	elsewhere := map[string]bool{}
	kept := selected.Artifacts[:0]
	for _, artifact := range selected.Artifacts {
		if !containsString(artifact.SiteRefs, placement.SiteRef) || !containsString(artifact.NodeRefs, placement.NodeRef) {
			if containsString(target.ArtifactRefs, artifact.ID) || !adapterReferences(target.RuntimeAdapter, artifact.ID) {
				return runtimeexecutor.ExecutionRequest{}, errors.New("applied workload placement is outside referenced artifact authority")
			}
			elsewhere[artifact.ID] = true
			continue
		}
		artifact.SiteRefs = []string{placement.SiteRef}
		artifact.NodeRefs = []string{placement.NodeRef}
		kept = append(kept, artifact)
	}
	selected.Artifacts = kept
	if len(elsewhere) > 0 {
		adapter := target.RuntimeAdapter
		adapter.ArtifactRefs = withoutRefs(adapter.ArtifactRefs, elsewhere)
		agents := adapter.Agents[:0]
		for _, agent := range adapter.Agents {
			if agent.ArtifactRefs = withoutRefs(agent.ArtifactRefs, elsewhere); len(agent.ArtifactRefs) > 0 {
				agents = append(agents, agent)
			}
		}
		adapter.Agents = agents
		if len(adapter.ArtifactRefs) == 0 {
			return runtimeexecutor.ExecutionRequest{}, errors.New("applied workload placement has no runtime adapter artifact on its node")
		}
	}
	selected.RequestDigest = ""
	sealed, err := runtimeexecutor.SealRequest(selected)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, fmt.Errorf("seal applied workload placement authority: %w", err)
	}
	return sealed, nil
}

func adapterReferences(adapter *runtimeexecutor.RuntimeAdapterBinding, ref string) bool {
	if adapter == nil {
		return false
	}
	if containsString(adapter.ArtifactRefs, ref) {
		return true
	}
	for _, agent := range adapter.Agents {
		if containsString(agent.ArtifactRefs, ref) {
			return true
		}
	}
	return false
}

func withoutRefs(refs []string, drop map[string]bool) []string {
	kept := make([]string, 0, len(refs))
	for _, ref := range refs {
		if !drop[ref] {
			kept = append(kept, ref)
		}
	}
	return kept
}

func containsString(values []string, candidate string) bool {
	for _, value := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func AuthorizationBytes(applied runtimeexecutor.ExecutionRequest, workloadRef, dataDisposition string, requestedAt, validUntil time.Time) ([]byte, error) {
	payload, err := authorizationPayload(applied, applied.RequestDigest, workloadRef, dataDisposition, requestedAt, validUntil)
	if err != nil {
		return nil, err
	}
	return resolvedplan.CanonicalJSON(payload)
}

func SealRequest(applied runtimeexecutor.ExecutionRequest, workloadRef, dataDisposition string, requestedAt, validUntil time.Time, authorization OwnerAuthorization) (Request, error) {
	return sealRequest(applied, applied.RequestDigest, workloadRef, dataDisposition, requestedAt, validUntil, authorization)
}

// AuthorizationBytesForPlacement binds Owner approval to the original shared
// Apply receipt while authorizing only one exact verified placement below it.
func AuthorizationBytesForPlacement(applied runtimeexecutor.ExecutionRequest, placement AppliedPlacement, dataDisposition string, requestedAt, validUntil time.Time) ([]byte, error) {
	selected, err := SelectAppliedWorkloadPlacement(applied, placement)
	if err != nil {
		return nil, err
	}
	payload, err := authorizationPayload(selected, applied.RequestDigest, placement.WorkloadRef, dataDisposition, requestedAt, validUntil)
	if err != nil {
		return nil, err
	}
	return resolvedplan.CanonicalJSON(payload)
}

// SealRequestForPlacement preserves the original shared Apply digest as
// lineage while sealing the exact narrowed child request used for removal.
func SealRequestForPlacement(applied runtimeexecutor.ExecutionRequest, placement AppliedPlacement, dataDisposition string, requestedAt, validUntil time.Time, authorization OwnerAuthorization) (Request, error) {
	selected, err := SelectAppliedWorkloadPlacement(applied, placement)
	if err != nil {
		return Request{}, err
	}
	return sealRequest(selected, applied.RequestDigest, placement.WorkloadRef, dataDisposition, requestedAt, validUntil, authorization)
}

func sealRequest(applied runtimeexecutor.ExecutionRequest, appliedRequestDigest, workloadRef, dataDisposition string, requestedAt, validUntil time.Time, authorization OwnerAuthorization) (Request, error) {
	payload, err := authorizationPayload(applied, appliedRequestDigest, workloadRef, dataDisposition, requestedAt, validUntil)
	if err != nil {
		return Request{}, err
	}
	request := Request{
		APIVersion: APIVersion, AppliedRequestDigest: appliedRequestDigest, Applied: runtimeexecutor.CloneExecutionRequest(applied),
		WorkloadRef: workloadRef, DataDisposition: payload.DataDisposition,
		RequestedAt: payload.RequestedAt, ValidUntil: payload.ValidUntil,
		Authorization: authorization,
	}
	digest, err := requestHash(request)
	if err != nil {
		return Request{}, err
	}
	request.RequestDigest = digest
	if err := request.ValidateAt(requestedAt); err != nil {
		return Request{}, err
	}
	return request, nil
}

func (request Request) ValidateAt(now time.Time) error {
	if request.APIVersion != APIVersion || !validDigest(request.AppliedRequestDigest) || !validDigest(request.RequestDigest) {
		return errors.New("workload removal request identity is invalid")
	}
	if err := request.Applied.Validate(); err != nil {
		return fmt.Errorf("validate applied workload authority: %w", err)
	}
	if len(request.Applied.RuntimeTargets) != 1 || request.Applied.RuntimeTargets[0].WorkloadRef != request.WorkloadRef {
		return errors.New("workload removal request is not bound to exactly one applied workload")
	}
	if err := validateDataDisposition(request.DataDisposition); err != nil {
		return err
	}
	if !validDigest(appliedArtifactDigest(request.Applied, request.Applied.RuntimeTargets[0])) {
		return errors.New("workload removal request must bind exactly one applied executable artifact")
	}
	requestedAt, validUntil, err := parseValidity(request.RequestedAt, request.ValidUntil)
	if err != nil {
		return err
	}
	if now.IsZero() || now.Location() != time.UTC || now.Before(requestedAt) || !now.Before(validUntil) {
		return errors.New("workload removal authorization is not fresh")
	}
	if strings.TrimSpace(request.Authorization.OwnerRef) == "" || strings.TrimSpace(request.Authorization.KeyID) == "" {
		return errors.New("workload removal requires exact Owner authorization identity")
	}
	signature, err := base64.RawStdEncoding.DecodeString(request.Authorization.Value)
	if err != nil || len(signature) != 64 {
		return errors.New("workload removal Owner authorization signature is malformed")
	}
	digest, err := requestHash(request)
	if err != nil {
		return err
	}
	if digest != request.RequestDigest {
		return errors.New("workload removal request digest does not match its exact authority")
	}
	return nil
}

func (request Request) Canonical() ([]byte, error) {
	if !validDigest(request.RequestDigest) {
		return nil, errors.New("workload removal request is unsealed")
	}
	return resolvedplan.CanonicalJSON(request)
}

func NewResult(request Request, removedAt time.Time, outcome Outcome) (Result, error) {
	if err := request.ValidateAt(removedAt); err != nil {
		return Result{}, err
	}
	target := request.Applied.RuntimeTargets[0]
	if outcome.RequirementID != target.RequirementID || outcome.WorkloadRef != request.WorkloadRef ||
		outcome.InstanceRef != target.InstanceRef || outcome.RuntimeOwnerRef != runtimeOwnerRef(target) ||
		outcome.ArtifactDigest != appliedArtifactDigest(request.Applied, target) ||
		outcome.DataDisposition != request.DataDisposition ||
		outcome.Status != StatusRemoved || outcome.ObservedState != ObservedStateAbsent ||
		!strings.HasPrefix(outcome.ObservationRef, "removal-observation://") || !validDigest(outcome.ObservationDigest) {
		return Result{}, errors.New("workload removal outcome does not prove the exact target is absent under the signed data disposition")
	}
	result := Result{
		APIVersion: ResultAPIVersion, RequestDigest: request.RequestDigest,
		RemovedAt: removedAt.Format(time.RFC3339Nano), Outcome: outcome,
	}
	digest, err := resultHash(result)
	if err != nil {
		return Result{}, err
	}
	result.ResultDigest = digest
	return result, result.Validate(request)
}

func (result Result) Validate(request Request) error {
	removedAt, err := time.Parse(time.RFC3339Nano, result.RemovedAt)
	if err != nil || removedAt.Location() != time.UTC || removedAt.Format(time.RFC3339Nano) != result.RemovedAt {
		return errors.New("workload removal result time is invalid")
	}
	if err := request.ValidateAt(removedAt); err != nil {
		return fmt.Errorf("validate workload removal request at result time: %w", err)
	}
	target := request.Applied.RuntimeTargets[0]
	return validateResult(result, EvidenceAuthority{
		WorkloadRef: request.WorkloadRef, RequirementID: target.RequirementID,
		InstanceRef: target.InstanceRef, RuntimeOwnerRef: runtimeOwnerRef(target),
		ArtifactDigest:  appliedArtifactDigest(request.Applied, target),
		DataDisposition: request.DataDisposition,
		RequestedAt:     request.RequestedAt, ValidUntil: request.ValidUntil,
		RequestDigest: request.RequestDigest,
	})
}

func ParseResult(data []byte, request Request) (Result, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var result Result
	if err := decoder.Decode(&result); err != nil {
		return Result{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Result{}, errors.New("workload removal result contains trailing JSON")
	}
	if err := result.Validate(request); err != nil {
		return Result{}, err
	}
	canonical, err := resolvedplan.CanonicalJSON(result)
	if err != nil || !bytes.Equal(canonical, data) {
		return Result{}, errors.New("workload removal result is not canonical JSON")
	}
	return result, nil
}

func (result Result) Canonical() ([]byte, error) {
	if !validDigest(result.ResultDigest) {
		return nil, errors.New("workload removal result is unsealed")
	}
	return resolvedplan.CanonicalJSON(result)
}

// NewEvidence projects a fully validated local Request and Result into the
// bounded terminal proof that may cross the execution channel.
func NewEvidence(request Request, result Result) (Evidence, error) {
	if err := result.Validate(request); err != nil {
		return Evidence{}, err
	}
	target := request.Applied.RuntimeTargets[0]
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || strings.TrimSpace(target.ExecutionChannelRef) == "" {
		return Evidence{}, errors.New("workload removal evidence requires one exact Site, node, and execution channel")
	}
	evidence := Evidence{
		APIVersion: EvidenceAPIVersion,
		Authority: EvidenceAuthority{
			AppliedRequestDigest: request.AppliedRequestDigest, PlanHash: request.Applied.PlanHash,
			WorkloadRef: request.WorkloadRef, RequirementID: target.RequirementID,
			InstanceRef: target.InstanceRef, RuntimeOwnerRef: runtimeOwnerRef(target),
			ArtifactDigest:  appliedArtifactDigest(request.Applied, target),
			DataDisposition: request.DataDisposition, SiteRef: target.SiteRefs[0],
			NodeRef: target.NodeRefs[0], ExecutionChannelRef: target.ExecutionChannelRef,
			RequestedAt: request.RequestedAt, ValidUntil: request.ValidUntil,
			Authorization: request.Authorization, RequestDigest: request.RequestDigest,
		},
		Result: result,
	}
	digest, err := evidenceHash(evidence)
	if err != nil {
		return Evidence{}, err
	}
	evidence.EvidenceDigest = digest
	return evidence, evidence.Validate()
}

// Validate verifies canonical integrity and internal consistency. Authenticity
// still comes from the pinned producer channel and previously established
// Owner custody; EvidenceDigest is not a signature or a new trust root.
func (evidence Evidence) Validate() error {
	authority := evidence.Authority
	if evidence.APIVersion != EvidenceAPIVersion || !validDigest(evidence.EvidenceDigest) ||
		!validDigest(authority.AppliedRequestDigest) || !validDigest(authority.PlanHash) ||
		!validDigest(authority.ArtifactDigest) || !validDigest(authority.RequestDigest) {
		return errors.New("workload removal evidence identity is invalid")
	}
	for _, value := range []string{
		authority.RequirementID, authority.InstanceRef, authority.RuntimeOwnerRef,
		authority.SiteRef, authority.NodeRef, authority.ExecutionChannelRef,
		authority.Authorization.OwnerRef, authority.Authorization.KeyID,
	} {
		if value == "" || value != strings.TrimSpace(value) {
			return errors.New("workload removal evidence authority is incomplete")
		}
	}
	if authority.WorkloadRef == "" || authority.WorkloadRef != strings.ToLower(authority.WorkloadRef) ||
		authority.WorkloadRef != strings.TrimSpace(authority.WorkloadRef) {
		return errors.New("workload removal evidence workload ref is not canonical")
	}
	if err := validateDataDisposition(authority.DataDisposition); err != nil {
		return err
	}
	signature, err := base64.RawStdEncoding.DecodeString(authority.Authorization.Value)
	if err != nil || len(signature) != 64 {
		return errors.New("workload removal evidence Owner authorization signature is malformed")
	}
	if err := validateResult(evidence.Result, authority); err != nil {
		return err
	}
	digest, err := evidenceHash(evidence)
	if err != nil {
		return err
	}
	if digest != evidence.EvidenceDigest {
		return errors.New("workload removal evidence digest does not match")
	}
	return nil
}

// ParseEvidence accepts only canonical, complete terminal evidence.
func ParseEvidence(data []byte) (Evidence, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var evidence Evidence
	if err := decoder.Decode(&evidence); err != nil {
		return Evidence{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Evidence{}, errors.New("workload removal evidence contains trailing JSON")
	}
	if err := evidence.Validate(); err != nil {
		return Evidence{}, err
	}
	canonical, err := resolvedplan.CanonicalJSON(evidence)
	if err != nil || !bytes.Equal(canonical, data) {
		return Evidence{}, errors.New("workload removal evidence is not canonical JSON")
	}
	return evidence, nil
}

func (evidence Evidence) Canonical() ([]byte, error) {
	if !validDigest(evidence.EvidenceDigest) {
		return nil, errors.New("workload removal evidence is unsealed")
	}
	return resolvedplan.CanonicalJSON(evidence)
}

// AuthorizationBytes returns the original Owner-signed authorization payload.
// A consumer with a separately pinned Owner public key can authenticate it
// without receiving or reconstructing the complete local Request.
func (evidence Evidence) AuthorizationBytes() ([]byte, error) {
	if err := evidence.Validate(); err != nil {
		return nil, err
	}
	authority := evidence.Authority
	return resolvedplan.CanonicalJSON(AuthorizationPayload{
		APIVersion: APIVersion, AppliedRequestDigest: authority.AppliedRequestDigest,
		PlanHash: authority.PlanHash, WorkloadRef: authority.WorkloadRef,
		RequirementID: authority.RequirementID, InstanceRef: authority.InstanceRef,
		DataDisposition: authority.DataDisposition,
		RequestedAt:     authority.RequestedAt, ValidUntil: authority.ValidUntil,
	})
}

// AuthorizationBytes returns the Owner-signed payload for this request so a
// local executor can authenticate the data disposition before side effects.
func (request Request) AuthorizationBytes() ([]byte, error) {
	if len(request.Applied.RuntimeTargets) != 1 {
		return nil, errors.New("Owner authorization must bind exactly one selected workload")
	}
	if err := validateDataDisposition(request.DataDisposition); err != nil {
		return nil, err
	}
	target := request.Applied.RuntimeTargets[0]
	return resolvedplan.CanonicalJSON(AuthorizationPayload{
		APIVersion: APIVersion, AppliedRequestDigest: request.AppliedRequestDigest, PlanHash: request.Applied.PlanHash,
		WorkloadRef: request.WorkloadRef, RequirementID: target.RequirementID, InstanceRef: target.InstanceRef,
		DataDisposition: request.DataDisposition, RequestedAt: request.RequestedAt, ValidUntil: request.ValidUntil,
	})
}

func validateResult(result Result, authority EvidenceAuthority) error {
	if result.APIVersion != ResultAPIVersion || result.RequestDigest != authority.RequestDigest || !validDigest(result.ResultDigest) {
		return errors.New("workload removal result identity is invalid")
	}
	removedAt, err := time.Parse(time.RFC3339Nano, result.RemovedAt)
	if err != nil || removedAt.Location() != time.UTC || removedAt.Format(time.RFC3339Nano) != result.RemovedAt {
		return errors.New("workload removal result time is invalid")
	}
	requestedAt, validUntil, err := parseValidity(authority.RequestedAt, authority.ValidUntil)
	if err != nil || removedAt.Before(requestedAt) || !removedAt.Before(validUntil) {
		return errors.New("workload removal result is outside the fresh Owner authorization window")
	}
	if result.Outcome.RequirementID != authority.RequirementID || result.Outcome.WorkloadRef != authority.WorkloadRef ||
		result.Outcome.InstanceRef != authority.InstanceRef || result.Outcome.RuntimeOwnerRef != authority.RuntimeOwnerRef ||
		result.Outcome.ArtifactDigest != authority.ArtifactDigest || result.Outcome.DataDisposition != authority.DataDisposition ||
		result.Outcome.Status != StatusRemoved || result.Outcome.ObservedState != ObservedStateAbsent ||
		!strings.HasPrefix(result.Outcome.ObservationRef, "removal-observation://") ||
		!validDigest(result.Outcome.ObservationDigest) {
		return errors.New("workload removal result is not exact absence evidence under the signed data disposition")
	}
	digest, err := resultHash(result)
	if err != nil {
		return err
	}
	if digest != result.ResultDigest {
		return errors.New("workload removal result digest does not match")
	}
	return nil
}

func authorizationPayload(applied runtimeexecutor.ExecutionRequest, appliedRequestDigest, workloadRef, dataDisposition string, requestedAt, validUntil time.Time) (AuthorizationPayload, error) {
	if err := applied.Validate(); err != nil {
		return AuthorizationPayload{}, fmt.Errorf("validate selected applied workload: %w", err)
	}
	if !validDigest(appliedRequestDigest) || len(applied.RuntimeTargets) != 1 || applied.RuntimeTargets[0].WorkloadRef != workloadRef {
		return AuthorizationPayload{}, errors.New("Owner authorization must bind exactly one selected workload")
	}
	if err := validateDataDisposition(dataDisposition); err != nil {
		return AuthorizationPayload{}, err
	}
	if requestedAt.IsZero() || validUntil.IsZero() || requestedAt.Location() != time.UTC || validUntil.Location() != time.UTC ||
		!requestedAt.Before(validUntil) || validUntil.Sub(requestedAt) > maxValidity {
		return AuthorizationPayload{}, errors.New("workload removal authorization validity must be positive and at most five minutes")
	}
	target := applied.RuntimeTargets[0]
	return AuthorizationPayload{
		APIVersion: APIVersion, AppliedRequestDigest: appliedRequestDigest, PlanHash: applied.PlanHash,
		WorkloadRef: workloadRef, RequirementID: target.RequirementID, InstanceRef: target.InstanceRef,
		DataDisposition: dataDisposition,
		RequestedAt:     requestedAt.Format(time.RFC3339Nano), ValidUntil: validUntil.Format(time.RFC3339Nano),
	}, nil
}

func validateDataDisposition(value string) error {
	switch value {
	case DataDispositionRetain, DataDispositionDelete:
		return nil
	default:
		return errors.New("workload removal requires an exact retain or delete data disposition")
	}
}

func parseValidity(requested, valid string) (time.Time, time.Time, error) {
	requestedAt, err := time.Parse(time.RFC3339Nano, requested)
	if err != nil || requestedAt.Location() != time.UTC || requestedAt.Format(time.RFC3339Nano) != requested {
		return time.Time{}, time.Time{}, errors.New("workload removal requestedAt is not canonical UTC")
	}
	validUntil, err := time.Parse(time.RFC3339Nano, valid)
	if err != nil || validUntil.Location() != time.UTC || validUntil.Format(time.RFC3339Nano) != valid ||
		!requestedAt.Before(validUntil) || validUntil.Sub(requestedAt) > maxValidity {
		return time.Time{}, time.Time{}, errors.New("workload removal validUntil is invalid")
	}
	return requestedAt, validUntil, nil
}

func requestHash(request Request) (string, error) {
	request.RequestDigest = ""
	canonical, err := resolvedplan.CanonicalJSON(request)
	if err != nil {
		return "", err
	}
	return hash(canonical), nil
}

func resultHash(result Result) (string, error) {
	result.ResultDigest = ""
	canonical, err := resolvedplan.CanonicalJSON(result)
	if err != nil {
		return "", err
	}
	return hash(canonical), nil
}

func evidenceHash(evidence Evidence) (string, error) {
	evidence.EvidenceDigest = ""
	canonical, err := resolvedplan.CanonicalJSON(evidence)
	if err != nil {
		return "", err
	}
	return hash(canonical), nil
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != 71 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func runtimeOwnerRef(target runtimeexecutor.RuntimeTarget) string {
	if target.RuntimeAdapter != nil {
		return target.RuntimeAdapter.ID
	}
	return target.OwnerRef
}

// terramateRootOutput is the executable OpenTofu root of a Terramate unit; its
// stack file (stack.tm.hcl) is the second, non-root artifact of that unit.
const terramateRootOutput = "main.tf"

func appliedArtifactDigest(request runtimeexecutor.ExecutionRequest, target runtimeexecutor.RuntimeTarget) string {
	if len(target.ArtifactRefs) == 1 {
		for _, artifact := range request.Artifacts {
			if artifact.ID == target.ArtifactRefs[0] {
				return artifact.Digest
			}
		}
		return ""
	}
	// A Terramate unit applies its OpenTofu root together with the stack file
	// that places it. The removal binds the one executable root.
	if target.UnitRef != "terramate" || len(target.ArtifactRefs) != 2 {
		return ""
	}
	digest := ""
	for _, artifact := range request.Artifacts {
		if !containsString(target.ArtifactRefs, artifact.ID) || path.Base(artifact.OutputRef) != terramateRootOutput {
			continue
		}
		if digest != "" {
			return ""
		}
		digest = artifact.Digest
	}
	return digest
}

func selectAccessBindings(values []runtimeexecutor.AccessBinding, refs []string) []runtimeexecutor.AccessBinding {
	allowed := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		allowed[ref] = struct{}{}
	}
	result := make([]runtimeexecutor.AccessBinding, 0, len(refs))
	for _, value := range values {
		if _, ok := allowed[value.ID]; ok {
			result = append(result, value)
		}
	}
	return result
}

func selectBackupBindings(values []runtimeexecutor.BackupTargetBinding, refs []string) []runtimeexecutor.BackupTargetBinding {
	allowed := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		allowed[ref] = struct{}{}
	}
	result := make([]runtimeexecutor.BackupTargetBinding, 0, len(refs))
	for _, value := range values {
		if _, ok := allowed[value.ID]; ok {
			result = append(result, value)
		}
	}
	return result
}
