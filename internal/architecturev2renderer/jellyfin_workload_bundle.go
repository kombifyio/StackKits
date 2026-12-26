package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/jellyfinsso"

const jellyfinWorkloadRendererSchema = `stackkit.workload-bundle/v2|JellyfinWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:jellyfin|release:` +
	jellyfinRelease + `|secret-material:not-included|library-backup:owner-custodied|library-mount:read-only|source:storage.hostRoots.mediaRoot|sso:` + jellyfinsso.Version + `|artifact:` + jellyfinsso.SHA256

const jellyfinWorkloadModuleID = "stackkits-jellyfin-runtime"

func jellyfinWorkload() governedWorkload {
	return governedWorkload{
		kind: "JellyfinWorkloadBundle", name: "Jellyfin", slug: "jellyfin", workloadRef: "media",
		release: jellyfinRelease, imageRef: jellyfinImageRef, imageDigest: jellyfinImageDigest, schema: jellyfinWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 8096, dataClasses: []string{"personal"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 {
				return fail(ErrInvalidPlan, path, "Jellyfin runtime graph differs from the closed %s contract", jellyfinRelease)
			}
			if err := validateHomeIdentityRights(jellyfinWorkloadModuleID, components[0], path); err != nil {
				return err
			}
			return governedComponentGraph{
				moduleID: jellyfinWorkloadModuleID, name: "Jellyfin", release: jellyfinRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "jellyfin", Role: "application", Lifecycle: "daemon",
					Image:              selectedPaaSRuntimeImage{Ref: jellyfinImageRef, Digest: jellyfinImageDigest},
					NetworkRefs:        []string{"jellyfin-internal"},
					HomeIdentityAccess: components[0].HomeIdentityAccess,
					PocketIDClient:     components[0].PocketIDClient,
					JellyfinSSOPlugin:  components[0].JellyfinSSOPlugin,
					Volumes: []selectedPaaSRuntimeVolume{
						governedVolume("config", "/config", true),
						governedCacheVolume("cache", "/cache"),
						{ID: "library", Target: "/media", Class: "persistent", ReadOnly: true},
					},
					Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/health", Port: 8096},
				}},
			}.validate(components, path)
		},
	}.closed().withMediaLibrary()
}

func ParseJellyfinWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return jellyfinWorkload().parse(data)
}

func init() { registerGovernedApplication(jellyfinWorkload) }
