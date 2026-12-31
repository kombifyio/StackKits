package gateserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// applicationSessions hands the person who opened Files their own Cloudreve
// session, for the page the gate shows before the application
// (accessgate.ApplicationSessionPath). It reads who that is from the browser's
// sign-in itself, never from a header another container could send.
type applicationSessions struct {
	gate     *accessgate.Gate
	table    accessgate.Table
	accounts string
}

// applicationSessionTimeout bounds each of the two calls below the listener's
// write timeout.
const applicationSessionTimeout = 4 * time.Second

type applicationSessionRequest struct {
	// Before is the key of whoever last passed the page in this browser.
	Before string `json:"before"`
	// Person is the key of whoever the browser keeps a session for, and Live
	// whether that session can still be used.
	Person string `json:"person"`
	Live   bool   `json:"live"`
	// Target is the page the person opened, for the way back from the sign-in.
	Target string `json:"target"`
}

type applicationSessionAnswer struct {
	Person  string          `json:"person,omitempty"`
	Session json.RawMessage `json:"session,omitempty"`
	SignIn  string          `json:"signIn,omitempty"`
}

// route returns the application page's route of the request's own host.
func (s applicationSessions) route(r *http.Request) (accessgate.Route, bool) {
	host, _, _ := strings.Cut(strings.ToLower(r.Host), ":")
	route, found := s.table.Lookup(host, "/")
	return route, found && route.ApplicationPageSignIn()
}

func (s applicationSessions) serveSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	route, ok := s.route(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	// Only the application's own address asks; every other host of the homelab
	// is the same site to a browser.
	origins, site := r.Header.Values("Origin"), r.Header.Get("Sec-Fetch-Site")
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(origins) != 1 || origins[0] != "https://"+route.Host || site != "" && site != "same-origin" || contentType != "application/json" {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	var request applicationSessionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&request); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	person := s.person(r, route, request.Target)
	if person.proof == "" && person.signIn == "" {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	answer := applicationSessionAnswer{SignIn: person.signIn}
	switch {
	case person.subject == "" && person.proof != "":
		// A sign-in at home without a homelab account keeps only its own.
		answer.Person = localevidence.ApplicationPersonKey(person.proof)
	case person.subject != "":
		answer.Person = localevidence.ApplicationPersonKey(person.subject)
		if !request.Live || request.Person != answer.Person {
			answer.Session = s.session(r.Context(), route, person.subject)
		}
	}
	if person.proof != "" {
		for _, cookie := range accessgate.ApplicationSignInCookies(person.proof) {
			http.SetCookie(w, cookie)
		}
		if request.Before != "" && request.Before != answer.Person {
			// The way back must not reach a page the person before left open.
			w.Header().Set("Clear-Site-Data", `"cache"`)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// applicationPerson is who the route admits: the Pocket ID subject and the
// proof the gate checks the browser's next requests against, or the address
// where the browser signs in first. Neither means nobody.
type applicationPerson struct{ subject, proof, signIn string }

// person establishes the person the router's own gate admits to the
// application for this browser, in the same order.
func (s applicationSessions) person(r *http.Request, route accessgate.Route, target string) applicationPerson {
	header := r.Header.Clone()
	remote := header.Get(accessgate.HeaderListener) == accessgate.ListenerRemote
	for _, name := range accessgatetable.ResponseHeaders {
		header.Del(name)
	}
	listener, gatePath, kombify := accessgate.ListenerLAN, accessgate.PathLAN, false
	switch {
	case remote:
		listener, gatePath = accessgate.ListenerRemote, accessgate.PathRemote
	case route.LANGateSession:
	default:
		// At home a kombify session has its own router before TinyAuth's.
		kombify = route.KombifySessionAllowed(route.Path) && slices.ContainsFunc(r.Cookies(), func(cookie *http.Cookie) bool { return cookie.Name == accessgate.KombifySessionCookie })
		if !kombify {
			session := r.Clone(r.Context())
			session.Header = header
			if decision, ok := s.gate.HomeSession(r.Context(), accessgate.Request{Method: http.MethodGet, Host: route.Host, URI: "/", Header: header, HTTP: session}); ok {
				subject := decision.Headers.Get(accessgate.HeaderSubject)
				return applicationPerson{subject: subject, proof: accessgate.ApplicationSignInProof(subject, header)}
			}
			return s.homeSignIn(r, route, target)
		}
	}
	request := r.Clone(r.Context())
	request.Header, request.URL = header, &url.URL{Path: gatePath}
	decision := s.gate.Decide(r.Context(), accessgate.Request{
		Listener: listener, RequireKombifySession: kombify,
		Method: http.MethodGet, Host: route.Host, URI: "/", Header: header, HTTP: request,
	})
	subject := decision.Headers.Get(accessgate.HeaderSubject)
	if !decision.Allow || subject == "" {
		return applicationPerson{}
	}
	return applicationPerson{subject: subject, proof: accessgate.ApplicationSignInProof(subject, header)}
}

// homeSignIn asks TinyAuth, which holds the sign-in at home, whose browser this
// is and whether it may open the application.
func (s applicationSessions) homeSignIn(r *http.Request, route accessgate.Route, target string) applicationPerson {
	ctx, cancel := context.WithTimeout(r.Context(), applicationSessionTimeout)
	defer cancel()
	service := route.LANSignInService
	if service == "" {
		service = "tinyauth"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+service+":3000/api/auth/traefik", nil)
	if err != nil {
		return applicationPerson{}
	}
	if !strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\r\n\\") {
		target = "/"
	}
	for name, value := range map[string]string{
		"Accept": "text/html", "X-Forwarded-Method": http.MethodGet, "X-Forwarded-Proto": "https", "X-Forwarded-Host": route.Host, "X-Forwarded-Uri": target,
		"Cookie": strings.Join(r.Header.Values("Cookie"), "; "), "User-Agent": r.UserAgent(), "X-Forwarded-For": r.Header.Get("X-Forwarded-For"),
	} {
		if value != "" {
			request.Header.Set(name, value)
		}
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		slog.Warn("the sign-in service did not answer; the application waits for it", "service", service)
		return applicationPerson{}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusOK {
		return applicationPerson{subject: response.Header.Get("Remote-Sub"), proof: accessgate.ApplicationSignInProof("", r.Header)}
	}
	// TinyAuth redirects what it takes for a browser and tells everybody else.
	for _, name := range []string{"Location", "X-Tinyauth-Location"} {
		if location, err := url.Parse(response.Header.Get(name)); err == nil && location.Scheme == "https" && location.Host != "" {
			return applicationPerson{signIn: location.String()}
		}
	}
	return applicationPerson{}
}

// session signs in with the person's own account, or returns nothing when they
// have none here or its password was changed in the application.
func (s applicationSessions) session(ctx context.Context, route accessgate.Route, subject string) json.RawMessage {
	account, err := localevidence.ReadApplicationAccount(s.accounts, route.ApplicationSignIn, subject)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("an application account is unreadable; the application asks for its own sign-in", "application", route.ApplicationSignIn)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, applicationSessionTimeout)
	defer cancel()
	client := appsetup.NewCloudreveHTTPClient()
	client.Transport = &http.Transport{Proxy: nil, DialContext: applicationDialer{lookup: net.DefaultResolver.LookupNetIP, interfaces: net.InterfaceAddrs, dial: (&net.Dialer{}).DialContext}.connect}
	defer client.CloseIdleConnections()
	session, login, apiErr := appsetup.CloudreveLogin(ctx, client, account.Address, account.Email, account.Password)
	if apiErr != nil || !strings.EqualFold(login.User.Email, account.Email) || login.Token.RefreshToken == "" {
		slog.Warn("the application did not take the kept account; it asks for its own sign-in", "application", route.ApplicationSignIn)
		return nil
	}
	return session
}

// applicationDialer connects to the container the kept address names, and only
// on a network this server is attached to itself. Docker hands a name it does
// not know to the node's resolver, so after a removal the answer could be a
// machine outside the homelab, and the kept password must not reach it.
//
// This server runs in a container that every core attaches to the core network
// alone (core_stackkit_server.go), so its networks are the core network. Run
// anywhere else, for example on a host, they would include that host's own.
type applicationDialer struct {
	lookup     func(ctx context.Context, network, host string) ([]netip.Addr, error)
	interfaces func() ([]net.Addr, error)
	dial       func(ctx context.Context, network, address string) (net.Conn, error)
}

func (d applicationDialer) connect(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	// The final dot keeps the node's search domains out of the lookup.
	answers, err := d.lookup(ctx, "ip", strings.TrimSuffix(host, ".")+".")
	if err != nil {
		return nil, err
	}
	interfaces, err := d.interfaces()
	if err != nil {
		return nil, err
	}
	var attached []netip.Prefix
	for _, entry := range interfaces {
		if prefix, err := netip.ParsePrefix(entry.String()); err == nil {
			attached = append(attached, prefix)
		}
	}
	server, err := accessgate.ApplicationServer(answers, attached)
	if err != nil {
		return nil, err
	}
	return d.dial(ctx, network, net.JoinHostPort(server.String(), port))
}

// applicationWorker replaces the application's service worker in a browser that
// has one. It drops the kept pages, loads the open ones again and answers no
// request, so every page load reaches the gate. It does not wait for those
// loads: the browser holds them until the worker is active.
const applicationWorker = `self.addEventListener('install',()=>self.skipWaiting());
self.addEventListener('activate',event=>event.waitUntil((async()=>{
const names=await caches.keys();
if(!names.length)return;
await Promise.all(names.map(name=>caches.delete(name)));
await self.clients.claim();
for(const page of await self.clients.matchAll({type:'window'}))page.navigate(page.url).catch(()=>{});
})()));
`

func (s applicationSessions) serveWorker(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.route(r); !ok || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, applicationWorker)
}
