package pocketid

import (
	"net/url"
	"strings"
)

// AccountPath is where PocketID sends the holder after redeeming the
// one-time code: the account settings, where the passkey is enrolled.
// AccountPath is PocketID's own account page, where a person adds passkeys.
const AccountPath = "/settings/account"

// ActivationURL is the link a new owner or household member follows to enroll
// a passkey. PocketID serves one-time codes at /lc/<code> (an alias for
// /login/alternative/code) and since v3 redeems them only when the holder presses
// Sign in; it has no /setup-account route, which would drop
// the token and land on /login.
func ActivationURL(origin, token string) string {
	return strings.TrimRight(origin, "/") + "/lc/" + url.PathEscape(token) +
		"?redirect=" + url.QueryEscape(AccountPath)
}

// WelcomePath is the guided first sign-in page on the Pocket ID host. The
// passkey guard serves it (internal/auth/passkeyguard).
const WelcomePath = "/welcome"

// WelcomeURL is the link a household member opens to save their passkey. The
// one-time code travels in the fragment, which no browser sends to a server,
// so no access log ever holds it.
func WelcomeURL(origin, token string) string {
	return strings.TrimRight(origin, "/") + WelcomePath + "#" + url.PathEscape(token)
}

// ActivationToken returns the one-time code of an exact ActivationURL link and
// reports whether the link has exactly that shape (no user info, fragment or
// extra query). Callers still check the scheme and host.
func ActivationToken(link *url.URL) (string, bool) {
	if link == nil || link.User != nil || link.Fragment != "" || link.RawFragment != "" {
		return "", false
	}
	token, found := strings.CutPrefix(link.Path, "/lc/")
	query := link.Query()
	if !found || token == "" || strings.Contains(token, "/") ||
		len(query) != 1 || len(query["redirect"]) != 1 || query.Get("redirect") != AccountPath {
		return "", false
	}
	return token, true
}
