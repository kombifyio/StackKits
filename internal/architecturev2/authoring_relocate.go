package architecturev2

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// MaterializeApplicationRelocation rewrites placement of an exact selection
// onto one other node of the same StackSpec. The application stays in the
// shared intent: this is not MaterializeWorkloadRemovals and it does not go
// through configure, which refuses a node change. Settings, alternatives and
// secret references stay as they are. A cross-site move also moves that
// workload's data primary and aligns its route and access with the
// destination site kind. A module the compiler refuses on a cloud site is
// refused here, so relocation cannot author an intent Resolve will not admit.
func (s *Service) MaterializeApplicationRelocation(raw []byte, workloads []string, destinationNode string) (StackSpecValidation, error) {
	if len(workloads) == 0 {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "relocation requires one application or the selected members of one use case", nil)
	}
	current, err := s.ValidateStackSpec(raw)
	if err != nil {
		return StackSpecValidation{}, err
	}
	spec, err := resolvedplan.DecodeDocument[map[string]any](current.CanonicalStackSpec)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if spec["apiVersion"] != stackspecmigration.APIVersionV2Alpha2 {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "relocation requires native stackkit/v2alpha2 intent", nil)
	}
	site, node, err := useCaseChangePlacement(spec, strings.TrimSpace(destinationNode))
	if err != nil {
		return StackSpecValidation{}, err
	}
	definition := s.authority.definitions[current.KitProfile]
	policy, _ := definition["workloads"].(map[string]any)
	workloadMap := initialAuthoringObject(spec, "workloads")
	selected := map[string]bool{}
	var source string
	for _, rawID := range workloads {
		id := strings.TrimSpace(rawID)
		if id == "" || selected[id] {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "relocation selection contains an empty or duplicate workload", nil)
		}
		if nativeStringListContains(policy["required"], id) {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q is a required Foundation workload; relocation moves an optional application", id), nil)
		}
		rawEntry, exists := workloadMap[id]
		if !exists {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q is not selected; relocation does not add an application", id), nil)
		}
		entry, _ := rawEntry.(map[string]any)
		if enabled, declared := entry["enabled"].(bool); declared && !enabled {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q is explicitly disabled", id), nil)
		}
		from, err := relocationSourceNode(s.authority.catalog, spec, id, entry)
		if err != nil {
			return StackSpecValidation{}, err
		}
		if from == node {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q is already placed on %s", id, node), nil)
		}
		if _, err := requireEnabledNodeSite(spec, from); err != nil {
			return StackSpecValidation{}, err
		}
		if source == "" {
			source = from
		}
		if source != from {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "a relocation selection must share one source node", nil)
		}
		selected[id] = true
	}
	if err := refuseRelocationSplitPeers(s.authority.catalog, spec, workloadMap, source, selected); err != nil {
		return StackSpecValidation{}, err
	}
	sourceSite, err := requireEnabledNodeSite(spec, source)
	if err != nil {
		return StackSpecValidation{}, err
	}
	for _, id := range slices.Sorted(maps.Keys(selected)) {
		entry, _ := workloadMap[id].(map[string]any)
		placement, _ := entry["placement"].(map[string]any)
		if placement == nil {
			placement = map[string]any{}
			entry["placement"] = placement
		}
		placement["nodeRefs"] = []any{node}
		if sourceSite == site {
			continue
		}
		placement["siteRefs"] = []any{site}
		kind := initialSiteKind(spec, site)
		if err := relocateSiteAccess(s.authority.catalog, definition, spec, id, site, kind); err != nil {
			return StackSpecValidation{}, err
		}
		if err := relocateDataBinding(spec, id, site, kind); err != nil {
			return StackSpecValidation{}, err
		}
		relocateBridgeOrigin(spec, id, sourceSite, site)
	}
	return s.validateChangedIntent(spec)
}

// SpecUseCaseWorkloads returns the selected workloads of one catalog use case
// in desired intent, including companions. It does not resolve a plan.
func (s *Service) SpecUseCaseWorkloads(raw []byte, slug string) ([]string, error) {
	current, err := s.ValidateStackSpec(raw)
	if err != nil {
		return nil, err
	}
	spec, err := resolvedplan.DecodeDocument[map[string]any](current.CanonicalStackSpec)
	if err != nil {
		return nil, err
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, resolveError(ErrInvalidStackSpec, "relocation requires a use case", nil)
	}
	members := map[string]bool{}
	for _, contract := range s.authority.catalog.Workloads {
		if contract["useCaseRef"] != slug {
			continue
		}
		metadata, _ := contract["metadata"].(map[string]any)
		if id, _ := metadata["id"].(string); id != "" {
			members[id] = true
		}
	}
	workloads, _ := spec["workloads"].(map[string]any)
	selected := make([]string, 0, len(members))
	for id := range workloads {
		if members[id] {
			selected = append(selected, id)
		}
	}
	if len(selected) == 0 {
		return nil, resolveError(ErrInvalidStackSpec, fmt.Sprintf("use case %q has no selected catalog workloads", slug), nil)
	}
	sort.Strings(selected)
	return selected, nil
}

func pinnedNodeRefs(entry map[string]any) ([]string, error) {
	placement, _ := entry["placement"].(map[string]any)
	raw, _ := placement["nodeRefs"].([]any)
	refs := make([]string, 0, len(raw))
	for _, item := range raw {
		ref, ok := item.(string)
		if !ok || strings.TrimSpace(ref) == "" || ref != strings.TrimSpace(ref) {
			return nil, resolveError(ErrInvalidStackSpec, "placement.nodeRefs must be exact node ids", nil)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// workloadPlacementNodes lists the nodes a workload runs on: its pins, or for an
// unpinned workload every enabled node the compiler selects for it (site kind,
// placement.siteRefs, required roles; resolvedplan workloadPlacement).
func workloadPlacementNodes(catalog resolvedplan.Catalog, spec map[string]any, id string, entry map[string]any) ([]string, error) {
	pinned, err := pinnedNodeRefs(entry)
	if err != nil || len(pinned) != 0 {
		return pinned, err
	}
	var kinds []string
	for _, contract := range catalog.Workloads {
		if metadata, _ := contract["metadata"].(map[string]any); metadata["id"] == id {
			kinds = planStrings(contract["supportedSiteKinds"])
			break
		}
	}
	placement, _ := entry["placement"].(map[string]any)
	sites, roles := planStrings(placement["siteRefs"]), planStrings(placement["requiresRoles"])
	var selected []string
	for _, node := range enabledSpecNodes(spec) {
		site, _ := node["siteRef"].(string)
		if !slices.Contains(kinds, initialSiteKind(spec, site)) || (len(sites) != 0 && !slices.Contains(sites, site)) ||
			slices.ContainsFunc(roles, func(role string) bool { return !nativeStringListContains(node["roles"], role) }) {
			continue
		}
		if nodeID, _ := node["id"].(string); nodeID != "" {
			selected = append(selected, nodeID)
		}
	}
	return selected, nil
}

// relocationSourceNode is the one node an application runs on. init writes no
// pin, so an unpinned application counts as placed on the only enabled node of
// its only site. Any other unpinned placement is refused, not guessed.
func relocationSourceNode(catalog resolvedplan.Catalog, spec map[string]any, id string, entry map[string]any) (string, error) {
	pinned, err := pinnedNodeRefs(entry)
	if err != nil {
		return "", err
	}
	if len(pinned) == 1 {
		return pinned[0], nil
	}
	refused := resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q is not pinned to exactly one node and does not run on the only enabled node of one site; relocation does not guess its placement", id), nil)
	placement, _ := entry["placement"].(map[string]any)
	if len(pinned) != 0 || len(planStrings(placement["siteRefs"])) > 1 {
		return "", refused
	}
	nodes, err := workloadPlacementNodes(catalog, spec, id, entry)
	if err != nil {
		return "", err
	}
	if len(nodes) != 1 {
		return "", refused
	}
	site, err := requireEnabledNodeSite(spec, nodes[0])
	if err != nil {
		return "", err
	}
	onSite := 0
	for _, node := range enabledSpecNodes(spec) {
		if node["siteRef"] == site {
			onSite++
		}
	}
	if onSite != 1 {
		return "", refused
	}
	return nodes[0], nil
}

func enabledSpecNodes(spec map[string]any) []map[string]any {
	nodes, _ := spec["nodes"].([]any)
	enabledNodes := make([]map[string]any, 0, len(nodes))
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		if enabled, declared := node["enabled"].(bool); node == nil || declared && !enabled {
			continue
		}
		enabledNodes = append(enabledNodes, node)
	}
	return enabledNodes
}

func requireEnabledNodeSite(spec map[string]any, nodeID string) (string, error) {
	nodes, _ := spec["nodes"].([]any)
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		if node["id"] != nodeID {
			continue
		}
		if enabled, declared := node["enabled"].(bool); declared && !enabled {
			return "", resolveError(ErrInvalidStackSpec, fmt.Sprintf("node %q is disabled", nodeID), nil)
		}
		site, _ := node["siteRef"].(string)
		if site == "" {
			return "", resolveError(ErrInvalidStackSpec, fmt.Sprintf("node %q has no site", nodeID), nil)
		}
		return site, nil
	}
	return "", resolveError(ErrInvalidStackSpec, fmt.Sprintf("node %q is not in this StackSpec", nodeID), nil)
}

func refuseRelocationSplitPeers(catalog resolvedplan.Catalog, spec, workloads map[string]any, source string, selected map[string]bool) error {
	moduleOf := func(id string, entry map[string]any) string {
		alternative, _ := entry["alternative"].(string)
		return workloadAlternativeModule(catalog, id, alternative)
	}
	for _, id := range slices.Sorted(maps.Keys(workloads)) {
		raw := workloads[id]
		if selected[id] {
			continue
		}
		entry, _ := raw.(map[string]any)
		nodes, err := workloadPlacementNodes(catalog, spec, id, entry)
		if err != nil {
			return err
		}
		if !slices.Contains(nodes, source) {
			continue
		}
		other := moduleOf(id, entry)
		for _, chosen := range slices.Sorted(maps.Keys(selected)) {
			chosenEntry, _ := workloads[chosen].(map[string]any)
			chosenModule := moduleOf(chosen, chosenEntry)
			if slices.Contains(modulePeerWorkloads(catalog, other), chosen) || slices.Contains(modulePeerWorkloads(catalog, chosenModule), id) {
				return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q still shares a node network with %q; relocate the use case as a unit", id, chosen), nil)
			}
		}
	}
	return nil
}

// relocateSiteAccess applies the kit's access contract for the destination
// site kind. Home and cloud routes are not interchangeable: a cloud site
// refuses a home-shaped route, and a module that is not cloud-eligible is
// refused before any placement is returned.
func relocateSiteAccess(catalog resolvedplan.Catalog, definition, spec map[string]any, id, site, kind string) error {
	authoring, _ := definition["authoring"].(map[string]any)
	contract, _ := authoring["selectedWorkloadAccess"].(map[string]any)
	entry, _ := spec["workloads"].(map[string]any)[id].(map[string]any)
	alternative, _ := entry["alternative"].(string)
	moduleID := workloadAlternativeModule(catalog, id, alternative)
	if kind == "cloud" {
		cloudSite, _ := contract["cloudSite"].(map[string]any)
		if cloudSite == nil {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on cloud site %q: this kit declares no Cloud site for workloads", id, site), nil)
		}
		if reason := usecasecatalog.CloudIneligibility(catalogModule(catalog, moduleID)); reason != "" {
			return resolveError(ErrInvalidStackSpec, cloudIneligibleText(id, site, moduleID, reason), nil)
		}
		domain, _ := nestedString(spec, "network", "domain", "base")
		if isLocalOnlySpec(spec, domain) {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on a cloud site of a local-only homelab", id), nil)
		}
	}
	if contract == nil {
		return nil
	}
	effective := contract
	if kind == "cloud" {
		cloudSite, _ := contract["cloudSite"].(map[string]any)
		effective = cloudSiteAccessContract(contract, cloudSite)
	}
	routes, _ := spec["routes"].(map[string]any)
	var route map[string]any
	var routeKey string
	for _, key := range slices.Sorted(maps.Keys(routes)) {
		candidate, _ := routes[key].(map[string]any)
		if candidate["serviceRef"] == id {
			route = candidate
			routeKey = key
			break
		}
	}
	if route == nil {
		if kind == "cloud" {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on a cloud site: this kit gives it no route", id), nil)
		}
		return nil
	}
	policyRef, _ := route["accessPolicyRef"].(string)
	access, _ := spec["access"].(map[string]any)
	policy, _ := access[policyRef].(map[string]any)
	privilege, _ := policy["privilege"].(string)
	if privilege == "" {
		privilege = "user"
	}
	policies, _ := effective["accessPolicies"].(map[string]any)
	rawPolicy, ok := policies[privilege].(map[string]any)
	if !ok {
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q has no %s access policy for privilege %q", id, kind, privilege), nil)
	}
	next := maps.Clone(rawPolicy)
	if kind != "cloud" {
		domain, _ := nestedString(spec, "network", "domain", "base")
		if isLocalOnlySpec(spec, domain) && next["exposure"] == "remote-private" {
			next["exposure"] = "local-only"
			if next["privilege"] == "user" && next["authentication"] == "human+device" {
				next["authentication"] = "human"
				next["enrolledDeviceRequired"] = false
			}
		}
	}
	if access == nil {
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q route has no access policy", id), nil)
	}
	// Another route may share this policy. Replacing the shared object would
	// change that route. A relocated service gets its own policy ref instead.
	if accessPolicyShared(routes, routeKey, policyRef) {
		policyRef = freshAccessPolicyRef(access, id+"-relocated-access")
		route["accessPolicyRef"] = policyRef
	}
	access[policyRef] = next
	template, _ := effective["route"].(map[string]any)
	for key, value := range template {
		route[key] = value
	}
	if kind != "cloud" && route["exposure"] == "local" &&
		servesAwayFromHome(spec, moduleServiceEndpoint(catalogModule(catalog, moduleID), route["serviceRef"]), next) {
		route["exposure"] = "remote-private"
	}
	capabilities, _ := effective["enableCapabilities"].([]any)
	enable := make([]string, 0, len(capabilities))
	for _, raw := range capabilities {
		if capability, _ := raw.(string); capability != "" {
			enable = append(enable, capability)
		}
	}
	if len(enable) == 0 {
		return nil
	}
	return appendNestedStringList(spec, enable, "capabilities", "enable")
}

func relocateDataBinding(spec map[string]any, id, site, kind string) error {
	data, _ := spec["data"].(map[string]any)
	bindings, _ := data["bindings"].(map[string]any)
	raw, exists := bindings[id]
	if !exists {
		return nil
	}
	binding, _ := raw.(map[string]any)
	if binding == nil {
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("data binding %q is not an object", id), nil)
	}
	if kind == "cloud" {
		classes, _ := binding["classes"].([]any)
		if len(classes) == 0 {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q has no data classes to consent onto cloud site %s", id, site), nil)
		}
		next := cloudDataBinding(id, site, classes)
		for key, value := range binding {
			if _, replaced := next[key]; !replaced {
				next[key] = value
			}
		}
		bindings[id] = next
		return nil
	}
	binding["primarySiteRef"] = site
	binding["replicaSiteRefs"] = []any{}
	binding["cloudCopyAllowed"] = false
	delete(binding, "cloudCopyPolicy")
	return nil
}

// relocateBridgeOrigin keeps a bridge publication of a moved service sourced
// from the site the service now runs on. A publication whose edge is that
// same site is removed: it no longer describes a remote origin. Flows that
// named the old origin move with the service, and a flow that would start
// and end on one site is dropped. With no publication left, the explicit
// publication modules would be ungoverned.
func relocateBridgeOrigin(spec map[string]any, workload, from, to string) {
	bridge, _ := spec["bridge"].(map[string]any)
	if bridge == nil {
		return
	}
	raw, _ := bridge["publications"].([]any)
	kept := make([]any, 0, len(raw))
	for _, item := range raw {
		publication, _ := item.(map[string]any)
		if publication["serviceRef"] != workload {
			kept = append(kept, item)
			continue
		}
		if publication["sourceSiteRef"] == from {
			publication["sourceSiteRef"] = to
		}
		if publication["sourceSiteRef"] == publication["edgeSiteRef"] {
			continue
		}
		kept = append(kept, publication)
	}
	if len(raw) > 0 {
		bridge["publications"] = kept
	}
	relocateBridgeAllowedFlows(bridge, workload, from, to)
	if len(raw) > 0 && len(kept) == 0 {
		modules, _ := spec["modules"].(map[string]any)
		delete(modules, "stackkits-bridge-publication-runtime")
		delete(modules, "stackkits-bridge-origin-mtls-runtime")
	}
}

// relocateBridgeAllowedFlows rewrites the origin of flows for the moved
// service. A flow whose ends are then the same site is not a cross-site flow.
func relocateBridgeAllowedFlows(bridge map[string]any, workload, from, to string) {
	policy, _ := bridge["policy"].(map[string]any)
	raw, _ := policy["allowedFlows"].([]any)
	if len(raw) == 0 {
		return
	}
	kept := make([]any, 0, len(raw))
	for _, item := range raw {
		flow, _ := item.(map[string]any)
		if flow["serviceRef"] != workload {
			kept = append(kept, item)
			continue
		}
		if flow["toSiteRef"] == from {
			flow["toSiteRef"] = to
		}
		if flow["fromSiteRef"] == flow["toSiteRef"] {
			continue
		}
		kept = append(kept, flow)
	}
	policy["allowedFlows"] = kept
}

// accessPolicyShared reports that another route still names this policy.
func accessPolicyShared(routes map[string]any, routeKey, policyRef string) bool {
	if policyRef == "" {
		return false
	}
	for _, key := range slices.Sorted(maps.Keys(routes)) {
		if key == routeKey {
			continue
		}
		candidate, _ := routes[key].(map[string]any)
		if candidate["accessPolicyRef"] == policyRef {
			return true
		}
	}
	return false
}

// freshAccessPolicyRef allocates a policy name this intent does not already use.
func freshAccessPolicyRef(access map[string]any, base string) string {
	if _, exists := access[base]; !exists {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if _, exists := access[candidate]; !exists {
			return candidate
		}
	}
}

// cloudIneligibleText refuses a workload on a Cloud site and says why
// (usecasecatalog.CloudIneligibility).
func cloudIneligibleText(id, site, moduleID, reason string) string {
	text := fmt.Sprintf("workload %q cannot be placed on cloud site %q: module %q is not eligible for a cloud site", id, site, moduleID)
	if reason != "" {
		text += ": " + reason
	}
	return text
}
