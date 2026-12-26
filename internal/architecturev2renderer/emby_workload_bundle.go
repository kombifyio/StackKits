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
			return governedComponentGraph{
				moduleID: embyWorkloadModuleID, name: "Emby", release: embyRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "emby", Role: "application", Lifecycle: "daemon",
					Image:       selectedPaaSRuntimeImage{Ref: embyImageRef, Digest: embyImageDigest},
					NetworkRefs: []string{"emby-internal"},
					Volumes: []selectedPaaSRuntimeVolume{
						governedVolume("config", "/config", true),
						{ID: "library", Target: "/media", Class: "persistent", ReadOnly: true},
					},
					Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/emby/System/Ping", Port: 8096},
				}},
			}.validate(components, path)
		},
	}.closed().withMediaLibrary()
}

func ParseEmbyWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return embyWorkload().parse(data)
}

func init() { registerGovernedApplication(embyWorkload) }
