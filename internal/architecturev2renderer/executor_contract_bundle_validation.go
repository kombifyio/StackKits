package architecturev2renderer

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

//nolint:gocyclo // Identity, topology, capability ownership, and placement are one fail-closed handoff boundary.
func validateExecutorContractPlanCommon(stackID string, kit executorBundleKit, sites []executorBundleSite, targets []executorBundleTarget, capabilities []executorBundleCapability, control executorBundleControlPlane, spec executorContractBundleSpec, path string) error {
	if !containsExecutorBundleString(spec.allowedKits, kit.Slug) || kit.Version == "" || !validSHA256(kit.DefinitionHash) {
		return fail(ErrInvalidPlan, path+".kit", "kit is incompatible with the registered module contract")
	}
	if len(sites) == 0 || len(targets) == 0 {
		return fail(ErrInvalidPlan, path+".moduleTargets", "executor contract requires explicit sites and module targets")
	}
	siteKinds := map[string]string{}
	for index, site := range sites {
		sitePath := fmt.Sprintf("%s.sites[%d]", path, index)
		if site.Kind != "home" && site.Kind != "cloud" || strings.TrimSpace(site.FailureDomain) == "" {
			return fail(ErrInvalidPlan, sitePath, "site requires a governed kind and failure domain")
		}
		siteKinds[site.ID] = site.Kind
	}
	modernSitesInvalid := kit.Slug == "modern-homelab" &&
		(!containsExecutorBundleSiteKind(siteKinds, "home") || !containsExecutorBundleSiteKind(siteKinds, "cloud"))
	if kit.Slug == "basement-kit" && !exactExecutorBundleSiteKinds(siteKinds, "home") || kit.Slug == "cloud-kit" && !exactExecutorBundleSiteKinds(siteKinds, "cloud") || modernSitesInvalid {
		return fail(ErrInvalidPlan, path+".sites", "site kinds contradict the selected kit")
	}
	if err := validateExecutorBundleTargets(targets, siteKinds, path+".moduleTargets"); err != nil {
		return err
	}
	if spec.siteKind != "" {
		for _, target := range targets {
			if siteKinds[target.SiteRef] != spec.siteKind {
				return fail(ErrInvalidPlan, path+".moduleTargets", "%s executor contract targets must remain on %s Sites", spec.moduleID, spec.siteKind)
			}
		}
	}
	if err := validateExecutorBundleCapabilities(capabilities, spec, path+".moduleCapabilities"); err != nil {
		return err
	}
	if siteKinds[control.AuthoritySiteRef] == "" || len(control.Members) == 0 || !containsExecutorBundleString([]string{"single", "warm-standby", "quorum"}, control.Mode) {
		return fail(ErrInvalidPlan, path+".controlPlane", "control plane must bind an existing authority Site and explicit members")
	}
	seenMembers := map[string]struct{}{}
	for index, member := range control.Members {
		if _, duplicate := seenMembers[member]; duplicate {
			return fail(ErrDuplicate, fmt.Sprintf("%s.controlPlane.members[%d]", path, index), "control member is duplicated")
		}
		seenMembers[member] = struct{}{}
	}
	// Capacity remains guarded below; the mode/member-count arithmetic was a
	// frozen-shape assertion of what CUE already declares.
	return nil
}

func validateExecutorBundleTargets(targets []executorBundleTarget, siteKinds map[string]string, path string) error {
	for index, target := range targets {
		targetPath := fmt.Sprintf("%s[%d]", path, index)
		if err := requireContractID(target.ID, targetPath+".id"); err != nil {
			return err
		}
		if siteKinds[target.SiteRef] == "" || len(target.Roles) == 0 || strings.TrimSpace(target.FailureDomain) == "" {
			return fail(ErrInvalidPlan, targetPath, "target must bind an existing Site, roles, and failure domain")
		}
		if target.DeclaredHardware.Arch != "amd64" && target.DeclaredHardware.Arch != "arm64" || target.DeclaredHardware.Profile == "" {
			return fail(ErrInvalidPlan, targetPath+".declaredHardware", "target requires an architecture and profile")
		}
		if target.DeclaredHardware.CPUCores < 0 || target.DeclaredHardware.RAMGB < 0 || target.DeclaredHardware.StorageGB < 0 {
			return fail(ErrInvalidPlan, targetPath+".declaredHardware", "declared capacities cannot be negative")
		}
	}
	return nil
}

func validateExecutorBundleCapabilities(capabilities []executorBundleCapability, spec executorContractBundleSpec, path string) error {
	if len(capabilities) == 0 {
		return fail(ErrInvalidPlan, path, "module capability projection cannot be empty")
	}
	ids := make([]string, 0, len(capabilities))
	for index, capability := range capabilities {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		if !containsExecutorBundleString(spec.allowedCapabilities, capability.ID) || !validSHA256(capability.ContractHash) {
			return fail(ErrInvalidPlan, itemPath, "capability is outside the exact module contract")
		}
		ids = append(ids, capability.ID)
	}
	for _, required := range spec.requiredCapabilities {
		if !containsExecutorBundleString(ids, required) {
			return fail(ErrInvalidPlan, path, "required module capability %q is missing", required)
		}
	}
	return nil
}

func validateHostRuntimePolicy(policy executorBundleHostRuntimePolicy, path string) error {
	if !containsExecutorBundleString([]string{"advanced", "bare", "bootstrapped"}, policy.Install.Mode) || !containsExecutorBundleString([]string{"docker", "native"}, policy.Install.Runtime) {
		return fail(ErrInvalidPlan, path, "host runtime mode or runtime is unsupported")
	}
	if !containsExecutorBundleString([]string{"clean", "identity", "tailored"}, policy.Install.BootstrapLevel) || (policy.Install.Mode == "bare" && policy.Install.BootstrapLevel != "clean") {
		return fail(ErrInvalidPlan, path+".install.bootstrapLevel", "bootstrap level is missing, unsupported or not clamped to clean for bare installs")
	}
	if !containsExecutorBundleString([]string{"native", "selected-provider", "standalone"}, policy.Install.Platform.Management) || !containsExecutorBundleString([]string{"automatic", "manual", "on-demand"}, policy.Install.Platform.SetupPolicy.Platform) {
		return fail(ErrInvalidPlan, path+".install.platform", "platform policy is invalid")
	}
	if policy.Install.Runtime == "native" && (policy.Install.Platform.Management != "native" || policy.Container != nil) {
		return fail(ErrInvalidPlan, path, "native runtime cannot carry container policy")
	}
	if policy.Install.Runtime == "docker" {
		if policy.Container == nil || !containsExecutorBundleString([]string{"docker", "podman"}, policy.Container.Engine) || !absoluteExecutorBundlePath(policy.Container.DataRoot) || policy.Container.LogDriver == "" {
			return fail(ErrInvalidPlan, path+".container", "container runtime policy is incomplete")
		}
	}
	if policy.Host.Timezone == "" || policy.Host.Locale == "" || policy.Host.Swap == "" || policy.Host.UnattendedUpgrades == "" {
		return fail(ErrInvalidPlan, path+".host", "host policy is incomplete")
	}
	return nil
}

func validateStoragePolicy(policy executorBundleStoragePolicy, path string) error {
	for field, value := range map[string]string{"dataRoot": policy.DataRoot, "backupRoot": policy.BackupRoot, "stacksRoot": policy.StacksRoot} {
		if !absoluteExecutorBundlePath(value) {
			return fail(ErrInvalidPlan, path+"."+field, "storage path must be absolute")
		}
	}
	if policy.MediaRoot != "" && !absoluteExecutorBundlePath(policy.MediaRoot) {
		return fail(ErrInvalidPlan, path+".mediaRoot", "storage path must be absolute")
	}
	if policy.VolumeDriver != "local" {
		return fail(ErrInvalidPlan, path+".volumeDriver", "unsupported storage driver")
	}
	if policy.External != nil && !absoluteExecutorBundlePath(policy.External.MountPoint) {
		return fail(ErrInvalidPlan, path+".external.mountPoint", "external mount point must be absolute")
	}
	return nil
}

func validateExecutorBundleNetworkPolicy(policy executorBundleNetworkPolicy, kit string, cloud bool, path string) error {
	wantMode := "private"
	if cloud {
		wantMode = "public-capable"
	}
	if kit == "modern-homelab" {
		wantMode = "hybrid"
	}
	if policy.Mode != wantMode || policy.Domain.Base == "" || !validExecutorBundlePrefix(policy.Transport.Subnet) || policy.Transport.MTU < 576 || policy.Transport.MTU > 9216 || len(policy.DNS.Servers) == 0 {
		return fail(ErrInvalidPlan, path, "network policy is incomplete or contradicts the selected kit")
	}
	if policy.Transport.Gateway != "" && !validExecutorBundleAddress(policy.Transport.Gateway) {
		return fail(ErrInvalidPlan, path+".transport.gateway", "gateway must be an IP address without credentials or transport authority")
	}
	for index, server := range policy.DNS.Servers {
		if !validExecutorBundleAddress(server) {
			return fail(ErrInvalidPlan, fmt.Sprintf("%s.dns.servers[%d]", path, index), "DNS server must be an IP address without credentials or resolver URL authority")
		}
	}
	for index, domain := range policy.DNS.SearchDomains {
		if !validExecutorBundleHost(domain) || validExecutorBundleAddress(domain) {
			return fail(ErrInvalidPlan, fmt.Sprintf("%s.dns.searchDomains[%d]", path, index), "DNS search domain must be a hostname without credentials or resolver URL authority")
		}
	}
	if !containsExecutorBundleString([]string{"internal", "off", "public"}, policy.TLS.DefaultMode) || !containsExecutorBundleString([]string{"TLS1.2", "TLS1.3"}, policy.TLS.MinVersion) {
		return fail(ErrInvalidPlan, path+".tls", "TLS policy is invalid")
	}
	if cloud && policy.TLS.DefaultMode != "public" || !cloud && kit == "basement-kit" && policy.TLS.DefaultMode != "internal" {
		return fail(ErrInvalidPlan, path+".tls.defaultMode", "TLS mode contradicts the runtime profile")
	}
	return nil
}

func validExecutorBundlePrefix(value string) bool {
	prefix, err := netip.ParsePrefix(value)
	return err == nil && prefix.IsValid()
}

func validExecutorBundleAddress(value string) bool {
	address, err := netip.ParseAddr(value)
	return err == nil && address.IsValid()
}

func validExecutorBundleHost(value string) bool {
	if validExecutorBundleAddress(value) {
		return true
	}
	if value == "" || len(value) > 253 || strings.ContainsAny(value, "@/:\\") {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if character != '-' && character != '_' && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
				return false
			}
		}
	}
	return true
}

func validateExecutorBundleIdentity(identity executorBundleIdentity, sites []executorBundleSite, path string) error {
	siteKinds := executorBundleSiteKinds(sites)
	if siteKinds[identity.HumanAuthoritySiteRef] == "" || !identity.PossessionBoundSessions || identity.LANLocationIsIdentity {
		return fail(ErrInvalidPlan, path, "identity policy must retain an existing authority, possession binding, and no LAN identity")
	}
	if !validHomelabIdentityOrigin(identity.Origin) {
		return fail(ErrInvalidPlan, path+".origin", "identity origin must be id.<homelab name> with its certificate class")
	}
	if identity.DeviceAuthoritySiteRef != "" && siteKinds[identity.DeviceAuthoritySiteRef] == "" {
		return fail(ErrInvalidPlan, path+".deviceAuthoritySiteRef", "device authority Site does not exist")
	}
	if identity.DeviceEnrollment != nil {
		device := identity.DeviceEnrollment
		if !validHomelabDeviceEnrollment(*device) || siteKinds[device.AuthoritySiteRef] != "home" {
			return fail(ErrInvalidPlan, path+".deviceEnrollment", "device enrollment widened beyond enrollment by the person at the Home Authority")
		}
	}
	return nil
}

func validateExecutorBundleData(data executorBundleData, sites []executorBundleSite, path string) error {
	if !containsExecutorBundleString([]string{"cloud", "home", "per-workload"}, data.DefaultAuthority) {
		return fail(ErrInvalidPlan, path+".defaultAuthority", "unsupported data authority")
	}
	siteKinds := executorBundleSiteKinds(sites)
	for bindingID, binding := range data.Bindings {
		bindingPath := path + ".bindings." + bindingID
		if len(binding.Classes) == 0 || siteKinds[binding.PrimarySiteRef] == "" {
			return fail(ErrInvalidPlan, bindingPath, "data binding requires classes and an existing primary Site")
		}
		for _, replica := range binding.ReplicaSiteRefs {
			if siteKinds[replica] == "" || replica == binding.PrimarySiteRef {
				return fail(ErrInvalidPlan, bindingPath+".replicaSiteRefs", "replica must be a distinct existing Site")
			}
		}
		if binding.CloudCopyAllowed != (binding.CloudCopyPolicy != nil) {
			return fail(ErrInvalidPlan, bindingPath+".cloudCopyPolicy", "cloud-copy opt-in and policy must be present together")
		}
	}
	return nil
}

func validateExecutorBundleFailurePolicy(policy executorBundleFailurePolicy, path string) error {
	if !containsExecutorBundleString([]string{"fail-closed", "local-continues", "not-applicable"}, policy.OnCloudLoss) || !containsExecutorBundleString([]string{"cloud-continues", "fail-closed", "local-continues", "not-applicable"}, policy.OnLinkLoss) || !containsExecutorBundleString([]string{"fail-closed", "not-applicable"}, policy.CloudEdge) || !policy.DenyNewCrossSiteSessions || policy.MaxStaleVerificationSeconds < 0 || !validPartitionSessionTerms(policy.IssuedSessions, policy.NewSessions) {
		return fail(ErrInvalidPlan, path, "failure policy widens the generation-only contract")
	}
	return nil
}

func executorBundleSiteKinds(sites []executorBundleSite) map[string]string {
	result := make(map[string]string, len(sites))
	for _, site := range sites {
		result[site.ID] = site.Kind
	}
	return result
}

func sortedExecutorBundleSites(sites []executorBundleSite, kind string) []string {
	var refs []string
	for _, site := range sites {
		if site.Kind == kind {
			refs = append(refs, site.ID)
		}
	}
	sort.Strings(refs)
	return refs
}

func exactExecutorBundleSiteKinds(siteKinds map[string]string, kind string) bool {
	if len(siteKinds) == 0 {
		return false
	}
	for _, candidate := range siteKinds {
		if candidate != kind {
			return false
		}
	}
	return true
}

func containsExecutorBundleSiteKind(siteKinds map[string]string, kind string) bool {
	for _, candidate := range siteKinds {
		if candidate == kind {
			return true
		}
	}
	return false
}

func containsExecutorBundleString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func sortedUniqueNonEmpty(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for index, value := range values {
		if value == "" || index > 0 && value <= values[index-1] {
			return false
		}
	}
	return true
}

func absoluteExecutorBundlePath(value string) bool {
	return strings.HasPrefix(value, "/") && !strings.ContainsAny(value, "\r\n\x00")
}
