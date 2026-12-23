package architecturev2renderer

const immichPublicProxyWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichPublicProxyWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:immich-public-proxy|release:` +
	immichPublicProxyRelease + `|secret-material:references-only|peer:photos/immich-internal`

const immichPublicProxyWorkloadModuleID = "stackkits-immich-public-proxy-runtime"

func immichPublicProxyWorkload() governedWorkload {
	return governedWorkload{
		kind: "ImmichPublicProxyWorkloadBundle", name: "ImmichPublicProxy", slug: "immich-public-proxy", workloadRef: "photos-share",
		release: immichPublicProxyRelease, imageRef: immichPublicProxyImageRef, imageDigest: immichPublicProxyImageDigest, schema: immichPublicProxyWorkloadRendererSchema,
		endpoint: governedWorkloadEndpoint{port: 3000, unbound: true, protocols: []string{"https"}},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			if len(components) != 1 || !workloadHTTPDaemon(components[0], "immich-public-proxy", immichPublicProxyImageRef, immichPublicProxyImageDigest, "/share/healthcheck", 3000) ||
				!sameEnvironment(components[0].Environment, map[string]string{"IMMICH_URL": "http://immich-server:2283"}) ||
				!sameEnvironment(components[0].SecretEnvironment, map[string]string{}) ||
				validatePeerNetworks(immichPublicProxyWorkloadModuleID, components[0], path) != nil || len(components[0].Volumes) != 0 {
				return fail(ErrInvalidPlan, path, "ImmichPublicProxy runtime graph differs from the closed %s contract", immichPublicProxyRelease)
			}
			return nil
		},
	}.closed()
}

func init() { registerGovernedApplication(immichPublicProxyWorkload) }
