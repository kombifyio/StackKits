package commands

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/clientsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/pkg/models"
)

type accessSummary struct {
	SchemaVersion   string                 `json:"schemaVersion,omitempty"`
	StackID         string                 `json:"stackId,omitempty"`
	PlanHash        string                 `json:"planHash,omitempty"`
	ApplyResultHash string                 `json:"applyResultHash,omitempty"`
	StackKit        string                 `json:"stackkit"`
	StackKitVersion string                 `json:"stackkitVersion,omitempty"`
	Mode            string                 `json:"mode"`
	Domain          string                 `json:"domain"`
	SubdomainPrefix string                 `json:"subdomainPrefix,omitempty"`
	HubURL          string                 `json:"hubUrl"`
	SignInOriginURL string                 `json:"signInOriginUrl,omitempty"`
	Services        []accessService        `json:"services"`
	RuntimeServices []accessRuntimeService `json:"runtime_services,omitempty"`
	SetupActions    []string               `json:"setupActions,omitempty"`
	// ClientTrust carries the device-enrollment handoff for the canonical local
	// URLs. A device client consumes it to install scoped DNS and the public CA
	// root with OS approval; it is not an instruction to reconfigure the router.
	ClientTrust  *accessClientTrust  `json:"clientTrust,omitempty"`
	SecondDevice *accessSecondDevice `json:"secondDevice,omitempty"`
	// privateRemoteAccessEnabled is derived only from a verified, successfully
	// applied native plan. It controls the enrollment handoff and is never
	// serialized as a second authority.
	privateRemoteAccessEnabled bool
	GeneratedAt                time.Time `json:"generatedAt"`
}

// accessClientTrust is the I2 client-trust handoff for one workspace.
type accessSecondDevice struct {
	SetupURL string   `json:"setupUrl"`
	Network  string   `json:"network"`
	Steps    []string `json:"steps"`
}

type accessClientTrust struct {
	Authority                   string             `json:"authority"`
	CAFingerprint               string             `json:"caFingerprint"`
	CAWorkspacePath             string             `json:"caWorkspacePath"`
	EnrollmentMode              string             `json:"enrollmentMode"`
	CanonicalZone               string             `json:"canonicalZone"`
	OSApprovalRequired          bool               `json:"osApprovalRequired"`
	RouterConfigurationRequired bool               `json:"routerConfigurationRequired"`
	InstalledScopes             []string           `json:"installedScopes"`
	EnrollmentSteps             []string           `json:"enrollmentSteps"`
	RemoteAccess                accessRemoteAccess `json:"remoteAccess"`
	// Resolver names the realization the kit installs. Enrollment scopes the
	// device resolver to CanonicalZone; it does not replace global DNS.
	Resolver string `json:"resolver"`
	// ResolverAddress is the exact site address configured in the signed Unbound
	// zone and consumed by the device-enrollment profile.
	ResolverAddress string `json:"resolverAddress,omitempty"`
	// ResolverSteps describe verification after the device client has applied
	// the profile. They never ask the owner to edit router or device DNS.
	ResolverSteps []string `json:"resolverSteps"`
	// LinuxProfilePath is an executable OS trust adapter, not a device credential.
	LinuxProfilePath   string `json:"linuxProfilePath,omitempty"`
	LinuxProfileSHA256 string `json:"linuxProfileSha256,omitempty"`
}

type accessRemoteAccess struct {
	Selection            string `json:"selection"`
	Status               string `json:"status"`
	CapabilityRef        string `json:"capabilityRef"`
	TrafficMode          string `json:"trafficMode"`
	PreservesServiceURLs bool   `json:"preservesServiceUrls"`
	PublicExposure       bool   `json:"publicExposure"`
	ReachabilityRule     string `json:"reachabilityRule"`
}

type accessRuntimeService struct {
	ServiceKey        string                `json:"service_key"`
	ApplicationKey    string                `json:"application_key"`
	DisplayName       string                `json:"display_name"`
	Role              string                `json:"role"`
	Lifecycle         string                `json:"lifecycle"`
	OperationalImpact string                `json:"operational_impact"`
	RuntimeIdentity   accessRuntimeIdentity `json:"runtime_identity"`
	InternalAddress   string                `json:"internal_address,omitempty"`
}

type accessRuntimeIdentity struct {
	Kind       string `json:"kind"`
	Adapter    string `json:"adapter"`
	RuntimeRef string `json:"runtime_ref"`
	Project    string `json:"project,omitempty"`
	File       string `json:"file,omitempty"`
	Deployment string `json:"deployment,omitempty"`
	Service    string `json:"service,omitempty"`
	Unit       string `json:"unit,omitempty"`
}

type accessService struct {
	Key            string   `json:"key"`
	Name           string   `json:"name"`
	DisplayName    string   `json:"displayName"`
	ToolName       string   `json:"toolName"`
	ModuleSlug     string   `json:"moduleSlug"`
	RouteSlug      string   `json:"routeSlug"`
	RouteRef       string   `json:"routeRef,omitempty"`
	Section        string   `json:"section,omitempty"`
	URL            string   `json:"url"`
	Host           string   `json:"host"`
	Status         string   `json:"status,omitempty"`
	LegacyAliases  []string `json:"legacyAliases,omitempty"`
	DesiredState   string   `json:"desiredState,omitempty"`
	AllowedActions []string `json:"allowedActions,omitempty"`
	EvidenceRef    string   `json:"evidenceRef,omitempty"`
}

func writeAccessSummary(wd string, summary *accessSummary) error {
	if summary == nil {
		return nil
	}
	if err := writeAccessClientProfile(wd, summary); err != nil {
		return err
	}
	if summary.ClientTrust != nil {
		summary.SecondDevice = &accessSecondDevice{
			SetupURL: clientsetup.URL(summary.ClientTrust.ResolverAddress), Network: "same home network",
			Steps: []string{"Open setupUrl on the new device; no DNS or CA setup is needed for this page.", "Compare the Owner-CA SHA-256 fingerprint with this terminal, then follow the page for your device to configure DNS and approve the public CA.", "For a new homelab, open the one-time Owner passkey link printed when installation finished (or reissued by the Owner), then open the HTTPS Hub and enroll this device. Trust grants no service session."},
		}
	}
	dir := filepath.Join(wd, ".stackkit")
	if err := os.MkdirAll(dir, 0750); err != nil {
		return fmt.Errorf("create .stackkit directory: %w", err)
	}

	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal access summary: %w", err)
	}
	data = append(data, '\n')

	path := filepath.Join(dir, "access.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write access summary: %w", err)
	}
	return nil
}

// attachAccessSignInSite names the address a home signs in at, read from what
// its Pocket ID serves: its kombifyid.com name, a sign-in domain of its own or
// id.<domain>. The passkeys are bound to that address, and the plan may still
// pin a name that this home does not serve.
func attachAccessSignInSite(wd string, summary *accessSummary) {
	address, err := localevidence.LocalIdentityRuntimeAddress(wd)
	if summary == nil || err != nil {
		return
	}
	if address.SignInHost() != "" {
		summary.SignInOriginURL = address.PocketIDOrigin()
	}
}

// attachAccessClientTrust fills the advisory client-trust handoff from the
// workspace step-ca root: fingerprint, certificate path, enrollment guidance,
// and the exact resolver state. It never fails the manifest: outside the
// canonical private zone, or without complete local custody, the section stays
// absent. That is the honest pending state, never a pass.
func attachAccessClientTrust(wd string, summary *accessSummary) {
	if summary == nil || !canonicalPrivateZone(summary.Domain) {
		return
	}
	raw, relPath, err := localevidence.BasementStepCARootCAPEM(wd)
	if err != nil || len(raw) == 0 {
		return
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return
	}
	digest := sha256.Sum256(certificate.Raw)
	groups := make([]string, 0, len(digest))
	for _, b := range digest {
		groups = append(groups, strings.ToUpper(hex.EncodeToString([]byte{b})))
	}
	resolverAddress, err := localevidence.BasementLANDNSResolverAddress(wd)
	if err != nil || strings.TrimSpace(resolverAddress) == "" {
		return
	}
	remoteStatus := "not-requested"
	if summary.privateRemoteAccessEnabled {
		remoteStatus = "active"
	}
	summary.ClientTrust = &accessClientTrust{
		Authority:                   "step-ca basement root",
		CAFingerprint:               "SHA256:" + strings.Join(groups, ":"),
		CAWorkspacePath:             relPath,
		EnrollmentMode:              "device-managed",
		CanonicalZone:               summary.Domain,
		OSApprovalRequired:          true,
		RouterConfigurationRequired: false,
		InstalledScopes:             []string{"dns-zone:" + summary.Domain, "owner-ca"},
		EnrollmentSteps: []string{
			"Open " + clientsetup.URL(resolverAddress) + " on this device on the same home network; choose its device-specific DNS and CA trust steps.",
			"For Linux NetworkManager, download the existing enroll-linux.sh adapter from that page, or copy .stackkit/client-trust/enroll-linux.sh through trusted server access.",
			"Review the printed Owner-CA fingerprint, then approve the local OS trust profile with sudo sh enroll-linux.sh --approve.",
			"Register your passkey with the one-time link printed at the end of installation (household members use the link the Owner shares), or use an existing passkey, then sign in through auth. DNS and CA trust grant no service session or Home device credential.",
		},
		RemoteAccess: accessRemoteAccess{
			Selection: "optional", Status: remoteStatus, CapabilityRef: "private-remote-access",
			TrafficMode: "split-tunnel", PreservesServiceURLs: true, PublicExposure: false,
			ReachabilityRule: "requires an authenticated reachable coordination or relay path",
		},
		Resolver:         "lan-dns:unbound",
		ResolverAddress:  resolverAddress,
		LinuxProfilePath: ".stackkit/client-trust/enroll-linux.sh",
		ResolverSteps: []string{
			"The kit runs the site resolver on this node and the enrollment profile sends only " + summary.Domain + " lookups to it.",
			"Verify from the enrolled device that a printed hostname resolves to " + resolverAddress + " and that regular DNS remains unchanged.",
			"A device without this Homelab's enrollment profile must not resolve or trust the private service URLs.",
		},
	}
}

// canonicalPrivateZone reports whether domain is a private LAN domain the
// Basement runtime serves through its own resolver and Owner CA: a local,
// multi-label domain (such as models.DomainHomeLab in explicit local-only mode).
func canonicalPrivateZone(domain string) bool {
	domain = strings.Trim(strings.TrimSpace(strings.ToLower(domain)), ".")
	return strings.Contains(domain, ".") && models.IsLocalDomain(domain) && !models.IsKombifyMeDomain(domain)
}

func signInOriginURLForDomain(protocol, domain, explicitSignInOrigin string) string {
	domain = strings.TrimSpace(domain)
	explicitSignInOrigin = strings.TrimSpace(explicitSignInOrigin)
	if domain == "" && explicitSignInOrigin == "" {
		return ""
	}
	host, _ := resolvedplan.ResolveIdentityOrigin(domain, explicitSignInOrigin)
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if protocol == "" {
		protocol = "https"
	}
	return protocol + "://" + host
}
