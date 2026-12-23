package architecturev2renderer

const embyWorkloadRendererSchema = `stackkit.workload-bundle/v2|EmbyWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:emby|release:` +
	embyRelease + `|secret-material:not-included|library-backup:owner-custodied|library-mount:read-only|source:storage.hostRoots.mediaRoot`

const embyWorkloadModuleID = "stackkits-emby-runtime"

func embyWorkload() governedWorkload {
	return governedWorkload{
		kind: "EmbyWorkloadBundle", name: "Emby", slug: "emby", workloadRef: "media",
		release: embyRelease, imageRef: embyImageRef, imageDigest: embyImageDigest, schema: embyWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 8096, dataClasses: []string{"personal"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "emby", embyImageRef, embyImageDigest, "/emby/System/Ping", 8096) ||
				!sameWorkloadVolumes(components[0].Volumes,
					selectedPaaSRuntimeVolume{ID: "config", Target: "/config", Class: "persistent", Backup: true},
					selectedPaaSRuntimeVolume{ID: "library", Target: "/media", Class: "persistent", ReadOnly: true},
				) {
				return fail(ErrInvalidPlan, path, "Emby runtime graph differs from the closed %s contract", embyRelease)
			}
			return nil
		},
	}.closed().withMediaLibrary()
}

func ParseEmbyWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return embyWorkload().parse(data)
}

func init() { registerGovernedApplication(embyWorkload) }
