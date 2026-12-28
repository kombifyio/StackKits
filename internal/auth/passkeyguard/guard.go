// Package passkeyguard stands in front of the homelab's Pocket ID and decides
// who may add a passkey (platform-7rni.10.70).
//
// Pocket ID lets a signed-in session add one: a member's at any time, an
// administrator's within 15 minutes of the last passkey use. Whoever steals
// the session cookie turns it into a passkey of their own and then passes
// every passkey check of the homelab. Behind the guard a passkey is added only
// with a proof this browser earned:
//
//   - the person confirmed with a passkey the account already has, or
//   - the browser opened a one-time link this homelab issued
//     (internal/passkeylink): the first passkey, and the return of a person who
//     lost every device.
//
// The router asks CheckPath about every request to Pocket ID, so no spelling
// of the path gets around it. The few requests that earn or spend a proof go
// through the guard, which passes them on.
package passkeyguard

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/personlanguage"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

const (
	// CheckPath is the forward-auth endpoint of the Pocket ID routers.
	CheckPath = "/v1/gate/passkey"

	proofCookie = "__Host-stackkit-passkey-proof"
	// confirmLifetime is long enough to answer the browser's passkey dialog.
	confirmLifetime = 5 * time.Minute
	// linkLifetime is how long the browser that opened a link may take to add
	// the passkey.
	linkLifetime = time.Hour

	maxBody        = 1 << 20
	requestTimeout = 4 * time.Second
)

// proof is what one browser showed. Its cookie is the only way to use it, and
// one passkey or one link spends it.
type proof struct {
	user string
	// confirmed: with a passkey. Otherwise with a one-time link.
	confirmed bool
	expires   time.Time
}

// Guard keeps the proofs in memory: after a restart of the server the person
// confirms again.
type Guard struct {
	root, pocketID string
	transport      http.RoundTripper
	hub            func() (string, error) // where the welcome page leads

	mu     sync.Mutex
	proofs map[[sha256.Size]byte]proof
}

// New is the guard of the Pocket ID at the address pocketID; root holds the
// verification custody with the list of links.
func New(root, pocketID string) *Guard {
	return &Guard{root: root, pocketID: pocketID, transport: &http.Transport{ResponseHeaderTimeout: requestTimeout}, proofs: map[[sha256.Size]byte]proof{}}
}

// Register adds the guard's routes. The compiled routers send exactly these
// requests of the Pocket ID host here (pocketIDProofRule in
// internal/architecturev2renderer).
func (g *Guard) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+pocketid.WelcomePath, g.welcome)
	mux.HandleFunc(CheckPath, g.check)
	mux.HandleFunc("POST /api/webauthn/reauthenticate", g.confirm)
	mux.HandleFunc("POST /api/webauthn/register/finish", g.finish)
	mux.HandleFunc("POST /api/one-time-access-token", g.openLink)
	mux.HandleFunc("POST /api/signup", g.openLink)
	mux.HandleFunc("POST /api/admin/users/{id}/one-time-access-token", g.createLink)
	mux.HandleFunc("POST /api/admin/signup-tokens", g.createLink)
}

// check answers the router: 200 passes the request on to Pocket ID.
func (g *Guard) check(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	uris := r.Header.Values("X-Forwarded-Uri")
	if len(uris) != 1 {
		refuse(w, http.StatusBadRequest, "invalid_request", "The request address is not readable")
		return
	}
	target, err := url.ParseRequestURI(uris[0])
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid_request", "The request address is not readable")
		return
	}
	// Wider than the two routes that register a passkey, so that no spelling
	// Pocket ID may accept is missed. Of these only the start passes here; the
	// finish goes through the guard.
	path := strings.ToLower(target.Path)
	if !strings.Contains(path, "webauthn") || !strings.Contains(path, "register") {
		w.WriteHeader(http.StatusOK)
		return
	}
	if target.Path == "/api/webauthn/register/start" && g.holds(r, g.signedIn(r)) {
		w.WriteHeader(http.StatusOK)
		return
	}
	g.refuseRegistration(w, r)
}

// finish registers the passkey. The proof is spent before Pocket ID is asked,
// so two requests cannot share it, and comes back when nothing was registered:
// a person whose passkey dialog ran out may try again.
func (g *Guard) finish(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	giveBack, ok := g.spend(r, g.signedIn(r), false)
	if !ok {
		g.refuseRegistration(w, r)
		return
	}
	reply, err := g.ask(r, body)
	if err != nil {
		refuseUnavailable(w, err)
		return
	}
	if !reply.ok() {
		giveBack()
	}
	reply.write(w)
}

func (g *Guard) refuseRegistration(w http.ResponseWriter, r *http.Request) {
	switch passkeys, signedIn := g.passkeys(r); {
	case !signedIn:
		refuse(w, http.StatusUnauthorized, "not_signed_in", "You are not signed in")
	case passkeys == 0:
		slog.Info("passkey registration refused", "reason_code", "link_required")
		refuse(w, http.StatusForbidden, "passkey_link_required", linkRequired[personlanguage.FromAccept(r.Header.Get("Accept-Language"))])
	default:
		slog.Info("passkey registration refused", "reason_code", "confirmation_required")
		refuseUnconfirmed(w)
	}
}

// linkRequired tells a person whose account has no passkey, and who can
// therefore not confirm with one, what to do.
var linkRequired = map[string]string{
	"en": "Open a new link to add a passkey. The Owner of this homelab can create one.",
	"de": "Öffne einen neuen Link, um einen Passkey hinzuzufügen. Der Owner dieses Homelabs kann einen erstellen.",
	"fr": "Ouvrez un nouveau lien pour ajouter une clé d’accès. Le propriétaire de ce homelab peut en créer un.",
	"es": "Abre un enlace nuevo para añadir una clave de acceso. El propietario de este homelab puede crear uno.",
	"ar": "افتح رابطًا جديدًا لإضافة مفتاح مرور. يمكن لمالك هذا المختبر المنزلي إنشاء رابط.",
	"hi": "पासकी जोड़ने के लिए नया लिंक खोलें। इस होमलैब का मालिक एक लिंक बना सकता है।",
	"zh": "请打开新链接来添加通行密钥。此 homelab 的所有者可以创建链接。",
}

// confirm passes a passkey confirmation on and gives the browser its proof.
//
// Pocket ID also answers 2xx without a passkey while the session's passkey
// sign-in is less than a minute old: then any body it cannot read as a passkey
// answer will do. The sign-in route tells the two apart. It reads the same
// body in the same way, and a passkey answer works once: only a body Pocket ID
// did read as one is refused there with invalid_webauthn_session. The route has
// its own, larger rate limit, so a confirmation costs the person no second try.
func (g *Guard) confirm(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	reply, err := g.ask(r, body)
	if err != nil {
		refuseUnavailable(w, err)
		return
	}
	if reply.ok() {
		repeated, err := g.forward(r, "/api/webauthn/login/finish", body)
		if err != nil {
			refuseUnavailable(w, err)
			return
		}
		// Without a clear answer the person gets an error: a page that believes
		// in a confirmation would ask for the passkey again and again.
		switch code := repeated.field("code"); {
		case code == "invalid_webauthn_session":
			user := g.signedIn(r)
			if user == "" {
				refuseUnavailable(w, errors.New("the confirmed session could not be read"))
				return
			}
			g.grant(reply, user, true, confirmLifetime)
		case code == "invalid_webauthn_response":
		case repeated.status == http.StatusTooManyRequests:
			repeated.write(w)
			return
		default:
			refuseUnavailable(w, fmt.Errorf("the confirmation could not be checked: status %d", repeated.status))
			return
		}
	}
	reply.write(w)
}

// openLink passes the exchange of a one-time link, or a sign-up, on and gives
// the browser its proof when the link may lead to a passkey. A homelab that
// lets people sign up without a link lets them add the passkey of the account
// they just created.
func (g *Guard) openLink(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	body, token, ok := linkToken(body)
	if !ok {
		refuse(w, http.StatusBadRequest, "invalid_request_body", "The request body is not readable")
		return
	}
	signup := r.URL.Path == "/api/signup"
	allowed := token != "" && passkeylink.Allowed(g.root, token) || token == "" && signup
	reply, err := g.ask(r, body)
	if err != nil {
		refuseUnavailable(w, err)
		return
	}
	if allowed && reply.ok() {
		g.grant(reply, reply.field("id"), false, linkLifetime)
		if !signup { // A sign-up link may be meant for several people.
			passkeylink.Forget(g.root, token)
		}
	}
	reply.write(w)
}

// createLink passes the creation of a link in Pocket ID's administration on.
// In a browser it takes a passkey confirmation, and the link may then lead to
// a passkey. A link made with an API key or token only signs in. Pocket ID gets
// only the credential decided on here: a request with both could otherwise be
// confirmed with the one and made with the other.
func (g *Guard) createLink(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	user := g.signedIn(r)
	giveBack, confirmed := g.spend(r, user, true)
	switch {
	case confirmed:
		r.Header.Del("X-Api-Key")
		r.Header.Del("Authorization")
	case user != "":
		refuseUnconfirmed(w)
		return
	default:
		r.Header.Del("Cookie")
	}
	reply, err := g.ask(r, body)
	if err != nil {
		refuseUnavailable(w, err)
		return
	}
	if confirmed && !reply.ok() {
		giveBack()
	}
	if token := reply.field("token"); confirmed && reply.ok() && token != "" {
		if err := passkeylink.Allow(g.root, token); err != nil {
			refuseUnavailable(w, err)
			return
		}
	}
	reply.write(w)
}

// linkToken returns the token of a link and the body to pass on. It is written
// again from what was read here, so Pocket ID cannot read another token.
func linkToken(body []byte) ([]byte, string, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, "", false
	}
	token := ""
	for name, value := range fields {
		if !strings.EqualFold(name, "token") {
			continue
		}
		if name != "token" || json.Unmarshal(value, &token) != nil {
			return nil, "", false
		}
	}
	body, err := json.Marshal(fields)
	return body, token, err == nil
}

// holds reports whether the browser has any proof of user.
func (g *Guard) holds(r *http.Request, user string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, _, ok := g.held(r, user, false)
	return ok
}

// spend ends the proof of user the browser holds. giveBack undoes it.
func (g *Guard) spend(r *http.Request, user string, confirmed bool) (giveBack func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key, held, ok := g.held(r, user, confirmed)
	if !ok {
		return nil, false
	}
	delete(g.proofs, key)
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.proofs[key] = held
	}, true
}

func (g *Guard) held(r *http.Request, user string, confirmed bool) ([sha256.Size]byte, proof, bool) {
	for _, cookie := range r.CookiesNamed(proofCookie) {
		key := sha256.Sum256([]byte(cookie.Value))
		held, ok := g.proofs[key]
		if ok && user != "" && held.user == user && (held.confirmed || !confirmed) && time.Now().Before(held.expires) {
			return key, held, true
		}
	}
	return [sha256.Size]byte{}, proof{}, false
}

// grant adds a new proof of user to the answer.
func (g *Guard) grant(reply *answer, user string, confirmed bool, lifetime time.Duration) {
	if user == "" {
		return
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // Never fails (crypto/rand).
	value := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	g.mu.Lock()
	for key, held := range g.proofs {
		if !now.Before(held.expires) {
			delete(g.proofs, key)
		}
	}
	g.proofs[sha256.Sum256([]byte(value))] = proof{user: user, confirmed: confirmed, expires: now.Add(lifetime)}
	g.mu.Unlock()
	cookie := http.Cookie{
		Name: proofCookie, Value: value, Path: "/", MaxAge: int(lifetime.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}
	reply.header.Add("Set-Cookie", cookie.String())
}

// signedIn returns the account of the browser session, or nothing. It asks
// Pocket ID with the cookies alone: an API key or token is no session.
func (g *Guard) signedIn(r *http.Request) string {
	reply, err := g.session(r, "/api/users/me")
	if err != nil || !reply.ok() {
		return ""
	}
	return reply.field("id")
}

// passkeys counts the passkeys of the browser session's account.
func (g *Guard) passkeys(r *http.Request) (count int, signedIn bool) {
	reply, err := g.session(r, "/api/webauthn/credentials")
	var passkeys []json.RawMessage
	if err != nil || !reply.ok() || json.Unmarshal(reply.body, &passkeys) != nil {
		return 0, false
	}
	return len(passkeys), true
}

// session reads path of Pocket ID as the browser session of r.
func (g *Guard) session(r *http.Request, path string) (*answer, error) {
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, g.pocketID+path, nil)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Cookie", "User-Agent", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip"} {
		if values := r.Header.Values(name); len(values) != 0 {
			request.Header[name] = values
		}
	}
	return g.send(request)
}

// ask passes r with body on to Pocket ID.
func (g *Guard) ask(r *http.Request, body []byte) (*answer, error) {
	return g.forward(r, r.URL.RequestURI(), body)
}

// forward sends r with body to path of Pocket ID, with the forwarding headers
// the router wrote.
func (g *Guard) forward(r *http.Request, path string, body []byte) (*answer, error) {
	request, err := http.NewRequestWithContext(r.Context(), r.Method, g.pocketID+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header, request.Host = r.Header.Clone(), r.Host
	dropConnectionHeaders(request.Header)
	return g.send(request)
}

// answer is a complete answer of Pocket ID.
type answer struct {
	status int
	header http.Header
	body   []byte
}

func (g *Guard) send(request *http.Request) (*answer, error) {
	request.Header.Set("Accept-Encoding", "identity") // The guard reads the answer.
	response, err := g.transport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, errors.New("the answer is too long")
	}
	dropConnectionHeaders(response.Header)
	return &answer{status: response.StatusCode, header: response.Header, body: body}, nil
}

func (a *answer) ok() bool { return a.status >= 200 && a.status < 300 }

// field is a text field of the JSON answer, or nothing.
func (a *answer) field(name string) string {
	var fields map[string]json.RawMessage
	value := ""
	if json.Unmarshal(a.body, &fields) != nil || json.Unmarshal(fields[name], &value) != nil {
		return ""
	}
	return value
}

func (a *answer) write(w http.ResponseWriter) {
	for name, values := range a.header {
		w.Header()[name] = values
	}
	w.WriteHeader(a.status)
	_, _ = w.Write(a.body)
}

// dropConnectionHeaders removes what belongs to one connection.
func dropConnectionHeaders(header http.Header) {
	for _, names := range header.Values("Connection") {
		for _, name := range strings.Split(names, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Keep-Alive", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length"} {
		header.Del(name)
	}
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid_request_body", "The request body is not readable")
		return nil, false
	}
	return body, true
}

// refuseUnconfirmed is Pocket ID's own answer to a change that needs a
// confirmation: its pages ask for the passkey and repeat the request.
func refuseUnconfirmed(w http.ResponseWriter) {
	refuse(w, http.StatusForbidden, "sudo_required", "Confirm your identity with your passkey to continue")
}

func refuseUnavailable(w http.ResponseWriter, err error) {
	slog.Warn("the passkey guard could not complete a Pocket ID request", "error", err)
	refuse(w, http.StatusBadGateway, "internal_error", "Pocket ID did not answer")
}

// refuse answers like Pocket ID does (RFC 9457 with a code).
func refuse(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"title": http.StatusText(status), "status": status, "detail": detail, "code": code,
	})
}
