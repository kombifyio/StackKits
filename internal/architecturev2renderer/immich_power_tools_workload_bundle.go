package architecturev2renderer

const immichPowerToolsWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichPowerToolsWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:immich-power-tools|release:` +
	immichPowerToolsRelease + `|secret-material:references-only|peer:photos/immich-internal`

const immichPowerToolsWorkloadModuleID = "stackkits-immich-power-tools-runtime"

func immichPowerToolsWorkload() governedWorkload {
	return governedWorkload{
		kind: "ImmichPowerToolsWorkloadBundle", name: "ImmichPowerTools", slug: "immich-power-tools", workloadRef: "photos-tools",
		release: immichPowerToolsRelease, imageRef: immichPowerToolsImageRef, imageDigest: immichPowerToolsImageDigest, schema: immichPowerToolsWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 3000, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"database-password", "immich-api-key"},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "immich-power-tools", immichPowerToolsImageRef, immichPowerToolsImageDigest, "/api/health", 3000) ||
				!sameEnvironment(components[0].Environment, map[string]string{"IMMICH_URL": "http://immich-server:2283", "DB_HOST": "immich-postgres", "DB_PORT": "5432", "DB_USERNAME": "immich", "DB_DATABASE_NAME": "immich"}) ||
				!sameEnvironment(components[0].SecretEnvironment, map[string]string{"IMMICH_API_KEY": "immich-api-key", "DB_PASSWORD": "database-password"}) ||
				validatePeerNetworks(immichPowerToolsWorkloadModuleID, components[0], path) != nil ||
				!sameWorkloadVolumes(components[0].Volumes, selectedPaaSRuntimeVolume{ID: "data", Target: "/app/data", Class: "persistent", Backup: true}) {
				return fail(ErrInvalidPlan, path, "ImmichPowerTools runtime graph differs from the closed %s contract", immichPowerToolsRelease)
			}
			return nil
		},
	}.closed()
}

func ParseImmichPowerToolsWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return immichPowerToolsWorkload().parse(data)
}

func init() { registerGovernedApplication(immichPowerToolsWorkload) }
