package architecturev2renderer

import "reflect"

const audiobookshelfWorkloadRendererSchema = `stackkit.workload-bundle/v2|AudiobookshelfWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:audiobookshelf|release:` +
	audiobookshelfRelease + `|secret-material:not-included|library-backup:owner-custodied|library-mount:read-only|source:storage.hostRoots.mediaRoot`

func validateAudiobookshelfOIDC(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if moduleRef != audiobookshelfWorkloadModuleID || (component.HomeIdentityAccess == nil && component.PocketIDClient == nil) {
		return nil
	}
	access := &selectedPaaSHomeIdentityAccess{CABundleTarget: "/etc/stackkit/ca-bundle.pem", CABundleEnvironment: []string{"NODE_EXTRA_CA_CERTS"}}
	client := &selectedPaaSPocketIDClient{CallbackURLs: []string{"{{origin}}/auth/openid/callback", "{{origin}}/auth/openid/mobile-redirect"}, Environment: map[string]string{"ROUTER_BASE_PATH": ""}}
	if component.ID != "audiobookshelf" || !reflect.DeepEqual(component.HomeIdentityAccess, access) || !reflect.DeepEqual(component.PocketIDClient, client) {
		return fail(ErrInvalidPlan, path, "Audiobookshelf identity rights differ from its governed Pocket ID client")
	}
	return nil
}

const audiobookshelfWorkloadModuleID = "stackkits-audiobookshelf-runtime"

func audiobookshelfWorkload() governedWorkload {
	workload := governedWorkload{
		kind: "AudiobookshelfWorkloadBundle", name: "Audiobookshelf", slug: "audiobookshelf", workloadRef: "media-audiobooks",
		release: audiobookshelfRelease, imageRef: audiobookshelfImageRef, imageDigest: audiobookshelfImageDigest, schema: audiobookshelfWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 80, dataClasses: []string{"personal"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "audiobookshelf", audiobookshelfImageRef, audiobookshelfImageDigest, "/healthcheck", 80) || len(components[0].Environment) != 0 ||
				!sameWorkloadVolumes(components[0].Volumes,
					selectedPaaSRuntimeVolume{ID: "config", Target: "/config", Class: "persistent", Backup: true},
					selectedPaaSRuntimeVolume{ID: "metadata", Target: "/metadata", Class: "persistent", Backup: true},
					selectedPaaSRuntimeVolume{ID: "library", Target: "/audiobooks", Class: "persistent", ReadOnly: true},
				) {
				return fail(ErrInvalidPlan, path, "Audiobookshelf runtime graph differs from the closed %s contract", audiobookshelfRelease)
			}
			return validateAudiobookshelfOIDC(audiobookshelfWorkloadModuleID, components[0], path)
		},
	}.closed().withMediaLibrary()
	mountLibrary := workload.materialize
	workload.materialize = func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
		if bundle.Components[0].PocketIDClient != nil && inputs.route == nil {
			return fail(ErrInvalidPlan, path+".inputs", "Audiobookshelf OIDC requires a declared HTTPS delivery route; initialize the selected kit with its application routes")
		}
		return mountLibrary(unit, inputs, bundle, path)
	}
	return workload
}

func ParseAudiobookshelfWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return audiobookshelfWorkload().parse(data)
}

func init() { registerGovernedApplication(audiobookshelfWorkload) }
