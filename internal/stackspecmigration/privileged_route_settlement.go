package stackspecmigration

import (
	"fmt"
	"slices"
)

// Settlement of a StackSpec v2 stored before the owner opt-in rule. Such a
// document can also hold settings a later release retired. They carry no
// decision for the owner, so a settlement replaces them together with the
// privileged policies; every other member stays exactly as it was stored.
const (
	retiredLANStepDownField    = "lanStepDown"
	cloudCoreStandaloneModule  = "stackkits-cloud-core-standalone-runtime"
	previousSignInPrivilege    = "identity"
	signInPrivilege            = "sign-in"
	retiredApplicationDefault  = "install.platform.setupPolicy.applicationDefault"
	missingBootstrapLevelField = "install.bootstrapLevel"
)

// WithoutRetiredSettings returns a copy of spec without
// access.<policy>.lanStepDown and with install.bootstrapLevel in place of
// install.platform.setupPolicy.applicationDefault (the same mapping as
// MigrateBootstrapLevel), and the replaced fields, sorted. A retired setting
// whose stored value its own contract never allowed is refused.
func WithoutRetiredSettings(spec map[string]any) (map[string]any, []string, error) {
	current, err := jsonObject(spec)
	if err != nil {
		return nil, nil, err
	}
	var fields []string
	access, _ := current["access"].(map[string]any)
	for ref, raw := range access {
		policy, _ := raw.(map[string]any)
		value, stored := policy[retiredLANStepDownField]
		if !stored {
			continue
		}
		if _, valid := value.(bool); !valid {
			return nil, nil, fmt.Errorf("access.%s.%s must be a boolean", ref, retiredLANStepDownField)
		}
		delete(policy, retiredLANStepDownField)
		fields = append(fields, "access."+ref+"."+retiredLANStepDownField)
	}
	install, _ := current["install"].(map[string]any)
	platform, _ := install["platform"].(map[string]any)
	setupPolicy, _ := platform["setupPolicy"].(map[string]any)
	levelField := missingBootstrapLevelField
	if _, retired := setupPolicy["applicationDefault"]; retired {
		levelField = retiredApplicationDefault
	}
	migration, err := migrateBootstrapLevel(current)
	if err != nil {
		return nil, nil, err
	}
	if migration.Status == BootstrapLevelMigrationStatusMigrated {
		fields = append(fields, levelField)
	}
	slices.Sort(fields)
	return migration.Spec, fields, nil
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
