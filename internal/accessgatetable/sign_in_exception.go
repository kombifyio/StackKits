package accessgatetable

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"golang.org/x/text/unicode/norm"
)

// validateSignInExceptions admits excepted paths only on the address of an own
// application the Homelab sign-in protects. An address without that sign-in
// has nothing to except, and every catalog application keeps its own rules.
func (r Route) validateSignInExceptions() error {
	if r.SignInExceptions == nil {
		return nil
	}
	if !strings.HasPrefix(r.ID, "own-") || r.Path != "/" || r.ExactPath || r.Privilege != PrivilegeUser ||
		r.Authentication != AuthenticationHumanDevice || r.IngressAuth != IngressNative {
		return errors.New("sign-in exceptions exist only on the protected address of an own application")
	}
	return ownapplication.ValidateSignInExceptions(r.SignInExceptions)
}

// SignInExcepted reports whether the application signs callers of requestPath
// in itself. requestPath is the decoded path of the request. A prefix covers
// itself and everything below it, never a longer name (/api, not /apikeys). A
// path an application could resolve to a place outside the prefix, by a dot
// segment in any spelling, is not excepted: it takes the Homelab sign-in like
// every other path.
func (r Route) SignInExcepted(requestPath string) bool {
	if len(r.SignInExceptions) == 0 || !utf8.ValidString(requestPath) {
		return false
	}
	// Some servers fold compatibility characters (a full-width dot or slash)
	// before they resolve a path, so the folded spelling must stay below the
	// prefix as well.
	folded := norm.NFKC.String(requestPath)
	if ambiguousPath(requestPath) || ambiguousPath(folded) {
		return false
	}
	return slices.ContainsFunc(r.SignInExceptions, func(prefix string) bool {
		return ownapplication.CoversPath(prefix, requestPath) && ownapplication.CoversPath(prefix, folded)
	})
}

// ambiguousPath reports a control character, or a segment of dots alone once
// path parameters (..;x) and surrounding space are taken off.
func ambiguousPath(requestPath string) bool {
	if strings.ContainsFunc(requestPath, unicode.IsControl) {
		return true
	}
	segments := strings.FieldsFunc(requestPath, func(r rune) bool { return strings.ContainsRune(`/\⁄∕`, r) })
	return slices.ContainsFunc(segments, func(segment string) bool {
		name, _, _ := strings.Cut(segment, ";")
		name = strings.TrimSpace(name)
		return name != "" && strings.Trim(name, ".") == ""
	})
}
