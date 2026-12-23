package engine

import (
	_ "embed"
	"net/netip"
	"reflect"
	"slices"
	"strings"
)

// Home Assistant opt-in private HomeKit Bridge companion constants.
const (
	HomeAssistantHomeKitSettingRef     = "homekit-bridge-ip"
	HomeAssistantHomeKitComponentID    = "homekit-bridge-lan"
	HomeAssistantHomeKitSocketVolumeID = "homekit-socket"
	HomeAssistantHomeKitSocketDir      = "/run/stackkit-homekit"

	homeAssistantHomeKitObserverServiceDir = "/etc/services.d/stackkit-homekit-observer"
	homeAssistantHomeKitObserverScriptPath = homeAssistantHomeKitObserverServiceDir + "/observer.py"
	homeAssistantHomeKitEnvLANIP           = "HOMEKIT_LAN_IP"
	homeAssistantHomeKitHealthShellOp      = "kill -0 1 && test -d " + HomeAssistantHomeKitSocketDir +
		" && test ! -L " + HomeAssistantHomeKitSocketDir +
		" && test -r " + HomeAssistantHomeKitSocketDir +
		" && test -w " + HomeAssistantHomeKitSocketDir +
		" && test -x " + HomeAssistantHomeKitSocketDir
)

//go:embed home_assistant_homekit.py
var homeAssistantHomeKitScript string

// ValidHomeKitLANIP reports whether raw is a canonical RFC 1918 IPv4 address
// (10.0.0.0/8, 172.16.0.0/12, or 192.168.0.0/16). IPv6, IPv4-mapped IPv6,
// loopback, link-local, CGNAT, non-canonical, and public addresses are rejected.
func ValidHomeKitLANIP(raw string) bool {
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return false
	}
	return addr.Is4() && addr.IsPrivate() && addr.String() == raw
}

// HomeAssistantHomeKitEntrypoint returns the fixed Python announcer entrypoint
// for the private HomeKit Bridge companion.
func HomeAssistantHomeKitEntrypoint() []string {
	return []string{"python3", "-I", "-B", "-u", "-c", homeAssistantHomeKitScript, "announce"}
}

// HomeAssistantHomeKitHealthCommand returns the safe, bounded liveness check
// for the private HomeKit Bridge companion. It emits no HAP or LAN traffic and
// passes before pairing once PID 1 is running and the private socket directory
// has been prepared for UID 1000:1000.
func HomeAssistantHomeKitHealthCommand() []string {
	return []string{"/bin/sh", "-ec", homeAssistantHomeKitHealthShellOp}
}

func homeAssistantHomeKitInitSnippet() string {
	script := homeAssistantHomeKitScript
	if script != "" && !strings.HasSuffix(script, "\n") {
		script += "\n"
	}
	return `sock=` + HomeAssistantHomeKitSocketDir + `
test -d "$sock" && test ! -L "$sock" || exit 1
chown 1000:1000 "$sock"
chmod 0700 "$sock"
svc=` + homeAssistantHomeKitObserverServiceDir + `
test ! -L "$svc" || exit 1
mkdir -p "$svc"
chmod 0700 "$svc"
test ! -L "$svc/observer.py" && test ! -L "$svc/run" || exit 1
(umask 077; cat <<'STACKKIT_HOMEKIT_OBSERVER_EOF' > "$svc/observer.py"
` + script + `STACKKIT_HOMEKIT_OBSERVER_EOF
)
chmod 0600 "$svc/observer.py"
(umask 077; cat <<'STACKKIT_HOMEKIT_RUN_EOF' > "$svc/run"
#!/usr/bin/with-contenv sh
PATH="/usr/local/bin:/usr/bin:/bin${PATH:+:$PATH}"
exec python3 -I -B -u ` + homeAssistantHomeKitObserverScriptPath + ` observe
STACKKIT_HOMEKIT_RUN_EOF
)
chmod 0700 "$svc/run"
`
}

func admittedAppModuleV3ReadOnly(moduleRef, componentID string, readOnly bool) bool {
	return readOnly && moduleRef == "stackkits-home-assistant-runtime" &&
		(componentID == HomeAssistantHomeKitComponentID || componentID == HomeAssistantLANDiscoveryComponentID)
}

func validateHomeAssistantHomeKitComponent(module AppModuleV3, entry, component AppModuleV3Component, path string) error {
	wantVolumes := []AppModuleV3Volume{{
		ID:     HomeAssistantHomeKitSocketVolumeID,
		Target: HomeAssistantHomeKitSocketDir,
		Class:  "cache",
		Backup: false,
		SharedFrom: &AppModuleV3VolumeSource{
			ComponentRef: module.EntryComponent,
			VolumeRef:    HomeAssistantHomeKitSocketVolumeID,
		},
	}}
	if component.Image != entry.Image || entry.Image.Ref == "" || entry.Image.Digest == "" {
		return fail(ErrInvalidModule, path+".image", "HomeKit Bridge companion must reuse the pinned Home Assistant catalog image")
	}
	if len(component.Entrypoint) != 0 || len(component.Command) != 0 {
		return fail(ErrInvalidModule, path, "HomeKit Bridge companion must not declare module entrypoint or command code")
	}
	if component.Health.Kind != "command" ||
		component.Health.Path != "" ||
		component.Health.Port != 0 ||
		!slices.Equal(component.Health.Command, HomeAssistantHomeKitHealthCommand()) {
		return fail(ErrInvalidModule, path+".health", "HomeKit Bridge companion must use the fixed governed health command")
	}
	sec := component.Security
	secOK := sec != nil &&
		sec.User == "1000:1000" &&
		slices.Equal(sec.CapDrop, []string{"ALL"}) &&
		len(sec.CapAdd) == 0 &&
		slices.Equal(sec.SecurityOpt, []string{"no-new-privileges:true"}) &&
		len(sec.Sysctls) == 0 &&
		sec.ReadOnly != nil && *sec.ReadOnly &&
		len(sec.Tmpfs) == 0 && sec.ShmSize == "" && len(sec.Ulimits) == 0 &&
		sec.PidsLimit == 0 && sec.MemLimit == "" && sec.MemswapLimit == "" && sec.CPUs == 0 && sec.OOMScoreAdj == nil
	res := component.Resources
	resOK := res != nil && res.MemoryLimit == "128m" && res.MemoryReservation == "32m" && res.CPUs == 0
	traits := component.Traits
	traitsOK := traits.HostNetwork &&
		len(traits.LANListeners) == 0 &&
		len(traits.PublishedPorts) == 0 &&
		len(traits.DevicePassthrough) == 0 &&
		traits.Accelerator == nil &&
		traits.SandboxRuntime == nil &&
		len(traits.HostKernelCapabilities) == 0 &&
		len(traits.PeerNetworks) == 0 &&
		traits.BundledPlugin == nil &&
		!traits.DockerLifecycleOwner &&
		!traits.OwnHostSSH &&
		traits.HomeIdentityAccess == nil &&
		traits.PocketIDClient == nil &&
		traits.HomeAssistantNotify == nil
	if component.Role != "application" ||
		component.Lifecycle != "daemon" ||
		component.HealthFailure != "blocking" ||
		component.EnabledBySetting != HomeAssistantHomeKitSettingRef ||
		component.PullPolicy != "" ||
		component.Restart != "" ||
		component.Runtime != "" ||
		component.Init != nil ||
		component.StopSignal != "" ||
		!slices.Equal(component.DependsOn, []string{module.EntryComponent}) ||
		len(component.DependsOnConditions) != 0 ||
		len(component.Environment) != 0 ||
		len(component.SecretEnvironment) != 0 ||
		len(component.EnvironmentFromRoute) != 0 ||
		len(component.SecretFiles) != 0 ||
		!reflect.DeepEqual(component.Volumes, wantVolumes) ||
		len(component.Networks) != 0 ||
		component.Egress ||
		!resOK ||
		!secOK ||
		component.Logging != nil ||
		len(component.DNS) != 0 ||
		len(component.ExtraHosts) != 0 ||
		component.MACAddress != "" ||
		len(component.Labels) != 0 ||
		!traitsOK {
		return fail(ErrInvalidModule, path, "HomeKit Bridge companion differs from the closed private companion contract")
	}
	return nil
}
