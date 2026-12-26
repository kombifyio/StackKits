package architecturev2renderer

const navidromeWorkloadRendererSchema = `stackkit.workload-bundle/v2|NavidromeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:navidrome|release:` +
	navidromeRelease + `|secret-material:not-included|library-backup:owner-custodied|library-mount:read-only|source:storage.hostRoots.mediaRoot`

func navidromeEnvironment() map[string]string {
	return map[string]string{"ND_DATAFOLDER": "/data", "ND_MUSICFOLDER": "/music"}
}

const navidromeWorkloadModuleID = "stackkits-navidrome-runtime"

func navidromeWorkload() governedWorkload {
	return governedWorkload{
		kind: "NavidromeWorkloadBundle", name: "Navidrome", slug: "navidrome", workloadRef: "media-music",
		release: navidromeRelease, imageRef: navidromeImageRef, imageDigest: navidromeImageDigest, schema: navidromeWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 4533, dataClasses: []string{"personal"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			return governedComponentGraph{
				moduleID: navidromeWorkloadModuleID, name: "Navidrome", release: navidromeRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "navidrome", Role: "application", Lifecycle: "daemon",
					Image:       selectedPaaSRuntimeImage{Ref: navidromeImageRef, Digest: navidromeImageDigest},
					NetworkRefs: []string{"navidrome-internal"},
					Environment: navidromeEnvironment(),
					Volumes: []selectedPaaSRuntimeVolume{
						governedVolume("data", "/data", true),
						{ID: "library", Target: "/music", Class: "persistent", ReadOnly: true},
					},
					Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/ping", Port: 4533},
				}},
			}.validate(components, path)
		},
	}.closed().withMediaLibrary()
}

func ParseNavidromeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return navidromeWorkload().parse(data)
}

func init() { registerGovernedApplication(navidromeWorkload) }
