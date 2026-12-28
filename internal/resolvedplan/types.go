// Package resolvedplan compiles the Architecture v2 intent, immutable kit
// definition, observed inventory, and a governed contract catalog into the one
// deterministic plan consumed by later generators and runtimes.
//
// CUE remains the schema authority. The document types deliberately retain a
// JSON-shaped boundary instead of duplicating the full CUE type system in Go.
// Compile performs the cross-document and catalog resolution that CUE alone
// cannot perform, and MarshalCanonical emits a CUE-compatible JSON document.
package resolvedplan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const (
	// ResolvedPlanAPIVersion is the only plan contract emitted by the
	// Architecture v2 compiler. A StackSpec v1 document is never accepted as a
	// ResolvedPlan through the integrity helpers below.
	ResolvedPlanAPIVersion = "stackkit.resolved-plan/v1"
	ResolvedPlanKind       = "ResolvedPlan"
)

// KitDefinition is a JSON-decoded foundation.#KitDefinition document.
type KitDefinition map[string]any

// StackSpecV2 is a JSON-decoded foundation.#StackSpecV2 document.
type StackSpecV2 map[string]any

// InventoryFacts is a JSON-decoded foundation.#InventoryFacts document.
type InventoryFacts map[string]any

// ExternalHostBinding is the provider-free handoff for a host that has
// already been selected and supplied by the platform control plane.
type ExternalHostBinding map[string]any

// HostConformanceReceipt is StackKits-owned OS/host diagnostic evidence for
// one exact ExternalHostBinding. It is never server-provider compatibility.
type HostConformanceReceipt map[string]any

// HomeAccessRequirement is the StackKits-owned, provider-neutral Shadow-Plan
// contract for one Home access capability.
type HomeAccessRequirement map[string]any

// ExternalHomeAccessBinding is an opaque external realization binding. It
// carries no transport, endpoint, credential, or provider lifecycle data.
type ExternalHomeAccessBinding map[string]any

// BackupTargetRequirement is StackKits-owned provider-free intent for one
// Cloud offsite backup destination.
type BackupTargetRequirement map[string]any

// ExternalBackupTargetBinding is the opaque, time-bound custody attestation
// supplied by the external backup-target authority.
type ExternalBackupTargetBinding map[string]any

// HomeBackupTargetRequirement is StackKits-owned provider-free intent for one
// encrypted Home offsite backup destination.
type HomeBackupTargetRequirement map[string]any

// ExternalHomeBackupTargetBinding is the opaque, time-bound custody
// attestation supplied by the external Home backup-target authority.
type ExternalHomeBackupTargetBinding map[string]any

// FederationLinkRequirement is the compiler-owned, provider-free Modern
// Home-to-Cloud fabric requirement.
type FederationLinkRequirement map[string]any

// ExternalFederationLinkBinding is the opaque attestation for one exact
// FederationLinkRequirement. It has no validity window: the link lease
// bounds the link.
type ExternalFederationLinkBinding map[string]any

// CapabilityContract is a JSON-decoded foundation.#CapabilityContract document.
type CapabilityContract map[string]any

// CapabilityProvider is a JSON-decoded foundation.#CapabilityProvider document.
type CapabilityProvider map[string]any

// AddOnContract is a JSON-decoded foundation.#AddOnContract document.
type AddOnContract map[string]any

// ModuleContract is a JSON-decoded foundation.#ModuleContractV2 document.
type ModuleContract map[string]any

// WorkloadContract is a JSON-decoded foundation.#WorkloadContractV2 document. It
// owns logical workload and alternative selection; StackSpec never supplies
// the referenced provider or module implementation IDs.
type WorkloadContract map[string]any

// ApplicationLifecycleContract is a JSON-decoded
// foundation.#ApplicationLifecycleContractV1 document. It binds a selected
// application workload to the reusable lifecycle and its Application Kit
// package without exposing either choice as StackSpec input.
type ApplicationLifecycleContract map[string]any

// PrivilegedInterfaceApproval is centrally owned catalog authority for one
// narrowly scoped direct runtime-interface exception.
type PrivilegedInterfaceApproval map[string]any

// PlanArtifactContract is a JSON-decoded foundation.#CatalogPlanArtifactV2 document.
// It is CUE catalog authority, not caller-supplied compiler configuration.
type PlanArtifactContract map[string]any

// RILActionPrimitiveContract is a CUE-governed approved-action catalog entry.
// Presence in the catalog is not execution support; the contract's support
// field remains contract-only until an authenticated runtime owner is bound.
type RILActionPrimitiveContract map[string]any

// RILActionExecutorContract is the CUE-governed, provider-free identity and
// operation-class boundary for one authenticated in-process action owner.
type RILActionExecutorContract map[string]any

// ResolvedPlan is a JSON-decoded foundation.#ResolvedPlan document. It must only be
// constructed through Compiler.Compile so its source and plan hashes agree.
type ResolvedPlan map[string]any

// Input contains the only deployment-specific compiler inputs. Catalog data is
// immutable compiler configuration and is therefore supplied to NewCompiler.
type Input struct {
	Definition KitDefinition
	Spec       StackSpecV2
	Inventory  InventoryFacts
}

// Catalog is the governed set of contracts the compiler may resolve. Unknown
// IDs and capabilities without exactly one selected realization fail closed.
type Catalog struct {
	Capabilities                 []CapabilityContract
	Providers                    []CapabilityProvider
	AddOns                       []AddOnContract
	Modules                      []ModuleContract
	Workloads                    []WorkloadContract
	ApplicationLifecycles        []ApplicationLifecycleContract
	PrivilegedInterfaceApprovals []PrivilegedInterfaceApproval
	RILActionExecutors           []RILActionExecutorContract
	RILActionPrimitives          []RILActionPrimitiveContract
	PlanArtifacts                []PlanArtifactContract
}

// PlanAuthority is plan-bound provenance, not sidecar fixture metadata. The
// exact class/document/eligibility tuple is CUE constrained and carried into
// generation manifests and receipts so evidence consumers cannot graduate a
// contract fixture as a product kit.
type PlanAuthority struct {
	Class                string `json:"class"`
	Document             string `json:"document"`
	GraduationEligible   bool   `json:"graduationEligible"`
	Issuer               string `json:"issuer"`
	AuthorityFingerprint string `json:"authorityFingerprint,omitempty"`
	CatalogHash          string `json:"catalogHash,omitempty"`
}

func ProductPlanAuthority() PlanAuthority {
	return PlanAuthority{
		Class: "product", Document: "catalog", GraduationEligible: true,
		Issuer: "stackkits-product-authority/v1",
	}
}

func ContractFixturePlanAuthority() PlanAuthority {
	return PlanAuthority{
		Class: "contract-fixture", Document: "contractFixtureCatalog", GraduationEligible: false,
		Issuer: "stackkits-contract-fixture-authority/v1",
	}

}

// DevelopmentPlanAuthority is the non-graduating default for filesystem and
// caller-supplied CUE sources. Product eligibility is reserved for the embedded
// authority bundle shipped inside the binary.
func DevelopmentPlanAuthority() PlanAuthority {
	return PlanAuthority{
		Class: "development", Document: "catalog", GraduationEligible: false,
		Issuer: "stackkits-development-authority/v1",
	}
}

// Options records compiler identity in every plan. CompilerVersion must be a
// stable release/build identifier and must not contain timestamps.
type Options struct {
	CompilerVersion   string
	ContractValidator *CUEContractValidator
	PlanAuthority     PlanAuthority
	// AuthorityDefinitions is the complete CUE-exported Definition set owned
	// by the service constructing this compiler. When present, persisted-plan
	// verification is bound to those exact normalized definition hashes.
	AuthorityDefinitions []KitDefinition
	// CatalogIsNormalizedExport declares that Catalog is the verbatim CUE
	// export of the governed catalog contract (the embedded product bundle:
	// hash-verified and gated by VerifyNormalizedCatalog), so the compiler does
	// not evaluate #ArchitectureV2CatalogContract over it again. That
	// evaluation peaks near a gigabyte of heap; never set it for a catalog from
	// any other source.
	CatalogIsNormalizedExport bool
	MinimumCLIVersion         string
	MinimumRuntimeVersion     string
	MinimumGeneratorVersion   string
	RendererID                string
	RendererVersion           string
	// SetupDeclaration projects what a released module declares about its setup.
	// Without it no workload has prerequisites or a minimum above clean.
	SetupDeclaration SetupDeclarationLookup
}

// DecodeDocument decodes a CUE-exported JSON object into a typed document map.
// It rejects trailing JSON values and preserves numbers as json.Number so
// canonical hashes do not depend on float conversion.
func DecodeDocument[T ~map[string]any](data []byte) (T, error) {
	var document T
	decoder := json.NewDecoder(bytesReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("decode architecture document: %w", err)
	}
	if document == nil {
		return nil, fmt.Errorf("decode architecture document: expected JSON object")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return nil, fmt.Errorf("decode architecture document: multiple JSON values")
	} else if err != io.EOF {
		return nil, fmt.Errorf("decode architecture document: invalid trailing data: %w", err)
	}
	return document, nil
}

// MarshalCanonical emits stable JSON suitable for persisting or handing to
// CUE. It never applies secret redaction; plans are already sanitized before
// they are constructed.
func (p ResolvedPlan) MarshalCanonical() ([]byte, error) {
	return canonicalJSON(p, false)
}

// CanonicalJSON exposes the compiler's canonical JSON implementation for
// versioned downstream contracts such as generation manifests. Callers must
// not introduce a second JSON-normalization or object-hashing algorithm.
func CanonicalJSON(value any) ([]byte, error) {
	return canonicalJSON(value, false)
}

// CanonicalSHA256 returns the compiler canonical hash without applying secret
// redaction. ResolvedPlan integrity must instead use VerifyPlanHash, which
// applies the exact compiler rules and rejects unsafe secret material first.
func CanonicalSHA256(value any) (string, error) {
	return canonicalHash(value, false)
}

// VerifyPlanHash verifies the self-declared hash against the canonical plan
// with planHash removed. It also rejects plaintext secret material, the wrong
// contract kind/version, malformed hashes, and never mutates the caller's map.
func VerifyPlanHash(plan ResolvedPlan) (string, error) {
	if plan == nil {
		return "", fail(ErrInvalidInput, "resolvedPlan", "plan is required")
	}
	if plan["apiVersion"] != ResolvedPlanAPIVersion {
		return "", fail(ErrInvalidInput, "resolvedPlan.apiVersion", "must be %q", ResolvedPlanAPIVersion)
	}
	if plan["kind"] != ResolvedPlanKind {
		return "", fail(ErrInvalidInput, "resolvedPlan.kind", "must be %q", ResolvedPlanKind)
	}
	declared, ok := plan["planHash"].(string)
	if !ok || !isCanonicalSHA256(declared) {
		return "", fail(ErrInvalidInput, "resolvedPlan.planHash", "must be a lowercase sha256:<64-hex> digest")
	}
	actual, err := CanonicalPlanHash(plan)
	if err != nil {
		return "", err
	}
	if declared != actual {
		return "", fail(ErrPlanHashMismatch, "resolvedPlan.planHash", "declared %s, canonical hashless plan is %s", declared, actual)
	}
	return actual, nil
}

// CanonicalPlanHash returns the compiler-compatible hash of a plan with its
// declared planHash omitted. It preserves the established secret-redaction
// semantics and never mutates the supplied map.
func CanonicalPlanHash(plan ResolvedPlan) (string, error) {
	if plan == nil {
		return "", fail(ErrInvalidInput, "resolvedPlan", "plan is required")
	}
	if err := validateSecretReferences(map[string]any(plan), "resolvedPlan", ""); err != nil {
		return "", err
	}
	clone, err := cloneObject(map[string]any(plan), false)
	if err != nil {
		return "", fmt.Errorf("clone ResolvedPlan for hashing: %w", err)
	}
	delete(clone, "planHash")
	actual, err := canonicalHash(clone, true)
	if err != nil {
		return "", fmt.Errorf("hash canonical ResolvedPlan: %w", err)
	}
	return actual, nil
}

// DecodeCanonicalPlan accepts only byte-for-byte canonical JSON. Requiring the
// canonical representation rejects duplicate object keys and representation
// ambiguity before a persisted plan reaches a renderer or apply gate.
func DecodeCanonicalPlan(data []byte) (ResolvedPlan, error) {
	plan, err := DecodeDocument[ResolvedPlan](data)
	if err != nil {
		return nil, err
	}
	if _, err := VerifyPlanHash(plan); err != nil {
		return nil, err
	}
	canonical, err := plan.MarshalCanonical()
	if err != nil {
		return nil, fmt.Errorf("marshal canonical ResolvedPlan: %w", err)
	}
	if !bytes.Equal(data, canonical) {
		return nil, fail(ErrNonCanonicalPlan, "resolvedPlan", "input is not byte-for-byte canonical JSON")
	}
	return plan, nil
}
