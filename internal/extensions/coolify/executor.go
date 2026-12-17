package coolify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/extensions/deploy"
)

const (
	defaultCoolifyTimeout  = 30 * time.Second
	maxCoolifyResponseSize = 2 << 20 // 2 MiB
)

// ExecutorConfig binds a Coolify Executor to the node-local Coolify loopback
// API and the dedicated kombify-agent-apps AgentFacade policy.
type ExecutorConfig struct {
	// Endpoint must be a loopback HTTP URL (http://127.0.0.1:<port> or
	// http://[::1]:<port>). Non-loopback and HTTPS/proxy endpoints are refused
	// fail-closed.
	Endpoint string

	// ServerUUID is the Coolify own-host server UUID from node custody.
	ServerUUID string

	// ProjectUUID is the Coolify UUID of the dedicated kombify-agent-apps
	// project from node custody.
	ProjectUUID string

	// EnvironmentName defaults to "production".
	EnvironmentName string

	// AgentToken is the scoped Sanctum bearer token holding strictly
	// {read, write, deploy} abilities from node custody.
	AgentToken string

	// TokenScopes must satisfy ValidateAgentTokenScopes (only read/write/deploy).
	TokenScopes []string

	// AdmittedPublications lists publication IDs already admitted for
	// reversible domain-bind operations without new public exposure.
	AdmittedPublications map[string]bool

	// ScrubberBackendURL overrides DefaultCookieScrubberUpstreamURL for
	// rendered Kit-Traefik Option-A route fragments.
	ScrubberBackendURL string

	// ApprovalVerifier validates D-2026-11-20-06 human-approval tokens. When
	// nil, every human-approval-gated operation fails closed.
	ApprovalVerifier ApprovalVerifier

	// HTTPClient optionally overrides the HTTP client (primarily for tests).
	// Redirects are always refused.
	HTTPClient *http.Client

	// Now provides the verification clock; defaults to time.Now().UTC().
	Now func() time.Time
}

// Executor implements deploy.Engine against Coolify 4.7.5+'s loopback REST API
// while enforcing AgentFacade authorization fail-closed before every network
// call.
type Executor struct {
	endpoint        string
	serverUUID      string
	projectUUID     string
	environmentName string
	agentToken      string
	tokenScopes     []string
	admittedPubs    map[string]bool
	scrubberBackend string
	verifier        ApprovalVerifier
	client          *http.Client
	now             func() time.Time
}

var _ deploy.Engine = (*Executor)(nil)

// NewExecutor validates cfg fail-closed and constructs a live Coolify Layer-3
// Executor.
func NewExecutor(cfg ExecutorConfig) (*Executor, error) {
	endpoint, err := validateLoopbackEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.ServerUUID) == "" {
		return nil, errors.New("coolify executor: server_uuid is required")
	}
	if strings.TrimSpace(cfg.ProjectUUID) == "" {
		return nil, errors.New("coolify executor: project_uuid for kombify-agent-apps is required")
	}
	if strings.TrimSpace(cfg.AgentToken) == "" {
		return nil, errors.New("coolify executor: scoped agent token is required")
	}
	scopes := cfg.TokenScopes
	if len(scopes) == 0 {
		scopes = []string{ScopeRead, ScopeWrite, ScopeDeploy}
	}
	if err := ValidateAgentTokenScopes(scopes); err != nil {
		return nil, err
	}
	envName := strings.TrimSpace(cfg.EnvironmentName)
	if envName == "" {
		envName = "production"
	}
	pubs := map[string]bool{}
	for k, v := range cfg.AdmittedPublications {
		if v && strings.TrimSpace(k) != "" {
			pubs[strings.TrimSpace(k)] = true
		}
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:   defaultCoolifyTimeout,
			Transport: &http.Transport{Proxy: nil},
		}
	}
	// Never follow redirects (prevents bearer token leakage off loopback).
	clonedClient := *httpClient
	clonedClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("coolify executor: HTTP redirects are refused")
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Executor{
		endpoint:        endpoint,
		serverUUID:      strings.TrimSpace(cfg.ServerUUID),
		projectUUID:     strings.TrimSpace(cfg.ProjectUUID),
		environmentName: envName,
		agentToken:      cfg.AgentToken,
		tokenScopes:     append([]string(nil), scopes...),
		admittedPubs:    pubs,
		scrubberBackend: strings.TrimSpace(cfg.ScrubberBackendURL),
		verifier:        cfg.ApprovalVerifier,
		client:          &clonedClient,
		now:             nowFn,
	}, nil
}

// Capabilities reports the Layer-3 engine capabilities without exposing secrets.
func (e *Executor) Capabilities() deploy.EngineCapabilities {
	return deploy.EngineCapabilities{
		Engine:            "coolify",
		ContractVersion:   deploy.ContractVersion,
		ProjectName:       AgentProjectName,
		AllowedTools:      AgentToolNames(),
		TokenScopes:       append([]string(nil), e.tokenScopes...),
		SupportsGit:       true,
		SupportsCompose:   true,
		SupportsVaultEnv:  true,
		SupportsDomainMap: true,
	}
}

// AuthorizeRaw evaluates an arbitrary tool call request against the facade
// (including forbidden tools such as get_logs, get_env_values, delete, SSH)
// without contacting Coolify.
func (e *Executor) AuthorizeRaw(ctx context.Context, req ToolCallRequest, ownedResources map[string]string) (AuthorizationDecision, error) {
	facade, err := e.buildFacade(ownedResources)
	if err != nil {
		return AuthorizationDecision{Allowed: false, ApprovalClass: ApprovalClassDenied, Reason: err.Error()}, err
	}
	return facade.AuthorizeContext(ctx, req)
}

// Status reads and verifies resources owned inside kombify-agent-apps.
func (e *Executor) Status(ctx context.Context, req deploy.StatusRequest) (deploy.OperationResult, error) {
	projectID := e.resolveProjectID(req.ProjectID)
	// First check project-level authorization before any network call.
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:        "status",
		ProjectUUID: projectID,
	}, nil)
	if err != nil {
		return e.deniedResult("status", projectID, req.ResourceID, dec), err
	}

	resources, ownedMap, err := e.fetchOwnedResources(ctx)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	if strings.TrimSpace(req.ResourceID) != "" {
		dec, err = e.AuthorizeRaw(ctx, ToolCallRequest{
			Tool:         "status",
			ProjectUUID:  projectID,
			ResourceUUID: strings.TrimSpace(req.ResourceID),
		}, ownedMap)
		if err != nil {
			return e.deniedResult("status", projectID, req.ResourceID, dec), err
		}
		var filtered []deploy.OwnedResource
		for _, r := range resources {
			if r.UUID == strings.TrimSpace(req.ResourceID) {
				filtered = append(filtered, r)
			}
		}
		resources = filtered
	}
	return deploy.OperationResult{
		Engine:          "coolify",
		ContractVersion: deploy.ContractVersion,
		Action:          "status",
		ProjectID:       e.projectUUID,
		ResourceID:      strings.TrimSpace(req.ResourceID),
		Status:          "ok",
		ApprovalClass:   dec.ApprovalClass,
		GovernanceRef:   dec.GovernanceRef,
		Resources:       resources,
		Detail:          fmt.Sprintf("observed %d owned resource(s) in %s", len(resources), AgentProjectName),
	}, nil
}

// Deploy triggers deployment of an existing owned resource inside
// kombify-agent-apps, or provisions a new Git/Compose resource strictly inside
// kombify-agent-apps. If req.Domain is supplied on creation, it enforces
// Option-A HTTP-only routing (Coolify `domains` on Git applications; HTTP-only
// Traefik labels merged into `docker_compose_raw` on Compose services) and
// validates public-exposure approval before mutating state.
//
// Deploy fails closed if req.VaultSecretRefs is non-empty; callers must bind
// vault references via BindVaultEnv first so secret values stay exclusively in
// node-local 0600 .env.platform files.
func (e *Executor) Deploy(ctx context.Context, req deploy.DeployRequest) (deploy.OperationResult, error) {
	projectID := e.resolveProjectID(req.ProjectID)
	if len(req.VaultSecretRefs) > 0 {
		return deploy.OperationResult{}, errors.New("coolify executor: Deploy does not resolve VaultSecretRefs directly (zero secret material may pass through Coolify API); call BindVaultEnv first to write 0600 .env.platform and pass the attached Compose bundle with VerifiedEnvFilePath")
	}

	var routePlan *CustomDomainRoutePlan
	if req.Domain != nil {
		plan, err := RenderCustomDomainRoute(*req.Domain, e.scrubberBackend)
		if err != nil {
			return deploy.OperationResult{}, err
		}
		if err := ValidateOptionAFQDN(plan.InternalFQDN); err != nil {
			return deploy.OperationResult{}, err
		}
		routePlan = &plan
	}

	// Case 1: Redeploy an existing owned resource by UUID.
	if resID := strings.TrimSpace(req.ResourceID); resID != "" && req.Source == nil {
		if req.Domain != nil {
			return deploy.OperationResult{}, errors.New("coolify executor: redeploy of an existing resource does not bind domains; call BindDomain separately")
		}
		if preDec, preErr := e.preflightProjectAndScope(ctx, "deploy", projectID); preErr != nil {
			return e.deniedResult("deploy", projectID, resID, preDec), preErr
		}
		_, ownedMap, err := e.fetchOwnedResources(ctx)
		if err != nil {
			return deploy.OperationResult{}, err
		}
		dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
			Tool:               "deploy",
			ProjectUUID:        projectID,
			ResourceUUID:       resID,
			HumanApprovalToken: req.HumanApprovalToken,
		}, ownedMap)
		if err != nil {
			return e.deniedResult("deploy", projectID, resID, dec), err
		}
		var reply struct {
			Deployments []struct {
				DeploymentUUID string `json:"deployment_uuid"`
				ResourceUUID   string `json:"resource_uuid"`
				Message        string `json:"message"`
			} `json:"deployments"`
			DeploymentUUID string `json:"deployment_uuid"`
			Message        string `json:"message"`
		}
		if err := e.doJSON(ctx, http.MethodPost, "/api/v1/deploy?uuid="+url.QueryEscape(resID), nil, &reply); err != nil {
			return deploy.OperationResult{}, err
		}
		deployUUID := reply.DeploymentUUID
		if deployUUID == "" && len(reply.Deployments) > 0 {
			deployUUID = reply.Deployments[0].DeploymentUUID
		}
		return deploy.OperationResult{
			Engine:          "coolify",
			ContractVersion: deploy.ContractVersion,
			Action:          "deploy",
			ProjectID:       e.projectUUID,
			ResourceID:      resID,
			DeploymentID:    deployUUID,
			Status:          "queued",
			ApprovalClass:   dec.ApprovalClass,
			GovernanceRef:   dec.GovernanceRef,
			Detail:          "deployment queued inside " + AgentProjectName,
		}, nil
	}

	// Case 2: Provision a new Git or Compose application strictly inside kombify-agent-apps.
	if req.Source == nil {
		return deploy.OperationResult{}, errors.New("coolify executor: deploy requires either an existing owned resourceId or a validated app source")
	}
	if err := req.Source.Validate(); err != nil {
		return deploy.OperationResult{}, err
	}
	var effectiveCompose []byte
	if req.Source.Kind == deploy.SourceKindCompose {
		proxyOpts, err := verifyNodeSecretEnvFile(req.Source.VerifiedEnvFilePath)
		if err != nil {
			return deploy.OperationResult{}, err
		}
		if err := ValidateProxyComposeWithOptions([]byte(req.Source.ComposeYAML), proxyOpts); err != nil {
			return deploy.OperationResult{}, fmt.Errorf("coolify executor: compose bundle failed Option-A proxy guard: %w", err)
		}
		effectiveCompose = []byte(req.Source.ComposeYAML)
		if routePlan != nil {
			attached, err := AttachComposeOptionADomain(effectiveCompose, req.Source.TargetServices, req.Domain.UpstreamServiceName, *routePlan, req.Domain.UpstreamPort, proxyOpts)
			if err != nil {
				return deploy.OperationResult{}, err
			}
			effectiveCompose = attached
		}
	}

	// Authorize creation inside kombify-agent-apps using a synthetic owned key
	// representing the new project-scoped resource, including any public
	// exposure human-approval gate BEFORE making any API call.
	newResourcePlaceholder := "new:" + strings.TrimSpace(req.Source.Name)
	needsPublicGate := req.Domain != nil && req.Domain.Exposure == deploy.ExposurePublic && !e.admittedPubs[strings.TrimSpace(req.Domain.PublicationID)]
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:               "deploy",
		ProjectUUID:        projectID,
		ResourceUUID:       newResourcePlaceholder,
		NewPublicExposure:  needsPublicGate,
		HumanApprovalToken: req.HumanApprovalToken,
	}, map[string]string{newResourcePlaceholder: e.projectUUID})
	if err != nil {
		return e.deniedResult("deploy", projectID, "", dec), err
	}
	if req.Domain != nil {
		domDec, domErr := e.AuthorizeRaw(ctx, ToolCallRequest{
			Tool:               "domain-bind",
			ProjectUUID:        projectID,
			ResourceUUID:       newResourcePlaceholder,
			PublicationID:      strings.TrimSpace(req.Domain.PublicationID),
			NewPublicExposure:  needsPublicGate,
			HumanApprovalToken: req.HumanApprovalToken,
		}, map[string]string{newResourcePlaceholder: e.projectUUID})
		if domErr != nil {
			return e.deniedResult("domain-bind", projectID, "", domDec), domErr
		}
	}

	var created struct {
		UUID           string `json:"uuid"`
		DeploymentUUID string `json:"deployment_uuid"`
	}
	switch req.Source.Kind {
	case deploy.SourceKindCompose:
		payload := map[string]any{
			"project_uuid":       e.projectUUID,
			"server_uuid":        e.serverUUID,
			"environment_name":   e.environmentName,
			"name":               strings.TrimSpace(req.Source.Name),
			"docker_compose_raw": base64.StdEncoding.EncodeToString(effectiveCompose),
			"instant_deploy":     true,
		}
		if err := e.doJSON(ctx, http.MethodPost, "/api/v1/services", payload, &created); err != nil {
			return deploy.OperationResult{}, err
		}
	case deploy.SourceKindGit:
		buildPack := strings.TrimSpace(req.Source.BuildPack)
		if buildPack == "" {
			buildPack = "nixpacks"
		}
		baseDir := strings.TrimSpace(req.Source.BaseDirectory)
		if baseDir == "" {
			baseDir = "/"
		}
		payload := map[string]any{
			"project_uuid":     e.projectUUID,
			"server_uuid":      e.serverUUID,
			"environment_name": e.environmentName,
			"name":             strings.TrimSpace(req.Source.Name),
			"git_repository":   strings.TrimSpace(req.Source.GitRepository),
			"git_branch":       strings.TrimSpace(req.Source.GitBranch),
			"build_pack":       buildPack,
			"base_directory":   baseDir,
			"instant_deploy":   true,
		}
		if routePlan != nil {
			payload["domains"] = routePlan.InternalFQDN
		}
		if err := e.doJSON(ctx, http.MethodPost, "/api/v1/applications/public", payload, &created); err != nil {
			return deploy.OperationResult{}, err
		}
	}
	if strings.TrimSpace(created.UUID) == "" {
		return deploy.OperationResult{}, errors.New("coolify executor: resource creation returned no UUID")
	}

	status := "created"
	detail := fmt.Sprintf("created %s (%s) inside %s (observe status separately for runtime readiness)", req.Source.Name, req.Source.Kind, AgentProjectName)
	if strings.TrimSpace(created.DeploymentUUID) != "" {
		status = "queued"
		detail = fmt.Sprintf("created %s (%s) and queued deployment inside %s (observe status separately for runtime readiness)", req.Source.Name, req.Source.Kind, AgentProjectName)
	}
	res := deploy.OperationResult{
		Engine:          "coolify",
		ContractVersion: deploy.ContractVersion,
		Action:          "deploy",
		ProjectID:       e.projectUUID,
		ResourceID:      created.UUID,
		DeploymentID:    created.DeploymentUUID,
		Status:          status,
		ApprovalClass:   dec.ApprovalClass,
		GovernanceRef:   dec.GovernanceRef,
		Detail:          detail,
	}
	if len(effectiveCompose) > 0 {
		res.RenderedComposeYAML = string(effectiveCompose)
	}
	if routePlan != nil {
		res.InternalFQDN = routePlan.InternalFQDN
		res.PublicHostname = routePlan.Hostname
		res.RouteYAML = routePlan.RouteYAML
	}
	return res, nil
}

// Restart restarts one verified owned resource inside kombify-agent-apps.
func (e *Executor) Restart(ctx context.Context, req deploy.RestartRequest) (deploy.OperationResult, error) {
	projectID := e.resolveProjectID(req.ProjectID)
	resID := strings.TrimSpace(req.ResourceID)
	if resID == "" {
		return deploy.OperationResult{}, errors.New("coolify executor: restart requires resourceId")
	}
	if preDec, preErr := e.preflightProjectAndScope(ctx, "restart", projectID); preErr != nil {
		return e.deniedResult("restart", projectID, resID, preDec), preErr
	}
	resources, ownedMap, err := e.fetchOwnedResources(ctx)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:         "restart",
		ProjectUUID:  projectID,
		ResourceUUID: resID,
	}, ownedMap)
	if err != nil {
		return e.deniedResult("restart", projectID, resID, dec), err
	}

	observedKind := findResourceKind(resources, resID)
	requestedKind := strings.TrimSpace(req.ResourceKind)
	if requestedKind != "" && observedKind != "" && requestedKind != observedKind {
		return deploy.OperationResult{}, fmt.Errorf("coolify executor: restart resourceKind %q does not match owned resource kind %q", requestedKind, observedKind)
	}
	kind := observedKind
	if kind == "" {
		kind = requestedKind
	}
	if kind != "application" && kind != "service" {
		return deploy.OperationResult{}, fmt.Errorf("coolify executor: unsupported resource kind %q for restart", kind)
	}
	endpointPath := "/api/v1/applications/" + url.PathEscape(resID) + "/restart"
	if kind == "service" {
		endpointPath = "/api/v1/services/" + url.PathEscape(resID) + "/restart"
	}
	var reply struct {
		Message        string `json:"message"`
		DeploymentUUID string `json:"deployment_uuid"`
	}
	if err := e.doJSON(ctx, http.MethodPost, endpointPath, nil, &reply); err != nil {
		return deploy.OperationResult{}, err
	}
	restartStatus := "requested"
	restartDetail := "restart requested for owned resource inside " + AgentProjectName + " (observe status separately for runtime readiness)"
	if strings.TrimSpace(reply.DeploymentUUID) != "" {
		restartStatus = "queued"
		restartDetail = "restart queued for owned resource inside " + AgentProjectName + " (observe status separately for runtime readiness)"
	}
	return deploy.OperationResult{
		Engine:          "coolify",
		ContractVersion: deploy.ContractVersion,
		Action:          "restart",
		ProjectID:       e.projectUUID,
		ResourceID:      resID,
		DeploymentID:    reply.DeploymentUUID,
		Status:          restartStatus,
		ApprovalClass:   dec.ApprovalClass,
		GovernanceRef:   dec.GovernanceRef,
		Detail:          restartDetail,
	}, nil
}

// BindVaultEnv writes resolved secret:// references to an owner-only 0600
// .env.platform file and, when ComposeYAML is supplied for an owned Compose
// service, attaches that absolute path (zero raw secret values), validates the
// resulting Compose bundle against the Option-A proxy guard, patches the
// Coolify service, and returns the transformed Compose YAML.
func (e *Executor) BindVaultEnv(ctx context.Context, req deploy.VaultEnvRequest, resolve func(ref string) (string, error)) (deploy.OperationResult, error) {
	projectID := e.resolveProjectID(req.ProjectID)
	resID := strings.TrimSpace(req.ResourceID)
	if resID == "" {
		return deploy.OperationResult{}, errors.New("coolify executor: vault-ref-env requires resourceId")
	}
	if resolve == nil {
		return deploy.OperationResult{}, errors.New("coolify executor: vault secret resolver is required")
	}
	if len(req.VaultSecretRefs) == 0 {
		return deploy.OperationResult{}, errors.New("coolify executor: vault-ref-env requires at least one secret:// reference")
	}
	if err := deploy.ValidateVaultSecretRefs(req.VaultSecretRefs); err != nil {
		return deploy.OperationResult{}, err
	}
	if preDec, preErr := e.preflightProjectAndScope(ctx, "vault-ref-env", projectID); preErr != nil {
		return e.deniedResult("vault-ref-env", projectID, resID, preDec), preErr
	}
	resources, ownedMap, err := e.fetchOwnedResources(ctx)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:         "vault-ref-env",
		ProjectUUID:  projectID,
		ResourceUUID: resID,
	}, ownedMap)
	if err != nil {
		return e.deniedResult("vault-ref-env", projectID, resID, dec), err
	}

	observedKind := findResourceKind(resources, resID)
	hasCompose := strings.TrimSpace(req.ComposeYAML) != ""
	if hasCompose && observedKind != "service" {
		return deploy.OperationResult{}, fmt.Errorf("coolify executor: vault-ref-env with ComposeYAML applies to Compose services only (resource %s has kind %q)", resID, observedKind)
	}

	resolved := make(map[string]string, len(req.VaultSecretRefs))
	for _, ref := range req.VaultSecretRefs {
		if _, seen := resolved[ref]; seen {
			continue
		}
		val, err := resolve(ref)
		if err != nil {
			return deploy.OperationResult{}, fmt.Errorf("coolify executor: resolve vault reference %q: %w", ref, err)
		}
		resolved[ref] = val
	}
	envPath, err := RenderVaultEnvFile(req.TargetDir, req.VaultSecretRefs, resolved)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	var renderedCompose string
	if hasCompose && envPath != "" {
		attached, err := AttachVaultEnvFileToCompose([]byte(req.ComposeYAML), envPath, req.TargetServices)
		if err != nil {
			return deploy.OperationResult{}, err
		}
		if err := ValidateProxyComposeWithOptions(attached, ProxyValidationOptions{
			VerifiedEnvFiles: map[string]bool{envPath: true},
		}); err != nil {
			return deploy.OperationResult{}, fmt.Errorf("coolify executor: vault-attached compose failed Option-A proxy guard: %w", err)
		}
		if err := e.doJSON(ctx, http.MethodPatch, "/api/v1/services/"+url.PathEscape(resID), map[string]any{
			"docker_compose_raw": base64.StdEncoding.EncodeToString(attached),
		}, nil); err != nil {
			return deploy.OperationResult{}, err
		}
		renderedCompose = string(attached)
	}
	return deploy.OperationResult{
		Engine:              "coolify",
		ContractVersion:     deploy.ContractVersion,
		Action:              "vault-ref-env",
		ProjectID:           e.projectUUID,
		ResourceID:          resID,
		Status:              "bound",
		ApprovalClass:       dec.ApprovalClass,
		GovernanceRef:       dec.GovernanceRef,
		EnvFilePath:         envPath,
		RenderedComposeYAML: renderedCompose,
		Detail:              "bound vault secret references into node-private 0600 .env.platform (zero secret values sent to Coolify API)",
	}, nil
}

// BindDomain validates the custom domain, enforces AgentFacade and
// D-2026-11-20-06 public-exposure approval, patches the owned Coolify
// application with an Option-A HTTP-only internal FQDN, and returns the
// Kit-Traefik dynamic route YAML pointing at coolify-cookie-scrubber.
//
// Compose services fail closed here because Coolify's /api/v1/applications
// domains PATCH applies to applications only; Compose services bind Option-A
// HTTP-only routing through their Compose bundle on Deploy.
func (e *Executor) BindDomain(ctx context.Context, req deploy.DomainBindRequest) (deploy.OperationResult, error) {
	projectID := e.resolveProjectID(req.ProjectID)
	resID := strings.TrimSpace(req.ResourceID)
	if resID == "" {
		return deploy.OperationResult{}, errors.New("coolify executor: domain-bind requires resourceId")
	}
	routePlan, err := RenderCustomDomainRoute(req.Binding, e.scrubberBackend)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	if err := ValidateOptionAFQDN(routePlan.InternalFQDN); err != nil {
		return deploy.OperationResult{}, err
	}
	if preDec, preErr := e.preflightProjectAndScope(ctx, "domain-bind", projectID); preErr != nil {
		return e.deniedResult("domain-bind", projectID, resID, preDec), preErr
	}
	resources, ownedMap, err := e.fetchOwnedResources(ctx)
	if err != nil {
		return deploy.OperationResult{}, err
	}
	pubID := strings.TrimSpace(req.Binding.PublicationID)
	newPublic := req.NewPublicExposure || (req.Binding.Exposure == deploy.ExposurePublic && !e.admittedPubs[pubID])
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:               "domain-bind",
		ProjectUUID:        projectID,
		ResourceUUID:       resID,
		PublicationID:      pubID,
		NewPublicExposure:  newPublic,
		HumanApprovalToken: req.HumanApprovalToken,
	}, ownedMap)
	if err != nil {
		return e.deniedResult("domain-bind", projectID, resID, dec), err
	}

	observedKind := findResourceKind(resources, resID)
	requestedKind := strings.TrimSpace(req.ResourceKind)
	if requestedKind != "" && observedKind != "" && requestedKind != observedKind {
		return deploy.OperationResult{}, fmt.Errorf("coolify executor: domain-bind resourceKind %q does not match owned resource kind %q", requestedKind, observedKind)
	}
	kind := observedKind
	if kind == "" {
		kind = requestedKind
	}
	if kind != "application" {
		return deploy.OperationResult{}, fmt.Errorf("coolify executor: domain-bind via API PATCH is supported for applications only (resource %s has kind %q); for Compose services, attach Option-A routing via Deploy with ComposeYAML and Domain", resID, kind)
	}
	if err := e.doJSON(ctx, http.MethodPatch, "/api/v1/applications/"+url.PathEscape(resID), map[string]any{
		"domains": routePlan.InternalFQDN,
	}, nil); err != nil {
		return deploy.OperationResult{}, err
	}
	return deploy.OperationResult{
		Engine:          "coolify",
		ContractVersion: deploy.ContractVersion,
		Action:          "domain-bind",
		ProjectID:       e.projectUUID,
		ResourceID:      resID,
		Status:          "bound",
		ApprovalClass:   dec.ApprovalClass,
		GovernanceRef:   dec.GovernanceRef,
		InternalFQDN:    routePlan.InternalFQDN,
		PublicHostname:  routePlan.Hostname,
		RouteYAML:       routePlan.RouteYAML,
		Detail:          fmt.Sprintf("bound %s via Option-A Kit-Traefik + cookie-scrubber (Coolify internal FQDN %s)", routePlan.Hostname, routePlan.InternalFQDN),
	}, nil
}

func (e *Executor) preflightProjectAndScope(ctx context.Context, tool, projectID string) (AuthorizationDecision, error) {
	dec, err := e.AuthorizeRaw(ctx, ToolCallRequest{
		Tool:        "status",
		ProjectUUID: projectID,
	}, nil)
	if err != nil {
		return dec, err
	}
	scopeCheckTool := tool
	if scopeCheckTool == "domain-bind" {
		// domain-bind requires ScopeWrite; check via vault-ref-env so we verify
		// write scope before network I/O without invoking ApprovalVerifier twice.
		scopeCheckTool = "vault-ref-env"
	}
	if scopeCheckTool != "status" {
		const preflightRes = "preflight:scope-check"
		dec, err = e.AuthorizeRaw(ctx, ToolCallRequest{
			Tool:         scopeCheckTool,
			ProjectUUID:  projectID,
			ResourceUUID: preflightRes,
		}, map[string]string{preflightRes: e.projectUUID})
		if err != nil {
			return dec, err
		}
	}
	return dec, nil
}

func findResourceKind(resources []deploy.OwnedResource, resourceUUID string) string {
	for _, r := range resources {
		if r.UUID == resourceUUID {
			return r.Kind
		}
	}
	return ""
}

func verifyNodeSecretEnvFile(rawPath string) (ProxyValidationOptions, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ProxyValidationOptions{}, nil
	}
	if !filepath.IsAbs(trimmed) || filepath.Base(trimmed) != PlatformSecretEnvFile {
		return ProxyValidationOptions{}, fmt.Errorf("coolify executor: verifiedEnvFilePath %q must be an absolute path ending in %s", rawPath, PlatformSecretEnvFile)
	}
	info, err := os.Lstat(trimmed)
	if err != nil {
		return ProxyValidationOptions{}, fmt.Errorf("coolify executor: verifiedEnvFilePath %q could not be verified: %w", trimmed, err)
	}
	if !info.Mode().IsRegular() {
		return ProxyValidationOptions{}, fmt.Errorf("coolify executor: verifiedEnvFilePath %q must be a regular file, not a symlink or directory", trimmed)
	}
	if info.Mode().Perm() != PlatformSecretEnvMode {
		return ProxyValidationOptions{}, fmt.Errorf("coolify executor: verifiedEnvFilePath %q must have mode 0600 (got %04o)", trimmed, info.Mode().Perm())
	}
	return ProxyValidationOptions{
		VerifiedEnvFiles: map[string]bool{trimmed: true},
	}, nil
}

func (e *Executor) resolveProjectID(requested string) string {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" || trimmed == AgentProjectName {
		return e.projectUUID
	}
	return trimmed
}

func (e *Executor) buildFacade(ownedResources map[string]string) (*AgentFacade, error) {
	return NewAgentFacade(AgentFacadeConfig{
		ProjectName:          AgentProjectName,
		ProjectUUID:          e.projectUUID,
		TokenScopes:          e.tokenScopes,
		OwnedResources:       ownedResources,
		AdmittedPublications: e.admittedPubs,
		ApprovalVerifier:     e.verifier,
		Now:                  e.now,
	})
}

func (e *Executor) deniedResult(action, projectID, resourceID string, dec AuthorizationDecision) deploy.OperationResult {
	return deploy.OperationResult{
		Engine:          "coolify",
		ContractVersion: deploy.ContractVersion,
		Action:          action,
		ProjectID:       projectID,
		ResourceID:      strings.TrimSpace(resourceID),
		Status:          "denied",
		ApprovalClass:   dec.ApprovalClass,
		GovernanceRef:   dec.GovernanceRef,
		Detail:          dec.Reason,
	}
}

func (e *Executor) fetchOwnedResources(ctx context.Context) ([]deploy.OwnedResource, map[string]string, error) {
	var envResp struct {
		UUID         string `json:"uuid"`
		Name         string `json:"name"`
		Applications []struct {
			UUID   string `json:"uuid"`
			Name   string `json:"name"`
			Status string `json:"status"`
			FQDN   string `json:"fqdn"`
		} `json:"applications"`
		Services []struct {
			UUID   string `json:"uuid"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"services"`
	}
	path := "/api/v1/projects/" + url.PathEscape(e.projectUUID) + "/" + url.PathEscape(e.environmentName)
	if err := e.doJSON(ctx, http.MethodGet, path, nil, &envResp); err != nil {
		return nil, nil, fmt.Errorf("coolify executor: read kombify-agent-apps resources: %w", err)
	}
	resources := make([]deploy.OwnedResource, 0, len(envResp.Applications)+len(envResp.Services))
	owned := make(map[string]string, len(envResp.Applications)+len(envResp.Services))
	for _, app := range envResp.Applications {
		if strings.TrimSpace(app.UUID) == "" {
			continue
		}
		resources = append(resources, deploy.OwnedResource{
			UUID: app.UUID, Name: app.Name, Kind: "application", Status: app.Status, FQDN: app.FQDN,
		})
		owned[app.UUID] = e.projectUUID
	}
	for _, svc := range envResp.Services {
		if strings.TrimSpace(svc.UUID) == "" {
			continue
		}
		resources = append(resources, deploy.OwnedResource{
			UUID: svc.UUID, Name: svc.Name, Kind: "service", Status: svc.Status,
		})
		owned[svc.UUID] = e.projectUUID
	}
	return resources, owned, nil
}

func (e *Executor) doJSON(ctx context.Context, method, apiPath string, body any, out any) error {
	if ctx == nil {
		return errors.New("coolify executor: context is required")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.endpoint+apiPath, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.agentToken)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("coolify executor: loopback API %s %s failed: %w", method, apiPath, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoolifyResponseSize+1))
	if err != nil {
		return fmt.Errorf("coolify executor: read response for %s %s: %w", method, apiPath, err)
	}
	if len(data) > maxCoolifyResponseSize {
		return fmt.Errorf("coolify executor: response for %s %s exceeded limit", method, apiPath)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never echo raw upstream response bodies (may contain secrets).
		return fmt.Errorf("coolify executor: loopback API %s %s returned HTTP %d", method, apiPath, resp.StatusCode)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("coolify executor: decode response for %s %s: %w", method, apiPath, err)
		}
	}
	return nil
}

func validateLoopbackEndpoint(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("coolify executor: loopback endpoint is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("coolify executor: endpoint %q must be a bare http://127.0.0.1:<port> loopback URL", raw)
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("coolify executor: endpoint host %q is not loopback; remote endpoints are refused", host)
	}
	return trimmed, nil
}
