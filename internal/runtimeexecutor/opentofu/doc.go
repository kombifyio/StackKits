// Package opentofu is the StackKits runtime executor (ADR-0045) and the only
// one that applies a generated plan. It realizes one module's CUE-generated
// OpenTofu root with the packaged tofu binary and an offline provider mirror,
// keeps OpenTofu state in that root, and verifies the result with the native
// Verify semantics of the module. RequireAppliedGenerationTarget refuses every
// generation target it does not apply.
package opentofu
