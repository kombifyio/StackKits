package coolify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/extensions/deploy"
	"gopkg.in/yaml.v3"
)

// DefaultCookieScrubberUpstreamURL is the Kit-Traefik -> cookie-scrubber
// backend URL on single-node deployments (ADR-0054 §3 Option A).
const DefaultCookieScrubberUpstreamURL = "http://coolify-cookie-scrubber:8089"

// CustomDomainRoutePlan is the rendered Option-A Kit-Traefik route contract
// pairing an owner custom domain (BYOD or *.kombify.me) with Coolify's
// HTTP-only internal FQDN behind the zero-custody cookie-scrubber sidecar.
type CustomDomainRoutePlan struct {
	Hostname          string              `json:"hostname"`
	Exposure          deploy.ExposureZone `json:"exposure"`
	InternalFQDN      string              `json:"internalFqdn"`
	RouterName        string              `json:"routerName"`
	ServiceName       string              `json:"serviceName"`
	ScrubberBackend   string              `json:"scrubberBackend"`
	TLSMinVersion     string              `json:"tlsMinVersion"`
	ACMEResolver      string              `json:"acmeResolver,omitempty"`
	AccessGateEnabled bool                `json:"accessGateEnabled"`
	RouteYAML         string              `json:"routeYaml"`
}

// RenderCustomDomainRoute validates binding and renders a deterministic
// Kit-Traefik dynamic route YAML document enforcing ADR-0054 §3 Option A:
//   - Kit-Traefik exclusively owns HTTPS/443, TLS 1.3 (or 1.2), ACME / step-ca,
//     and Access Gate / TinyAuth middleware.
//   - Coolify receives ONLY an http:// internal FQDN (zero ACME, zero host 80/443).
//   - Traffic routes through the zero-custody coolify-cookie-scrubber sidecar
//     so Access Gate / TinyAuth cookies never reach Coolify or downstream apps.
func RenderCustomDomainRoute(binding deploy.DomainBinding, scrubberBackendURL string) (CustomDomainRoutePlan, error) {
	if err := binding.Validate(); err != nil {
		return CustomDomainRoutePlan{}, err
	}
	host, err := deploy.ValidateHostname(binding.Hostname)
	if err != nil {
		return CustomDomainRoutePlan{}, err
	}
	backend := strings.TrimSpace(scrubberBackendURL)
	if backend == "" {
		backend = DefaultCookieScrubberUpstreamURL
	}
	if !strings.HasPrefix(backend, "http://") {
		return CustomDomainRoutePlan{}, fmt.Errorf("coolify custom domain: scrubber backend %q must use internal http:// transport", backend)
	}
	tlsMin := strings.TrimSpace(binding.TLSMinVersion)
	if tlsMin == "" {
		tlsMin = "TLS1.3"
	}
	slug := sanitizeRouteSlug(host)
	routerName := "stackkit-l3-" + slug
	serviceName := "stackkit-l3-" + slug + "-scrubber"

	// Option A: Coolify receives http://<host>:<upstreamPort> (HTTP-only, never
	// https:// and never ACME). When upstreamPort is 80, omit the default port.
	internalFQDN := "http://" + host
	if binding.UpstreamPort != 80 {
		internalFQDN = fmt.Sprintf("http://%s:%d", host, binding.UpstreamPort)
	}

	middlewares := []string{}
	accessGate := binding.RequireAccessGate || binding.Exposure != deploy.ExposurePublic
	if accessGate {
		middlewares = append(middlewares, "access-gate@file")
	}

	tlsConfig := map[string]any{
		"options": tlsProfileName(tlsMin),
	}
	resolver := strings.TrimSpace(binding.ACMEResolver)
	if binding.Exposure == deploy.ExposurePublic {
		if resolver == "" {
			resolver = "letsencrypt"
		}
		tlsConfig["certResolver"] = resolver
	} else {
		resolver = ""
	}

	router := map[string]any{
		"rule":        fmt.Sprintf("Host(`%s`)", host),
		"entryPoints": []string{"websecure"},
		"service":     serviceName,
		"tls":         tlsConfig,
	}
	if len(middlewares) > 0 {
		router["middlewares"] = middlewares
	}

	doc := map[string]any{
		"http": map[string]any{
			"routers": map[string]any{
				routerName: router,
			},
			"services": map[string]any{
				serviceName: map[string]any{
					"loadBalancer": map[string]any{
						"passHostHeader": true,
						"servers": []map[string]string{
							{"url": backend},
						},
					},
				},
			},
		},
	}

	raw, err := yaml.Marshal(doc)
	if err != nil {
		return CustomDomainRoutePlan{}, fmt.Errorf("coolify custom domain: marshal Kit-Traefik route: %w", err)
	}
	return CustomDomainRoutePlan{
		Hostname:          host,
		Exposure:          binding.Exposure,
		InternalFQDN:      internalFQDN,
		RouterName:        routerName,
		ServiceName:       serviceName,
		ScrubberBackend:   backend,
		TLSMinVersion:     tlsMin,
		ACMEResolver:      resolver,
		AccessGateEnabled: accessGate,
		RouteYAML:         string(raw),
	}, nil
}

// ValidateOptionAFQDN refuses any https:// or multi-origin Coolify FQDN so
// Coolify never attempts to run ACME or bind ports 80/443.
func ValidateOptionAFQDN(fqdn string) error {
	trimmed := strings.TrimSpace(fqdn)
	if trimmed == "" {
		return errors.New("coolify option-a: internal FQDN must not be empty")
	}
	if strings.Contains(trimmed, ",") {
		return errors.New("coolify option-a: multiple FQDNs in one domain-bind are not admitted")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		return errors.New("coolify option-a: https:// FQDNs are forbidden on Coolify (Kit-Traefik exclusively owns TLS and ACME)")
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return errors.New("coolify option-a: Coolify internal FQDN must use http://")
	}
	return nil
}

// AttachComposeOptionADomain attaches strictly HTTP-only Option-A Traefik
// routing labels to a single target service inside composeYAML so Coolify's
// internal coolify-proxy (:80) routes Host(`<hostname>`) to upstreamPort while
// Kit-Traefik exclusively owns HTTPS/443, TLS/ACME, and Access Gate.
//
// It fails closed when the target service is missing or ambiguous, or if the
// resulting Compose document violates ValidateProxyComposeWithOptions.
func AttachComposeOptionADomain(composeYAML []byte, targetServices []string, upstreamServiceName string, plan CustomDomainRoutePlan, upstreamPort int, proxyOpts ProxyValidationOptions) ([]byte, error) {
	if err := ValidateOptionAFQDN(plan.InternalFQDN); err != nil {
		return nil, err
	}
	if upstreamPort <= 0 || upstreamPort > 65535 {
		return nil, fmt.Errorf("coolify custom domain: invalid upstream port %d", upstreamPort)
	}
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil, fmt.Errorf("coolify custom domain: parse compose YAML: %w", err)
	}
	if len(doc.Services) == 0 {
		return nil, errors.New("coolify custom domain: compose document defines no services")
	}

	target := strings.TrimSpace(upstreamServiceName)
	if target == "" {
		switch {
		case len(targetServices) == 1 && strings.TrimSpace(targetServices[0]) != "":
			target = strings.TrimSpace(targetServices[0])
		case len(doc.Services) == 1:
			for name := range doc.Services {
				target = name
			}
		default:
			return nil, errors.New("coolify custom domain: compose deploy with domain binding requires upstreamServiceName (or a single-service compose bundle)")
		}
	}
	if _, exists := doc.Services[target]; !exists {
		return nil, fmt.Errorf("coolify custom domain: upstream service %q does not exist in compose document", target)
	}

	overlayDoc := map[string]any{
		"services": map[string]any{
			target: map[string]any{
				"labels": map[string]string{
					"traefik.enable": "true",
					"traefik.http.routers." + plan.RouterName + ".rule":                      fmt.Sprintf("Host(`%s`)", plan.Hostname),
					"traefik.http.routers." + plan.RouterName + ".entrypoints":               "http",
					"traefik.http.services." + plan.RouterName + ".loadbalancer.server.port": strconv.Itoa(upstreamPort),
				},
			},
		},
	}
	overlayBytes, err := yaml.Marshal(overlayDoc)
	if err != nil {
		return nil, fmt.Errorf("coolify custom domain: marshal compose domain overlay: %w", err)
	}
	merged, err := MergeComposeDocuments(composeYAML, overlayBytes)
	if err != nil {
		return nil, fmt.Errorf("coolify custom domain: merge compose domain overlay: %w", err)
	}
	if err := ValidateProxyComposeWithOptions(merged, proxyOpts); err != nil {
		return nil, fmt.Errorf("coolify custom domain: merged compose failed Option-A proxy guard: %w", err)
	}
	return merged, nil
}

func tlsProfileName(minVersion string) string {
	if minVersion == "TLS1.2" {
		return "stackkit-tls12@file"
	}
	return "stackkit-tls13@file"
}

func sanitizeRouteSlug(host string) string {
	var b strings.Builder
	for _, r := range host {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = strings.TrimRight(out[:48], "-")
	}
	if out == "" {
		return "app"
	}
	return out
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
