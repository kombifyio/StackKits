package resolvedplan

import "fmt"

type siteView struct {
	id     string
	kind   string
	object map[string]any
}

type nodeView struct {
	id             string
	siteRef        string
	roles          []string
	enabled        bool
	object         map[string]any
	siteKind       string
	inventoryFacts map[string]any
	runtimeDaemons map[string]runtimeDaemonFact
}

type runtimeDaemonFact struct {
	instanceRef string
	engine      string
	socketPath  string
}

func populateSpecSites(profile *profileView, view *specView, siteObjects []map[string]any) error {
	for i, object := range siteObjects {
		path := fmt.Sprintf("spec.sites[%d]", i)
		id, err := stringField(object, path, "id")
		if err != nil {
			return err
		}
		kind, err := stringField(object, path, "kind")
		if err != nil {
			return err
		}
		if _, exists := view.siteByID[id]; exists {
			return fail(ErrInvalidInput, path+".id", "duplicate site %q", id)
		}
		if !contains(profile.allowedSiteKinds, kind) {
			return fail(ErrProfileMismatch, path+".kind", "site kind %q is not allowed by %s", kind, profile.slug)
		}
		site := siteView{id: id, kind: kind, object: object}
		view.sites = append(view.sites, site)
		view.siteByID[id] = site
		view.siteKinds[kind] = struct{}{}
	}
	for _, required := range profile.requiredSiteKinds {
		if _, exists := view.siteKinds[required]; !exists {
			return fail(ErrProfileMismatch, "spec.sites", "profile requires a %q site", required)
		}
	}
	return nil
}

func populateSpecNodes(view *specView, nodeObjects []map[string]any) error {
	for i, object := range nodeObjects {
		path := fmt.Sprintf("spec.nodes[%d]", i)
		id, err := stringField(object, path, "id")
		if err != nil {
			return err
		}
		if _, exists := view.nodeByID[id]; exists {
			return fail(ErrInvalidInput, path+".id", "duplicate node %q", id)
		}
		siteRef, err := stringField(object, path, "siteRef")
		if err != nil {
			return err
		}
		site, exists := view.siteByID[siteRef]
		if !exists {
			return fail(ErrProfileMismatch, path+".siteRef", "unknown site %q", siteRef)
		}
		roles, err := stringListField(object, path, "roles", true)
		if err != nil {
			return err
		}
		enabled, err := boolFieldDefault(object, path, "enabled", true)
		if err != nil {
			return err
		}
		node := nodeView{
			id: id, siteRef: siteRef, roles: roles, enabled: enabled, object: object, siteKind: site.kind,
			inventoryFacts: make(map[string]any),
			runtimeDaemons: make(map[string]runtimeDaemonFact),
		}
		view.nodes = append(view.nodes, node)
		view.nodeByID[id] = node
	}
	return nil
}

func parseControlPlane(profile *profileView, spec map[string]any, view *specView) error {
	controlPlane, err := objectField(spec, "spec", "controlPlane")
	if err != nil {
		return err
	}
	mode, err := stringField(controlPlane, "spec.controlPlane", "mode")
	if err != nil {
		return err
	}
	if !contains(profile.allowedModes, mode) {
		return fail(ErrProfileMismatch, "spec.controlPlane.mode", "%q is not allowed by %s", mode, profile.slug)
	}
	authority, err := stringField(controlPlane, "spec.controlPlane", "authoritySiteRef")
	if err != nil {
		return err
	}
	authoritySite, exists := view.siteByID[authority]
	if !exists || !contains(profile.allowedAuthorityKinds, authoritySite.kind) {
		return fail(ErrProfileMismatch, "spec.controlPlane.authoritySiteRef", "site %q is not an allowed authority", authority)
	}
	members, err := stringListField(controlPlane, "spec.controlPlane", "members", true)
	if err != nil {
		return err
	}
	for i, member := range members {
		node, exists := view.nodeByID[member]
		if !exists || !node.enabled || !contains(node.roles, "controller") {
			return fail(ErrProfileMismatch, fmt.Sprintf("spec.controlPlane.members[%d]", i), "%q is not an enabled controller", member)
		}
		if profile.controlMemberSiteScope == "authority-site" && node.siteRef != authority {
			return fail(ErrProfileMismatch, fmt.Sprintf("spec.controlPlane.members[%d]", i), "%q belongs to site %q; %s requires every control-plane member at authority site %q", member, node.siteRef, profile.slug, authority)
		}
	}
	view.controlPlane = controlPlane
	view.authoritySiteRef = authority
	view.controlMode = mode
	return nil
}

func validateInventory(view *specView, inventory map[string]any) error {
	nodes, err := objectField(inventory, "inventory", "nodes")
	if err != nil {
		return err
	}
	for id, rawFacts := range nodes {
		node, exists := view.nodeByID[id]
		if !exists {
			return fail(ErrProfileMismatch, "inventory.nodes."+id, "inventory contains a node absent from the spec")
		}
		facts, err := asObject(rawFacts, "inventory.nodes."+id)
		if err != nil {
			return err
		}
		for key, value := range facts {
			node.inventoryFacts[key] = value
		}
		observed, ok, err := optionalStringField(facts, "inventory.nodes."+id, "observedSiteKind")
		if err != nil {
			return err
		}
		if ok && observed != node.siteKind {
			return fail(ErrProfileMismatch, "inventory.nodes."+id+".observedSiteKind", "observed %q but spec binds node to %q", observed, node.siteKind)
		}
		runtimeDaemons, exists, err := optionalObjectField(facts, "inventory.nodes."+id, "runtimeDaemons")
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		for daemonRef, rawDaemon := range runtimeDaemons {
			daemonPath := "inventory.nodes." + id + ".runtimeDaemons." + daemonRef
			daemon, err := asObject(rawDaemon, daemonPath)
			if err != nil {
				return err
			}
			instanceRef, err := stringField(daemon, daemonPath, "instanceRef")
			if err != nil {
				return err
			}
			engine, err := stringField(daemon, daemonPath, "engine")
			if err != nil {
				return err
			}
			socketPath, err := stringField(daemon, daemonPath, "socketPath")
			if err != nil {
				return err
			}
			if err := validateUnixSocketPath(socketPath, daemonPath+".socketPath", ErrInvalidInput); err != nil {
				return err
			}
			node.runtimeDaemons[daemonRef] = runtimeDaemonFact{instanceRef: instanceRef, engine: engine, socketPath: socketPath}
		}
	}
	return nil
}
