package architecturev2renderer

import "slices"

// governedPeerNetworks lists the only add-on components that may join the
// internal network of another workload, and exactly which one. Joining lets
// an add-on reach its primary application (and that network's other
// services), so it is never a generic right.
var governedPeerNetworks = map[string]struct {
	component string
	networks  []selectedPaaSPeerNetwork
}{
	euroofficeWorkloadModuleID:        {component: "euro-office", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "files", NetworkRef: "nextcloud-internal"}}},
	mosquittoWorkloadModuleID:         {component: "mosquitto", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "smart-home", NetworkRef: "home-assistant-internal"}}},
	immichPublicProxyWorkloadModuleID: {component: "immich-public-proxy", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}}},
	immichKioskWorkloadModuleID:       {component: "immich-kiosk", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}}},
	immichPowerToolsWorkloadModuleID:  {component: "immich-power-tools", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "photos", NetworkRef: "immich-internal"}}},
	// Private AI add-ons join the private AI network so Open WebUI reaches them.
	searxngWorkloadModuleID: {component: "searxng", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	tikaWorkloadModuleID:    {component: "tika", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	doclingWorkloadModuleID: {component: "docling", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// The model router joins the private AI network to reach Ollama.
	litellmWorkloadModuleID: {component: "litellm", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// The vector store joins the private AI network so the chat module reaches it.
	qdrantWorkloadModuleID: {component: "qdrant", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// ComfyUI joins the private AI network so Open WebUI reaches it.
	comfyUIWorkloadModuleID: {component: "comfyui", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// OpenHands joins the private AI network to reach Ollama.
	openHandsWorkloadModuleID: {component: "openhands", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Paperclip joins the private AI network to reach Hermes (hermes_gateway) and Ollama.
	paperclipWorkloadModuleID: {component: "paperclip", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Hermes reaches Ollama and, when selected, SearXNG on the private AI network.
	hermesWorkloadModuleID: {component: "hermes", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Only the SpeechKit server joins the private AI network (Ollama for
	// Assist, the chat module as its client); its provider sidecars do not.
	speechKitWorkloadModuleID: {component: "speechkit", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Forgejo Actions Runner joins Forgejo's internal network so first-start
	// registration and job polling reach http://forgejo:3000 privately.
	forgejoRunnerWorkloadModuleID: {component: "forgejo-runner", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "dev", NetworkRef: "forgejo-internal"}}},
}

// validatePeerNetworks accepts a component's peer networks only when they are
// exactly the governed declaration of its module.
func validatePeerNetworks(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if len(component.PeerNetworks) == 0 {
		return nil
	}
	rights, ok := governedPeerNetworks[moduleRef]
	if !ok || rights.component != component.ID || !slices.Equal(component.PeerNetworks, rights.networks) {
		return fail(ErrInvalidPlan, path+".peerNetworks", "peer networks are admitted only for their governed add-on component")
	}
	return nil
}

func parsePeerNetworks(component selectedPaaSRuntimeComponent, moduleRef, path string) ([]ApplicationDeliveryPeerNetwork, error) {
	if err := validatePeerNetworks(moduleRef, component, path); err != nil {
		return nil, err
	}
	networks := make([]ApplicationDeliveryPeerNetwork, 0, len(component.PeerNetworks))
	for _, network := range component.PeerNetworks {
		networks = append(networks, ApplicationDeliveryPeerNetwork{WorkloadRef: network.WorkloadRef, NetworkRef: network.NetworkRef})
	}
	if len(networks) == 0 {
		return nil, nil
	}
	return networks, nil
}
