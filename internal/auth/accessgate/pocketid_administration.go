package accessgate

import "strings"

// isPocketIDAdministration classifies a request on the Pocket ID host as
// identity administration (user, group, client, configuration, key, claim,
// signup and audit management, and the admin pages) as opposed to the
// sign-in surface (passkey and one-time-code login, OIDC authorize and token,
// the signed-in person's own account, and the public assets the login and
// consent pages load). It is pinned to the Pocket ID API of the images the
// catalog pins. The path is the decoded request path; repeated slashes are
// collapsed first, so the classification only ever widens.
//
// Pocket ID v3.0.0 makes this rule exact instead of a route list: its router
// panics unless every route that requires an admin scope is registered below
// `AdminPathPrefix` (`"/api/admin/"`) and no other route is
// (pocket-id/pocket-id v3.0.0 backend/internal/authz/router.go). The name is
// misleading: the MCP endpoint lives below the prefix too (`/api/admin/mcp`),
// by design, so a proxy that keeps the admin API private also keeps the AI
// assistant surface private.
//
// Upstream moved every administration route there: `/api/admin/users`,
// `/api/admin/user-groups`, `/api/admin/clients` (the former
// `/api/oidc/clients`), `/api/admin/application-configuration`,
// `/api/admin/application-assets`, `/api/admin/custom-claims`,
// `/api/admin/audit-logs`, `/api/admin/signup-tokens`, `/api/admin/scim`,
// `/api/admin/apis` and `/api/admin/claim-mapping-policies`. What used to
// share `/api/users` and `/api/application-images` with administration is now
// either the caller's own account (`/api/users/me`, `/api/api-keys`,
// `/api/audit-logs`, `/api/sessions`, `/api/webauthn/*`) or a public read the
// sign-in and consent pages load (`/api/application-configuration`,
// `/api/application-assets/*`, `/api/clients/:id/logo`,
// `/api/users/:id/profile-picture.png`), so both stay on the sign-in surface.
func isPocketIDAdministration(method, path string) bool {
	path = collapseSlashes(path)
	switch {
	case under(path, "/settings/admin"):
		// The admin pages themselves, which call the routes below.
		return true
	case under(path, "/api/admin"):
		return true
	case under(path, "/api/signup/setup"):
		// First-admin setup is public at the API, so it carries no admin scope
		// and the prefix rule above does not cover it. Through the gate it takes
		// an Owner's device, which a home without an admin does not have.
		return true
	case under(path, "/api/membership-capabilities"):
		// The kombify membership CAS capability is written for the managed
		// provider only and reports its contract to StackKits, not to people.
		return true
	}
	return false
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func collapseSlashes(path string) string {
	for strings.Contains(path, "//") {
		path = strings.ReplaceAll(path, "//", "/")
	}
	return path
}
