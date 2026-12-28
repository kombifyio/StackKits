package stackblueprint

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
)

func shares(roles []string, sets [][]string) bool {
	return slices.ContainsFunc(sets, func(set []string) bool {
		count := 0
		for _, role := range set {
			count += boolOrder(slices.Contains(roles, role))
		}
		return count > 1
	})
}

func (c *compilation) separated(roles []string) bool {
	constraints := c.input.Blueprint.RoleConstraints
	return constraints != nil && shares(roles, constraints.Separation)
}

// permitted reports a role set the kit itself runs on one node, the home
// already runs, or the blueprint allows. Only the last needs confirmation.
func (c *compilation) permitted(roles []string) (allowed, confirm bool) {
	sets := seededRoleSets(c.input.Binding.Kit)
	if base, err := decodeObject(c.base); err == nil {
		for _, node := range list(base["nodes"]) {
			sets = append(sets, stringList(object(node)["roles"]))
		}
	}
	covers := func(set []string) bool { return subset(roles, set) }
	if slices.ContainsFunc(sets, covers) {
		return true, false
	}
	constraints := c.input.Blueprint.RoleConstraints
	return constraints != nil && slices.ContainsFunc(constraints.CoLocation, covers), true
}

// checkColocation decides every role set a node carries before anything is
// placed on it.
func (c *compilation) checkColocation() {
	for _, id := range slices.Sorted(maps.Keys(c.nodes)) {
		roles := uniqueSorted(c.nodes[id].Roles)
		if issue, bad := c.colocationIssue(id, roles, nil); bad {
			c.fail(issue)
		}
	}
}

func (c *compilation) colocationIssue(node string, roles []string, before []PatchOp) (Issue, bool) {
	names := strings.Join(roles, ", ")
	alternatives := []Repair{needs("separate_node", "/nodes")}
	for _, role := range roles {
		if role == "edge" || role == "storage" {
			alternatives = append([]Repair{omit("omit_role", "roles", role)}, alternatives...)
		}
	}
	if c.separated(roles) {
		return Issue{Code: "separation_required", Severity: SeverityBlocked, NodeRef: node,
			Message: fmt.Sprintf("the blueprint requires separate nodes for roles that node %s would share (%s)", node, names), Repairs: alternatives}, true
	}
	allowed, confirm := c.permitted(roles)
	if !allowed {
		return Issue{Code: "colocation_not_permitted", Severity: SeverityBlocked, NodeRef: node,
			Message: fmt.Sprintf("neither the blueprint nor the kit permits the roles %s on the one node %s", names, node), Repairs: alternatives}, true
	}
	if confirm && !c.input.Binding.confirms(node, roles) {
		accept := Repair{Kind: "confirm_colocation", Patch: append(slices.Clone(before), add("/coLocations/-", CoLocation{Node: node, Roles: roles, Confirmed: true}))}
		return Issue{Code: "colocation_unconfirmed", Severity: SeverityDecision, NodeRef: node,
			Message: fmt.Sprintf("the blueprint permits the roles %s on one node. Confirm it for node %s", names, node),
			Repairs: append([]Repair{accept}, alternatives...)}, true
	}
	return Issue{}, false
}

// place picks the one node that can hold a new application, or explains per
// choice why none can.
func (c *compilation) place(choice *Choice) {
	if !choice.retained() {
		return
	}
	if _, present := object(c.spec["workloads"])[choice.Workload]; present {
		return
	}
	workload := c.workload(*choice)
	candidates := slices.Sorted(maps.Keys(c.nodes))
	if wanted := c.input.Binding.Placements[choice.Workload]; wanted != "" {
		if _, known := c.nodes[wanted]; !known {
			choice.fail(Issue{Code: "placement_unknown", Severity: SeverityDecision, NodeRef: wanted,
				Message: "the binding places " + choice.Workload + " on a node it does not name", Repairs: c.placements(*choice, candidates)})
			return
		}
		candidates = []string{wanted}
	}
	needed := workload.neededRoles()
	carrying := slices.DeleteFunc(slices.Clone(candidates), func(id string) bool { return !subset(needed, c.nodes[id].Roles) })
	if len(carrying) == 0 {
		choice.fail(c.unboundRole(*choice, candidates, needed))
		return
	}
	local := slices.DeleteFunc(slices.Clone(carrying), func(id string) bool {
		return !slices.Contains(workload.SupportedSiteKinds, c.nodes[id].siteKind)
	})
	if len(local) == 0 {
		choice.fail(Issue{Code: "locality_unsupported", Severity: SeverityBlocked, NodeRef: carrying[0],
			Message: fmt.Sprintf("%s runs only on %s sites", choice.Workload, strings.Join(workload.SupportedSiteKinds, " or ")), Repairs: c.leaveOut(*choice)})
		return
	}
	fitting := slices.DeleteFunc(slices.Clone(local), func(id string) bool { return !c.selectorsAdmit(*choice, c.nodes[id]) })
	switch len(fitting) {
	case 0:
		choice.fail(Issue{Code: "separation_required", Severity: SeverityBlocked, NodeRef: local[0],
			Message: fmt.Sprintf("%s must run apart from the control plane or its site, and no bound node offers that", choice.Workload),
			Repairs: append(c.leaveOut(*choice), needs("separate_node", "/nodes"))})
	case 1:
		choice.NodeRef = fitting[0]
	default:
		choice.fail(Issue{Code: "placement_required", Severity: SeverityDecision,
			Message: fmt.Sprintf("%s fits several nodes: %s", choice.Workload, strings.Join(fitting, ", ")), Repairs: c.placements(*choice, fitting)})
	}
}

func (c *compilation) placements(choice Choice, nodes []string) []Repair {
	var repairs []Repair
	for _, id := range nodes {
		repairs = append(repairs, Repair{Kind: "place", Patch: []PatchOp{add("/placements/"+pointer(choice.Workload), id)}})
	}
	return repairs
}

func (c *compilation) unboundRole(choice Choice, nodes, needed []string) Issue {
	var first Issue
	for _, id := range nodes {
		node := c.nodes[id]
		if !c.selectorsAdmit(choice, node) || !slices.Contains(c.workload(choice).SupportedSiteKinds, node.siteKind) {
			continue
		}
		option := c.roleRepair(choice, node, needed)
		if option.Severity == SeverityDecision {
			return option
		}
		if first.Code == "" {
			first = option
		}
	}
	if first.Code != "" {
		return first
	}
	return Issue{Code: "role_unbound", Severity: SeverityBlocked, Message: "no eligible site for " + choice.Workload,
		Repairs: append(c.leaveOut(choice), needs("separate_node", "/nodes"))}
}

func (c *compilation) roleRepair(choice Choice, node specNode, needed []string) Issue {
	missing := slices.DeleteFunc(slices.Clone(needed), func(role string) bool { return slices.Contains(node.Roles, role) })
	issue := Issue{Code: "role_unbound", Severity: SeverityBlocked, NodeRef: node.ID,
		Message: fmt.Sprintf("%s needs a node with the role %s, and the binding names none", choice.Workload, strings.Join(missing, ", ")),
		Repairs: []Repair{}}
	roles := uniqueSorted(append(slices.Clone(node.Roles), missing...))
	bind := []PatchOp{add("/nodes/"+pointer(node.ID), BoundNode{Site: node.SiteRef, Roles: roles})}
	if blocker, bad := c.colocationIssue(node.ID, roles, bind); !bad {
		issue.Severity, issue.Repairs = SeverityDecision, []Repair{{Kind: "bind_role", Patch: bind}}
	} else if blocker.Severity == SeverityDecision {
		issue.Severity, issue.Repairs = SeverityDecision, blocker.Repairs[:1]
	}
	for _, role := range missing {
		issue.Repairs = append(issue.Repairs, omit("omit_role", "roles", role))
	}
	issue.Repairs = append(issue.Repairs, needs("separate_node", "/nodes"))
	return issue
}

func (c *compilation) selectorsAdmit(choice Choice, node specNode) bool {
	for _, module := range c.workload(choice).Alternatives[choice.Alternative].Modules {
		if module.AuthoritySite == "control-authority-site" && !node.home || module.AuthoritySite == "non-control-authority-sites" && node.home ||
			module.ControlPlaneMembers == "only" && !node.control || module.ControlPlaneMembers == "exclude" && node.control {
			return false
		}
	}
	return true
}

// checkSeparation keeps an application that owns a dedicated node alone.
func (c *compilation) checkSeparation() {
	occupants := map[string][]string{}
	for id, raw := range object(c.spec["workloads"]) {
		if nodes := stringList(object(object(raw)["placement"])["nodeRefs"]); len(nodes) == 1 {
			occupants[nodes[0]] = append(occupants[nodes[0]], id)
		}
	}
	for _, choice := range c.preview.Choices {
		if choice.retained() && choice.NodeRef != "" {
			occupants[choice.NodeRef] = append(occupants[choice.NodeRef], choice.Workload)
		}
	}
	for index := range c.preview.Choices {
		choice := &c.preview.Choices[index]
		if !choice.retained() || choice.NodeRef == "" || !c.workload(*choice).ExclusiveNode {
			continue
		}
		others := slices.DeleteFunc(uniqueSorted(occupants[choice.NodeRef]), func(id string) bool { return id == choice.Workload })
		if len(others) > 0 {
			choice.fail(Issue{Code: "separation_required", Severity: SeverityBlocked, NodeRef: choice.NodeRef,
				Message: fmt.Sprintf("%s needs a node of its own and shares %s with %s", choice.Workload, choice.NodeRef, strings.Join(others, ", ")),
				Repairs: append(c.leaveOut(*choice), needs("separate_node", "/nodes"))})
		}
	}
}

func runtimeComponents(module map[string]any) []map[string]any {
	var components []map[string]any
	for _, raw := range list(object(module["runtime"])["components"]) {
		components = append(components, object(raw))
	}
	return components
}

// alternativeModule is the module that carries an alternative's profiles.
func alternativeModule(choice Choice) string {
	targets, err := profileTargets(choice.Workload)
	if err == nil && targets[choice.Alternative] != "" {
		return targets[choice.Alternative]
	}
	return choice.modules[0]
}

func profileTargets(workload string) (map[string]string, error) {
	contract, err := architecturev2.EmbeddedCatalogWorkload(workload)
	if err != nil {
		return nil, err
	}
	targets := map[string]string{}
	for _, raw := range list(contract["alternatives"]) {
		alternative := object(raw)
		if ref := text(alternative["moduleRef"]); ref != "" {
			targets[text(alternative["id"])] = ref
		}
	}
	return targets, nil
}
