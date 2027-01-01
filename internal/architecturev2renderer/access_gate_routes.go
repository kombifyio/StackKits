package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kombifyio/stackkits/foundation"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"gopkg.in/yaml.v3"
)

// accessGateRoutesEnvironment carries the compiler-owned route table into the
// stackkit-server that runs the Access Gate. It is part of the digest-bound
// Compose artifact, so the table cannot drift from the plan.
const accessGateRoutesEnvironment = "STACKKIT_ACCESS_GATE_ROUTES"

var (
	accessGateRoutesAnchor = regexp.MustCompile(`(?m)^([ ]+)STACKKIT_MCP_PIN_BASE_DIR: "true"\n`)
	accessGateRoutesLine   = regexp.MustCompile(`(?m)^[ ]+` + accessGateRoutesEnvironment + `: ".*"\n`)
)

func isHomeCoreModule(moduleID string) bool {
	return moduleID == basementCoreLiteModuleID
}

// isIdentityAuthorityCoreModule reports a core that holds its homelab's own
// Pocket ID, device registry and Homelab Hub.
func isIdentityAuthorityCoreModule(moduleID string) bool {
	return isHomeCoreModule(moduleID) || moduleID == cloudStandaloneCoreModuleID
}

// coreServiceHost is the host the core template routes a core endpoint on.
func coreServiceHost(unit RenderUnit, serviceRef string) (string, error) {
	domain, _ := unit.NetworkDomainBase()
	prefix, _ := unit.NetworkSubdomainPrefix()
	service := serviceRef
	if service == "basement-hub" {
		service = "base"
	}
	if !isHomeCoreModule(unit.ModuleID()) {
		topology, err := cloudSessionTopology(unit)
		if err != nil {
			return "", err
		}
		switch service {
		case "id":
			return topology.PocketIDHost, nil
		case "auth":
			return topology.TinyAuthHost, nil
		case "base":
			return topology.HubHost, nil
		}
	}
	if prefix != "" {
		return prefix + "-" + service + "." + domain, nil
	}
	return service + "." + domain, nil
}

// accessGateRouteFromAccess projects a resolved route access decision.
func accessGateRouteFromAccess(id, host, path, serviceRef, ingressAuth string, access rawPublicRouteAccessV2) accessgatetable.Route {
	route := accessgatetable.Route{
		ID: id, Host: host, Path: path,
		Exposure: access.PolicyExposure, Privilege: access.Privilege, Authentication: access.Authentication,
		IngressAuth:    ingressAuth,
		AllowedMethods: append([]string(nil), access.AllowedMethods...),
		AppAccessAway:  access.AppAccessAway,
	}
	if access.AnonymousRateLimit != nil {
		limit := *access.AnonymousRateLimit
		route.AnonymousRateLimit = &limit
	}
	if access.Privilege == accessgatetable.PrivilegeSignIn {
		if serviceRef == "id" {
			route.IdentityAdministration = accessgatetable.IdentityAdministrationPocketID
		}
	} else {
		if groups, ok := applicationAudienceGroups(access, serviceRef); ok {
			route.Groups = strings.Split(groups, ",")
		}
	}
	return route
}

// homeCoreDefaultAccess is the fixed access of a Home core endpoint the plan
// routes no explicit policy to: server administration and Pocket ID are on
// every enabled path of a homelab with a public identity origin, at home and
// away under the same rules (D-2026-12-24-13). TinyAuth's login stays on the
// LAN listener because its cookie is no remote credential: it has no function
// away. A homelab whose person chose local-only, and a reserved name (lab.home
// included), have no remote path. A Cloud core has no LAN listener and no
// default: without its plan route an endpoint stays closed.
func homeCoreDefaultAccess(unit RenderUnit, endpoint rawModuleServiceEndpoint) rawPublicRouteAccessV2 {
	access := rawPublicRouteAccessV2{PolicyExposure: accessgatetable.ExposureLocalOnly, Privilege: endpoint.RequiredPrivilege, Authentication: accessgatetable.AuthenticationHumanDevice}
	if endpoint.RequiredPrivilege == accessgatetable.PrivilegeSignIn {
		access.Authentication = accessgatetable.AuthenticationHuman
	}
	domain, _ := unit.NetworkDomainBase()
	if endpoint.ServiceRef != "auth" && isHomeCoreModule(unit.ModuleID()) && !unit.HomeOnly() && !homelabReservedName(domain) {
		access.PolicyExposure = accessgatetable.ExposureRemotePrivate
	}
	return access
}

// accessGateRoutes builds the gate's table from the core endpoints and every
// compiler-owned route this core serves.
//
//nolint:gocyclo // One projection per route family, each with its own guard.
func accessGateRoutes(unit RenderUnit) (accessgatetable.Table, error) {
	path := "resolvedPlan.modules." + unit.ModuleID() + ".values." + tinyAuthRouteACLInputRef
	var values coreRuntimeValues
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return accessgatetable.Table{}, wrap(ErrInvalidPlan, path, "decode compiler-owned routes", err)
	}
	var endpoints []rawModuleServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil {
		return accessgatetable.Table{}, wrap(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".serviceEndpoints", "decode core endpoints", err)
	}
	table := accessgatetable.Table{Schema: accessgatetable.RoutesSchema, LANListener: isHomeCoreModule(unit.ModuleID())}
	// The joined Cloud core serves no route of its own: no core endpoint, no
	// hub and no /mcp. Its table holds only the routes of the Cloud
	// applications it carries, and may be empty.
	joined := unit.ModuleID() == cloudJoinedCoreModuleID
	if joined {
		endpoints = nil
	}
	var hubRoute, signInRoute *accessgatetable.Route
	for _, endpoint := range endpoints {
		host, err := coreServiceHost(unit, endpoint.ServiceRef)
		if err != nil {
			return accessgatetable.Table{}, wrap(ErrInvalidPlan, path, "resolve core host", err)
		}
		ingressAuth := endpoint.IngressAuth
		if ingressAuth == "" {
			ingressAuth = accessgatetable.IngressNative
		}
		var access *rawPublicRouteAccessV2
		for index := range values.TinyAuthRouteACLs {
			route := values.TinyAuthRouteACLs[index]
			if route.ModuleRef != unit.ModuleID() || route.ServiceRef != endpoint.ServiceRef || route.Host != host {
				continue
			}
			if access != nil && !sameGateAccess(*access, route.Access) {
				return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "core service %q has conflicting route access", endpoint.ServiceRef)
			}
			access = &values.TinyAuthRouteACLs[index].Access
		}
		if access == nil {
			defaults := homeCoreDefaultAccess(unit, endpoint)
			if !isHomeCoreModule(unit.ModuleID()) {
				defaults.PolicyExposure = accessgatetable.ExposureLocalOnly
			}
			access = &defaults
		}
		if access.Privilege != endpoint.RequiredPrivilege {
			return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "core service %q route privilege differs from its endpoint", endpoint.ServiceRef)
		}
		route := accessGateRouteFromAccess("core-"+endpoint.ServiceRef, host, "/", endpoint.ServiceRef, ingressAuth, *access)
		overview := endpoint.ServiceRef == "basement-hub" || endpoint.ServiceRef == "base"
		// The overview is a page a person opens in a browser.
		route.ApplicationTool = overview && route.IngressAuth == accessgatetable.IngressForwardAuth &&
			route.Privilege == accessgatetable.PrivilegeAdmin && route.Authentication == accessgatetable.AuthenticationHumanDevice
		table.Routes = append(table.Routes, route)
		if overview {
			hub := route
			hubRoute = &hub
			names, err := cloudHubAddresses(unit)
			if err != nil {
				return accessgatetable.Table{}, err
			}
			for index, name := range names {
				address := route
				address.ID, address.Host = fmt.Sprintf("%s-address-%d", route.ID, index+1), name
				table.Routes = append(table.Routes, address)
			}
		}
		if endpoint.ServiceRef == "id" {
			signIn := route
			signInRoute = &signIn
			// The homelab's own sign-in host is the same Pocket ID under the
			// same access: the gate decides a request on it like one on
			// id.<domain>, on both listeners.
			if host := ownSignInHost(unit); host != "" && isHomeCoreModule(unit.ModuleID()) {
				site := route
				site.ID, site.Host = route.ID+accessgatetable.OwnSignInHostSuffix, host
				table.Routes = append(table.Routes, site)
			}
		}
	}
	if hubRoute == nil && !joined {
		return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "core has no hub endpoint for the StackKits MCP route")
	}
	// The node /mcp of a Home core is behind the gate's agent class (homelab
	// identity target §7, §10): a Gateway-signed envelope mapped to an Owner
	// or admin Homelab account on both listeners, and on the LAN listener the Owner's local
	// agents with the dedicated MCP token, which the endpoint verifies. A
	// Cloud core has no LAN listener; its /mcp keeps the native token only.
	if !joined {
		mcp := accessgatetable.Route{
			ID: "core-mcp", Host: hubRoute.Host, Path: "/mcp", ExactPath: true,
			Exposure: hubRoute.Exposure, Privilege: hubRoute.Privilege, Authentication: accessgatetable.AuthenticationWorkload,
			IngressAuth: accessgatetable.IngressNative,
		}
		if isHomeCoreModule(unit.ModuleID()) {
			mcp.Authentication, mcp.Groups = accessgatetable.AuthenticationAgent, accessgatetable.AdministratorGroups()
		}
		table.Routes = append(table.Routes, mcp)
	}
	// The Homelab Hub on a core that is its own identity authority (a Home
	// core or the standalone Cloud core): the device client PWA and the
	// device-facing identity routes on the Hub host. They are the Authority's
	// sign-in surface for devices, reachable wherever its Pocket ID sign-in
	// is: every identity route verifies a device proof or a passkey sign-in
	// itself, and only the LAN enrollment listener attests home. The joined
	// Cloud core has none; its servers use the Hub of their home.
	if isIdentityAuthorityCoreModule(unit.ModuleID()) && signInRoute != nil {
		for _, hubPath := range []struct{ id, path string }{{"core-hub-device", "/device/"}, {"core-hub-identity", accessgatetable.DeviceProofEndpointPath}} {
			// A phone away installs the Hub where it signs in (homelab
			// identity target §6.2, P1 exit), so the shell has the sign-in
			// exposure. The edge of a remote path reads but does not modify
			// traffic (target §8, Connect D5); one that modified it could
			// answer for this host without asking the homelab, so a
			// local-only shell would not stop it either.
			exposure := signInRoute.Exposure
			table.Routes = append(table.Routes, accessgatetable.Route{
				ID: hubPath.id, Host: hubRoute.Host, Path: hubPath.path,
				Exposure: exposure, Privilege: accessgatetable.PrivilegeSignIn, Authentication: accessgatetable.AuthenticationHuman,
				IngressAuth: accessgatetable.IngressNative, DeviceProofEndpoint: hubPath.path == accessgatetable.DeviceProofEndpointPath,
			})
		}
	}
	for _, route := range values.TinyAuthRouteACLs {
		if joined && route.ModuleRef == unit.ModuleID() {
			return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "route %q targets the joined Cloud core, which serves no route of its own", route.ID)
		}
		if route.ModuleRef == unit.ModuleID() || route.CoreModuleRef != unit.ModuleID() {
			continue
		}
		if route.ModuleRef != entePhotosWorkloadModuleID && route.Host == "" {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(route.Host))
		routePath := route.Path
		if route.ModuleRef != entePhotosWorkloadModuleID && routePath == "" {
			routePath = "/"
		}
		ingressAuth := route.IngressAuth
		if route.ModuleRef != entePhotosWorkloadModuleID && ingressAuth == "" {
			ingressAuth = accessgatetable.IngressNative
		}
		if route.Access.Audience != nil {
			if _, ok := applicationAudienceGroups(route.Access, route.ServiceRef); !ok || route.IngressAuth != "forward-auth" {
				return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "invalid application audience")
			}
		}
		projected, err := accessGateProjectedRoutes(route, host, ingressAuth, path)
		if err != nil {
			return accessgatetable.Table{}, err
		}
		if route.ModuleRef == entePhotosWorkloadModuleID {
			routePath = enteorigins.RequiredPath
			ingressAuth = enteorigins.RequiredIngressAuth
		}
		for _, target := range projected {
			next := accessGateRouteFromAccess(target.id, target.host, routePath, route.ServiceRef, ingressAuth, route.Access)
			// The Hub names the application by the plan's service; Ente's sibling
			// origins are parts of one app, not further apps.
			if target.id == route.ID || route.ModuleRef != entePhotosWorkloadModuleID {
				next.Service = route.ServiceRef
			}
			// A host no TinyAuth zone serves takes the gate's own LAN session
			// (#ResolvedServiceRouteV2.lanSignIn); the table refuses the marker
			// on anything but a forward-auth route a person signs in to.
			next.LANGateSession = route.LANSignIn == foundation.LANSignInGateSession
			next.FrameEmbed = applicationEmbedAllowed(route.ModuleRef) && next.Privilege == accessgatetable.PrivilegeUser
			// The Hub that makes a personal app address is the identity
			// authority's; a joined server's gate could not verify one.
			if !joined {
				next = next.WithAppAddress(route.ModuleRef)
			}
			// Only a Home core serves every name of its domain with one
			// certificate, one DNS answer and one tunnel.
			if isHomeCoreModule(unit.ModuleID()) {
				next = next.WithAppHost(route.ModuleRef)
			}
			next.ApplicationTool = next.Privilege == accessgatetable.PrivilegeAdmin && next.IngressAuth == accessgatetable.IngressForwardAuth &&
				next.Authentication == accessgatetable.AuthenticationHumanDevice && accessgatetable.ApplicationToolPage(route.ModuleRef)
			if next.ApplicationTool {
				next.ApplicationSignIn = accessgatetable.ApplicationToolSignIn(route.ModuleRef)
			}
			if signIn := accessgatetable.PersonApplicationSignIn(route.ModuleRef); signIn != "" {
				page := next
				page.ApplicationSignIn = signIn
				if page.ApplicationPageSignIn() {
					if route.LANSignInZone != "" && !page.LANGateSession {
						page.LANSignInService = tinyAuthZoneInstancePrefix + TinyAuthZoneHash(route.LANSignInZone)
					}
					next = page
				}
			}
			duplicate := false
			for _, existing := range table.Routes {
				if existing.Host == next.Host && existing.Path == next.Path && !existing.ExactPath {
					// Two routes on one router rule (a LAN route and the remote route of
					// the same policy) share one gate decision; differing ones are
					// ambiguous and refused.
					existing.ID = next.ID
					if !reflect.DeepEqual(existing, next) {
						return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "route %q shares its host and path with a route of different access", target.id)
					}
					duplicate = true
					continue
				}
				if existing.ID == next.ID {
					return accessgatetable.Table{}, fail(ErrInvalidPlan, path, "route %q collides with an existing Access Gate route id", target.id)
				}
			}
			if !duplicate {
				table.Routes = append(table.Routes, next)
			}
		}
	}
	sort.Slice(table.Routes, func(i, j int) bool { return table.Routes[i].ID < table.Routes[j].ID })
	if joined {
		if err := joinedCloudRoutesRefusal(table, path); err != nil {
			return accessgatetable.Table{}, err
		}
	}
	if err := table.Validate(); err != nil {
		return accessgatetable.Table{}, wrap(ErrInvalidPlan, path, "the Access Gate cannot enforce the plan's routes exactly", err)
	}
	return table, nil
}

type projectedAccessGateRoute struct {
	id   string
	host string
}

// accessGateProjectedRoutes returns the exact host(s) governed by one route.
// Only stackkits-ente-photos-runtime projects sibling origins: its web
// accounts, Museum API, and S3 object-store hosts derived from the primary
// Photos host via internal/enteorigins, strictly for private native-auth HTTPS
// port-443 root-path routes with exact owner route policy parity.
func accessGateProjectedRoutes(route rawPublicServiceRouteV4, host, ingressAuth, path string) ([]projectedAccessGateRoute, error) {
	if route.ModuleRef != entePhotosWorkloadModuleID {
		projected := []projectedAccessGateRoute{{id: route.ID, host: host}}
		// Every further address of the service (#ServiceRouteAddressV1) is
		// gated with the same access as the primary; an unlisted name would be
		// an unknown host the gate refuses.
		if err := validateRouteAddresses(host, route.Addresses, path+".addresses"); err != nil {
			return nil, err
		}
		for index, address := range route.Addresses {
			if index > 0 {
				projected = append(projected, projectedAccessGateRoute{id: fmt.Sprintf("%s-address-%d", route.ID, index), host: address.Host})
			}
		}
		return projected, nil
	}
	if !enteorigins.IsAllowedPolicyExposure(route.Access.PolicyExposure) {
		return nil, fail(ErrInvalidPlan, path, "Ente Photos route %q only admits local-only or remote-private access projection", route.ID)
	}
	if route.Access.Exposure != "" && !enteorigins.IsAllowedExposure(route.Access.Exposure) {
		return nil, fail(ErrInvalidPlan, path, "Ente Photos route %q access exposure %q is not private", route.ID, route.Access.Exposure)
	}
	origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
		Host:        route.Host,
		Path:        route.Path,
		Port:        route.Port,
		Protocol:    route.Protocol,
		Exposure:    route.Exposure,
		IngressAuth: route.IngressAuth,
		TLSRequired: route.TLS.Required,
		TLSMode:     route.TLS.Mode,
	})
	if err != nil {
		return nil, wrap(ErrInvalidPlan, path, "derive Ente Photos sibling hosts for Access Gate", err)
	}
	projected := []projectedAccessGateRoute{{id: route.ID, host: origins.PhotosHost}}
	for _, sibling := range origins.Siblings() {
		projected = append(projected, projectedAccessGateRoute{
			id:   route.ID + "-" + sibling.Suffix,
			host: sibling.Host,
		})
	}
	return projected, nil
}

func sameGateAccess(left, right rawPublicRouteAccessV2) bool {
	return left.PolicyExposure == right.PolicyExposure && left.Privilege == right.Privilege &&
		left.Authentication == right.Authentication && left.OwnerRemoteOptIn == right.OwnerRemoteOptIn &&
		left.AppAccessAway == right.AppAccessAway && reflect.DeepEqual(left.AnonymousRateLimit, right.AnonymousRateLimit) &&
		strings.Join(left.AllowedMethods, ",") == strings.Join(right.AllowedMethods, ",")
}

// renderAccessGateRoutes inserts the table into the stackkit-server
// environment directly after its unique governed anchor.
func renderAccessGateRoutes(unit RenderUnit, compose []byte) ([]byte, error) {
	table, err := accessGateRoutes(unit)
	if err != nil {
		return nil, err
	}
	return insertAccessGateRoutes(table, compose)
}

// insertAccessGateRoutes writes one computed table at the governed anchor.
func insertAccessGateRoutes(table accessgatetable.Table, compose []byte) ([]byte, error) {
	encoded, err := json.Marshal(table)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.access-gate-routes", "encode route table", err)
	}
	anchors := accessGateRoutesAnchor.FindAllSubmatchIndex(compose, -1)
	if len(anchors) != 1 || accessGateRoutesLine.Match(compose) {
		return nil, fail(ErrOutputChanged, "renderer.access-gate-routes", "Compose template lacks the exact Access Gate route insertion point")
	}
	match := anchors[0]
	indent := string(compose[match[2]:match[3]])
	line := fmt.Sprintf("%s%s: %s\n", indent, accessGateRoutesEnvironment, strconv.Quote(string(encoded)))
	var out bytes.Buffer
	out.Write(compose[:match[1]])
	out.WriteString(line)
	out.Write(compose[match[1]:])
	return out.Bytes(), nil
}

// stripAccessGateRoutes removes the route table line for the closed artifact
// comparison. The table's content is bound by the plan digest; here it must
// only be one the gate accepts. An artifact without it stays closed: the gate
// refuses to start without a table, so every gated route fails its
// forward-auth call.
func stripAccessGateRoutes(content []byte) ([]byte, bool) {
	_, stripped, _, ok := accessGateRoutesFromArtifact(content)
	return stripped, ok
}

// accessGateRoutesFromArtifact parses the one route table line of an
// artifact and returns the artifact without it. found is false, and the
// content is returned as it is, when the artifact has no table line.
func accessGateRoutesFromArtifact(content []byte) (table accessgatetable.Table, stripped []byte, found, ok bool) {
	lines := accessGateRoutesLine.FindAllIndex(content, -1)
	if len(lines) == 0 {
		return accessgatetable.Table{}, content, false, true
	}
	if len(lines) != 1 {
		return accessgatetable.Table{}, nil, true, false
	}
	line := content[lines[0][0]:lines[0][1]]
	var document map[string]string
	if yaml.Unmarshal(bytes.TrimSpace(line), &document) != nil {
		return accessgatetable.Table{}, nil, true, false
	}
	table, err := accessgatetable.ParseTable([]byte(document[accessGateRoutesEnvironment]))
	if err != nil {
		return accessgatetable.Table{}, nil, true, false
	}
	stripped = append(append([]byte(nil), content[:lines[0][0]]...), content[lines[0][1]:]...)
	return table, stripped, true, true
}
