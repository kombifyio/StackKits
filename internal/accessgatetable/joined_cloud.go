package accessgatetable

import (
	"errors"
	"fmt"
)

// JoinedCloudCoreModuleID is the joined Cloud core of a Modern Homelab: the
// remote Access Gate on the Cloud member, with Home as identity authority.
const JoinedCloudCoreModuleID = "stackkits-cloud-core-joined-runtime"

// ErrJoinedCloudRouteRefused marks a route the joined Cloud core cannot serve.
var ErrJoinedCloudRouteRefused = errors.New("the joined Cloud core serves only public human or human+device user routes before joined trust")

// JoinedCloudRouteRefusal is the one admission rule for routes bound to the
// joined Cloud core, shared by the plan compiler and the renderer. Until the
// member identity join installs joined trust the remote gate must answer no
// route with Allow. An anonymous, workload, agent or sign-in route, or an
// administration route opted in to remote access, is decided without a
// Homelab browser session, so it would be reachable before the join. A
// Modern Homelab's Cloud origins are public only. Admitted: a public user
// route a browser session opens (human or human+device), without a remote
// opt-in, identity administration or device proof endpoint.
func JoinedCloudRouteRefusal(route Route) error {
	if route.Exposure == ExposurePublic && route.Privilege == PrivilegeUser && route.BrowserSessionAllowed(route.Path) &&
		route.IdentityAdministration == "" && !route.AdministrationRemoteOptIn && !route.DeviceProofEndpoint && !route.OwnerRemoteOptIn {
		return nil
	}
	return fmt.Errorf("%w: route %q has exposure %q, authentication %q and privilege %q",
		ErrJoinedCloudRouteRefused, route.ID, route.Exposure, route.Authentication, route.Privilege)
}
