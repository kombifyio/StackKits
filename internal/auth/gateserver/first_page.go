package gateserver

import (
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/identity"
)

// firstPages answers "/" of an application that would otherwise ask a person
// who has just signed in at the home to sign in once more
// (accessgatetable.FirstPageModule). The page opens the application's session
// and goes on to the application. Files has its own page
// (applicationSessions).
type firstPages struct {
	table         accessgate.Table
	gate          *accessgate.Gate
	lanCredential string
}

func (p firstPages) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", p.page)
}

const (
	mediaService = "media"
	mediaHome    = "/web/"
)

func (p firstPages) page(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	route, _ := p.table.Lookup(r.Host, "/")
	if route.Service != mediaService {
		http.NotFound(w, r)
		return
	}
	writeFirstPage(w, r, firstPage{Name: "Media", Home: mediaHome, Person: p.person(r), Framed: route.FrameEmbed})
}

// person is the Pocket ID subject behind the request. A LAN router replaced
// the identity headers with those of the gate and TinyAuth and proves itself
// with the Hub LAN credential. Any other caller could have written them, so
// its own gate session decides again.
func (p firstPages) person(r *http.Request) string {
	if identity.HomeRouterLANGated(r, p.lanCredential) {
		if subject := r.Header.Get(accessgate.HeaderSubject); subject != "" {
			return subject
		}
		return r.Header.Get("Remote-Sub")
	}
	call := r.Clone(r.Context())
	call.URL.Path = accessgate.PathRemote
	// The gate in front of this router has already answered: its own headers
	// are on the request, and Decide refuses a request that carries them. They
	// prove nothing here; the session cookie does.
	for _, name := range accessgate.ResponseHeaders {
		call.Header.Del(name)
	}
	decision := p.gate.Decide(r.Context(), accessgate.Request{
		Listener: accessgatetable.ListenerRemote, Method: http.MethodGet, Host: r.Host, URI: "/", Header: call.Header, HTTP: call,
	})
	if !decision.Allow {
		return ""
	}
	return decision.Headers.Get(accessgate.HeaderSubject)
}

// firstPage is what the page needs to know. Person is who signed in at the
// home, or "" where that is not known. Framed is an application the kombify app
// may show in a frame.
type firstPage struct {
	Name, Home, Person, Nonce string
	Framed                    bool
	Language, SignIn          string
}

func writeFirstPage(w http.ResponseWriter, r *http.Request, page firstPage) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		http.Redirect(w, r, page.Home, http.StatusFound)
		return
	}
	page.Nonce = base64.RawURLEncoding.EncodeToString(nonce)
	page.Language, page.SignIn = accessgate.FrameSignInButton(r.Header.Get("Accept-Language"))
	// The router adds no framing policy of its own to this page.
	ancestors := "frame-ancestors 'self'"
	if page.Framed {
		ancestors = accessgatetable.ApplicationEmbedFrameAncestors
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+page.Nonce+"'; style-src 'nonce-"+page.Nonce+"'; connect-src 'self'; base-uri 'none'; form-action 'none'; "+ancestors)
	_ = firstPageTemplate.Execute(w, page)
}

// firstPageTemplate does not trust a session the browser kept: after a restore
// or a new start of the application nobody may accept it any more. It asks
// Jellyfin whether the kept session is still good, and otherwise starts the passkey sign-in the owner
// setup configured (appsetup, provider "pocketid"). Jellyfin's session does not
// name the person of the home, so the page notes who opened Media last
// (localStorage "stackkit_media_person") and drops the session for anybody else.
var firstPageTemplate = template.Must(template.New("first-page").Parse(`<!doctype html>
<html lang="{{.Language}}">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<meta name="color-scheme" content="light dark">
<title>{{.Name}}</title>
<style nonce="{{.Nonce}}">body{margin:0;min-height:100vh;display:grid;place-items:center}button{padding:.65rem 1.1rem;border:0;border-radius:9px;background:#14655c;color:#fff;font:16px system-ui,sans-serif;cursor:pointer}</style>
<noscript><a href="{{.Home}}">{{.Name}}</a></noscript>
<script nonce="{{.Nonce}}">
const stored = key => { try { return JSON.parse(localStorage.getItem(key)) || {}; } catch { return {}; } };
// No sign-in page renders in a frame. There a window of this application signs
// in, and the frame takes that session over; only this origin can read it.
const signedInBeside = () => new Promise(done => {
  const button = document.createElement('button');
  let beside, wait;
  button.textContent = {{.SignIn}};
  button.onclick = () => {
    if (beside && !beside.closed) return beside.focus();
    clearInterval(wait);
    beside = window.open('/', '_blank');
    wait = setInterval(() => {
      if (!beside || beside.closed) return clearInterval(wait);
      try {
        const theirs = beside.localStorage.getItem('jellyfin_credentials');
        if (!beside.location.pathname.startsWith({{.Home}}) || !(JSON.parse(theirs).Servers || []).some(server => server.AccessToken)) return;
        localStorage.setItem('jellyfin_credentials', theirs);
        const device = beside.localStorage.getItem('_deviceId2');
        if (device) localStorage.setItem('_deviceId2', device);
        clearInterval(wait);
        beside.close();
        done();
      } catch {}
    }, 500);
  };
  document.body.append(button);
});
const media = async () => {
  const person = {{.Person}}, credentials = stored('jellyfin_credentials'), servers = credentials.Servers || [];
  if (person && localStorage.getItem('stackkit_media_person') !== person) {
    for (const server of servers) { delete server.AccessToken; delete server.UserId; }
    if (servers.length) localStorage.setItem('jellyfin_credentials', JSON.stringify(credentials));
    localStorage.setItem('stackkit_media_person', person);
  }
  const kept = servers.find(server => server.AccessToken);
  if (kept && (await fetch('/Users/Me', { headers: { Authorization: 'MediaBrowser Token="' + kept.AccessToken + '"' } })).ok) return;
  const providers = await (await fetch('/sso/OID/GetNames')).json();
  if (!providers.includes('pocketid')) return;
  if (window.top === window.self) return '/sso/OID/start/pocketid';
  await signedInBeside();
};
media().catch(() => {}).then(next => location.replace(next || {{.Home}}));
</script>
</html>
`))
