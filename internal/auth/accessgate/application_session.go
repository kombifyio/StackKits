package accessgate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/personlanguage"
)

// Files (Cloudreve) has no OIDC and keeps its session in the browser's storage
// for its own address. So a person the gate admitted would meet a second
// sign-in, for an account whose password the server made. The gate answers the
// page load with a page of its own instead: it asks the server for the
// application session of exactly this person, stores it where the application
// looks for it and loads the address again.

// ApplicationSessionPath answers that page, on the gate's own listener.
const ApplicationSessionPath = accessgatetable.ApplicationSessionPath

// Both cookies carry ApplicationSignInProof, so they end with the sign-in they
// were set for. The page's own lets the next load through; the other one lets
// the application's page use its interface.
const (
	applicationPageCookie    = "__Host-stackkit-application-page"
	applicationProofCookie   = "__Host-stackkit-application-sign-in"
	applicationPageLifetime  = 15 * time.Second
	applicationProofLifetime = 30 * 24 * time.Hour
)

// ApplicationSignInProof names the sign-in a request carries: the person the
// gate verified, or at home, where TinyAuth verifies next, its session cookie.
// It is "" for a request with neither.
func ApplicationSignInProof(subject string, header http.Header) string {
	material := "person\x00" + subject
	if subject == "" {
		var sessions []string
		for _, cookie := range (&http.Request{Header: header}).Cookies() {
			if strings.HasPrefix(strings.ToLower(cookie.Name), "tinyauth-session") {
				sessions = append(sessions, cookie.Name+"="+cookie.Value)
			}
		}
		if len(sessions) == 0 {
			return ""
		}
		slices.Sort(sessions)
		material = "home\x00" + strings.Join(sessions, "\x00")
	}
	sum := sha256.Sum256([]byte("stackkit-application-sign-in-v1\x00" + material))
	return hex.EncodeToString(sum[:])
}

// ApplicationServer picks the one server a kept account may be sent to from the
// answers for its name. It lies on a network the gate's server is attached to
// itself and has at most one address per IP version; two containers answering
// to one name are refused.
func ApplicationServer(answers []netip.Addr, attached []netip.Prefix) (netip.Addr, error) {
	var v4, v6 netip.Addr
	for _, answer := range answers {
		answer = answer.Unmap()
		if answer.IsLoopback() || answer.IsLinkLocalUnicast() || !slices.ContainsFunc(attached, func(network netip.Prefix) bool { return network.Contains(answer) }) {
			return netip.Addr{}, errors.New("the application's name leads out of the core network")
		}
		known := &v6
		if answer.Is4() {
			known = &v4
		}
		if known.IsValid() && *known != answer {
			return netip.Addr{}, errors.New("several containers answer to the application's name")
		}
		*known = answer
	}
	if v4.IsValid() {
		return v4, nil
	}
	if !v6.IsValid() {
		return netip.Addr{}, errors.New("the application's name has no address")
	}
	return v6, nil
}

// ApplicationSignInCookies are set once the person behind proof is established.
func ApplicationSignInCookies(proof string) []*http.Cookie {
	return []*http.Cookie{
		hostCookie(applicationPageCookie, proof, applicationPageLifetime),
		hostCookie(applicationProofCookie, proof, applicationProofLifetime),
	}
}

// applicationSignInScript stores a Cloudreve 4 session as Cloudreve's own page
// does after a sign-in. It keeps a session only when it knows that it belongs
// to the person the server names: the gate handed it to them, or it appeared
// after they were the last to pass this page. The session is out of the way
// before the page asks. Without an answer it stays away and the page asks
// again, so the application never starts for somebody the server did not name.
const applicationSignInScript = `(async function ask(){
const key='cloudreve_session',list='stackkit_people',last='stackkit_person';
try{
const raw=localStorage.getItem(key);
localStorage.removeItem(key);
const parse=text=>{try{return JSON.parse(text)}catch{return null}},read=name=>parse(localStorage.getItem(name));
const kept=parse(raw),people=read(list)||{},before=localStorage.getItem(last)||'';
const owner=id=>before&&(people[id]||before),current=kept?.sessions?.[kept.current];
const live=!!(current&&!current.signedOut&&Date.parse(current.token?.refresh_expires)>Date.now()+6e4);
const reply=await fetch('` + ApplicationSessionPath + `',{method:'POST',cache:'no-store',headers:{'Content-Type':'application/json'},body:JSON.stringify({before,person:owner(kept?.current),live,target:location.pathname+location.search}),signal:AbortSignal.timeout(9e3)});
if(!reply.ok)throw reply.status;
const answer=await reply.json(),person=answer.person||'';
if(answer.signIn){if(raw)localStorage.setItem(key,raw);location.replace(answer.signIn);return}
for(const each in kept?.sessions)if(owner(each))people[each]=owner(each);
const sessions=Object.fromEntries(Object.entries(kept?.sessions||{}).filter(([id])=>person&&owner(id)===person));
let id=kept?.current;
if(answer.session){id=answer.session.user.id;sessions[id]={...answer.session,settings:sessions[id]?.settings||{}}}
for(const each in sessions)people[each]=person;
if(sessions[id])localStorage.setItem(key,JSON.stringify({anonymousSettings:{},...kept,sessions,current:id}));
localStorage.setItem(list,JSON.stringify(people));
localStorage.setItem(last,person);
}catch(refused){setTimeout(refused>0?()=>location.reload():ask,2e3);return}
location.reload();
})()`

// applicationProgramPath reports a path that never answers with the
// application's own page: its interface, WebDAV, direct file links, the frame
// of its document viewer and the gate's service worker. Everything else, a
// share link too, starts the application in the browser.
func applicationProgramPath(path string) bool {
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/f/") || path == "/dav" || strings.HasPrefix(path, "/dav/") ||
		path == "/pdfviewer.html" || path == accessgatetable.ApplicationServiceWorkerPath
}

// writeApplicationSignIn answers, for an application whose session the gate
// hands out, an admitted page load of a browser that did not pass the gate's
// page with its present sign-in, and reports whether it did. An application
// page that is already running, or that the browser took from a cache or a
// service worker, may hold the session of whoever used the browser before. Its
// requests are refused until the browser passed the page.
func (g *Gate) writeApplicationSignIn(w http.ResponseWriter, header http.Header, decision Decision) bool {
	host, hostOK := canonicalHost(singleHeader(header, "X-Forwarded-Host"))
	path, pathOK := canonicalPath(singleHeader(header, "X-Forwarded-Uri"))
	if !hostOK || !pathOK || carriesProgramCredential(header) && header.Get("Sec-Fetch-Site") == "" {
		return false
	}
	route, found := g.table.Lookup(host, path)
	if !found || !route.ApplicationPageSignIn() {
		return false
	}
	proof := ApplicationSignInProof(decision.Headers.Get(HeaderSubject), header)
	passed := func(name string) bool {
		value, ok := singleCookie(header, name)
		return ok && proof != "" && value == proof
	}
	if strings.HasPrefix(path, "/api/") {
		scheme, _, _ := strings.Cut(header.Get(HeaderAuthorization), " ")
		if header.Get("Sec-Fetch-Site") != "same-origin" || !strings.EqualFold(scheme, "Bearer") || passed(applicationProofCookie) {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": "access_gate_denied", "reason_code": string(ReasonApplicationSignIn), "retryable": false,
			"user_guidance": "Load this page again.",
		})
		return true
	}
	method := strings.ToUpper(strings.TrimSpace(singleHeader(header, "X-Forwarded-Method")))
	if !isNavigation(header, method) || applicationProgramPath(path) || passed(applicationPageCookie) {
		return false
	}
	language := personlanguage.FromAccept(header.Get("Accept-Language"))
	text := denialPageTexts["wait"][language]
	// Only an answer that is no success reaches the browser through the router.
	return writePersonPage(w, http.StatusUnauthorized, denialPage{
		Language: language, Title: text.Title, Text: text.Text, Reason: string(ReasonApplicationSignIn),
		Script: template.JS(applicationSignInScript), //nolint:gosec // A constant of this package.
	})
}
