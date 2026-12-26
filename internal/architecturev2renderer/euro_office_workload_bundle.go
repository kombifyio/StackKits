package architecturev2renderer

const euroofficeWorkloadRendererSchema = `stackkit.workload-bundle/v2|EuroofficeWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:euro-office|release:` +
	euroofficeRelease + `|secret-material:not-included|peer:files/nextcloud-internal|private-ip:true`

func euroofficeEnvironment() map[string]string {
	return map[string]string{
		"ALLOW_PRIVATE_IP_ADDRESS": "true",
		"JWT_ENABLED":              "true",
		"JWT_HEADER":               "Authorization",
	}
}

const euroofficeWorkloadModuleID = "stackkits-euro-office-runtime"

func euroofficeWorkload() governedWorkload {
	return governedWorkload{
		kind: "EuroofficeWorkloadBundle", name: "Eurooffice", slug: "euro-office", workloadRef: "files-office",
		release: euroofficeRelease, imageRef: euroofficeImageRef, imageDigest: euroofficeImageDigest, schema: euroofficeWorkloadRendererSchema,
		endpoint:      governedWorkloadEndpoint{port: 80, dataClasses: []string{"personal"}, protocols: []string{"https"}, ingressAuth: "native"},
		secretSlots:   []string{"jwt-secret"},
		routeRequired: true,
		routeRule: func(route *applicationDeliveryRoute, _ string) error {
			_, err := applicationHTTPSRootURL(route)
			return err
		},
		components: validateEuroofficeRuntimeComponents,
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.JWTSecretRef = bundle.SecretRefs["jwt-secret"]
		},
	}.closed()
}

func ParseEuroofficeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return euroofficeWorkload().parse(data)
}

func validateEuroofficeRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	return governedComponentGraph{
		moduleID: euroofficeWorkloadModuleID, name: "Euro-Office", release: euroofficeRelease,
		allowAnyResources: true, forbidAccelerator: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "euro-office", Role: "application", Lifecycle: "daemon",
			Image:             selectedPaaSRuntimeImage{Ref: euroofficeImageRef, Digest: euroofficeImageDigest},
			NetworkRefs:       []string{"euro-office-internal"},
			Environment:       euroofficeEnvironment(),
			SecretEnvironment: map[string]string{"JWT_SECRET": "jwt-secret"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "files", NetworkRef: "nextcloud-internal"}},
			Volumes:           []selectedPaaSRuntimeVolume{governedVolume("data", "/var/www/euro-office/Data", true)},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthcheck", Port: 80},
		}},
	}.validate(components, path)
}

func init() { registerGovernedApplication(euroofficeWorkload) }
