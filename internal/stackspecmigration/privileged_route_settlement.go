package stackspecmigration

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/stackspecretired"
)

// Settlement of a StackSpec v2 stored before the owner opt-in rule. Such a
// document can also hold settings a later release retired. They carry no
// decision for the owner, so a settlement replaces them together with the
// privileged policies; every other member stays exactly as it was stored.
const (
	cloudCoreStandaloneModule = "stackkits-cloud-core-standalone-runtime"
	previousSignInPrivilege   = "identity"
	signInPrivilege           = "sign-in"
)

// WithoutRetiredSettings returns a copy of spec with its retired settings
// replaced, and the replaced fields, sorted; see
// stackspecretired.WithoutRetiredSettings.
func WithoutRetiredSettings(spec map[string]any) (map[string]any, []string, error) {
	return stackspecretired.WithoutRetiredSettings(spec)
}

// MigrateSignInPolicies moves the access policies of the Cloud Kit's own
// sign-in routes (Pocket ID and TinyAuth) from privilege identity to sign-in,
// in place, and returns their names, sorted. Those services require sign-in
// since login and identity administration on the same host became separate
// privileges; the Access Gate still classifies that administration as
// identity.
//
// It never decides for the owner: a policy without ownerRemoteOptIn true stays
// refused as identity. A policy that also guards any other route, or that is
// not in the exact form identity requires, is left alone.
func MigrateSignInPolicies(spec map[string]any) []string {
	kit, _ := spec["kit"].(map[string]any)
	if kit["slug"] != string(KitProfileCloud) {
		return nil
	}
	guardsOnlySignIn := map[string]bool{}
	routes, _ := spec["routes"].(map[string]any)
	for _, raw := range routes {
		route, _ := raw.(map[string]any)
		ref, _ := route["accessPolicyRef"].(string)
		signIn := route["moduleRef"] == cloudCoreStandaloneModule && (route["serviceRef"] == "id" || route["serviceRef"] == "auth")
		previous, seen := guardsOnlySignIn[ref]
		guardsOnlySignIn[ref] = signIn && (previous || !seen)
	}
	var migrated []string
	access, _ := spec["access"].(map[string]any)
	for ref, raw := range access {
		policy, _ := raw.(map[string]any)
		if !guardsOnlySignIn[ref] || policy["privilege"] != previousSignInPrivilege || policy["ownerRemoteOptIn"] != true ||
			policy["authentication"] != "human+device" || policy["enrolledDeviceRequired"] != true || policy["ownerStepUpRequired"] != true {
			continue
		}
		policy["privilege"] = signInPrivilege
		policy["authentication"] = "human"
		policy["enrolledDeviceRequired"] = false
		policy["ownerStepUpRequired"] = false
		migrated = append(migrated, ref)
	}
	slices.Sort(migrated)
	return migrated
}
