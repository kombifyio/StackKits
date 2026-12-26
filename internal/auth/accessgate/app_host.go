package accessgate

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// AppHostGrant is what a personal app host stands for: the person and the
// device it was given to, the service it opens and how long its sign-in pages
// answer.
type AppHostGrant struct {
	Principal   Principal
	ID          string
	ServiceHost string
	SignInUntil time.Time
}

// AppHostVerifier resolves personal app hosts (accessgatetable.AppHostRequest).
// ResolveAppHost refuses a name nobody has, a revoked and an ended one, and one
// whose device or account is no longer active. AppHostUsed records a use only
// the person's own app can make: a token or a webhook address the application
// confirmed as theirs.
type AppHostVerifier interface {
	ResolveAppHost(ctx context.Context, host string) (AppHostGrant, error)
	AppHostUsed(ctx context.Context, grant AppHostGrant)
}

// ErrAppAccessRefused reports the application's own no.
var ErrAppAccessRefused = errors.New("accessgate: the application refused the app's key")

// AppAccessQuestion is what the gate asks the application under a personal app
// host: whether Token or Webhook is that of Subject. With neither it asks only
// whether the application binds such names to their person at all, which it
// must before anything reaches it that it decides alone.
type AppAccessQuestion struct{ Subject, Token, Webhook string }

// AppAccessChecker asks the application at backend. Any error but
// ErrAppAccessRefused means that it could not be asked.
type AppAccessChecker interface {
	CheckAppAccess(ctx context.Context, backend string, question AppAccessQuestion) error
}

const (
	// A yes about a token or a webhook address is taken as good for a minute.
	// The application checks the token and its person again on every request it
	// receives and answers for a webhook address only while its registration is
	// there, so the minute spares questions and lets nothing ended go on.
	appHostYesTTL = time.Minute
	// A no is not asked about again for a while.
	appHostNoTTL = 30 * time.Second
	// That the application binds names holds for less than it takes to restart.
	appHostReadyTTL = 5 * time.Second
	appHostAnswers  = 4096

	// An address that showed a good key of the name keeps its own budget,
	// whatever strangers do, for a day.
	appHostKnown       = 24 * time.Hour
	appHostCallers     = 8192
	appHostKnownMax    = 4096
	appHostTokenMaxLen = 4096
	// Counts that are over are swept at most this often.
	appHostSweep = 5 * time.Second
)

// appHostBudget is how many requests of one class a name takes in a window:
// from one caller, and from all callers together that never showed a good key.
type appHostBudget struct {
	window               time.Duration
	caller, allStrangers int
}

// appHostBudgets keep load off the home. A sign-in needs one code, a few steps
// and one stream, so those are small: they bound how many codes a stranger can
// have open at a time (hassoidc, BoundStateStore).
var appHostBudgets = map[string]appHostBudget{
	string(accessgatetable.AppHostShell):       {time.Minute, 1800, 9000},
	string(accessgatetable.AppHostContent):     {time.Minute, 1800, 9000},
	string(accessgatetable.AppHostSignIn):      {5 * time.Minute, 40, 200},
	string(accessgatetable.AppHostSignInCode):  {5 * time.Minute, 6, 30},
	string(accessgatetable.AppHostSignInWait):  {5 * time.Minute, 20, 60},
	string(accessgatetable.AppHostSignInLogin): {5 * time.Minute, 20, 100},
	string(accessgatetable.AppHostSignInFile):  {time.Minute, 120, 600},
	string(accessgatetable.AppHostToken):       {time.Minute, 30, 150},
	string(accessgatetable.AppHostSocket):      {time.Minute, 60, 300},
	string(accessgatetable.AppHostWebhook):     {time.Minute, 240, 1200},
	appHostAsk:                                 {time.Minute, 30, 150},
}

// appHostAsk is the budget of the questions about tokens and webhook addresses
// the gate has no answer to.
const appHostAsk = "ask"

// appHostJWT is the form of Home Assistant's tokens. Anything else is refused
// without a question.
var appHostJWT = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

type appHostAnswer struct {
	done  chan struct{}
	until time.Time
	err   error
}

// appHostDoor is what the gate remembers about personal app hosts: answers of
// the application under a digest of the question, and request counts. It lives
// in memory only.
type appHostDoor struct {
	mu      sync.Mutex
	answers map[[sha256.Size]byte]*appHostAnswer
	// callers counts per name, class and caller, names per name and class.
	callers, names map[string]appHostCount
	known          map[string]time.Time
	swept          time.Time
}

type appHostCount struct {
	until time.Time
	count int
}

func newAppHostDoor() *appHostDoor {
	return &appHostDoor{answers: map[[sha256.Size]byte]*appHostAnswer{}, callers: map[string]appHostCount{}, names: map[string]appHostCount{}, known: map[string]time.Time{}}
}

func countAppHost(counts map[string]appHostCount, key string, budget int, window time.Duration, now time.Time) bool {
	current := counts[key]
	if !now.Before(current.until) || current.until.Sub(now) > window {
		current = appHostCount{until: now.Add(window)}
	}
	if current.count >= budget {
		return false
	}
	current.count++
	counts[key] = current
	return true
}

// sweep drops what is over, at most every appHostSweep, so that a flood of
// callers never makes one request pay for all of them.
func (d *appHostDoor) sweep(now time.Time) {
	if now.Sub(d.swept).Abs() < appHostSweep {
		return
	}
	d.swept = now
	for _, counts := range []map[string]appHostCount{d.callers, d.names} {
		for key, count := range counts {
			if !now.Before(count.until) {
				delete(counts, key)
			}
		}
	}
	for key, seen := range d.known {
		if now.Sub(seen).Abs() >= appHostKnown {
			delete(d.known, key)
		}
	}
}

// allow counts one request to name. A caller that showed a good key of the name
// has its own budget alone; every other one shares the name's as well.
func (d *appHostDoor) allow(name, client, class string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sweep(now)
	budget := appHostBudgets[class]
	if client != "" {
		seen, known := d.known[name+"\x00"+client]
		known = known && now.Sub(seen).Abs() < appHostKnown
		key := name + "\x00" + class + "\x00" + client
		// With too many callers at once a new stranger counts for the name only.
		_, counted := d.callers[key]
		if (known || counted || len(d.callers) < appHostCallers) && !countAppHost(d.callers, key, budget.caller, budget.window, now) {
			return false
		}
		if known {
			return true
		}
	}
	return countAppHost(d.names, name+"\x00"+class, budget.allStrangers, budget.window, now)
}

func (d *appHostDoor) learn(name, client string, now time.Time) {
	if client == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	key := name + "\x00" + client
	if _, known := d.known[key]; known || len(d.known) < appHostKnownMax {
		d.known[key] = now
	}
}

// ask puts a question to the application, once for all requests that have the
// same one at the same time. mayAsk is consulted only when the answer is not
// known; asked is false when it said no. Only the application's own answer is
// kept, for exactly this person.
func (d *appHostDoor) ask(ctx context.Context, checker AppAccessChecker, backend string, question AppAccessQuestion, now func() time.Time, mayAsk func() bool) (asked bool, err error) {
	yes := appHostYesTTL
	if question.Token == "" && question.Webhook == "" {
		yes = appHostReadyTTL
	}
	key := sha256.Sum256([]byte(strings.Join([]string{backend, question.Subject, question.Token, question.Webhook}, "\x00")))
	allowed := false
	for {
		d.mu.Lock()
		entry, found := d.answers[key]
		if !found && allowed {
			break
		}
		d.mu.Unlock()
		if !found {
			if !mayAsk() {
				return false, nil
			}
			allowed = true
			continue
		}
		select {
		case <-entry.done:
		case <-ctx.Done():
			return true, ctx.Err()
		}
		if entry.until.IsZero() || now().Before(entry.until) {
			return true, entry.err
		}
		d.forget(key, entry)
	}
	for other, old := range d.answers {
		if len(d.answers) < appHostAnswers {
			break
		}
		select {
		case <-old.done:
			delete(d.answers, other)
		default:
		}
	}
	entry := &appHostAnswer{done: make(chan struct{}), err: errors.New("accessgate: the application was not asked")}
	d.answers[key] = entry
	d.mu.Unlock()
	// Whatever happens, nobody waits for ever and nothing counts as good.
	defer close(entry.done)
	// The first caller may hang up while others wait for the same answer.
	entry.err = checker.CheckAppAccess(context.WithoutCancel(ctx), backend, question)
	switch {
	case entry.err == nil:
		entry.until = now().Add(yes)
	case errors.Is(entry.err, ErrAppAccessRefused):
		entry.until = now().Add(appHostNoTTL)
	default:
		d.forget(key, entry)
	}
	return true, entry.err
}

func (d *appHostDoor) forget(key [sha256.Size]byte, entry *appHostAnswer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.answers[key] == entry {
		delete(d.answers, key)
	}
}

// AppHostName reports a host in the form of a personal app host of one of the
// table's services, given out or not. Everything about it is decided by
// appHost, never by another route.
func (g *Gate) AppHostName(rawHost string) bool {
	host, ok := canonicalHost(rawHost)
	return ok && g.appHostName(host)
}

func (g *Gate) appHostName(host string) bool {
	parent, ok := accessgatetable.AppHostName(host)
	return ok && slices.ContainsFunc(g.table.Routes, func(route Route) bool {
		return route.AppHost != "" && accessgatetable.AppHostParent(route.Host) == parent
	})
}

// appHostClient is the caller's address as the router of the listener saw it:
// at home the connection's, away what Cloudflare's edge puts on every request
// of the tunnel. It is "" where neither names one, and never a proof of
// anything. An IPv6 caller owns its whole /64.
func appHostClient(header http.Header, remote bool) string {
	name := "X-Forwarded-For"
	if remote {
		name = "Cf-Connecting-Ip"
	}
	values := header.Values(name)
	if len(values) != 1 {
		return ""
	}
	parsed, err := netip.ParseAddr(strings.TrimSpace(values[0]))
	if err != nil || parsed.Zone() != "" {
		return ""
	}
	parsed = parsed.Unmap()
	if parsed.Is6() {
		network, _ := parsed.Prefix(64)
		return network.String()
	}
	return parsed.String()
}

// appHost decides a request to a personal app host, on either listener alike:
// the name's device, account and household groups on every request, then what
// the application's own app may call (accessgatetable.AppHostRequest). The name
// is known to others, so it opens nothing by itself but the application's
// public page and the doors at which the application asks for a key itself. It
// lets only the person the name belongs to in there (hassoidc, bind_app_hosts).
//
//nolint:gocyclo // One ordered decision; each step is a guard.
func (g *Gate) appHost(ctx context.Context, request Request, host, method, path string, remote bool) Decision {
	unknown := deny(http.StatusForbidden, ReasonAppHostUnknown)
	if g.appHosts == nil {
		return unknown
	}
	grant, err := g.appHosts.ResolveAppHost(ctx, host)
	if err != nil || grant.Principal.Subject == "" || grant.Principal.Device == "" {
		return unknown
	}
	route, found := g.table.Lookup(grant.ServiceHost, "/")
	parent, _ := accessgatetable.AppHostName(host)
	if !found || route.AppHost == "" || accessgatetable.AppHostParent(route.Host) != parent {
		return unknown
	}
	if remote && route.Exposure == ExposureLocalOnly {
		return deny(http.StatusForbidden, ReasonRouteLocalOnly)
	}
	if behind, ok := g.table.Lookup(route.Host, path); !ok || behind.ID != route.ID {
		return deny(http.StatusForbidden, ReasonAppHostPathClosed)
	}
	if len(route.AllowedMethods) != 0 && !slices.Contains(route.AllowedMethods, method) {
		return deny(http.StatusForbidden, ReasonMethodNotAllowed)
	}
	principal := grant.Principal
	principal.AuthMethod = AuthMethodAppHost
	headers := http.Header{}
	headers.Set(HeaderListener, request.Listener)
	admitted := g.admit(route, path, principal, headers, false)
	if !admitted.Allow {
		return admitted
	}

	rawPath, query, _ := strings.Cut(request.URI, "?")
	token, bearer := appHostBearer(request.Header)
	class := route.AppHostRequest(accessgatetable.AppHostCall{
		Method: method, RawPath: rawPath, Path: path, Query: query, Bearer: bearer,
		WebSocket: len(request.Header.Values("Sec-Websocket-Key")) != 0 || len(request.Header.Values("Sec-Websocket-Version")) != 0,
		MapToken:  request.Header.Get("X-Map-Tiles-Token"),
	})
	client := appHostClient(request.Header, remote)
	now := g.now()
	switch {
	case class == accessgatetable.AppHostClosed:
		return deny(http.StatusForbidden, ReasonAppHostPathClosed)
	case class == accessgatetable.AppHostAPI && token == "":
		return deny(http.StatusUnauthorized, ReasonAppTokenRefused)
	case class.SignIn() && !now.Before(grant.SignInUntil):
		return deny(http.StatusForbidden, ReasonAppSignInClosed)
	case class != accessgatetable.AppHostAPI && !g.appHostDoor.allow(host, client, string(class), now):
		return deny(http.StatusTooManyRequests, ReasonAppRateLimited)
	case class == accessgatetable.AppHostShell:
		// Files for everybody.
		return admitted
	}
	question := AppAccessQuestion{Subject: principal.Subject}
	switch class {
	case accessgatetable.AppHostAPI:
		question.Token = token
	case accessgatetable.AppHostWebhook:
		question.Webhook = accessgatetable.AppHostWebhookID(path)
	}
	if refused, ok := g.appHostAsk(ctx, route, host, client, question); !ok {
		return refused
	}
	if question.Token != "" || question.Webhook != "" {
		g.appHostDoor.learn(host, client, g.now())
		g.appHosts.AppHostUsed(ctx, grant)
	}
	if question.Token != "" {
		admitted.Headers.Set(HeaderAuthorization, "Bearer "+token)
	}
	return admitted
}

// appHostAsk has the application confirm a token or a webhook address as this
// person's, or that it binds personal hosts to their person at all: behind the
// token endpoint, the WebSocket, the sign-in pages and an address signed for a
// session it decides alone whose session it is.
func (g *Gate) appHostAsk(ctx context.Context, route Route, host, client string, question AppAccessQuestion) (Decision, bool) {
	unchecked := deny(http.StatusServiceUnavailable, ReasonAppTokenUnchecked)
	if g.appAccess == nil || route.AppHostBackend() == "" {
		return unchecked, false
	}
	asked, err := g.appHostDoor.ask(ctx, g.appAccess, route.AppHostBackend(), question, g.now, func() bool {
		return question.Token == "" && question.Webhook == "" || g.appHostDoor.allow(host, client, appHostAsk, g.now())
	})
	switch {
	case !asked:
		return deny(http.StatusTooManyRequests, ReasonAppRateLimited), false
	case errors.Is(err, ErrAppAccessRefused) && question.Token != "":
		return deny(http.StatusUnauthorized, ReasonAppTokenRefused), false
	case errors.Is(err, ErrAppAccessRefused) && question.Webhook != "":
		// What Home Assistant answers for a registration that is gone: the app
		// registers again.
		return deny(http.StatusGone, ReasonAppWebhookUnknown), false
	case err != nil:
		return unchecked, false
	}
	return Decision{}, true
}

// appHostBearer is the request's bearer token. carried reports that an
// Authorization header is there at all: one the application would not take is
// refused and never passed over in favor of a weaker rule.
func appHostBearer(header http.Header) (token string, carried bool) {
	values := header.Values(HeaderAuthorization)
	if len(values) == 0 {
		return "", false
	}
	scheme, value, _ := strings.Cut(values[0], " ")
	if len(values) != 1 || !strings.EqualFold(scheme, "Bearer") || len(value) > appHostTokenMaxLen || !appHostJWT.MatchString(value) {
		return "", true
	}
	return value, true
}
