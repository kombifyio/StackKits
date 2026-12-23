package engine

import (
	_ "embed"
	"reflect"
	"slices"
)

// The LAN discovery helper of the managed Home Assistant: a host-network
// companion that browses mDNS and publishes findings on one private Unix
// socket, while Home Assistant stays on its isolated bridge. It is on for a
// Home node unless the owner sets lan-discovery to false; a Cloud placement
// and Full Local never run it.
const (
	HomeAssistantLANDiscoveryComponentID    = "lan-discovery"
	HomeAssistantLANDiscoverySocketVolumeID = "lan-discovery-socket"
	HomeAssistantLANDiscoverySocketDir      = "/run/kombify-lan-discovery"
	HomeAssistantLANDiscoverySocketPath     = HomeAssistantLANDiscoverySocketDir + "/discovery.sock"
)

//go:embed home_assistant_lan_discovery.py
var homeAssistantLANDiscoveryScript string

// HomeAssistantLANDiscoveryEntrypoint returns the fixed Python helper
// entrypoint; it runs on the Home Assistant image's own Python and zeroconf.
func HomeAssistantLANDiscoveryEntrypoint() []string {
	return []string{"python3", "-I", "-B", "-u", "-c", homeAssistantLANDiscoveryScript}
}

// HomeAssistantLANDiscoveryHealthCommand passes once the helper publishes.
func HomeAssistantLANDiscoveryHealthCommand() []string {
	return []string{"/bin/sh", "-ec", "kill -0 1 && test -S " + HomeAssistantLANDiscoverySocketPath}
}

// The helper runs unprivileged, so Home Assistant's start script hands it the
// shared socket directory.
func homeAssistantLANDiscoveryInitSnippet() string {
	return `sock=` + HomeAssistantLANDiscoverySocketDir + `
test -d "$sock" && test ! -L "$sock" || exit 1
chown 1000:1000 "$sock"
chmod 0700 "$sock"
`
}

func validateHomeAssistantLANDiscoveryComponent(module AppModuleV3, entry, component AppModuleV3Component, path string) error {
	wantVolumes := []AppModuleV3Volume{{
		ID:     HomeAssistantLANDiscoverySocketVolumeID,
		Target: HomeAssistantLANDiscoverySocketDir,
		Class:  "cache",
		Backup: false,
		SharedFrom: &AppModuleV3VolumeSource{
			ComponentRef: module.EntryComponent,
			VolumeRef:    HomeAssistantLANDiscoverySocketVolumeID,
		},
	}}
	sec := component.Security
	secOK := sec != nil && sec.User == "1000:1000" &&
		slices.Equal(sec.CapDrop, []string{"ALL"}) && len(sec.CapAdd) == 0 &&
		slices.Equal(sec.SecurityOpt, []string{"no-new-privileges:true"}) && len(sec.Sysctls) == 0 &&
		sec.ReadOnly != nil && *sec.ReadOnly &&
		len(sec.Tmpfs) == 0 && sec.ShmSize == "" && len(sec.Ulimits) == 0 &&
		sec.PidsLimit == 0 && sec.MemLimit == "" && sec.MemswapLimit == "" && sec.CPUs == 0 && sec.OOMScoreAdj == nil
	res := component.Resources
	// hostNetwork is the only trait the helper carries.
	traits := component.Traits
	traits.HostNetwork = false
	if component.Image != entry.Image || entry.Image.Digest == "" ||
		component.Role != "application" || component.Lifecycle != "daemon" || component.HealthFailure != "blocking" ||
		component.EnabledBySetting != HomeAssistantLANDiscoverySettingRef ||
		len(component.Entrypoint) != 0 || len(component.Command) != 0 ||
		component.Health.Kind != "command" || component.Health.Path != "" || component.Health.Port != 0 ||
		!slices.Equal(component.Health.Command, HomeAssistantLANDiscoveryHealthCommand()) ||
		component.PullPolicy != "" || component.Restart != "" || component.Runtime != "" ||
		component.Init != nil || component.StopSignal != "" ||
		!slices.Equal(component.DependsOn, []string{module.EntryComponent}) || len(component.DependsOnConditions) != 0 ||
		len(component.Environment) != 0 || len(component.SecretEnvironment) != 0 ||
		len(component.EnvironmentFromRoute) != 0 || len(component.SecretFiles) != 0 ||
		!reflect.DeepEqual(component.Volumes, wantVolumes) ||
		len(component.Networks) != 0 || component.Egress ||
		res == nil || res.MemoryLimit != "128m" || res.MemoryReservation != "32m" || res.CPUs != 0 ||
		!secOK || component.Logging != nil || len(component.DNS) != 0 || len(component.ExtraHosts) != 0 ||
		component.MACAddress != "" || len(component.Labels) != 0 ||
		!component.Traits.HostNetwork || !reflect.ValueOf(traits).IsZero() {
		return fail(ErrInvalidModule, path, "LAN discovery helper differs from the closed private companion contract")
	}
	return nil
}
