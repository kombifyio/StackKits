package architecturev2renderer

const esphomeWorkloadRendererSchema = `stackkit.workload-bundle/v2|EsphomeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:esphome|release:` +
	esphomeRelease + `|secret-material:not-included`

const esphomeWorkloadModuleID = "stackkits-esphome-runtime"

func esphomeWorkload() governedWorkload {
	return governedWorkload{
		kind: "EsphomeWorkloadBundle", name: "Esphome", slug: "esphome", workloadRef: "smart-home-esphome",
		release: esphomeRelease, imageRef: esphomeImageRef, imageDigest: esphomeImageDigest, schema: esphomeWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 6052, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			return governedComponentGraph{
				moduleID: esphomeWorkloadModuleID, name: "Esphome", release: esphomeRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "esphome", Role: "application", Lifecycle: "daemon",
					Image:       selectedPaaSRuntimeImage{Ref: esphomeImageRef, Digest: esphomeImageDigest},
					NetworkRefs: []string{"esphome-internal"},
					Volumes:     []selectedPaaSRuntimeVolume{governedVolume("config", "/config", true)},
					Health:      selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 6052},
				}},
			}.validate(components, path)
		},
	}.closed()
}

func init() { registerGovernedApplication(esphomeWorkload) }
