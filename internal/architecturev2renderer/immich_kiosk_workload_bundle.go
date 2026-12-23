package architecturev2renderer

const immichKioskWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichKioskWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:immich-kiosk|release:` +
	immichKioskRelease + `|secret-material:references-only|peer:photos/immich-internal`

const immichKioskWorkloadModuleID = "stackkits-immich-kiosk-runtime"

func immichKioskWorkload() governedWorkload {
	return governedWorkload{
		kind: "ImmichKioskWorkloadBundle", name: "ImmichKiosk", slug: "immich-kiosk", workloadRef: "photos-kiosk",
		release: immichKioskRelease, imageRef: immichKioskImageRef, imageDigest: immichKioskImageDigest, schema: immichKioskWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 3000, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"immich-api-key"},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "immich-kiosk", immichKioskImageRef, immichKioskImageDigest, "/health", 3000) ||
				!sameEnvironment(components[0].Environment, map[string]string{"KIOSK_IMMICH_URL": "http://immich-server:2283"}) ||
				!sameEnvironment(components[0].SecretEnvironment, map[string]string{"KIOSK_IMMICH_API_KEY": "immich-api-key"}) ||
				validatePeerNetworks(immichKioskWorkloadModuleID, components[0], path) != nil ||
				!sameWorkloadVolumes(components[0].Volumes, selectedPaaSRuntimeVolume{ID: "config", Target: "/config", Class: "persistent", Backup: true}) {
				return fail(ErrInvalidPlan, path, "ImmichKiosk runtime graph differs from the closed %s contract", immichKioskRelease)
			}
			return nil
		},
	}.closed()
}

func ParseImmichKioskWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return immichKioskWorkload().parse(data)
}

func init() { registerGovernedApplication(immichKioskWorkload) }
