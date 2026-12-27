package resolvedplan

import (
	"net/netip"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/enteorigins"
)

//nolint:gocyclo // Route lowering validates the complete reachability, endpoint, access, TLS, and backend-pool contract atomically.
func buildRoute(profile *profileView, spec *specView, resolved *resolution, modules []any, providerSites map[string][]string, serviceEndpoints resolvedServiceEndpointIndex, catalog *indexedCatalog, routeID string) (map[string]any, map[string]any, map[string]any, error) {
	routePath := "spec.routes." + routeID
	intent, err := asObject(spec.routes[routeID], routePath)
	if err != nil {
		return nil, nil, nil, err
	}
	moduleRef, exists, err := optionalStringField(intent, routePath, "moduleRef")
	if err != nil {
		return nil, nil, nil, err
	}
	if !exists {
		return nil, nil, nil, fail(ErrUnresolvedPlacement, routePath+".moduleRef", "route must name a governed resolved module")
	}
	serviceRef, err := stringField(intent, routePath, "serviceRef")
	if err != nil {
		return nil, nil, nil, err
	}
	nodeSites := make(map[string]string, len(spec.nodeByID))
	for nodeID, node := range spec.nodeByID {
		nodeSites[nodeID] = node.siteRef
	}
	endpoint, err := resolveRouteServiceEndpoint(serviceEndpoints, moduleRef, serviceRef, spec.authoritySiteRef, nodeSites, routePath, spec)
	if err != nil {
		return nil, nil, nil, err
	}
	exposure, err := stringField(intent, routePath, "exposure")
	if err != nil {
		return nil, nil, nil, err
	}
	for _, originSiteRef := range endpoint.siteRefs {
		if err := validateRouteReachability(profile, spec, resolved, routeID, exposure, originSiteRef); err != nil {
			return nil, nil, nil, err
		}
	}
	realizations, err := buildRouteCapabilityRealizations(profile.reachability.routes[exposure].requiredRealizations, resolved, modules, providerSites, nodeSites, catalog, routePath+".capabilityRealizations")
	if err != nil {
		return nil, nil, nil, err
	}
	protocol, err := stringField(intent, routePath, "protocol")
	if err != nil {
		return nil, nil, nil, err
	}
	if exposure == "public" {
		host, err := stringField(intent, routePath, "host")
		if err != nil {
			return nil, nil, nil, err
		}
		if _, err := netip.ParseAddr(host); err == nil {
			return nil, nil, nil, fail(ErrProfileMismatch, routePath+".host", "public WebPKI routes require a DNS hostname, not an IP address")
		}
	}
	port, err := intField(intent, routePath, "port")
	if err != nil {
		return nil, nil, nil, err
	}
	targetPort := endpoint.targetPort
	if rawTarget, hasTarget := intent["targetPort"]; hasTarget {
		targetPort, err = intField(map[string]any{"value": rawTarget}, routePath, "value")
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if err := validateRouteEndpointContract(endpoint, spec, routePath, exposure, protocol, targetPort); err != nil {
		return nil, nil, nil, err
	}
	policyRef, err := stringField(intent, routePath, "accessPolicyRef")
	if err != nil {
		return nil, nil, nil, err
	}
	policy, exists := spec.access[policyRef]
	if !exists {
		return nil, nil, nil, fail(ErrProfileMismatch, routePath+".accessPolicyRef", "access policy %q does not exist", policyRef)
	}
	resolvedAccess, err := resolveRouteAccess(routeID, exposure, policyRef, policy)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, explicit := resolvedAccess["audience"]; explicit {
		// This first executable contract covers the native Compose OIDC pipeline
		// for Photos and Documents. Other account and protocol adapters stay closed.
		if len(endpoint.siteRefs) != 1 || spec.siteByID[endpoint.siteRefs[0]].kind != "home" {
			return nil, nil, nil, fail(ErrProfileMismatch, routePath+".access.audience", "local application audiences require one home-site origin")
		}
		workload := resolved.workloads[serviceRef]
		if workload == nil || workload.runtimeAdapterID != "standalone-compose" || len(workload.runtimeAdapterFallbackIDs) != 0 ||
			(serviceRef != "photos" && serviceRef != "documents") ||
			(moduleRef != "stackkits-immich-runtime" && moduleRef != "stackkits-immich-lite-runtime" && moduleRef != "stackkits-paperless-runtime") {
			return nil, nil, nil, fail(ErrProfileMismatch, routePath+".access.audience", "application audience v1 requires Photos or Documents on standalone-compose without fallback adapters")
		}
	}
	if _, explicit := resolvedAccess["audience"]; explicit && (endpoint.ingressAuth != "forward-auth" || protocol != "https") {
		return nil, nil, nil, fail(ErrProfileMismatch, routePath+".access.audience", "application audiences require a governed HTTPS forward-auth endpoint")
	}
	if err := validateServiceEndpointAccess(endpoint, resolvedAccess, routePath+".access"); err != nil {
		return nil, nil, nil, err
	}
	resolvedTLS, err := resolveRouteTLS(routeID, protocol, exposure, spec.network, catalog, resolved.providerByCap, profile.reachability.routes[exposure].requiredRealizations)
	if err != nil {
		return nil, nil, nil, err
	}
	backendPool, err := buildRouteBackendPool(routeID, endpoint)
	if err != nil {
		return nil, nil, nil, err
	}
	healthGate, err := buildRouteHealthGate(routeID, backendPool, endpoint)
	if err != nil {
		return nil, nil, nil, err
	}
	route := map[string]any{
		"id": routeID, "serviceRef": serviceRef, "moduleRef": moduleRef,
		"originSiteRefs": stringSliceAny(endpoint.siteRefs), "originNodeRefs": stringSliceAny(endpoint.nodeRefs),
		"originSelector": endpoint.originSelector,
		"exposure":       exposure, "protocol": protocol, "upstreamProtocol": endpoint.upstreamProtocol,
		"port": port, "targetPort": targetPort, "ingressAuth": endpoint.ingressAuth,
		"access": resolvedAccess, "tls": resolvedTLS,
		"capabilityRealizations": realizations,
		"healthGateRef":          healthGate["id"],
		"backendPoolRef":         backendPool["id"],
	}
	if endpoint.originSelector == "single-site" || endpoint.originSelector == "control-authority-site" {
		route["originSiteRef"] = endpoint.siteRefs[0]
	} else {
		selection, err := cloneObject(endpoint.resolvedOriginSelection, true)
		if err != nil {
			return nil, nil, nil, err
		}
		route["originSelection"] = selection
	}
	for _, optional := range []string{"host", "path"} {
		if value, present := intent[optional]; present {
			route[optional] = value
		}
	}
	// One host normalization for the host and every address, so the primary
	// address always equals route.host (mixed case, trailing root dot).
	if hostValue, ok := route["host"].(string); ok {
		route["host"] = normalizeRouteHost(hostValue)
	}
	if hostValue, ok := route["host"].(string); ok && hostValue != "" {
		if foundation.IsManagedSignInName(hostValue) {
			return nil, nil, nil, fail(ErrInvalidInput, routePath+".host", "%q is on the sign-in parent domain %s, which never carries a service", hostValue, foundation.ManagedSignInParentDomain)
		}
	}
	if rawAddresses, present := intent["addresses"]; present {
		addresses, err := resolveRouteAddresses(rawAddresses, intent["host"], routePath+".addresses")
		if err != nil {
			return nil, nil, nil, err
		}
		route["addresses"] = addresses
	}
	// A forward-auth service whose names are not all served by one TinyAuth
	// zone (the primary zone or one declared owned zone) takes the Access
	// Gate's own LAN session on every name; it is never bound to another
	// zone's TinyAuth (platform-ko3uj5 slices 3-4, #1507). buildRoutes later
	// moves the services of an owned zone with fewer than two names to the
	// Gate session as well.
	if base := specDomainBase(spec); endpoint.ingressAuth == "forward-auth" && base != "" {
		owned, err := specOwnedZones(spec)
		if err != nil {
			return nil, nil, nil, err
		}
		if names := routeNames(route); len(names) > 0 {
			zone, served := routeTinyAuthZone(base, owned, names)
			switch {
			case !served:
				route["lanSignIn"] = foundation.LANSignInGateSession
			case zone != normalizeRouteHost(base):
				route["lanSignInZone"] = zone
			}
		}
	}
	if moduleRef == enteorigins.ModuleRef {
		hostValue, hostErr := stringField(intent, routePath, "host")
		if hostErr != nil {
			return nil, nil, nil, hostErr
		}
		pathValue, pathErr := stringField(intent, routePath, "path")
		if pathErr != nil {
			return nil, nil, nil, pathErr
		}
		tlsRequired, tlsReqErr := boolFieldDefault(resolvedTLS, routePath+".tls", "required", false)
		if tlsReqErr != nil {
			return nil, nil, nil, tlsReqErr
		}
		tlsMode, tlsModeErr := stringField(resolvedTLS, routePath+".tls", "mode")
		if tlsModeErr != nil {
			return nil, nil, nil, tlsModeErr
		}
		policyExposure, policyErr := stringField(resolvedAccess, routePath+".access", "policyExposure")
		if policyErr != nil {
			return nil, nil, nil, policyErr
		}
		if !enteorigins.IsAllowedPolicyExposure(policyExposure) {
			return nil, nil, nil, fail(ErrProfileMismatch, routePath+".access.policyExposure", "Ente Photos only admits local-only or remote-private policy exposure")
		}
		origins, origErr := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        hostValue,
			Path:        pathValue,
			Port:        port,
			Protocol:    protocol,
			Exposure:    exposure,
			IngressAuth: endpoint.ingressAuth,
			TLSRequired: tlsRequired,
			TLSMode:     tlsMode,
		})
		if origErr != nil {
			return nil, nil, nil, fail(ErrProfileMismatch, routePath, "%v", origErr)
		}
		route["host"] = origins.PhotosHost
		route["path"] = enteorigins.RequiredPath
	}
	return route, backendPool, healthGate, nil
}

func validateRouteReachability(profile *profileView, spec *specView, resolved *resolution, routeID, exposure, originSiteRef string) error {
	path := "spec.routes." + routeID
	rule, exists := profile.reachability.routes[exposure]
	if !exists {
		return fail(ErrProfileMismatch, path+".exposure", "route exposure %q has no kit reachability rule", exposure)
	}
	if !rule.allowed {
		return fail(ErrProfileMismatch, path+".exposure", "route exposure %q is denied by the kit reachability contract", exposure)
	}
	resolvedCapabilities := stringSet(resolved.capabilityIDs)
	for _, requirement := range rule.requiredRealizations {
		if _, enabled := resolvedCapabilities[requirement.capabilityRef]; !enabled {
			return fail(ErrProfileMismatch, path+".exposure", "route exposure %q requires resolved capability %q for role %q", exposure, requirement.capabilityRef, requirement.role)
		}
	}
	origin, exists := spec.siteByID[originSiteRef]
	if !exists {
		return fail(ErrUnresolvedPlacement, path+".moduleRef", "route origin site %q is not part of the resolved topology", originSiteRef)
	}
	if !contains(rule.allowedOriginKinds, origin.kind) {
		return fail(ErrProfileMismatch, path+".moduleRef", "route exposure %q cannot originate from site kind %q", exposure, origin.kind)
	}
	return nil
}

// specDomainBase is spec.network.domain.base, or "" when the spec names none.
func specDomainBase(spec *specView) string {
	domain, _ := spec.network["domain"].(map[string]any)
	base, _ := domain["base"].(string)
	return base
}

// routeNames is the route host followed by every address host.
func routeNames(route map[string]any) []string {
	var names []string
	if host, ok := route["host"].(string); ok && host != "" {
		names = append(names, host)
	}
	addresses, _ := route["addresses"].([]any)
	for _, raw := range addresses {
		if address, ok := raw.(map[string]any); ok {
			if host, ok := address["host"].(string); ok && host != "" {
				names = append(names, host)
			}
		}
	}
	return names
}
