package architecturev2renderer

const cloudreveWorkloadRendererSchema = `stackkit.workload-bundle/v2|CloudreveWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:cloudreve|release:4.20.0|secret-material:not-included|site-url:declared-https-route`

// cloudreveRequiredIngressAuth keeps every Files path behind the TinyAuth
// gateway. Until the patched Files runtime is admitted
// (kombify-StackKits-fusz), a native or unauthenticated Files route fails
// closed.
const cloudreveRequiredIngressAuth = "forward-auth"

func requireCloudreveForwardAuthRoute(route *applicationDeliveryRoute, path string) error {
	if route != nil && route.IngressAuth != cloudreveRequiredIngressAuth {
		return fail(ErrInvalidPlan, path+".ingressAuth", "Files route must stay behind forward-auth")
	}
	return nil
}

const (
	cloudreveWorkloadModuleID = "stackkits-cloudreve-runtime"
	cloudreveImageRef         = "docker.io/cloudreve/cloudreve:4.20.0"
	cloudreveRelease          = "4.20.0"
	cloudreveImageDigest      = "sha256:a71c51548f8c6795cd4d9a7a069768a3ffccf7494003bd05594f683a25232deb"
)

func cloudreveWorkload() governedWorkload {
	return governedWorkload{
		kind: "CloudreveWorkloadBundle", name: "Cloudreve", slug: "cloudreve", workloadRef: "files",
		release: cloudreveRelease, imageRef: cloudreveImageRef, imageDigest: cloudreveImageDigest, schema: cloudreveWorkloadRendererSchema,
		endpoint:  governedWorkloadEndpoint{port: 5212, dataClasses: []string{"personal"}, ingressAuth: cloudreveRequiredIngressAuth},
		routeRule: requireCloudreveForwardAuthRoute,
		originEnv: "CR_SETTING_siteURL", originOptional: true, originUnsetAdmitted: true,
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			for _, component := range components {
				if _, provided := component.Environment["CR_SETTING_siteURL"]; provided {
					return fail(ErrInvalidPlan, path, "Cloudreve site URL comes only from the delivery route")
				}
			}
			return nil
		},
		expectedStatuses: []int{200, 302}, admitsEarlierContract: true,
		healthPin: &ApplicationHealthPin{Port: 5212, Path: "/", Blocking: true},
	}.closed()
}

func ParseCloudreveWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return cloudreveWorkload().parse(data)
}

func init() { registerGovernedApplication(cloudreveWorkload) }
