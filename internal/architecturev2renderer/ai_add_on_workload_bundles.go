package architecturev2renderer

import "slices"

// Private AI add-ons (docs/use-case-expansion/ai-agents.md): stateless
// services that join the node's private AI network so Open WebUI reaches
// them by name. They hold no owner data, publish no port and get no initial
// route; an owner route may be local or remote-private, never public.
const (
	searxngWorkloadModuleID = "stackkits-searxng-runtime"
	tikaWorkloadModuleID    = "stackkits-tika-runtime"
	doclingWorkloadModuleID = "stackkits-docling-runtime"
	litellmWorkloadModuleID = "stackkits-litellm-runtime"
	qdrantWorkloadModuleID  = "stackkits-qdrant-runtime"
)

// singleContainerWorkload binds one private application to an exact component graph.
type singleContainerWorkload struct {
	kind           string
	name           string
	moduleID       string
	unitID         string
	workloadRef    string
	alternativeRef string
	release        string
	imageRef       string
	imageDigest    string
	port           int
	secretRefs     []string
	component      selectedPaaSRuntimeComponent
	// dataBinding names the owner-data binding of a stateful add-on; empty
	// for the stateless ones, whose endpoint declares no data.
	dataBinding string
	// Optional recipe-owned boundaries retain existing AI defaults.
	serviceSchema     string
	schemaBoundary    string
	requiredPrivilege string
	ingressAuth       string
	routeOriginEnv    string
	// cloudSite is the recipe's Cloud-site admission (private services only):
	// the endpoint selects its one placed site and may be published.
	cloudSite bool
}

func (w singleContainerWorkload) schema() string {
	if w.serviceSchema != "" {
		return w.serviceSchema
	}
	secretMaterial := "not-included"
	if len(w.secretRefs) > 0 {
		secretMaterial = "references-only"
	}
	boundary := w.schemaBoundary
	if boundary == "" {
		boundary = "|peer:ai/private-ai-internal"
	}
	state := ""
	if w.dataBinding != "" {
		state = "|data:" + w.dataBinding
	}
	return "stackkit.workload-bundle/v2|" + w.kind + "|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:" +
		w.unitID + state + "|release:" + w.release + "|secret-material:" + secretMaterial + boundary
}

func (w singleContainerWorkload) contract() RendererContract {
	return w.governed().contract()
}

func (w singleContainerWorkload) governed() governedWorkload {
	originSelector, exposures := "control-authority-site", []string{"local", "remote-private"}
	if w.cloudSite {
		originSelector, exposures = "single-site", []string{"local", "remote-private", "public"}
	}
	var dataClasses []string
	if w.dataBinding != "" {
		dataClasses = []string{"personal"}
	}
	var secretRefPins map[string]string
	if w.moduleID == wikiWorkloadModuleID {
		secretRefPins = map[string]string{"registry-auth": WikiRegistrySecretRef}
	}
	g := governedWorkload{
		kind: w.kind, name: w.name, slug: w.unitID, workloadRef: w.workloadRef,
		moduleID: w.moduleID, unitID: w.unitID, alternativeRef: w.alternativeRef,
		release: w.release, imageRef: w.imageRef, imageDigest: w.imageDigest, schema: w.schema(),
		endpoint: governedWorkloadEndpoint{
			port: w.port, privilege: w.requiredPrivilege, originSelector: originSelector,
			ingressAuth: w.ingressAuth, unbound: w.dataBinding == "",
			dataClasses: dataClasses, protocols: []string{"https"}, exposures: exposures,
		},
		secretSlots:    w.secretRefs,
		secretRefPins:  secretRefPins,
		originEnv:      w.routeOriginEnv,
		originBare:     true,
		originOptional: true,
		routeRule: func(route *applicationDeliveryRoute, path string) error {
			if w.ingressAuth != "" && (route.IngressAuth != w.ingressAuth || route.Protocol != "https" || route.UpstreamProtocol != "http" || !route.TLS.Required) {
				return fail(ErrInvalidPlan, path, "private service route differs from its authenticated HTTPS recipe")
			}
			if route.Exposure == "public" && !w.cloudSite {
				return fail(ErrInvalidPlan, path, "%s is never published", w.name)
			}
			return nil
		},
		components: func(components []selectedPaaSRuntimeComponent, path string) error {
			return governedComponentGraph{
				moduleID: w.moduleID, name: w.name, release: w.release,
				components: []selectedPaaSRuntimeComponent{w.component},
			}.validate(components, path)
		},
	}
	if len(w.component.LANListeners) != 0 {
		g.inputs = governedSettingInputs("lan-listener")
		g.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			if err := validateDeclaredLANRights(w.moduleID, bundle.Components[0], path); err != nil {
				return err
			}
			return materializeLANRights(&bundle.Components[0], inputs.settings, path+".inputs")
		}
		g.rendered = func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, _ string) error {
			if len(components) == 1 && len(components[0].LANListeners) == 0 {
				components[0].LANListeners = slices.Clone(w.component.LANListeners)
			}
			return nil
		}
	}
	return g.closed()
}

func searxngWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "SearxngWorkloadBundle", name: "SearXNG", moduleID: searxngWorkloadModuleID, unitID: "searxng",
		workloadRef: "ai-search", alternativeRef: "searxng", release: searxngRelease,
		imageRef: searxngImageRef, imageDigest: searxngImageDigest, port: 8080, secretRefs: []string{"searxng-secret"},
		component: selectedPaaSRuntimeComponent{
			ID: "searxng", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:     selectedPaaSRuntimeImage{Ref: searxngImageRef, Digest: searxngImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"searxng-internal"},
			Entrypoint: []string{"/bin/sh", "-ec", `printf 'use_default_settings: true\nsearch:\n  formats:\n    - html\n    - json\n' > /etc/searxng/settings.yml && ` +
				`if [ -f ` + SearxngSecretSettingsPath + ` ]; then cat ` + SearxngSecretSettingsPath + ` >> /etc/searxng/settings.yml && chmod 0600 /etc/searxng/settings.yml; fi && ` +
				`exec /usr/local/searxng/entrypoint.sh`},
			Environment:       map[string]string{"SEARXNG_LIMITER": "false", "SEARXNG_PUBLIC_INSTANCE": "false"},
			SecretEnvironment: map[string]string{"SEARXNG_SECRET": "searxng-secret"},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: 8080},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
	}
}

func tikaWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "TikaWorkloadBundle", name: "Tika", moduleID: tikaWorkloadModuleID, unitID: "tika",
		workloadRef: "ai-documents", alternativeRef: "tika", release: tikaRelease,
		imageRef: tikaImageRef, imageDigest: tikaImageDigest, port: 9998,
		component: selectedPaaSRuntimeComponent{
			ID: "tika", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: tikaImageRef, Digest: tikaImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"tika-internal"},
			Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/tika", Port: 9998},
			Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "512m"},
			PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
	}
}

func doclingWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "DoclingWorkloadBundle", name: "Docling", moduleID: doclingWorkloadModuleID, unitID: "docling",
		workloadRef: "ai-documents", alternativeRef: "docling", release: doclingRelease,
		imageRef: doclingImageRef, imageDigest: doclingImageDigest, port: 5001,
		component: selectedPaaSRuntimeComponent{
			ID: "docling", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: doclingImageRef, Digest: doclingImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"docling-internal"},
			Environment:  map[string]string{"HF_HUB_OFFLINE": "1", "DOCLING_SERVE_ENABLE_UI": "false", "DOCLING_SERVE_MAX_SYNC_WAIT": "600"},
			Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/health", Port: 5001},
			Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "6g", MemoryReservation: "1g"},
			PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
	}
}

// litellmWorkload is the model router: one OpenAI-compatible endpoint in
// front of the node's Ollama for the owner's apps and devices. Unlike the
// other add-ons it is meant to be routed, but devices cannot complete the
// kit's browser login, so its route uses LiteLLM's own authentication: the
// master key from custody guards every model route. It stays private (local
// or remote-private, never public), has no egress and holds no data.
func litellmWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "LitellmWorkloadBundle", name: "LiteLLM", moduleID: litellmWorkloadModuleID, unitID: "litellm",
		workloadRef: "ai-gateway", alternativeRef: "litellm", release: litellmRelease,
		imageRef: litellmImageRef, imageDigest: litellmImageDigest, port: 4000, secretRefs: []string{"master-key"},
		component: selectedPaaSRuntimeComponent{
			ID: "litellm", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: litellmImageRef, Digest: litellmImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"litellm-internal"},
			Entrypoint: []string{"/bin/sh", "-ec", `mkdir -p /etc/litellm && printf 'model_list:\n  - model_name: "ollama/*"\n    litellm_params:\n      model: "ollama_chat/*"\n      api_base: "http://ollama:11434"\n` +
				`litellm_settings:\n  drop_params: true\n  check_provider_endpoint: true\ngeneral_settings:\n  master_key: os.environ/LITELLM_MASTER_KEY\n' > /etc/litellm/config.yaml && ` +
				`exec /app/docker/prod_entrypoint.sh --config /etc/litellm/config.yaml --port 4000`},
			Environment:       map[string]string{"DISABLE_ADMIN_UI": "True", "LITELLM_LOCAL_MODEL_COST_MAP": "True", "LITELLM_LOG": "INFO"},
			SecretEnvironment: map[string]string{"LITELLM_MASTER_KEY": "master-key"},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/health/liveliness", Port: 4000},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "512m"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
		schemaBoundary: "|peer:ai/private-ai-internal|ingress:native",
		ingressAuth:    "native",
	}
}

// qdrantWorkload is the vector store of the Private AI use case: Qdrant on the
// node's private AI network, reached by the selected chat module over its REST
// API (6333) with the API key from custody. It is the one add-on that keeps
// owner data (the collections), so its storage volume is a backup source. It
// has no egress, publishes no port and is never routed publicly.
func qdrantWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "QdrantWorkloadBundle", name: "Qdrant", moduleID: qdrantWorkloadModuleID, unitID: "qdrant",
		workloadRef: "ai-vectors", alternativeRef: "qdrant", release: qdrantRelease,
		imageRef: qdrantImageRef, imageDigest: qdrantImageDigest, port: 6333, secretRefs: []string{"api-key"},
		dataBinding: "ai-vectors",
		component: selectedPaaSRuntimeComponent{
			ID: "qdrant", Role: "application", Lifecycle: "daemon",
			Image:     selectedPaaSRuntimeImage{Ref: qdrantImageRef, Digest: qdrantImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"qdrant-internal"},
			Environment:       map[string]string{"QDRANT__TELEMETRY_DISABLED": "true"},
			SecretEnvironment: map[string]string{"QDRANT__SERVICE__API_KEY": "api-key"},
			Volumes:           []selectedPaaSRuntimeVolume{{ID: "storage", Target: "/qdrant/storage", Class: "persistent", Backup: true}},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: 6333},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "256m"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
		},
	}
}

// SingleContainerWorkloadBundleDescriptor is the credential-free runtime identity of a private service.
type SingleContainerWorkloadBundleDescriptor = WorkloadBundleDescriptor

func ParseSearxngWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return searxngWorkload().parse(data)
}

func ParseTikaWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return tikaWorkload().parse(data)
}

func ParseDoclingWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return doclingWorkload().parse(data)
}

func ParseLitellmWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return litellmWorkload().parse(data)
}

func ParseQdrantWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return qdrantWorkload().parse(data)
}

func (w singleContainerWorkload) parse(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return w.governed().parse(data)
}

func (w singleContainerWorkload) validateServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	return w.governed().validateEndpoint(endpoint, path)
}

func (w singleContainerWorkload) validateRoute(route applicationDeliveryRoute, path string) error {
	g := w.governed()
	if err := validateParsedApplicationDeliveryRoute(route, g.moduleID, g.workloadRef, g.endpoint.port, path); err != nil {
		return err
	}
	return g.routeRule(&route, path)
}

func init() { registerSingleContainerApplication("Searxng", searxngWorkload) }

func init() { registerSingleContainerApplication("Tika", tikaWorkload) }

func init() { registerSingleContainerApplication("Docling", doclingWorkload) }

func init() { registerSingleContainerApplication("Litellm", litellmWorkload) }

func init() { registerSingleContainerApplication("Qdrant", qdrantWorkload) }
