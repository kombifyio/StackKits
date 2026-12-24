// Package nativehost holds the host operations that every generation target
// shares. It does not apply a generated plan itself: the executor in
// internal/runtimeexecutor/opentofu does (ADR-0045 §6), and a plan with the
// compose target is refused before anything changes.
//
// The package provides the halves around `tofu apply` (Compose prepare and
// complete for the cores and the standalone workloads, native Verify
// observation, project naming, generation-target reading) and the host owners
// that have no OpenTofu counterpart, for example internal PKI, public TLS,
// host security, identity policy, the federation link and the Marketplace
// Coolify installer. Own applications are not part of a generated plan, have
// no OpenTofu root and are started here.
//
// Reading, backing up, restoring and removing a homelab that an earlier
// release applied with the compose target stays supported.
package nativehost
