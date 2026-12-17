package coolify

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/extensions/deploy"
)

// DevGitBootstrapInput describes a Dev use-case project (Gitea/Forgejo or
// explicit Git repo) to deploy into the node's optional Layer-3 engine.
type DevGitBootstrapInput struct {
	ProjectID          string
	AppName            string
	GitRepository      string
	GitBranch          string
	BuildPack          string
	BaseDirectory      string
	CustomDomain       string
	Exposure           deploy.ExposureZone
	PublicationID      string
	UpstreamPort       int
	ACMEResolver       string
	VaultSecretRefs    map[string]string
	HumanApprovalToken string
}

// SitesFactoryBootstrapInput describes a kombify Sites export (Docker Compose
// bundle) to deploy onto the owner's homelab Layer-3 engine with an owner
// custom domain or *.kombify.me route.
type SitesFactoryBootstrapInput struct {
	ProjectID           string
	SiteName            string
	ComposeYAML         string
	TargetServices      []string
	UpstreamServiceName string
	VerifiedEnvFilePath string
	CustomDomain        string
	Exposure            deploy.ExposureZone
	PublicationID       string
	UpstreamPort        int
	ACMEResolver        string
	VaultSecretRefs     map[string]string
	HumanApprovalToken  string
}

// BuildDevGitDeployRequest validates a Dev use-case Git deployment input and
// returns an engine-agnostic deploy.DeployRequest plus its Option-A
// Kit-Traefik route plan when a custom domain is requested.
func BuildDevGitDeployRequest(in DevGitBootstrapInput) (deploy.DeployRequest, *CustomDomainRoutePlan, error) {
	if strings.TrimSpace(in.AppName) == "" {
		return deploy.DeployRequest{}, nil, errors.New("dev deploy bootstrap: app name is required")
	}
	branch := strings.TrimSpace(in.GitBranch)
	if branch == "" {
		branch = "main"
	}
	src := &deploy.AppSource{
		Kind:          deploy.SourceKindGit,
		Origin:        deploy.OriginKindDevGit,
		Name:          strings.TrimSpace(in.AppName),
		GitRepository: strings.TrimSpace(in.GitRepository),
		GitBranch:     branch,
		BuildPack:     strings.TrimSpace(in.BuildPack),
		BaseDirectory: strings.TrimSpace(in.BaseDirectory),
	}
	if err := src.Validate(); err != nil {
		return deploy.DeployRequest{}, nil, err
	}
	if len(in.VaultSecretRefs) > 0 {
		return deploy.DeployRequest{}, nil, errors.New("dev deploy bootstrap: Deploy does not accept raw VaultSecretRefs directly; bind vault secrets via BindVaultEnv")
	}
	var dom *deploy.DomainBinding
	var routePlan *CustomDomainRoutePlan
	if strings.TrimSpace(in.CustomDomain) != "" {
		exposure := in.Exposure
		if exposure == "" {
			exposure = deploy.ExposureLocal
		}
		port := in.UpstreamPort
		if port == 0 {
			port = 3000
		}
		binding := deploy.DomainBinding{
			Hostname:          strings.TrimSpace(in.CustomDomain),
			Exposure:          exposure,
			PublicationID:     strings.TrimSpace(in.PublicationID),
			UpstreamPort:      port,
			TLSMinVersion:     "TLS1.3",
			ACMEResolver:      strings.TrimSpace(in.ACMEResolver),
			RequireAccessGate: exposure != deploy.ExposurePublic,
		}
		plan, err := RenderCustomDomainRoute(binding, "")
		if err != nil {
			return deploy.DeployRequest{}, nil, err
		}
		dom = &binding
		routePlan = &plan
	}
	req := deploy.DeployRequest{
		ProjectID:          strings.TrimSpace(in.ProjectID),
		Source:             src,
		VaultSecretRefs:    in.VaultSecretRefs,
		Domain:             dom,
		HumanApprovalToken: in.HumanApprovalToken,
	}
	return req, routePlan, nil
}

// BuildSitesFactoryDeployRequest validates a Sites Factory Compose export +
// owner custom-domain binding against ADR-0054 Option-A proxy guards and
// returns an engine-agnostic deploy.DeployRequest plus its Kit-Traefik route
// plan.
func BuildSitesFactoryDeployRequest(in SitesFactoryBootstrapInput) (deploy.DeployRequest, CustomDomainRoutePlan, error) {
	if strings.TrimSpace(in.SiteName) == "" {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, errors.New("sites factory bootstrap: site name is required")
	}
	if strings.TrimSpace(in.CustomDomain) == "" {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, errors.New("sites factory bootstrap: owner custom domain is required")
	}
	src := &deploy.AppSource{
		Kind:                deploy.SourceKindCompose,
		Origin:              deploy.OriginKindSitesFactory,
		Name:                strings.TrimSpace(in.SiteName),
		ComposeYAML:         in.ComposeYAML,
		TargetServices:      append([]string(nil), in.TargetServices...),
		VerifiedEnvFilePath: strings.TrimSpace(in.VerifiedEnvFilePath),
	}
	if err := src.Validate(); err != nil {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, err
	}
	if len(in.VaultSecretRefs) > 0 {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, errors.New("sites factory bootstrap: Deploy does not accept raw VaultSecretRefs directly; call BindVaultEnv first and pass VerifiedEnvFilePath with the attached ComposeYAML")
	}
	proxyOpts := ProxyValidationOptions{}
	if src.VerifiedEnvFilePath != "" {
		if !filepath.IsAbs(src.VerifiedEnvFilePath) || filepath.Base(src.VerifiedEnvFilePath) != PlatformSecretEnvFile {
			return deploy.DeployRequest{}, CustomDomainRoutePlan{}, fmt.Errorf("sites factory bootstrap: verifiedEnvFilePath %q must be an absolute path ending in %s", src.VerifiedEnvFilePath, PlatformSecretEnvFile)
		}
		proxyOpts.VerifiedEnvFiles = map[string]bool{src.VerifiedEnvFilePath: true}
	}
	if err := ValidateProxyComposeWithOptions([]byte(src.ComposeYAML), proxyOpts); err != nil {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, fmt.Errorf("sites factory bootstrap: compose failed Option-A proxy guard: %w", err)
	}
	exposure := in.Exposure
	if exposure == "" {
		exposure = deploy.ExposurePublic
	}
	port := in.UpstreamPort
	if port == 0 {
		port = 8080
	}
	binding := deploy.DomainBinding{
		Hostname:            strings.TrimSpace(in.CustomDomain),
		Exposure:            exposure,
		PublicationID:       strings.TrimSpace(in.PublicationID),
		UpstreamPort:        port,
		UpstreamServiceName: strings.TrimSpace(in.UpstreamServiceName),
		TLSMinVersion:       "TLS1.3",
		ACMEResolver:        strings.TrimSpace(in.ACMEResolver),
		RequireAccessGate:   exposure != deploy.ExposurePublic,
	}
	plan, err := RenderCustomDomainRoute(binding, "")
	if err != nil {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, err
	}
	if _, err := AttachComposeOptionADomain([]byte(src.ComposeYAML), src.TargetServices, binding.UpstreamServiceName, plan, binding.UpstreamPort, proxyOpts); err != nil {
		return deploy.DeployRequest{}, CustomDomainRoutePlan{}, err
	}
	req := deploy.DeployRequest{
		ProjectID:          strings.TrimSpace(in.ProjectID),
		Source:             src,
		Domain:             &binding,
		HumanApprovalToken: in.HumanApprovalToken,
	}
	return req, plan, nil
}
