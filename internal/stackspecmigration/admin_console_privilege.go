package stackspecmigration

import (
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/stackspecretired"
	"gopkg.in/yaml.v3"
)

// Admin-console privilege cutover (D-2026-12-16-06). Pre-change StackSpecs that
// enabled Marketplace (Coolify or Runtipi) or Dokploy carried initial access
// policies with privilege "user". Because user-tier services now default to
// remote-private while administration consoles require privilege "admin"
// (LAN-bound unless the Owner opts in), this bounded v2-to-v2 transform moves
// those three initial access policies from privilege "user" to "admin".
const (
	AdminConsolePolicyMigrationStatusMigrated       = "migrated"
	AdminConsolePolicyMigrationStatusAlreadyCurrent = "already-current"

	moduleRefMarketplaceCoolify = "stackkits-marketplace-coolify-runtime"
	moduleRefMarketplaceRuntipi = "stackkits-marketplace-runtipi-runtime"
	moduleRefDokployBootstrap   = "stackkits-dokploy-bootstrap-runtime"
)

// AdminConsolePolicyChange records one migrated route/policy pair.
type AdminConsolePolicyChange struct {
	RouteRef          string `json:"routeRef" yaml:"routeRef"`
	ModuleRef         string `json:"moduleRef" yaml:"moduleRef"`
	ServiceRef        string `json:"serviceRef" yaml:"serviceRef"`
	PolicyRef         string `json:"policyRef" yaml:"policyRef"`
	PreviousPrivilege string `json:"previousPrivilege" yaml:"previousPrivilege"`
	NewPrivilege      string `json:"newPrivilege" yaml:"newPrivilege"`
	ClonedPolicy      bool   `json:"clonedPolicy,omitempty" yaml:"clonedPolicy,omitempty"`
}

// AdminConsolePolicyMigration is the result of migrating pre-change
// Marketplace, Runtipi and Dokploy initial access policies to privilege admin.
type AdminConsolePolicyMigration struct {
	Status           string                     `json:"status"`
	MigratedPolicies []AdminConsolePolicyChange `json:"migratedPolicies"`
	Spec             map[string]any             `json:"-"`
}

func isAdminConsoleRoute(route map[string]any) bool {
	if route == nil {
		return false
	}
	moduleRef, _ := route["moduleRef"].(string)
	serviceRef, _ := route["serviceRef"].(string)
	switch strings.TrimSpace(moduleRef) {
	case moduleRefMarketplaceCoolify, moduleRefMarketplaceRuntipi, moduleRefDokployBootstrap:
		return true
	}
	switch strings.TrimSpace(serviceRef) {
	case "marketplace", "dokploy":
		return true
	}
	return false
}

// MigrateAdminConsolePolicies moves pre-change Marketplace (Coolify), Runtipi
// and Dokploy route access policies from privilege "user" to "admin",
// preserving #AccessPolicyV2 and compiler invariants (human+device or agent
// authentication, ownerStepUpRequired: true, and LAN-bound local-only exposure
// on home servers unless ownerRemoteOptIn is already true; Cloud Kit keeps its
// public exposure with ownerRemoteOptIn: true because it has no LAN listener).
func MigrateAdminConsolePolicies(raw []byte) (AdminConsolePolicyMigration, error) {
	document, err := Read(raw)
	if err != nil {
		return AdminConsolePolicyMigration{}, err
	}
	if !document.Version.IsV2() {
		return AdminConsolePolicyMigration{}, fmt.Errorf("--admin-console-policies migrates a StackSpec v2 only; migrate a v1 StackSpec with `stackkit migrate --complete-with` first")
	}
	var spec map[string]any
	if err := yaml.Unmarshal(document.Raw, &spec); err != nil {
		return AdminConsolePolicyMigration{}, fmt.Errorf("decode StackSpec v2: %w", err)
	}
	spec, err = stackspecretired.JSONObject(spec)
	if err != nil {
		return AdminConsolePolicyMigration{}, err
	}
	routes, _ := spec["routes"].(map[string]any)
	access, _ := spec["access"].(map[string]any)
	if len(routes) == 0 || len(access) == 0 {
		return AdminConsolePolicyMigration{
			Status:           AdminConsolePolicyMigrationStatusAlreadyCurrent,
			MigratedPolicies: []AdminConsolePolicyChange{},
			Spec:             spec,
		}, nil
	}

	kitSlug := ""
	if kit, _ := spec["kit"].(map[string]any); kit != nil {
		kitSlug, _ = kit["slug"].(string)
	}
	isCloudKit := strings.EqualFold(strings.TrimSpace(kitSlug), string(KitProfileCloud))

	// Track policy references used by non-admin routes so we never widen or
	// tighten a shared user policy in place.
	nonAdminPolicyRefs := make(map[string]bool)
	routeIDs := make([]string, 0, len(routes))
	for routeID, rawRoute := range routes {
		routeIDs = append(routeIDs, routeID)
		route, _ := rawRoute.(map[string]any)
		if !isAdminConsoleRoute(route) {
			if ref, _ := route["accessPolicyRef"].(string); strings.TrimSpace(ref) != "" {
				nonAdminPolicyRefs[strings.TrimSpace(ref)] = true
			}
		}
	}
	sort.Strings(routeIDs)

	changes := []AdminConsolePolicyChange{}
	mutatedPolicies := make(map[string]bool)

	for _, routeID := range routeIDs {
		route, _ := routes[routeID].(map[string]any)
		if !isAdminConsoleRoute(route) {
			continue
		}
		policyRef, _ := route["accessPolicyRef"].(string)
		policyRef = strings.TrimSpace(policyRef)
		if policyRef == "" {
			continue
		}
		rawPolicy, exists := access[policyRef]
		if !exists {
			continue
		}
		policy, ok := rawPolicy.(map[string]any)
		if !ok {
			continue
		}
		prevPriv, _ := policy["privilege"].(string)
		prevPriv = strings.TrimSpace(prevPriv)
		if prevPriv == "" {
			prevPriv = "user"
		}
		if prevPriv != "user" {
			continue
		}

		serviceRef, _ := route["serviceRef"].(string)
		moduleRef, _ := route["moduleRef"].(string)
		targetRef := policyRef
		cloned := false
		if nonAdminPolicyRefs[policyRef] {
			cloned = true
			baseRef := strings.TrimSpace(serviceRef)
			if baseRef == "" {
				baseRef = policyRef
			}
			targetRef = uniquePolicyRef(access, baseRef+"-initial-access")
			policy = maps.Clone(policy)
			access[targetRef] = policy
			route["accessPolicyRef"] = targetRef
		}

		if !mutatedPolicies[targetRef] {
			upgradePolicyToAdmin(policy, route, isCloudKit)
			mutatedPolicies[targetRef] = true
		}

		changes = append(changes, AdminConsolePolicyChange{
			RouteRef:          routeID,
			ModuleRef:         strings.TrimSpace(moduleRef),
			ServiceRef:        strings.TrimSpace(serviceRef),
			PolicyRef:         targetRef,
			PreviousPrivilege: prevPriv,
			NewPrivilege:      "admin",
			ClonedPolicy:      cloned,
		})
	}

	status := AdminConsolePolicyMigrationStatusAlreadyCurrent
	if len(changes) > 0 {
		status = AdminConsolePolicyMigrationStatusMigrated
	}
	return AdminConsolePolicyMigration{
		Status:           status,
		MigratedPolicies: changes,
		Spec:             spec,
	}, nil
}

func upgradePolicyToAdmin(policy, route map[string]any, isCloudKit bool) {
	policy["privilege"] = "admin"
	auth, _ := policy["authentication"].(string)
	if strings.TrimSpace(auth) != "agent" {
		policy["authentication"] = "human+device"
		policy["enrolledDeviceRequired"] = true
	} else {
		policy["enrolledDeviceRequired"] = false
	}
	policy["ownerStepUpRequired"] = true
	delete(policy, "audience")
	delete(policy, "appAccessAway")
	delete(policy, "anonymousRateLimit")

	if isCloudKit {
		// Cloud Kit has no LAN listener; its Owner's choice of a cloud server
		// is the opt-in that reaches administration consoles remotely.
		policy["ownerRemoteOptIn"] = true
		if exp, _ := policy["exposure"].(string); strings.TrimSpace(exp) == "" || exp == "local-only" {
			policy["exposure"] = "public"
		}
		return
	}
	// On home kits (Basement Kit, Modern Homelab), administration consoles stay
	// LAN-bound unless the Owner already opted in explicitly.
	if policy["ownerRemoteOptIn"] != true {
		policy["exposure"] = "local-only"
		policy["ownerRemoteOptIn"] = false
		if routeExp, _ := route["exposure"].(string); routeExp == "remote-private" || routeExp == "public" {
			route["exposure"] = "local"
		}
	}
}

func uniquePolicyRef(access map[string]any, candidate string) string {
	if _, exists := access[candidate]; !exists {
		return candidate
	}
	for i := 2; ; i++ {
		next := fmt.Sprintf("%s-%d", candidate, i)
		if _, exists := access[next]; !exists {
			return next
		}
	}
}
