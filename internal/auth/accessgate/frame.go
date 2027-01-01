package accessgate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/personlanguage"
)

// A kombify page shows an application of the homelab in a frame. There the
// browser sends none of the gate's Lax session cookies, and no sign-in page
// renders in a frame. So the gate answers the frame with a page of its own: its
// button opens this application's address in a window, where the person's normal
// session of the homelab applies, and one confirmation there grants the frame a
// session of its own. That cookie is partitioned to the kombify page around the
// frame, reaches this host only and is honoured only for the application's own
// requests and for loading it into a frame.
//
// The grant belongs to the browser that asked for it. The window has to be
// opened by a page of the application itself, and it comes from the same
// address and browser as the frame, so nobody gets a frame of their own
// confirmed by sending a person a link.
const (
	// FrameOpenPath is the window a person confirms the frame in.
	FrameOpenPath = "/.well-known/stackkit/frame/open"
	// FrameClaimPath is where the frame picks its session up.
	FrameClaimPath = "/.well-known/stackkit/frame/claim"

	// FrameSessionCookie is the session of a framed page.
	FrameSessionCookie = "__Host-stackkit-frame"
	// FramePairCookie holds the frame's secret until the window confirmed it.
	FramePairCookie = "__Host-stackkit-frame-pair"
	// FrameOpenCookie remembers, across the Hub sign-in, that the application's
	// own page opened the window.
	FrameOpenCookie = "__Host-stackkit-frame-open"

	framePairingLifetime = 5 * time.Minute
	framePairingLimit    = 256
	// A browser waits with a few frames at once; more replace its own.
	frameClientLimit = 8
	// The cookie outlives the session in it, so an expired frame is still known
	// as one and shows the sign-in again instead of a page no frame renders.
	frameCookieLifetime = 24 * time.Hour
)

// FrameSessions mints and verifies the session of a framed page
// (internal/identity).
type FrameSessions interface {
	IssueFrameSession(ctx context.Context, host string, principal Principal, home bool) (string, time.Duration, error)
	VerifyFrameSession(ctx context.Context, host string, request *http.Request) (Principal, error)
}

type framePairing struct {
	// client is the browser the frame is in; network the address it counts
	// against, which a caller cannot vary the way it can its User-Agent.
	host, client, network string
	expires               time.Time
	approved              *Principal
}

// framePairings are the frames that wait for their window. They live in memory:
// a restart only makes a person press the button again.
type framePairings struct {
	mu     sync.Mutex
	byCode map[string]framePairing
}

func (p *framePairings) add(code string, pairing framePairing, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byCode == nil {
		p.byCode = map[string]framePairing{}
	}
	// waiting gives way before confirmed, and the caller's own before others.
	var waiting, confirmed, own oldestPairing
	owned := 0
	for known, each := range p.byCode {
		switch {
		case !now.Before(each.expires):
			delete(p.byCode, known)
		case each.approved != nil:
			confirmed.see(known, each.expires)
		default:
			waiting.see(known, each.expires)
			if each.network == pairing.network {
				owned++
				own.see(known, each.expires)
			}
		}
	}
	switch {
	case owned >= frameClientLimit:
		delete(p.byCode, own.code)
	case len(p.byCode) < framePairingLimit:
	case waiting.code != "":
		delete(p.byCode, waiting.code)
	default:
		delete(p.byCode, confirmed.code)
	}
	p.byCode[code] = pairing
}

type oldestPairing struct {
	code    string
	expires time.Time
}

func (o *oldestPairing) see(code string, expires time.Time) {
	if o.code == "" || expires.Before(o.expires) {
		o.code, o.expires = code, expires
	}
}

func (p *framePairings) get(code string, now time.Time) (framePairing, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pairing, ok := p.byCode[code]
	return pairing, ok && now.Before(pairing.expires)
}

func (p *framePairings) approve(code string, principal Principal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pairing, ok := p.byCode[code]; ok {
		pairing.approved = &principal
		p.byCode[code] = pairing
	}
}

// take removes an approved pairing, so one grant makes one session.
func (p *framePairings) take(code string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.byCode[code]
	delete(p.byCode, code)
	return ok
}

// frameNavigation reports the load of a page into a frame.
func frameNavigation(header http.Header, method string) bool {
	return method == http.MethodGet && header.Get("Sec-Fetch-Mode") == "navigate" && header.Get("Sec-Fetch-Dest") == "iframe"
}

// kombifyFrame reports a page load into a frame of another site, or of a frame
// that already holds one of the partitioned frame cookies.
func kombifyFrame(header http.Header, method string) bool {
	return frameNavigation(header, method) && (header.Get("Sec-Fetch-Site") == "cross-site" ||
		hasCookie(header, FrameSessionCookie) || hasCookie(header, FramePairCookie))
}

// frameRoute reports an address kombify may frame: one a person signs in to.
func frameRoute(route Route) bool {
	return route.FrameEmbed && route.Privilege == PrivilegeUser &&
		(route.Authentication == AuthenticationHuman || route.Authentication == AuthenticationHumanDevice)
}

// frameSession returns the principal of the request's frame session. The cookie
// is SameSite=None, so any page inside kombify could make the browser send it:
// only the application's own requests and the load into a frame count.
func (g *Gate) frameSession(ctx context.Context, route Route, host, method string, request Request) (Principal, bool) {
	if !frameRoute(route) || g.frames == nil || request.HTTP == nil || !hasCookie(request.Header, FrameSessionCookie) {
		return Principal{}, false
	}
	switch request.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
	case "":
		// A browser that sends no fetch metadata on a WebSocket names the
		// calling page in Origin.
		if origins := request.Header.Values("Origin"); len(origins) != 1 || origins[0] != "https://"+route.Host {
			return Principal{}, false
		}
	default:
		if !frameNavigation(request.Header, method) {
			return Principal{}, false
		}
	}
	principal, err := g.frames.VerifyFrameSession(ctx, host, request.HTTP)
	return principal, err == nil && principal.Subject != "" && principal.Device != ""
}

// hostTakesFrames reports a host with an application kombify may frame.
func (g *Gate) hostTakesFrames(host string, remote bool) (Route, bool) {
	if g.frames == nil {
		return Route{}, false
	}
	for _, route := range g.table.Routes {
		if route.Host == host && frameRoute(route) && route.BrowserSessionAllowed(route.Path) && (!remote || route.Exposure != ExposureLocalOnly) {
			return route, true
		}
	}
	return Route{}, false
}

// frameClient names the browser a pairing belongs to. The router writes the
// forwarding header from the connection; a Cloudflare edge names the visitor
// behind it in its own.
func frameClient(header http.Header) string {
	return header.Get("X-Forwarded-For") + "\x00" + header.Get("Cf-Connecting-Ip") + "\x00" + header.Get("User-Agent")
}

func frameCode(secret string) string {
	sum := sha256.Sum256([]byte("stackkit-frame-pairing-v1\x00" + secret))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// frameCookie is a "__Host-" cookie of a framed page: the browser sends it only
// to this host and only inside the same site around the frame.
func frameCookie(name, value string, lifetime time.Duration) *http.Cookie {
	cookie := hostCookie(name, value, lifetime)
	cookie.SameSite, cookie.Partitioned = http.SameSiteNoneMode, true
	return cookie
}

// framePage answers the load into a frame that carries no session yet.
func (g *Gate) framePage(request Request, route Route, host string, remote bool) Decision {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return deny(http.StatusUnauthorized, ReasonFrameSignIn)
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	code := frameCode(secret)
	g.pairings.add(code, framePairing{host: host, client: frameClient(request.Header), network: appHostClient(request.Header, remote), expires: g.now().Add(framePairingLifetime)}, g.now())
	language := personlanguage.FromAccept(request.Header.Get("Accept-Language"))
	text := framePageTexts["frame"][language]
	decision := deny(http.StatusUnauthorized, ReasonFrameSignIn)
	decision.Cookies = []*http.Cookie{frameCookie(FramePairCookie, secret, framePairingLifetime)}
	decision.Page = &denialPage{
		Language: language, Title: text.Title, Text: text.Text, Button: framePageButtons["frame"][language],
		Hub: FrameOpenPath + "?code=" + code, Target: "_blank", Framed: true, Script: frameClaimScript,
	}
	return decision
}

// frameClaimScript asks whether the window confirmed this frame and then loads
// the application into it.
const frameClaimScript = `(function ask(){setTimeout(async function(){
try{const answer=await fetch('` + FrameClaimPath + `',{cache:'no-store',redirect:'manual'});
if(answer.type==='opaqueredirect'||answer.status===410){location.reload();return}}catch(unreachable){}
ask()},1500)})()`

// frameEndpoint answers the two paths of a frame grant.
func (g *Gate) frameEndpoint(ctx context.Context, request Request, host, method, path string, remote bool) Decision {
	route, ok := g.hostTakesFrames(host, remote)
	if !ok {
		return deny(http.StatusForbidden, ReasonFrameRefused)
	}
	if path == FrameClaimPath {
		return g.frameClaim(ctx, request, host, method, remote)
	}
	if method != http.MethodGet && method != http.MethodPost {
		return deny(http.StatusForbidden, ReasonMethodNotAllowed)
	}
	_, rawQuery, _ := strings.Cut(request.URI, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil || len(query["code"]) != 1 || len(query["code"][0]) != 22 {
		return deny(http.StatusBadRequest, ReasonFrameRefused)
	}
	code := query["code"][0]
	marker, _ := singleCookie(request.Header, FrameOpenCookie)
	if marker != code && request.Header.Get("Sec-Fetch-Site") != "same-origin" {
		// Only the application's own page opens this window.
		return deny(http.StatusForbidden, ReasonFrameRefused)
	}
	language := personlanguage.FromAccept(request.Header.Get("Accept-Language"))
	page := func(status int, reason Reason, kind string) Decision {
		text := framePageTexts[kind][language]
		decision := deny(status, reason)
		decision.Page = &denialPage{Language: language, Title: text.Title, Text: text.Text}
		return decision
	}
	pairing, ok := g.pairings.get(code, g.now())
	if !ok || pairing.host != host || pairing.client != frameClient(request.Header) {
		return page(http.StatusForbidden, ReasonFrameRefused, "expired")
	}
	if method == http.MethodPost && marker != code {
		// The confirmation comes from the page that asked for it.
		return page(http.StatusForbidden, ReasonFrameRefused, "expired")
	}
	principal, ok := g.browserSession(ctx, host, request)
	if !ok {
		if method == http.MethodPost {
			return page(http.StatusForbidden, ReasonFrameRefused, "expired")
		}
		if hasCookie(request.Header, KombifySessionCookie) {
			// A kombify account sign-in has no device that could be revoked
			// with the frame's session; asking the Hub again would loop.
			return page(http.StatusForbidden, ReasonFrameRefused, "device")
		}
		decision := g.sendToHub(request, host, method, ReasonRemoteProofRequired)
		if decision.Redirect != "" {
			decision.Cookies = append(decision.Cookies, hostCookie(FrameOpenCookie, code, framePairingLifetime))
		}
		return decision
	}
	if admitted := g.admit(route, "/", principal, http.Header{}, false); !admitted.Allow {
		return admitted
	}
	if method == http.MethodGet {
		decision := page(http.StatusUnauthorized, ReasonFrameSignIn, "confirm")
		decision.Cookies = []*http.Cookie{hostCookie(FrameOpenCookie, code, framePairingLifetime)}
		decision.Page.Button = framePageButtons["confirm"][language]
		decision.Page.Confirm = FrameOpenPath + "?code=" + code
		return decision
	}
	g.pairings.approve(code, principal)
	slog.Info("frame session confirmed", "host", host, "device", principal.Device)
	decision := page(http.StatusUnauthorized, ReasonFrameSignIn, "done")
	decision.Cookies = []*http.Cookie{hostCookie(FrameOpenCookie, "", -1)}
	decision.Page.Script = "window.close()"
	return decision
}

// frameClaim hands a confirmed frame its session, once.
func (g *Gate) frameClaim(ctx context.Context, request Request, host, method string, remote bool) Decision {
	secret, ok := singleCookie(request.Header, FramePairCookie)
	if method != http.MethodGet || request.Header.Get("Sec-Fetch-Site") != "same-origin" || !ok {
		return deny(http.StatusForbidden, ReasonFrameRefused)
	}
	code := frameCode(secret)
	pairing, ok := g.pairings.get(code, g.now())
	if !ok || pairing.host != host {
		return deny(http.StatusGone, ReasonFrameRefused)
	}
	if pairing.approved == nil {
		return deny(http.StatusNotFound, ReasonFrameSignIn)
	}
	if !g.pairings.take(code) {
		return deny(http.StatusGone, ReasonFrameRefused)
	}
	value, lifetime, err := g.frames.IssueFrameSession(ctx, host, *pairing.approved, !remote)
	if err != nil || value == "" || lifetime <= 0 {
		return deny(http.StatusGone, ReasonFrameRefused)
	}
	return Decision{Status: http.StatusFound, Reason: ReasonBrowserSessionStarted, Redirect: "https://" + host + "/", Cookies: []*http.Cookie{
		frameCookie(FrameSessionCookie, value, frameCookieLifetime),
		frameCookie(FramePairCookie, "", -1),
	}}
}

// FrameSignInButton is the sign-in button of a framed page in the person's
// language.
func FrameSignInButton(acceptLanguage string) (language, label string) {
	code := personlanguage.FromAccept(acceptLanguage)
	return code, framePageButtons["frame"][code]
}

// framesAllowed is the policy of the one page of the gate a frame renders.
const framesAllowed = accessgatetable.ApplicationEmbedFrameAncestors
