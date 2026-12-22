// Legacy NodeContext vocabulary.
//
// Architecture v2 does not select a kit, product graph, or architecture from
// this enum. Native v2 init rejects --context. Migration maps:
//   local -> site.kind home
//   cloud -> site.kind cloud
//   pi    -> site.kind home + nodes[].hardware.profile pi
//
// hardware.profile pi is a constrained homelab device class (SBC, mini-PC,
// low-RAM NUC, and similar), not Raspberry-only. Architecture is
// nodes[].hardware.arch or attested inventory. The product graph is
// install.computeTier.
//
// The former #ContextConfig/#ContextDefaults resolver (per-context TLS, PaaS,
// memory factor, arch defaults) had no consumer and contradicted v2, where
// those decisions are KitDefinition, computeTier graph, and inventory owned.
package foundation

// #NodeContext is legacy migration input: "local" | "cloud" | "pi".
#NodeContext: "local" | "cloud" | "pi"
