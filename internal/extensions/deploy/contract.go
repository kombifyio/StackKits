// Package deploy defines the engine-agnostic Layer-3 application deployment
// contract for optional homelab extensibility platforms (currently Coolify
// 4.7.5+ per ADR-0054 / D-2026-11-27-20; kept decoupled from Coolify internals
// so future engines such as post-1.0 Dokploy can plug in without rewriting the
// Dev use case or Sites Factory integrations).
//
// Core StackKits workloads stay exclusively on OpenTofu Stage 1 over Compose
// and never pass through this interface.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// ContractVersion identifies the wire/capability version of the Layer-3 seam.
const ContractVersion = "layer3-extension/v1"

// SourceKind classifies how an application artifact enters the Layer-3 engine.
type SourceKind string

const (
	SourceKindGit     SourceKind = "git"
	SourceKindCompose SourceKind = "compose"
)

// OriginKind identifies the product workflow requesting the Layer-3 deploy.
type OriginKind string

const (
	OriginKindCustom       OriginKind = "custom"
	OriginKindDevGit       OriginKind = "dev-git"
	OriginKindSitesFactory OriginKind = "sites-factory"
)

// ExposureZone matches StackKits' three equal address zones (ADR-0054).
type ExposureZone string

const (
	ExposureLocal         ExposureZone = "local"
	ExposureRemotePrivate ExposureZone = "remote-private"
	ExposurePublic        ExposureZone = "public"
)

// EngineCapabilities summarizes what a Layer-3 deployment engine supports.
type EngineCapabilities struct {
	Engine            string   `json:"engine"`
	ContractVersion   string   `json:"contractVersion"`
	ProjectName       string   `json:"projectName"`
	AllowedTools      []string `json:"allowedTools"`
	TokenScopes       []string `json:"tokenScopes"`
	SupportsGit       bool     `json:"supportsGit"`
	SupportsCompose   bool     `json:"supportsCompose"`
	SupportsVaultEnv  bool     `json:"supportsVaultEnv"`
	SupportsDomainMap bool     `json:"supportsDomainMap"`
}

// AppSource describes a Git repository or Docker Compose bundle to deploy.
type AppSource struct {
	Kind                SourceKind `json:"kind"`
	Origin              OriginKind `json:"origin,omitempty"`
	Name                string     `json:"name"`
	GitRepository       string     `json:"gitRepository,omitempty"`
	GitBranch           string     `json:"gitBranch,omitempty"`
	BuildPack           string     `json:"buildPack,omitempty"`
	BaseDirectory       string     `json:"baseDirectory,omitempty"`
	ComposeYAML         string     `json:"composeYaml,omitempty"`
	TargetServices      []string   `json:"targetServices,omitempty"`
	VerifiedEnvFilePath string     `json:"verifiedEnvFilePath,omitempty"`
}

// DomainBinding binds an owner's custom domain or *.kombify.me hostname to a
// Layer-3 application while keeping Kit-Traefik as the sole owner of host
// ports 80/443, TLS certificates, and Access Gate policy (ADR-0054 §3).
type DomainBinding struct {
	Hostname            string       `json:"hostname"`
	Exposure            ExposureZone `json:"exposure"`
	PublicationID       string       `json:"publicationId,omitempty"`
	UpstreamPort        int          `json:"upstreamPort"`
	UpstreamServiceName string       `json:"upstreamServiceName,omitempty"`
	TLSMinVersion       string       `json:"tlsMinVersion,omitempty"`
	ACMEResolver        string       `json:"acmeResolver,omitempty"`
	RequireAccessGate   bool         `json:"requireAccessGate"`
}

// StatusRequest observes resources owned inside the dedicated agent project.
type StatusRequest struct {
	ProjectID  string `json:"projectId"`
	ResourceID string `json:"resourceId,omitempty"`
}

// DeployRequest triggers a deploy on an existing owned resource or provisions
// a new application strictly inside the dedicated agent project.
type DeployRequest struct {
	ProjectID          string            `json:"projectId"`
	ResourceID         string            `json:"resourceId,omitempty"`
	Source             *AppSource        `json:"source,omitempty"`
	VaultSecretRefs    map[string]string `json:"vaultSecretRefs,omitempty"`
	Domain             *DomainBinding    `json:"domain,omitempty"`
	HumanApprovalToken string            `json:"-"`
}

// RestartRequest restarts one owned resource inside the dedicated agent project.
type RestartRequest struct {
	ProjectID    string `json:"projectId"`
	ResourceID   string `json:"resourceId"`
	ResourceKind string `json:"resourceKind,omitempty"`
}

// VaultEnvRequest binds secret:// references from node custody into an
// owner-only .env.platform file without sending secret values to the engine API.
type VaultEnvRequest struct {
	ProjectID       string            `json:"projectId"`
	ResourceID      string            `json:"resourceId"`
	TargetDir       string            `json:"targetDir"`
	ComposeYAML     string            `json:"composeYaml,omitempty"`
	TargetServices  []string          `json:"targetServices,omitempty"`
	VaultSecretRefs map[string]string `json:"vaultSecretRefs"`
}

// DomainBindRequest binds a custom domain / admitted publication to an owned
// resource and produces the Kit-Traefik Option-A route fragment.
type DomainBindRequest struct {
	ProjectID          string        `json:"projectId"`
	ResourceID         string        `json:"resourceId"`
	ResourceKind       string        `json:"resourceKind,omitempty"`
	Binding            DomainBinding `json:"binding"`
	NewPublicExposure  bool          `json:"newPublicExposure,omitempty"`
	HumanApprovalToken string        `json:"-"`
}

// OwnedResource describes one application or service verified to belong to the
// dedicated agent project.
type OwnedResource struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status,omitempty"`
	FQDN   string `json:"fqdn,omitempty"`
}

// OperationResult is the secret-free outcome returned by every Engine call.
type OperationResult struct {
	Engine              string          `json:"engine"`
	ContractVersion     string          `json:"contractVersion"`
	Action              string          `json:"action"`
	ProjectID           string          `json:"projectId"`
	ResourceID          string          `json:"resourceId,omitempty"`
	DeploymentID        string          `json:"deploymentId,omitempty"`
	Status              string          `json:"status"`
	ApprovalClass       string          `json:"approvalClass,omitempty"`
	GovernanceRef       string          `json:"governanceRef,omitempty"`
	Resources           []OwnedResource `json:"resources,omitempty"`
	EnvFilePath         string          `json:"envFilePath,omitempty"`
	RenderedComposeYAML string          `json:"renderedComposeYaml,omitempty"`
	InternalFQDN        string          `json:"internalFqdn,omitempty"`
	PublicHostname      string          `json:"publicHostname,omitempty"`
	RouteYAML           string          `json:"routeYaml,omitempty"`
	Detail              string          `json:"detail,omitempty"`
}

// Engine is the engine-agnostic Layer-3 application deployment interface.
// Every implementation must enforce authorization fail-closed before mutating
// external state and must never leak secret material into logs or results.
type Engine interface {
	Capabilities() EngineCapabilities
	Status(ctx context.Context, req StatusRequest) (OperationResult, error)
	Deploy(ctx context.Context, req DeployRequest) (OperationResult, error)
	Restart(ctx context.Context, req RestartRequest) (OperationResult, error)
	BindVaultEnv(ctx context.Context, req VaultEnvRequest, resolve func(ref string) (string, error)) (OperationResult, error)
	BindDomain(ctx context.Context, req DomainBindRequest) (OperationResult, error)
}

var (
	hostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	appNamePattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	envKeyPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidateHostname enforces a strict RFC 1123 FQDN (lowercase, no scheme, no
// port, no wildcard, no IP literal, at least one dot).
func ValidateHostname(raw string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" || len(host) > 253 {
		return "", fmt.Errorf("layer3 deploy: invalid hostname %q", raw)
	}
	if strings.Contains(host, "://") || strings.ContainsAny(host, "/:@*? \t\r\n") {
		return "", fmt.Errorf("layer3 deploy: hostname %q must be a bare FQDN without scheme, port, path, or wildcard", raw)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", fmt.Errorf("layer3 deploy: hostname %q must be a domain name, not an IP literal", raw)
	}
	if !hostnamePattern.MatchString(host) {
		return "", fmt.Errorf("layer3 deploy: hostname %q is not a valid FQDN", raw)
	}
	return host, nil
}

// Validate validates an AppSource fail-closed.
func (s AppSource) Validate() error {
	if !appNamePattern.MatchString(strings.TrimSpace(s.Name)) {
		return fmt.Errorf("layer3 deploy: invalid application name %q", s.Name)
	}
	switch s.Kind {
	case SourceKindGit:
		repo := strings.TrimSpace(s.GitRepository)
		if repo == "" || strings.ContainsAny(repo, " \t\r\n") {
			return errors.New("layer3 deploy: git source requires a non-empty repository URL without whitespace")
		}
		if !strings.HasPrefix(repo, "https://") && !strings.HasPrefix(repo, "http://") && !strings.HasPrefix(repo, "git@") {
			return fmt.Errorf("layer3 deploy: git repository %q must use https://, http:// (local Gitea/Forgejo), or git@", repo)
		}
		if strings.TrimSpace(s.GitBranch) == "" {
			return errors.New("layer3 deploy: git source requires an explicit branch")
		}
		return nil
	case SourceKindCompose:
		if strings.TrimSpace(s.ComposeYAML) == "" {
			return errors.New("layer3 deploy: compose source requires non-empty compose YAML")
		}
		return nil
	default:
		return fmt.Errorf("layer3 deploy: unsupported source kind %q", s.Kind)
	}
}

// Validate validates a DomainBinding fail-closed.
func (b DomainBinding) Validate() error {
	if _, err := ValidateHostname(b.Hostname); err != nil {
		return err
	}
	switch b.Exposure {
	case ExposureLocal, ExposureRemotePrivate, ExposurePublic:
	default:
		return fmt.Errorf("layer3 deploy: unsupported exposure zone %q", b.Exposure)
	}
	if b.UpstreamPort <= 0 || b.UpstreamPort > 65535 {
		return fmt.Errorf("layer3 deploy: invalid upstream HTTP port %d", b.UpstreamPort)
	}
	if b.TLSMinVersion != "" && b.TLSMinVersion != "TLS1.2" && b.TLSMinVersion != "TLS1.3" {
		return fmt.Errorf("layer3 deploy: unsupported TLS minimum version %q", b.TLSMinVersion)
	}
	return nil
}

// ValidateVaultSecretRefs enforces that every environment entry maps a valid
// env var key to an opaque secret:// reference (never raw secret values).
func ValidateVaultSecretRefs(refs map[string]string) error {
	for k, v := range refs {
		if !envKeyPattern.MatchString(k) {
			return fmt.Errorf("layer3 deploy: invalid environment variable key %q", k)
		}
		trimmed := strings.TrimSpace(v)
		if !strings.HasPrefix(trimmed, "secret://") || len(trimmed) <= len("secret://") || strings.ContainsAny(trimmed, " \t\r\n") {
			return fmt.Errorf("layer3 deploy: env %s must reference an opaque secret:// URI, never raw secret material", k)
		}
	}
	return nil
}
