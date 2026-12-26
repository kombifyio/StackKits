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
			if len(components) != 1 {
				return fail(ErrInvalidPlan, path, "Audiobookshelf runtime graph differs from the closed %s contract", audiobookshelfRelease)
			}
			if err := validateAudiobookshelfOIDC(audiobookshelfWorkloadModuleID, components[0], path); err != nil {
				return err
			}
			return governedComponentGraph{
				moduleID: audiobookshelfWorkloadModuleID, name: "Audiobookshelf", release: audiobookshelfRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "audiobookshelf", Role: "application", Lifecycle: "daemon",
					Image:              selectedPaaSRuntimeImage{Ref: audiobookshelfImageRef, Digest: audiobookshelfImageDigest},
					NetworkRefs:        []string{"audiobookshelf-internal"},
					Environment:        map[string]string{},
					HomeIdentityAccess: components[0].HomeIdentityAccess,
					PocketIDClient:     components[0].PocketIDClient,
					Volumes: []selectedPaaSRuntimeVolume{
						governedVolume("config", "/config", true),
						governedVolume("metadata", "/metadata", true),
						{ID: "library", Target: "/audiobooks", Class: "persistent", ReadOnly: true},
					},
					Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthcheck", Port: 80},
				}},
			}.validate(components, path)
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
