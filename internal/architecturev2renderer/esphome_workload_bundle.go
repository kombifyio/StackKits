package architecturev2renderer

const esphomeWorkloadRendererSchema = `stackkit.workload-bundle/v2|EsphomeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:esphome|release:` +
	esphomeRelease + `|secret-material:not-included`

func esphomeWorkload() governedWorkload {
	return governedWorkload{
		kind: "EsphomeWorkloadBundle", name: "Esphome", slug: "esphome", workloadRef: "smart-home-esphome",
		release: esphomeRelease, imageRef: esphomeImageRef, imageDigest: esphomeImageDigest, schema: esphomeWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 6052, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "esphome", esphomeImageRef, esphomeImageDigest, "/", 6052) ||
				!sameEnvironment(components[0].Environment, map[string]string{}) ||
				!sameWorkloadVolumes(components[0].Volumes, selectedPaaSRuntimeVolume{ID: "config", Target: "/config", Class: "persistent", Backup: true}) {
				return fail(ErrInvalidPlan, path, "Esphome runtime graph differs from the closed %s contract", esphomeRelease)
			}
			return nil
		},
	}.closed()
}

func init() { registerGovernedApplication(esphomeWorkload) }
