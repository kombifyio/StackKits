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
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "jellyfin", jellyfinImageRef, jellyfinImageDigest, "/health", 8096) ||
				!sameWorkloadVolumes(components[0].Volumes,
					selectedPaaSRuntimeVolume{ID: "config", Target: "/config", Class: "persistent", Backup: true},
					selectedPaaSRuntimeVolume{ID: "cache", Target: "/cache", Class: "cache"},
					selectedPaaSRuntimeVolume{ID: "library", Target: "/media", Class: "persistent", ReadOnly: true},
				) {
				return fail(ErrInvalidPlan, path, "Jellyfin runtime graph differs from the closed %s contract", jellyfinRelease)
			}
			return validateHomeIdentityRights(jellyfinWorkloadModuleID, components[0], path)
		},
	}.closed().withMediaLibrary()
}

func ParseJellyfinWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return jellyfinWorkload().parse(data)
}

func init() { registerGovernedApplication(jellyfinWorkload) }
