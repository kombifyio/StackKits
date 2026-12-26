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
			return governedComponentGraph{
				moduleID: immichKioskWorkloadModuleID, name: "ImmichKiosk", release: immichKioskRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "immich-kiosk", Role: "application", Lifecycle: "daemon",
					Image:             selectedPaaSRuntimeImage{Ref: immichKioskImageRef, Digest: immichKioskImageDigest},
					NetworkRefs:       []string{"immich-kiosk-internal"},
					Environment:       map[string]string{"KIOSK_IMMICH_URL": "http://immich-server:2283"},
					SecretEnvironment: map[string]string{"KIOSK_IMMICH_API_KEY": "immich-api-key"},
					PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}},
					Volumes:           []selectedPaaSRuntimeVolume{governedVolume("config", "/config", true)},
					Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/health", Port: 3000},
				}},
			}.validate(components, path)
		},
	}.closed()
}

func ParseImmichKioskWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return immichKioskWorkload().parse(data)
}

func init() { registerGovernedApplication(immichKioskWorkload) }
