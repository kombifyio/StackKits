package accessgate

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
)

// Gate paths. The LAN router's forward-auth middleware calls PathLAN; the
// dedicated LAN kombify-session middleware calls PathLANSession (never falling
// through to TinyAuth); the remote router binds PathRemote to its only entrypoint.
const (
	PathLAN        = "/v1/gate/lan"
	PathLANSession = "/v1/gate/lan-session"
	PathRemote     = "/v1/gate/remote"
	// PathHomeSignIn, followed by the name of the zone's TinyAuth, is what a LAN
	// router asks after PathLAN on a host with a TinyAuth zone (gateserver).
	PathHomeSignIn = "/v1/gate/home/"
)

// ServeHTTP answers one forward-auth call. The router sends the original
// method, host and request URI as X-Forwarded-Method, X-Forwarded-Host and
// X-Forwarded-Uri derived from the request itself (trustForwardHeader is off
// on both gate middlewares); everything else about the request is read from
// its own headers.
func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var listener string
	var requireKombifySession bool
	switch r.URL.Path {
	case PathLAN:
		listener = ListenerLAN
	case PathLANSession:
		listener = ListenerLAN
		requireKombifySession = true
	case PathRemote:
		listener = ListenerRemote
	default:
		http.NotFound(w, r)
		return
	}
	header := r.Header.Clone()
	method := strings.ToUpper(strings.TrimSpace(singleHeader(r.Header, "X-Forwarded-Method")))
	if !requireKombifySession && isNavigation(r.Header, method) && !carriesProgramCredential(r.Header) {
		if hub, ok := g.hubFrontDoor(listener, singleHeader(r.Header, "X-Forwarded-Host"), singleHeader(r.Header, "X-Forwarded-Uri")); ok {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Location", hub)
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.WriteHeader(http.StatusFound)
			return
		}
	}
	decision := g.Decide(r.Context(), Request{
		Listener:              listener,
		RequireKombifySession: requireKombifySession,
		Method:                singleHeader(r.Header, "X-Forwarded-Method"),
		Host:                  singleHeader(r.Header, "X-Forwarded-Host"),
		URI:                   singleHeader(r.Header, "X-Forwarded-Uri"),
		Header:                header,
		HTTP:                  r,
	})
	w.Header().Set("Cache-Control", "no-store")
	if decision.Allow {
		if g.writeApplicationSignIn(w, r.Header, decision) {
			return
		}
		g.recordArrival(listener, decision, r.Header)
		for name, values := range decision.Headers {
			w.Header()[name] = values
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	// A launch answer: the router relays this non-2xx response, cookies and
	// Location included, to the browser.
	if decision.Redirect != "" {
		for _, cookie := range decision.Cookies {
			http.SetCookie(w, cookie)
		}
		for name, values := range decision.Response {
			w.Header()[name] = values
		}
		w.Header().Set("Location", decision.Redirect)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusFound)
		return
	}
	if decision.Page != nil {
		for _, cookie := range decision.Cookies {
			http.SetCookie(w, cookie)
		}
		if writePersonPage(w, decision.Status, *decision.Page) {
			return
		}
	}
	reason := reportedDenialReason(decision)
	g.logDenial(listener, singleHeader(r.Header, "X-Forwarded-Host"), decision.Status, reason)
	// A person sees a page with the next step; a program keeps the JSON.
	if isNavigation(r.Header, strings.ToUpper(strings.TrimSpace(singleHeader(r.Header, "X-Forwarded-Method")))) && !carriesProgramCredential(r.Header) {
		if hub, ok := g.hubFrontDoor(listener, singleHeader(r.Header, "X-Forwarded-Host"), singleHeader(r.Header, "X-Forwarded-Uri")); ok {
			w.Header().Set("Location", hub)
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.WriteHeader(http.StatusFound)
			return
		}
		if g.writeDenialPage(w, r.Header, decision.Status, reason, decision.Reopen) {
			return
		}
	}
	answer := map[string]any{
		"error_code":    "access_gate_denied",
		"reason_code":   string(reason),
		"retryable":     decision.Status == http.StatusTooManyRequests || decision.Status == http.StatusServiceUnavailable,
		"user_guidance": guidance(reason),
	}
	if route, path, ok := g.requestedRoute(r.Header); ok && route.IdentityAdministration != "" && under(collapseSlashes(path), "/api/admin") {
		// Pocket ID's page shows this field to the person.
		answer["detail"] = administrationText(reason, r.Header.Get("Accept-Language"))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(decision.Status)
	_ = json.NewEncoder(w).Encode(answer)
}

// ServeHomeSession answers a forward-auth call at PathHomeSignIn for a request
// HomeSession admits, and reports whether it did.
func (g *Gate) ServeHomeSession(w http.ResponseWriter, r *http.Request) bool {
	decision, ok := g.HomeSession(r.Context(), Request{
		Method: singleHeader(r.Header, "X-Forwarded-Method"), Host: singleHeader(r.Header, "X-Forwarded-Host"),
		URI: singleHeader(r.Header, "X-Forwarded-Uri"), Header: r.Header, HTTP: r,
	})
	if !ok {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	// The router takes only TinyAuth's header names from this answer.
	w.Header().Set("Remote-Sub", decision.Headers.Get(HeaderSubject))
	w.WriteHeader(http.StatusOK)
	return true
}

// requestedRoute is the table's route of the forwarded request.
func (g *Gate) requestedRoute(header http.Header) (Route, string, bool) {
	host, hostOK := canonicalHost(singleHeader(header, "X-Forwarded-Host"))
	path, pathOK := canonicalPath(singleHeader(header, "X-Forwarded-Uri"))
	if !hostOK || !pathOK {
		return Route{}, "", false
	}
	route, ok := g.table.Lookup(host, path)
	return route, path, ok
}

// recordArrival notes an admitted request to a route a person can open. The
// gate's own session endpoints, the sign-in surfaces and the machine endpoints
// that share a host with a service are no visit to it.
func (g *Gate) recordArrival(listener string, decision Decision, header http.Header) {
	if g.arrivals == nil || decision.Reason == ReasonDBSCEndpoint || decision.Reason == ReasonApplicationSignIn || decision.Reason == ReasonSignInExcepted {
		return
	}
	route, path, ok := g.requestedRoute(header)
	if !ok {
		return
	}
	if administration, ok := route.IdentityAdministrationRoute(); ok && isPocketIDAdministration(singleHeader(header, "X-Forwarded-Method"), path) {
		route = administration
	}
	if route.OpensInBrowser() {
		g.arrivals.Record(route, listener, g.now())
	}
}

// logDenial records one 401 or 403 answer as stable codes only: the listener
// class, the status, the reason code (always a constant of this package) and
// the route host when the gate's own table names it. Cookies, credentials,
// proofs, paths, queries and the request's own host spelling never reach the
// log, so a routed denial is identifiable without any value in it.
func (g *Gate) logDenial(listener, rawHost string, status int, reason Reason) {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return
	}
	route := "unknown"
	if host, ok := canonicalHost(rawHost); ok && slices.ContainsFunc(g.table.Routes, func(r Route) bool { return r.Host == host }) {
		route = host
	}
	slog.Info("access gate denied", "listener", listener, "status", status, "reason_code", string(reason), "route", route)
}

// singleHeader refuses a repeated routing header instead of picking one.
func singleHeader(header http.Header, name string) string {
	values := header.Values(name)
	if len(values) != 1 || (name != "X-Forwarded-Uri" && strings.Contains(values[0], ",")) {
		return ""
	}
	return values[0]
}

func guidance(reason Reason) string {
	switch reason {
	case ReasonRouteLocalOnly:
		return "This service is reachable only from your home network or the VPN add-on."
	case ReasonRemoteProofRequired, ReasonDeviceProofRequired, ReasonDeviceProofUnverified, ReasonDeviceVerifierUnavailable:
		return "Open this service from the Homelab Hub or a kombify app on a device enrolled to your Homelab account."
	case ReasonGroupDenied:
		return "Your Homelab account has no access to this service; ask the Owner to grant it."
	case ReasonHomeActivation:
		return "Connect this device once in the home network; the Homelab Hub shows the step. After that the service opens from everywhere."
	case ReasonAgentEnvelopeUnverified:
		return "Agent access needs this homelab linked to your kombify account."
	case ReasonAnonymousRateLimited, ReasonAppRateLimited:
		return "Too many requests; try again shortly."
	case ReasonAppPassRefused:
		return "This app pass is not valid for this service. Create a new one in the Homelab Hub on an enrolled device."
	case ReasonAppOIDCSessionRefused:
		return "This app's server address is not valid for this service. Get a new one in the Homelab Hub on an enrolled device."
	case ReasonAppHostUnknown:
		return "This app's server address is no longer valid. Get a new one in the Homelab Hub."
	case ReasonAppSignInClosed:
		return "Signing in is open for 15 minutes. Choose Phone app in the Homelab Hub to open it again."
	case ReasonAppTokenRefused, ReasonAppWebhookUnknown:
		return "Sign in to the app again."
	case ReasonAppTokenUnchecked:
		return "The application does not answer right now; try again shortly."
	case ReasonLaunchStateMismatch, ReasonLaunchRefused, ReasonLaunchMalformed, ReasonBrowserSessionsUnavailable:
		return "Open this service again from the Homelab Hub on a device enrolled to your Homelab account."
	case ReasonBrowserSessionUnverified, ReasonBrowserSessionCrossSite:
		return "Your browser session for this service is no longer valid; open the service again from the Homelab Hub on an enrolled device."
	case ReasonPasskeyRequired:
		return "Confirm with your passkey: open this service again from the Homelab Hub."
	case ReasonDeviceWaits:
		return "This device was added with a passkey alone and may administer the homelab 24 hours later. Use a device you had before."
	case ReasonGroupMembershipUnverified:
		return "Your household membership could not be checked right now; try again shortly."
	default:
		return "Access to this route is denied."
	}
}
