package ownapplication

import (
	"errors"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"strings"
)

var approvalRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidOutboundApprovalRef reports whether ref is a bounded, canonical owner
// approval reference for elevating a local build to outbound Internet.
func ValidOutboundApprovalRef(ref string) bool {
	return approvalRef.MatchString(ref)
}

// LocalBuildOutboundApprovalRef returns the owner elevation reference carried
// by a local-build application, or "" when absent.
func (a Application) LocalBuildOutboundApprovalRef() string {
	if a.LocalBuild == nil {
		return ""
	}
	return a.LocalBuild.OutboundApprovalRef
}

// validateLocalBuild admits a locally built image only under strict
// isolation: digest-pinned image and build context, outbound Internet off
// unless the owner named an elevation, a non-empty RFC1918 egress allowlist on
// the managed firewall bridge (loopback, link-local/metadata, multicast and
// reserved ranges stay refused by ValidateEgressTarget) and explicit caps.
// The closed contract already carries no command, capability, device, host
// mount or network setting.
func (a Application) validateLocalBuild() error {
	lb := a.LocalBuild
	if a.APIVersion != APIVersionV2 {
		return errors.New("localBuild belongs to homelab.own-application/v2 only")
	}
	if !digest.MatchString(lb.ImageDigest) || !digest.MatchString(lb.SourceDigest) {
		return errors.New("localBuild requires sha256:<64 lowercase hex> imageDigest and sourceDigest")
	}
	if a.Image != LocalBuildImage(a.Name, lb.ImageDigest) {
		return errors.New("a local build declares image local-build/<name>@<localBuild.imageDigest>")
	}
	if a.OutboundEnabled() {
		if !approvalRef.MatchString(lb.OutboundApprovalRef) {
			return errors.New("outbound Internet for a local build requires the owner's elevation (localBuild.outboundApprovalRef)")
		}
	} else if lb.OutboundApprovalRef != "" {
		return errors.New("localBuild.outboundApprovalRef elevates outbound Internet; set outboundInternet true or omit it")
	}
	if len(a.EgressAllowlist) == 0 {
		return errors.New("a local build requires a non-empty egressAllowlist of pinned RFC1918 IPv4 targets")
	}
	for _, target := range a.EgressAllowlist {
		ip, err := netip.ParseAddr(target.Host)
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return fmt.Errorf("local build egress target %s must be a pinned RFC1918 IPv4 address", target.Host)
		}
	}
	if a.Resources.MemoryMiB == 0 || a.Resources.CPUs == 0 {
		return errors.New("a local build declares explicit resources.memoryMiB and resources.cpus caps")
	}
	return nil
}

var containerID = regexp.MustCompile(`^[a-f0-9]{64}$`)
var adoptedVolume = regexp.MustCompile(`^(?:volume:[A-Za-z0-9][A-Za-z0-9_.-]{0,254}|bind:/[^\x00\r\n:]{0,511})$`)
var configRef = regexp.MustCompile(`^(?:compose|docker):[A-Za-z0-9][A-Za-z0-9_./-]{0,255}$`)

// AdoptedDataRoots are the host directories an adopted bind-mounted data
// source may live below. System paths, the Docker socket and / never are.
var AdoptedDataRoots = []string{"/srv/", "/opt/", "/data/", "/home/", "/mnt/", "/media/"}

// AdoptableBindSource reports whether a host path is a clean path strictly
// below one of the admitted data roots.
func AdoptableBindSource(source string) bool {
	if path.Clean(source) != source {
		return false
	}
	for _, root := range AdoptedDataRoots {
		if strings.HasPrefix(source, root) && len(source) > len(root) {
			return true
		}
	}
	return false
}

// validateAdoption admits the v4 adoption source and the host ports the
// adopted container keeps. Every other version carries neither.
func (a Application) validateAdoption() error {
	if a.APIVersion != APIVersionV4 {
		if a.AdoptedFrom != nil || len(a.PublishedPorts) != 0 {
			return errors.New("adoptedFrom and publishedPorts belong to homelab.own-application/v4 only")
		}
		return nil
	}
	from := a.AdoptedFrom
	if from == nil {
		return errors.New("homelab.own-application/v4 requires adoptedFrom")
	}
	if !containerID.MatchString(from.ContainerID) || !digest.MatchString(from.ImageDigest) || !configRef.MatchString(from.OriginalConfigRef) {
		return errors.New("adoptedFrom requires the 64-hex container ID, the sha256 image digest and a compose: or docker: configuration reference")
	}
	if from.SourceImage != "" && (from.SourceImage != strings.TrimSpace(from.SourceImage) || len(from.SourceImage) > 512 || strings.ContainsAny(from.SourceImage, "\x00\r\n")) {
		return errors.New("adoptedFrom sourceImage must be a bounded single-line image reference")
	}
	if len(from.Volumes) > 1 {
		return errors.New("an adopted container brings at most one data source")
	}
	for _, source := range from.Volumes {
		if !adoptedVolume.MatchString(source) || (strings.HasPrefix(source, "bind:") && !AdoptableBindSource(source[5:])) {
			return errors.New("adoptedFrom volumes name volume:<name> or a clean bind:<path> below " + strings.Join(AdoptedDataRoots, ", "))
		}
	}
	if len(a.PublishedPorts) > 16 {
		return errors.New("an adopted container keeps at most 16 published ports")
	}
	for i, p := range a.PublishedPorts {
		if p.Protocol != "tcp" && p.Protocol != "udp" {
			return errors.New("published port protocol must be tcp or udp")
		}
		if p.HostPort < 1 || p.HostPort > 65535 || p.ContainerPort < 1 || p.ContainerPort > 65535 {
			return errors.New("published ports must be 1..65535")
		}
		if p.Protocol == "tcp" && (p.HostPort == 80 || p.HostPort == 443) {
			return errors.New("host ports 80 and 443 belong to the installation router")
		}
		if p.HostIP != "" {
			ip, err := netip.ParseAddr(p.HostIP)
			if err != nil || !ip.Is4() || ip.String() != p.HostIP {
				return errors.New("published port hostIP must be an IPv4 address or empty for every address")
			}
		}
		// Two bindings collide on the same port and protocol when either binds
		// every address or both bind the same one.
		for _, other := range a.PublishedPorts[:i] {
			if other.HostPort == p.HostPort && other.Protocol == p.Protocol && (other.HostIP == "" || p.HostIP == "" || other.HostIP == "0.0.0.0" || p.HostIP == "0.0.0.0" || other.HostIP == p.HostIP) {
				return errors.New("published host ports must be unique")
			}
		}
	}
	return nil
}

var forbiddenEgressTargetPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// ValidateEgressTarget admits one canonical IPv4 host:port/protocol destination
// for a per-app egress allowlist. Loopback, link-local/metadata, unspecified,
// multicast, reserved/broadcast and IPv6 addresses are always forbidden.
func ValidateEgressTarget(t EgressTarget) error {
	if t.Protocol != "tcp" && t.Protocol != "udp" {
		return errors.New("egress allowlist protocol must be tcp or udp")
	}
	if t.Port < 1 || t.Port > 65535 {
		return errors.New("egress allowlist port must be 1..65535")
	}
	ip, err := netip.ParseAddr(t.Host)
	if err != nil || !ip.Is4() || ip.String() != t.Host {
		return errors.New("egress allowlist host must be a canonical IPv4 address")
	}
	for _, prefix := range forbiddenEgressTargetPrefixes {
		if prefix.Contains(ip) {
			return fmt.Errorf("egress allowlist destination %s is in forbidden range %s", t.Host, prefix)
		}
	}
	return nil
}

func (a Application) validateEgressAllowlist() error {
	if len(a.EgressAllowlist) == 0 {
		return nil
	}
	if a.APIVersion != APIVersionV2 && a.APIVersion != APIVersionV4 {
		return errors.New("egressAllowlist belongs to homelab.own-application/v2 and v4 only")
	}
	if len(a.EgressAllowlist) > MaxEgressAllowlist {
		return fmt.Errorf("egressAllowlist permits at most %d targets", MaxEgressAllowlist)
	}
	seen := make(map[EgressTarget]bool, len(a.EgressAllowlist))
	for _, target := range a.EgressAllowlist {
		if err := ValidateEgressTarget(target); err != nil {
			return err
		}
		if seen[target] {
			return errors.New("egressAllowlist targets must be unique")
		}
		seen[target] = true
	}
	return nil
}
