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
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "navidrome", navidromeImageRef, navidromeImageDigest, "/ping", 4533) || !sameEnvironment(components[0].Environment, navidromeEnvironment()) ||
				!sameWorkloadVolumes(components[0].Volumes,
					selectedPaaSRuntimeVolume{ID: "data", Target: "/data", Class: "persistent", Backup: true},
					selectedPaaSRuntimeVolume{ID: "library", Target: "/music", Class: "persistent", ReadOnly: true},
				) {
				return fail(ErrInvalidPlan, path, "Navidrome runtime graph differs from the closed %s contract", navidromeRelease)
			}
			return nil
		},
	}.closed().withMediaLibrary()
}

func ParseNavidromeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return navidromeWorkload().parse(data)
}

func init() { registerGovernedApplication(navidromeWorkload) }
