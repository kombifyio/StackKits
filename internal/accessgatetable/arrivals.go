package accessgatetable

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// OpensInBrowser reports a route a person can open: not a sign-in surface,
// not a machine endpoint, and readable with GET. The Gate records and the Hub
// lists exactly these.
func (r Route) OpensInBrowser() bool {
	return r.Privilege != PrivilegeSignIn && r.Authentication != AuthenticationAgent && r.Authentication != AuthenticationWorkload &&
		(len(r.AllowedMethods) == 0 || slices.Contains(r.AllowedMethods, http.MethodGet))
}

// ServiceEntries are the addresses a person can open, one per route, sorted by
// host and path. A route whose own address another rule serves (an exact path
// over a prefix) is left out: opening it would reach that other rule. The
// identity provider is listed with its people page, at the one address its
// passkeys work on.
func (t Table) ServiceEntries() []Route {
	var entries []Route
	for _, route := range t.Routes {
		if administration, ok := route.IdentityAdministrationRoute(); ok {
			if !slices.ContainsFunc(t.Routes, func(other Route) bool { return other.ID == route.ID+OwnSignInHostSuffix }) {
				entries = append(entries, administration)
			}
			continue
		}
		if served, ok := t.Lookup(route.Host, route.Path); ok && served.ExactPath == route.ExactPath && route.OpensInBrowser() {
			entries = append(entries, route)
		}
	}
	slices.SortFunc(entries, func(a, b Route) int {
		return cmp.Or(strings.Compare(a.Host, b.Host), strings.Compare(a.Path, b.Path))
	})
	return entries
}

// OwnSignInHostSuffix ends the ID of the identity provider's route on the
// homelab's own sign-in host. Its passkeys belong to that host then.
const OwnSignInHostSuffix = "-sign-in-site"

// OpensOn reports whether the Gate lets a person reach a service entry on a
// listener at all; each request still needs its own sign-in or proof.
func (t Table) OpensOn(route Route, listener string) bool {
	if listener == ListenerRemote {
		return route.Exposure != ExposureLocalOnly
	}
	return t.LANListener && (route.Authentication != AuthenticationHuman || route.IngressAuth != IngressNone)
}

// Arrivals is when the Access Gate last let a request through, per route rule
// and listener class, since this process started. It is the Owner's evidence
// that a way to an address carries requests; the service behind it may still
// have refused the request afterwards, and another application at the same
// address continues the record. It holds no caller and no request path, is lost
// with the process and decides nothing.
type Arrivals struct {
	since time.Time
	mu    sync.Mutex
	last  map[arrivalKey]time.Time
}

// arrivalKey names one router rule (Table.Validate keeps them unique) and the
// listener the request used.
type arrivalKey struct {
	host, path string
	exact      bool
	listener   string
}

func keyOf(route Route, listener string) arrivalKey {
	return arrivalKey{route.Host, route.Path, route.ExactPath, listener}
}

// NewArrivals starts an empty record.
func NewArrivals(now time.Time) *Arrivals {
	return &Arrivals{since: now, last: map[arrivalKey]time.Time{}}
}

// Since is when the record started.
func (a *Arrivals) Since() time.Time { return a.since }

// Record notes one admitted request; concurrent requests may arrive out of
// order, so the newest time stays. The Gate records only routes of its own
// table, so a caller cannot grow the record.
func (a *Arrivals) Record(route Route, listener string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if key := keyOf(route, listener); at.After(a.last[key]) {
		a.last[key] = at
	}
}

// Last is the newest admitted request to route on listener; false without one.
func (a *Arrivals) Last(route Route, listener string) (time.Time, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	at, ok := a.last[keyOf(route, listener)]
	return at, ok
}
