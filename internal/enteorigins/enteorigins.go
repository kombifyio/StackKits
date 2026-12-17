// Package enteorigins validates Ente Photos private HTTPS route authorities
// and derives the lowercase normalized primary and sibling DNS hosts.
package enteorigins

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

const (
	// ModuleRef is the catalog module identifier for Ente Photos.
	ModuleRef = "stackkits-ente-photos-runtime"

	RequiredProtocol    = "https"
	RequiredPort        = 443
	RequiredPath        = "/"
	RequiredIngressAuth = "native"

	MaxDNSLabelLength = 63
	MaxDNSHostLength  = 253
)

// Sibling pairs one derived Ente Photos sibling suffix with its normalized DNS host.
type Sibling struct {
	Suffix string
	Host   string
}

// Origins holds the lowercase normalized primary and derived sibling DNS hosts
// for one Ente Photos installation.
type Origins struct {
	PhotosHost   string
	AccountsHost string
	APIHost      string
	S3Host       string
}

// PhotosOrigin returns the canonical HTTPS origin for the primary Photos web app.
func (o Origins) PhotosOrigin() string { return "https://" + o.PhotosHost }

// AccountsOrigin returns the canonical HTTPS origin for the Ente accounts app.
func (o Origins) AccountsOrigin() string { return "https://" + o.AccountsHost }

// APIOrigin returns the canonical HTTPS origin for the Ente Museum API.
func (o Origins) APIOrigin() string { return "https://" + o.APIHost }

// S3Origin returns the canonical HTTPS origin for the Ente S3 object endpoint.
func (o Origins) S3Origin() string { return "https://" + o.S3Host }

// Siblings returns the three derived sibling hosts in canonical order.
func (o Origins) Siblings() []Sibling {
	return []Sibling{
		{Suffix: "accounts", Host: o.AccountsHost},
		{Suffix: "api", Host: o.APIHost},
		{Suffix: "s3", Host: o.S3Host},
	}
}

// AllHosts returns the primary host followed by the three derived sibling hosts.
func (o Origins) AllHosts() []string {
	return []string{o.PhotosHost, o.AccountsHost, o.APIHost, o.S3Host}
}

// RouteInput carries the complete route authority attributes checked for Ente Photos.
type RouteInput struct {
	Host        string
	Path        string
	Port        int
	Protocol    string
	Exposure    string
	IngressAuth string
	TLSRequired bool
	TLSMode     string
}

// IsAllowedExposure reports whether a route exposure is permitted for Ente Photos.
func IsAllowedExposure(exposure string) bool {
	return exposure == "local" || exposure == "remote-private"
}

// IsAllowedPolicyExposure reports whether an Access Gate policy exposure is permitted for Ente Photos.
func IsAllowedPolicyExposure(policyExposure string) bool {
	return policyExposure == "local-only" || policyExposure == "remote-private"
}

// DeriveHosts validates rawHost as a bare multi-label ASCII DNS host and derives
// the lowercase normalized primary and accounts/api/s3 sibling hosts.
func DeriveHosts(rawHost string) (Origins, error) {
	normalized, err := normalizeAndValidateDNSHost(rawHost)
	if err != nil {
		return Origins{}, err
	}
	label, rest, ok := strings.Cut(normalized, ".")
	if !ok || label == "" || rest == "" {
		return Origins{}, errors.New("ente photos requires a multi-label DNS host")
	}
	accountsHost := label + "-accounts." + rest
	apiHost := label + "-api." + rest
	s3Host := label + "-s3." + rest
	for _, sibling := range []struct {
		suffix string
		host   string
	}{
		{suffix: "accounts", host: accountsHost},
		{suffix: "api", host: apiHost},
		{suffix: "s3", host: s3Host},
	} {
		if _, err := normalizeAndValidateDNSHost(sibling.host); err != nil {
			return Origins{}, fmt.Errorf("ente photos %s sibling host %q is invalid (%w)", sibling.suffix, sibling.host, err)
		}
	}
	return Origins{
		PhotosHost:   normalized,
		AccountsHost: accountsHost,
		APIHost:      apiHost,
		S3Host:       s3Host,
	}, nil
}

// ValidateRoute enforces Ente Photos' closed private HTTPS route authority and
// returns the lowercase normalized primary and sibling hosts.
func ValidateRoute(input RouteInput) (Origins, error) {
	if !IsAllowedExposure(input.Exposure) {
		return Origins{}, fmt.Errorf("ente photos route exposure %q is not allowed (requires local or remote-private)", input.Exposure)
	}
	if input.Protocol != RequiredProtocol {
		return Origins{}, fmt.Errorf("ente photos route protocol %q is not allowed (requires %s)", input.Protocol, RequiredProtocol)
	}
	if input.Port != RequiredPort {
		return Origins{}, fmt.Errorf("ente photos route port %d is not allowed (requires %d)", input.Port, RequiredPort)
	}
	if input.Path != RequiredPath {
		return Origins{}, fmt.Errorf("ente photos route path %q is not allowed (requires %s)", input.Path, RequiredPath)
	}
	if input.IngressAuth != RequiredIngressAuth {
		return Origins{}, fmt.Errorf("ente photos route ingressAuth %q is not allowed (requires %s)", input.IngressAuth, RequiredIngressAuth)
	}
	if !input.TLSRequired || input.TLSMode == "" || input.TLSMode == "disabled" || input.TLSMode == "off" {
		return Origins{}, fmt.Errorf("ente photos route requires enabled TLS (required=%t, mode=%q)", input.TLSRequired, input.TLSMode)
	}
	return DeriveHosts(input.Host)
}

func normalizeAndValidateDNSHost(raw string) (string, error) {
	normalized, err := normalizeASCIIHostChars(raw)
	if err != nil {
		return "", err
	}
	if len(normalized) > MaxDNSHostLength {
		return "", fmt.Errorf("ente photos DNS host %q exceeds %d characters", normalized, MaxDNSHostLength)
	}
	if isIPAddressHost(normalized) {
		return "", fmt.Errorf("ente photos DNS host %q must not be an IP address", normalized)
	}
	labels := strings.Split(normalized, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("ente photos DNS host %q must have at least two labels", normalized)
	}
	for _, label := range labels {
		if err := validateDNSLabel(label, normalized); err != nil {
			return "", err
		}
	}
	if allASCIIDigits(labels[len(labels)-1]) {
		return "", fmt.Errorf("ente photos DNS host %q cannot use an all-numeric top-level label", normalized)
	}
	return normalized, nil
}

func normalizeASCIIHostChars(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("ente photos DNS host is empty")
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 'a' && c <= 'z':
			out.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			out.WriteByte(c + ('a' - 'A'))
		case (c >= '0' && c <= '9') || c == '-' || c == '.':
			out.WriteByte(c)
		default:
			return "", fmt.Errorf("ente photos DNS host %q contains disallowed character", raw)
		}
	}
	return out.String(), nil
}

func isIPAddressHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}

func validateDNSLabel(label, host string) error {
	if label == "" {
		return fmt.Errorf("ente photos DNS host %q contains an empty label", host)
	}
	if len(label) > MaxDNSLabelLength {
		return fmt.Errorf("ente photos DNS label %q exceeds %d characters", label, MaxDNSLabelLength)
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return fmt.Errorf("ente photos DNS label %q cannot start or end with a hyphen", label)
	}
	return nil
}

func allASCIIDigits(label string) bool {
	if label == "" {
		return false
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}
