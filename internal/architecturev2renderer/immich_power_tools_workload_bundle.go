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
			return governedComponentGraph{
				moduleID: immichPowerToolsWorkloadModuleID, name: "ImmichPowerTools", release: immichPowerToolsRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "immich-power-tools", Role: "application", Lifecycle: "daemon",
					Image:             selectedPaaSRuntimeImage{Ref: immichPowerToolsImageRef, Digest: immichPowerToolsImageDigest},
					NetworkRefs:       []string{"immich-power-tools-internal"},
					Environment:       map[string]string{"IMMICH_URL": "http://immich-server:2283", "DB_HOST": "immich-postgres", "DB_PORT": "5432", "DB_USERNAME": "immich", "DB_DATABASE_NAME": "immich"},
					SecretEnvironment: map[string]string{"IMMICH_API_KEY": "immich-api-key", "DB_PASSWORD": "database-password"},
					PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}},
					Volumes:           []selectedPaaSRuntimeVolume{governedVolume("data", "/app/data", true)},
					Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/health", Port: 3000},
				}},
			}.validate(components, path)
		},
	}.closed()
}

func ParseImmichPowerToolsWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return immichPowerToolsWorkload().parse(data)
}

func init() { registerGovernedApplication(immichPowerToolsWorkload) }
