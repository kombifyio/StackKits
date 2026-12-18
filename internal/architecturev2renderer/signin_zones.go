package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// Sign-in at home across several address domains (platform-ko3uj5 slice 3,
// D-2026-12-16-09: TinyAuth stays).
//
// TinyAuth keeps its session in a cookie on the parent domain of its own host,
// so TinyAuth and every app it protects must share that parent. A forward-auth
// app on domain-b bound to domain-a's TinyAuth redirects to auth.domain-a,
// whose cookie domain-b never receives: the #1507 sign-in loop. The planner
// below therefore partitions every LAN forward-auth host into exactly one of:
//
//   - a TinyAuth zone: one instance per private, owner-controlled multi-service
//     zone (the primary zone, or a declared owned zone carrying two or more
//     forward-auth hosts). Each instance is its own Pocket ID OIDC client
//     against the homelab's single sign-in issuer, with partitioned route ACLs,
//     a LAN-only router, auth.<zone> DNS and certificate.
//   - the Access Gate LAN per-host session (stackkit-access-gate-lan@docker,
//     __Host-stackkit-session opened through the Hub launch): flat kombify.me
//     names, apex and single-host domains, foreign-parent hosts and any zone
//     that may not carry TinyAuth.
//
// Fail-closed rules: no TinyAuth instance ever exists for kombify.me itself,
// for the sign-in parent domain (kombifyid.com) or a name under it, for a
// single-label zone, or for a parent the owner does not control. Away from
// home nothing changes: the remote listener never consults TinyAuth.
//
// Slice boundary: this planner computes the full partition, including the
// secondary owned-zone instances (stackkit-tinyauth-<zoneHash>). Emitting
// those secondary TinyAuth containers, their routers, auth.<zone> DNS and
// certificates is platform-ko3uj5 Slice 4. Until then (Slice 3) the compiler
// stamps lanSignIn: "gate-session" on every forward-auth route with a name
// outside the private primary zone, and the core TinyAuth refuses any such
// name without that marker (tinyAuthRouteACLs), so a non-primary host is
// always protected by the fail-closed Access Gate LAN per-host session and
// never bound to the wrong zone's TinyAuth.
const (
	// PrimaryTinyAuthService and PrimaryForwardAuthMiddleware are the existing
	// core TinyAuth of the primary zone.
	PrimaryTinyAuthService       = "tinyauth"
	PrimaryForwardAuthMiddleware = "stackkit-forward-auth@docker"
	// GateLANMiddleware is the LAN Access Gate; alone it is the per-host
	// session fallback for a host without TinyAuth.
	GateLANMiddleware = "stackkit-access-gate-lan@docker"

	tinyAuthZoneInstancePrefix   = "stackkit-tinyauth-"
	tinyAuthZoneMiddlewarePrefix = "stackkit-forward-auth-"
	tinyAuthOAuthCallbackPath    = "/api/oauth/callback/pocketid"
)

// Reasons a forward-auth host is served by the Gate LAN per-host session.
const (
	GateLANReasonManagedAddressFlat = "managed-address-flat-name"
	GateLANReasonApex               = "apex-or-single-host"
	GateLANReasonForeignParent      = "foreign-parent"
	GateLANReasonSingleLabelZone    = "single-label-zone"
	GateLANReasonSparseZone         = "single-service-zone"
)

// SignInZoneRoute is one LAN forward-auth host and its TinyAuth group ACL.
type SignInZoneRoute struct {
	Host   string
	Groups string
}

// SignInZoneInput is the compiler-owned input of the planner.
type SignInZoneInput struct {
	// PrimaryZone is network.domain.base; SubdomainPrefix is set for a flat
	// kombify.me layout (<prefix>-<service>.kombify.me).
	PrimaryZone     string
	SubdomainPrefix string
	// OwnedZones are additional private parent domains the owner controls
	// (custom domains). A zone outside this list and not primary is foreign.
	OwnedZones []string
	// IssuerHost is the homelab's single Pocket ID host: the key-bound sign-in
	// host on kombifyid.com when the plan carries identity.signIn.
	IssuerHost string
	Routes     []SignInZoneRoute
}

// TinyAuthZone is one compiled TinyAuth instance.
type TinyAuthZone struct {
	Zone        string
	Primary     bool
	Service     string
	ClientID    string
	AuthHost    string
	CallbackURL string
	IssuerURL   string
	Middleware  string
	// ACLs maps each protected host of this zone to its groups.
	ACLs map[string]string
}

// GateLANHost is one host served by the Gate LAN per-host session.
type GateLANHost struct {
	Host   string
	Groups string
	Reason string
}

// SignInZonePlan is the complete LAN sign-in partition of one homelab core.
type SignInZonePlan struct {
	Zones   []TinyAuthZone
	GateLAN []GateLANHost
	byHost  map[string]string
}

// TinyAuthZoneHash is the 16-hex digest naming a zone's instance and client.
// It is domain-separated from joined-server client names
// (identity.HomeJoinClientID), which share the stackkit-tinyauth- prefix.
func TinyAuthZoneHash(zone string) string {
	sum := sha256.Sum256([]byte("stackkit-tinyauth-zone-v1\x00" + strings.ToLower(zone)))
	return hex.EncodeToString(sum[:])[:16]
}

func normalizeZoneHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// tinyAuthZoneAllowed reports whether zone may ever carry a TinyAuth instance.
func tinyAuthZoneAllowed(zone string) (bool, string) {
	switch {
	case !strings.Contains(zone, "."):
		return false, GateLANReasonSingleLabelZone
	case zone == foundation.ManagedAddressParentDomain:
		return false, GateLANReasonManagedAddressFlat
	case foundation.IsManagedSignInName(zone):
		return false, GateLANReasonForeignParent
	}
	return true, ""
}

// PlanSignInZones partitions the LAN forward-auth hosts. It fails closed on a
// host on the sign-in parent domain (which never carries a service), a
// malformed host or conflicting groups for one host.
func PlanSignInZones(input SignInZoneInput) (SignInZonePlan, error) {
	primary := normalizeZoneHost(input.PrimaryZone)
	if primary == "" || !basementDomainPattern.MatchString(primary) {
		return SignInZonePlan{}, fmt.Errorf("sign-in zones: primary zone %q is not a DNS name", input.PrimaryZone)
	}
	issuer := normalizeZoneHost(input.IssuerHost)
	if issuer == "" || !basementDomainPattern.MatchString(issuer) {
		return SignInZonePlan{}, fmt.Errorf("sign-in zones: issuer host %q is not a DNS name", input.IssuerHost)
	}
	prefix := strings.ToLower(strings.TrimSpace(input.SubdomainPrefix))
	owned := map[string]bool{}
	for _, raw := range input.OwnedZones {
		zone := normalizeZoneHost(raw)
		if zone == "" || !basementDomainPattern.MatchString(zone) {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: owned zone %q is not a DNS name", raw)
		}
		if ok, _ := tinyAuthZoneAllowed(zone); !ok || foundation.IsManagedAddressName(zone) {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: %q cannot be an owner-controlled TinyAuth zone", zone)
		}
		owned[zone] = true
	}

	groupsByHost := map[string]string{}
	for _, route := range input.Routes {
		host := normalizeZoneHost(route.Host)
		if host == "" || !basementDomainPattern.MatchString(host) {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: forward-auth host %q is not a DNS name", route.Host)
		}
		if foundation.IsManagedSignInName(host) {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: %q is on the sign-in parent domain %s, which never carries a service", host, foundation.ManagedSignInParentDomain)
		}
		// auth.<zone> is the TinyAuth host of the primary or an owned zone; a
		// service there would shadow the sign-in callback.
		if zone, isAuth := strings.CutPrefix(host, "auth."); isAuth && (zone == primary || owned[zone]) {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: %q is the TinyAuth host of zone %s and never carries a service", host, zone)
		}
		if host == issuer {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: %q is the sign-in issuer host and never carries a service", host)
		}
		if existing, ok := groupsByHost[host]; ok && existing != route.Groups {
			return SignInZonePlan{}, fmt.Errorf("sign-in zones: host %q has conflicting route groups", host)
		}
		groupsByHost[host] = route.Groups
	}

	// Candidate zone of each host: the primary zone for any host under it (or
	// a flat <prefix>-<service> name under kombify.me goes to the Gate),
	// otherwise the immediate parent.
	members := map[string][]string{}
	plan := SignInZonePlan{byHost: map[string]string{}}
	hosts := make([]string, 0, len(groupsByHost))
	for host := range groupsByHost {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	for _, host := range hosts {
		parent := ""
		if dot := strings.IndexByte(host, '.'); dot > 0 {
			parent = host[dot+1:]
		}
		primaryFlat := prefix != "" && primary == foundation.ManagedAddressParentDomain && parent == primary && strings.HasPrefix(host, prefix+"-")
		switch {
		case primaryFlat:
			// A flat kombify.me layout has no private parent: Gate only.
			plan.addGate(host, groupsByHost[host], GateLANReasonManagedAddressFlat)
			continue
		case host == primary || owned[host]:
			plan.addGate(host, groupsByHost[host], GateLANReasonApex)
			continue
		}
		if foundation.LANSignInGateReason(primary, host) == "" {
			// Any depth under a private primary zone shares its TinyAuth
			// cookie parent (the classifier the compiler stamps lanSignIn by).
			parent = primary
		}
		members[parent] = append(members[parent], host)
	}

	zones := make([]string, 0, len(members))
	for zone := range members {
		zones = append(zones, zone)
	}
	sort.Strings(zones)
	for _, zone := range zones {
		allowed, reason := tinyAuthZoneAllowed(zone)
		isPrimary := zone == primary
		switch {
		case !allowed:
		case isPrimary:
		case !owned[zone]:
			allowed, reason = false, GateLANReasonForeignParent
		case len(members[zone]) < 2:
			allowed, reason = false, GateLANReasonSparseZone
		}
		if !allowed {
			for _, host := range members[zone] {
				plan.addGate(host, groupsByHost[host], reason)
			}
			continue
		}
		tz := TinyAuthZone{
			Zone: zone, Primary: isPrimary, AuthHost: "auth." + zone,
			IssuerURL: "https://" + issuer, ACLs: map[string]string{},
		}
		if isPrimary {
			tz.Service, tz.Middleware = PrimaryTinyAuthService, PrimaryForwardAuthMiddleware
			tz.ClientID = "stackkit-tinyauth"
		} else {
			hash := TinyAuthZoneHash(zone)
			tz.Service = tinyAuthZoneInstancePrefix + hash
			tz.ClientID = tinyAuthZoneInstancePrefix + hash
			tz.Middleware = tinyAuthZoneMiddlewarePrefix + hash + "@docker"
		}
		tz.CallbackURL = "https://" + tz.AuthHost + tinyAuthOAuthCallbackPath
		for _, host := range members[zone] {
			tz.ACLs[host] = groupsByHost[host]
			plan.byHost[host] = tz.Middleware
		}
		if isPrimary {
			plan.Zones = append([]TinyAuthZone{tz}, plan.Zones...)
		} else {
			plan.Zones = append(plan.Zones, tz)
		}
	}
	return plan, nil
}

func (p *SignInZonePlan) addGate(host, groups, reason string) {
	p.GateLAN = append(p.GateLAN, GateLANHost{Host: host, Groups: groups, Reason: reason})
	p.byHost[host] = ""
}

// LANMiddlewares is the exact LAN router middleware chain of a forward-auth
// host: the LAN Access Gate, then the host's own zone TinyAuth, or the Gate
// alone for a per-host session host. An unknown host fails closed.
func (p SignInZonePlan) LANMiddlewares(host string) (string, error) {
	middleware, ok := p.byHost[normalizeZoneHost(host)]
	if !ok {
		return "", fmt.Errorf("sign-in zones: forward-auth host %q has no compiled LAN sign-in", host)
	}
	if middleware == "" {
		return GateLANMiddleware, nil
	}
	return GateLANMiddleware + "," + middleware, nil
}

// GateLANSession reports whether host is served by the Gate per-host session
// on the LAN (no TinyAuth behind the Gate).
func (p SignInZonePlan) GateLANSession(host string) bool {
	middleware, ok := p.byHost[normalizeZoneHost(host)]
	return ok && middleware == ""
}

// ValidateForwardAuthBinding refuses a forward-auth host bound to a TinyAuth
// middleware other than its own zone's (the #1507 cross-domain loop), and any
// TinyAuth binding of a Gate per-host session host.
func (p SignInZonePlan) ValidateForwardAuthBinding(host, middleware string) error {
	host = normalizeZoneHost(host)
	want, ok := p.byHost[host]
	if !ok {
		return fmt.Errorf("sign-in zones: forward-auth host %q has no compiled LAN sign-in", host)
	}
	if middleware == want {
		return nil
	}
	if want == "" {
		return fmt.Errorf("sign-in zones: %q is served by the Access Gate per-host session; binding TinyAuth middleware %q is refused", host, middleware)
	}
	return fmt.Errorf("sign-in zones: %q belongs to TinyAuth %q; binding it to %q would loop between sign-in domains (#1507)", host, want, middleware)
}

// PocketIDClients lists the Pocket ID OIDC client of every TinyAuth zone, each
// against the single issuer with its own auth.<zone> callback.
func (p SignInZonePlan) PocketIDClients() map[string][]string {
	clients := map[string][]string{}
	for _, zone := range p.Zones {
		clients[zone.ClientID] = []string{zone.CallbackURL}
	}
	return clients
}
