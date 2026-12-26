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
			return governedComponentGraph{
				moduleID: immichPublicProxyWorkloadModuleID, name: "ImmichPublicProxy", release: immichPublicProxyRelease,
				allowAnyResources: true, forbidAccelerator: true,
				components: []selectedPaaSRuntimeComponent{{
					ID: "immich-public-proxy", Role: "application", Lifecycle: "daemon",
					Image:        selectedPaaSRuntimeImage{Ref: immichPublicProxyImageRef, Digest: immichPublicProxyImageDigest},
					NetworkRefs:  []string{"immich-public-proxy-internal"},
					Environment:  map[string]string{"IMMICH_URL": "http://immich-server:2283"},
					PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}},
					Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/share/healthcheck", Port: 3000},
				}},
			}.validate(components, path)
		},
	}.closed()
}

func init() { registerGovernedApplication(immichPublicProxyWorkload) }
