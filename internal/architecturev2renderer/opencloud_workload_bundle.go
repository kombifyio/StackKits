package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

// Retain the v1 template's exact schema identity, including its startup bytes.
func opencloudWorkloadRendererSchema(script string) string {
	sum := sha256.Sum256([]byte(script))
	return "stackkit.workload-bundle/v2|OpencloudWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:opencloud|bootstrap:node-owned-private-env|startup:sha256:" + hex.EncodeToString(sum[:]) + "|secret-material:not-included"
}

const opencloudWorkloadModuleID = "stackkits-opencloud-runtime"

// The released plan omits the startup command. Only the renderer may add
// that command, and only from the registered application declaration.
func opencloudWorkload() governedWorkload {
	module := registeredAppModule(opencloudWorkloadModuleID)
	expected, media, listeners := appModuleV3ExpectedComponents(module)
	if len(expected) != 1 || expected[0].ID != module.EntryComponent || module.Route == nil || media || len(listeners) != 0 {
		panic("architecturev2renderer: incompatible OpenCloud application declaration")
	}
	entry := &expected[0]
	startup := entry.Entrypoint
	if len(startup) != 3 || startup[0] != "/bin/sh" || startup[1] != "-ec" || startup[2] == "" {
		panic("architecturev2renderer: missing governed OpenCloud startup")
	}
	entry.Entrypoint = nil
	graph := governedComponentGraph{
		moduleID: module.ModuleRef, name: "OpenCloud", release: module.Release,
		forbidAccelerator: true, components: expected,
	}
	return governedWorkload{
		kind: "OpencloudWorkloadBundle", name: "Opencloud", slug: module.AlternativeRef,
		moduleID: module.ModuleRef, workloadRef: module.WorkloadRef, entry: module.EntryComponent,
		release: module.Release, imageRef: entry.Image.Ref, imageDigest: entry.Image.Digest, schema: opencloudWorkloadRendererSchema(startup[2]),
		endpoint: governedWorkloadEndpoint{
			port: module.Route.TargetPort, protocols: []string{"https"}, exposures: slices.Clone(module.Route.AllowedExposures),
			dataClasses: engine.ComputeAppModuleV3Effects(module).DataClasses,
		},
		secretSlots: []string{"owner-password"},
		originEnv:   "OC_URL", originOptional: true,
		components: graph.validate,
		materialize: func(_ RenderUnit, _ governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, _ string) error {
			bundle.Components[0].Entrypoint = slices.Clone(startup)
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
		rendered: func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
			for index := range components {
				if !slices.Equal(components[index].Entrypoint, startup) {
					return fail(ErrInvalidPlan, path, "startup differs from the governed bootstrap")
				}
				components[index].Entrypoint = nil
			}
			return nil
		},
	}.closed()
}

func init() { registerGovernedApplication(opencloudWorkload) }
