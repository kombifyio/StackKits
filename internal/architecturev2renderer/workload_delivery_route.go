package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/householdapps"
)

const (
	applicationDeliveryRouteInputRef    = "delivery-route"
	applicationDeliveryRouteSourceRef   = "network.moduleRoute"
	applicationDeliveryRouteValueType   = "authority-bound-module-route-v1"
	applicationDeliveryRouteCardinality = "single"
)

// applicationHTTPSRootURL projects one validated delivery route for native
// application links. Runtime loopback ports and request headers are not URL
// authorities. Files and Git share this projection.
func applicationHTTPSRootURL(route *applicationDeliveryRoute) (string, error) {
	if route == nil || route.Host == "" || route.Protocol != "https" || !route.TLS.Required {
		return "", fail(ErrInvalidPlan, "application.deliveryRoute", "native application links require a declared HTTPS route")
	}
	host := route.Host
	if route.Port != 0 && route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(route.Port))
	}
	return (&url.URL{Scheme: "https", Host: host, Path: strings.TrimRight(route.Path, "/") + "/"}).String(), nil
}

type applicationDeliveryTLS struct {
	Required           bool   `json:"required"`
	Mode               string `json:"mode"`
	MinVersion         string `json:"minVersion,omitempty"`
	ProfileRef         string `json:"profileRef,omitempty"`
	IssuerRef          string `json:"issuerRef,omitempty"`
	OwnerCapabilityRef string `json:"ownerCapabilityRef,omitempty"`
}

// applicationDeliveryRoute preserves the complete compiler-owned, secret-safe
// route projection in the workload artifact. Complex backend, health, access,
// and capability bodies remain opaque to the renderer but are checked for
// forbidden authority and remain covered by the artifact digest.
type applicationDeliveryRoute struct {
	CoreModuleRef         string                     `json:"coreModuleRef,omitempty"`
	ID                    string                     `json:"id"`
	ServiceRef            string                     `json:"serviceRef"`
	ModuleRef             string                     `json:"moduleRef"`
	Exposure              string                     `json:"exposure"`
	Protocol              string                     `json:"protocol"`
	UpstreamProtocol      string                     `json:"upstreamProtocol"`
	HealthGateRef         string                     `json:"healthGateRef"`
	BackendPoolRef        string                     `json:"backendPoolRef"`
	OriginSelector        string                     `json:"originSelector"`
	OriginSiteRefs        []string                   `json:"originSiteRefs"`
	OriginSiteRef         string                     `json:"originSiteRef,omitempty"`
	OriginSelection       json.RawMessage            `json:"originSelection,omitempty"`
	Port                  int                        `json:"port"`
	TargetPort            int                        `json:"targetPort"`
	Host                  string                     `json:"host,omitempty"`
	Addresses             []rawServiceRouteAddressV1 `json:"addresses,omitempty"`
	LANSignIn             string                     `json:"lanSignIn,omitempty"`
	LANSignInZone         string                     `json:"lanSignInZone,omitempty"`
	Path                  string                     `json:"path,omitempty"`
	OriginNodeRefs        []string                   `json:"originNodeRefs"`
	BackendPool           json.RawMessage            `json:"backendPool"`
	HealthProbe           json.RawMessage            `json:"healthProbe"`
	CapabilityAuthorities json.RawMessage            `json:"capabilityAuthorities"`
	Access                json.RawMessage            `json:"access"`
	IngressAuth           string                     `json:"ingressAuth,omitempty"`
	TLS                   applicationDeliveryTLS     `json:"tls"`
}

// ApplicationDeliveryRouteDescriptor is the non-secret route identity every
// Coolify or standalone adapter must observe after Apply.
//
// Audience is the explicit application-wide access decision. It is omitted
// from every marshalled artifact while no decision exists, so a plan without a
// decision renders exactly the bytes origin/main rendered.
type ApplicationDeliveryRouteDescriptor struct {
	CoreModuleRef         string
	ID                    string
	ServiceRef            string
	ModuleRef             string
	Exposure              string
	Protocol              string
	UpstreamProtocol      string
	HealthGateRef         string
	BackendPoolRef        string
	Host                  string
	Path                  string
	Port                  int
	TargetPort            int
	TLSRequired           bool
	TLSMode               string
	TLSMinVersion         string
	TLSProfileRef         string
	TLSIssuerRef          string
	TLSOwnerCapabilityRef string
	IngressAuth           string
	// AdditionalHosts are the service's non-primary addresses
	// (#ServiceRouteAddressV1): every one is an active origin whose Pocket ID
	// callbacks, CSRF origins and trusted domains are registered with Host's.
	AdditionalHosts []string `json:"additionalHosts,omitempty"`
	// LANGateSession routes the LAN listener through the Access Gate alone:
	// no TinyAuth zone serves the host (#ResolvedServiceRouteV2.lanSignIn).
	LANGateSession bool `json:"lanGateSession,omitempty"`
	// LANForwardAuthMiddleware is the LAN forward-auth middleware of a host
	// on an owned zone (#ResolvedServiceRouteV2.lanSignInZone): that zone's
	// own TinyAuth, never the primary one (#1507). Empty for the primary
	// zone and for a Gate-session host.
	LANForwardAuthMiddleware string                  `json:"lanForwardAuthMiddleware,omitempty"`
	Audience                 *householdapps.Audience `json:"audience,omitempty"`
	// Embed is true when the application's catalog presentation allows a
	// kombify.io frame (`embed: "allowed"`). Omitted while false, so every
	// other route renders the bytes it rendered before.
	Embed bool `json:"embed,omitempty"`
}

func (route applicationDeliveryRoute) descriptor() ApplicationDeliveryRouteDescriptor {
	ingressAuth := route.IngressAuth
	if ingressAuth == "" {
		ingressAuth = "native"
	}
	var access map[string]json.RawMessage
	// The artifact parser validates an explicitly present audience before the
	// descriptor is created. Other access facts retain their opaque contract.
	_ = json.Unmarshal(route.Access, &access)
	var audience *householdapps.Audience
	if raw, explicit := access["audience"]; explicit {
		_ = json.Unmarshal(raw, &audience)
	}
	return ApplicationDeliveryRouteDescriptor{
		Audience:      audience,
		CoreModuleRef: route.CoreModuleRef,
		ID:            route.ID, ServiceRef: route.ServiceRef, ModuleRef: route.ModuleRef,
		Exposure: route.Exposure, Protocol: route.Protocol, UpstreamProtocol: route.UpstreamProtocol,
		HealthGateRef: route.HealthGateRef, BackendPoolRef: route.BackendPoolRef,
		Host: route.Host, Path: route.Path, Port: route.Port, TargetPort: route.TargetPort,
		TLSRequired: route.TLS.Required, TLSMode: route.TLS.Mode, TLSMinVersion: route.TLS.MinVersion,
		TLSProfileRef: route.TLS.ProfileRef, TLSIssuerRef: route.TLS.IssuerRef,
		TLSOwnerCapabilityRef:    route.TLS.OwnerCapabilityRef,
		IngressAuth:              ingressAuth,
		AdditionalHosts:          route.additionalHosts(),
		LANGateSession:           route.LANSignIn == foundation.LANSignInGateSession,
		LANForwardAuthMiddleware: TinyAuthZoneMiddleware(route.LANSignInZone),
		Embed:                    applicationEmbedAllowed(route.ModuleRef),
	}
}

// additionalHosts are the route's non-primary addresses in plan order.
func (route applicationDeliveryRoute) additionalHosts() []string {
	var hosts []string
	for _, address := range route.Addresses {
		if !address.Primary && address.Host != route.Host {
			hosts = append(hosts, address.Host)
		}
	}
	return hosts
}

// hosts is the primary host followed by every additional address.
func (route applicationDeliveryRoute) hosts() []string {
	return append([]string{route.Host}, route.additionalHosts()...)
}

func validateApplicationDeliveryRouteInput(
	unit RenderUnit,
	moduleRef, serviceRef string,
	targetPort int,
	path string,
) (*applicationDeliveryRoute, error) {
	if !exactStringList(unit.PublicInputRefs(), []string{applicationDeliveryRouteInputRef}) ||
		len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return nil, fail(ErrInvalidPlan, path, "requires only the exact compiler-owned delivery route input")
	}
	var bindings []struct {
		TargetRef    string          `json:"targetRef"`
		SourceRef    string          `json:"sourceRef"`
		ValueType    string          `json:"valueType"`
		Cardinality  string          `json:"cardinality"`
		Required     bool            `json:"required"`
		DefaultValue json.RawMessage `json:"defaultValue"`
	}
	if err := decodeStrict(unit.InputBindingsJSON(), &bindings); err != nil || len(bindings) != 1 ||
		bindings[0].TargetRef != applicationDeliveryRouteInputRef ||
		bindings[0].SourceRef != applicationDeliveryRouteSourceRef ||
		bindings[0].ValueType != applicationDeliveryRouteValueType ||
		bindings[0].Cardinality != applicationDeliveryRouteCardinality || bindings[0].Required ||
		!bytes.Equal(bytes.TrimSpace(bindings[0].DefaultValue), []byte("null")) {
		return nil, fail(ErrInvalidPlan, path+".inputBindings", "delivery route binding identity differs from the compiler-owned contract")
	}
	var values struct {
		Route *applicationDeliveryRoute `json:"delivery-route"`
	}
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, wrap(ErrInvalidPlan, path+".values", "decode exact delivery route", err)
	}
	if values.Route == nil {
		return nil, nil
	}
	route := values.Route
	if err := validateParsedApplicationDeliveryRoute(*route, moduleRef, serviceRef, targetPort, path+".values.delivery-route"); err != nil {
		return nil, err
	}
	return route, nil
}

func validateParsedApplicationDeliveryRoute(
	route applicationDeliveryRoute,
	moduleRef, serviceRef string,
	targetPort int,
	path string,
) error {
	if route.ModuleRef != moduleRef || route.ServiceRef != serviceRef || route.TargetPort != targetPort ||
		route.ID == "" || route.HealthGateRef == "" || route.BackendPoolRef == "" ||
		route.Port < 1 || route.Port > 65535 || route.TargetPort < 1 || route.TargetPort > 65535 ||
		!containsStringValue([]string{"local", "remote-private", "public"}, route.Exposure) ||
		!containsStringValue([]string{"http", "https", "tcp"}, route.Protocol) ||
		!containsStringValue([]string{"http", "https", "tcp"}, route.UpstreamProtocol) {
		return fail(ErrInvalidPlan, path, "route identity differs from the exact workload endpoint")
	}
	if route.Exposure != "local" && strings.TrimSpace(route.Host) == "" {
		return fail(ErrInvalidPlan, path+".host", "non-local delivery route requires an exact host")
	}
	if route.Protocol == "https" && (!route.TLS.Required || route.TLS.Mode == "disabled") {
		return fail(ErrInvalidPlan, path+".tls", "HTTPS route requires an enabled TLS contract")
	}
	if err := validateRouteAddresses(route.Host, route.Addresses, path+".addresses"); err != nil {
		return err
	}
	if route.LANSignIn != "" && (route.LANSignIn != foundation.LANSignInGateSession || route.IngressAuth != "forward-auth" || route.Host == "") {
		return fail(ErrInvalidPlan, path+".lanSignIn", "only a forward-auth host takes the Access Gate LAN session")
	}
	if route.LANSignInZone != "" {
		if route.LANSignIn != "" || route.IngressAuth != "forward-auth" || route.Host == "" {
			return fail(ErrInvalidPlan, path+".lanSignInZone", "only a forward-auth host without the Gate session takes an owned-zone TinyAuth")
		}
		if err := validateLANSignInZoneNames(route.LANSignInZone, append([]string{route.Host}, route.additionalHosts()...)); err != nil {
			return fail(ErrInvalidPlan, path+".lanSignInZone", "%v", err)
		}
	}
	ingressAuth := route.IngressAuth
	if ingressAuth == "" {
		ingressAuth = "native"
	}
	if !containsStringValue([]string{"none", "native", "forward-auth"}, ingressAuth) {
		return fail(ErrInvalidPlan, path+".ingressAuth", "ingress auth mode is not supported")
	}
	for field, raw := range map[string]json.RawMessage{
		"backendPool": route.BackendPool, "healthProbe": route.HealthProbe,
		"capabilityAuthorities": route.CapabilityAuthorities, "access": route.Access,
	} {
		if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fail(ErrInvalidPlan, path+"."+field, "required route projection is missing")
		}
		if err := rejectForbiddenApplicationRouteAuthority(raw, path+"."+field); err != nil {
			return err
		}
	}
	var accessFields map[string]json.RawMessage
	if err := json.Unmarshal(route.Access, &accessFields); err != nil {
		return wrap(ErrInvalidPlan, path+".access", "decode route access object", err)
	}
	if _, explicit := accessFields["audience"]; explicit {
		var access rawPublicRouteAccessV2
		if err := decodeStrict(route.Access, &access); err != nil {
			return wrap(ErrInvalidPlan, path+".access", "decode audience-bound route access", err)
		}
		if access.Audience == nil {
			return fail(ErrInvalidPlan, path+".access.audience", "an explicit audience cannot be null")
		}
		if _, ok := applicationAudienceGroups(access, serviceRef); !ok || ingressAuth != "forward-auth" || route.Exposure != "local" || route.Protocol != "https" {
			return fail(ErrInvalidPlan, path+".access.audience", "invalid local application audience")
		}
	}
	if len(route.OriginSelection) > 0 {
		if err := rejectForbiddenApplicationRouteAuthority(route.OriginSelection, path+".originSelection"); err != nil {
			return err
		}
	}
	return nil
}
