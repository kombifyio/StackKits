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
	mosquittoWorkloadModuleID: {component: "mosquitto", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "smart-home", NetworkRef: "home-assistant-internal"}}},
	// ComfyUI joins the private AI network so Open WebUI reaches it.
	comfyUIWorkloadModuleID: {component: "comfyui", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// OpenHands joins the private AI network to reach Ollama.
	openHandsWorkloadModuleID: {component: "openhands", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Paperclip joins the private AI network to reach Hermes (hermes_gateway) and Ollama.
	paperclipWorkloadModuleID: {component: "paperclip", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
	// Only the SpeechKit server joins the private AI network (Ollama for
	// Assist, the chat module as its client); its provider sidecars do not.
	speechKitWorkloadModuleID: {component: "speechkit", networks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}}},
}

// validatePeerNetworks accepts a component's peer networks only when they are
// exactly the governed declaration of its module.
func validatePeerNetworks(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if len(component.PeerNetworks) == 0 {
		return nil
	}
	declared, standard := standardAppModuleComponent(moduleRef, component.ID)
	rights, ok := governedPeerNetworks[moduleRef]
	admitted := ok && rights.component == component.ID && slices.Equal(component.PeerNetworks, rights.networks)
	if standard {
		admitted = len(component.PeerNetworks) == len(declared.Traits.PeerNetworks)
		for index, peer := range declared.Traits.PeerNetworks {
			if !admitted || component.PeerNetworks[index] != (selectedPaaSPeerNetwork{WorkloadRef: peer.WorkloadRef, NetworkRef: peer.NetworkRef}) {
				admitted = false
				break
			}
		}
	}
	if !admitted {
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
