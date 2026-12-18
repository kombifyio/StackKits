package resolvedplan

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// Bind the selected core workload on the route's actual nodes. Site kind and
// ambient Docker networks are not authority for choosing a routing owner.
func bindDeliveryRouteCore(route map[string]any, workloads []any) error {
	nodes, err := stringListField(route, "deliveryRoute", "originNodeRefs", true)
	if err != nil {
		return err
	}
	sites, err := stringListField(route, "deliveryRoute", "originSiteRefs", true)
	if err != nil {
		return err
	}
	owner := ""
	for i, raw := range workloads {
		p := fmt.Sprintf("workloads[%d]", i)
		workload, err := asObject(raw, p)
		if err != nil {
			return err
		}
		id, _ := workload["id"].(string)
		if id != "basement-core" && id != "cloud-core" {
			continue
		}
		alternative, err := objectField(workload, p, "alternative")
		if err != nil {
			return err
		}
		module, err := stringField(alternative, p+".alternative", "moduleRef")
		if err != nil {
			return err
		}
		coreNodes, err := stringListField(workload, p, "nodeRefs", true)
		if err != nil {
			return err
		}
		coreSites, err := stringListField(workload, p, "siteRefs", true)
		if err != nil {
			return err
		}
		covers := len(nodes) > 0 && len(sites) > 0
		for _, node := range nodes {
			covers = covers && contains(coreNodes, node)
		}
		for _, site := range sites {
			covers = covers && contains(coreSites, site)
		}
		if !covers {
			continue
		}
		if owner != "" {
			return fmt.Errorf("delivery route has multiple selected core owners")
		}
		owner = module
	}
	if owner == accessgatetable.JoinedCloudCoreModuleID {
		if err := admitJoinedCloudRoute(route); err != nil {
			return err
		}
	}
	if owner != "" {
		route["coreModuleRef"] = owner
	}
	return nil
}

// admitJoinedCloudRoute applies the joined Cloud core's route admission at
// compile time, the rule its renderer applies to the gate table, so a plan
// with a route the joined core cannot serve before joined trust never
// compiles. The gate route is projected as the renderer projects it.
func admitJoinedCloudRoute(route map[string]any) error {
	id, _ := route["id"].(string)
	path := "resolvedPlan.network.routes[" + id + "]"
	access, err := objectField(route, path, "access")
	if err != nil {
		return err
	}
	gateRoute := accessgatetable.Route{ID: id, Path: "/"}
	if routePath, _ := route["path"].(string); routePath != "" {
		gateRoute.Path = routePath
	}
	gateRoute.Exposure, _ = access["policyExposure"].(string)
	gateRoute.Privilege, _ = access["privilege"].(string)
	gateRoute.Authentication, _ = access["authentication"].(string)
	optIn, _ := access["ownerRemoteOptIn"].(bool)
	if gateRoute.Privilege == accessgatetable.PrivilegeSignIn {
		gateRoute.AdministrationRemoteOptIn = optIn
	} else {
		gateRoute.OwnerRemoteOptIn = optIn
	}
	if refusal := accessgatetable.JoinedCloudRouteRefusal(gateRoute); refusal != nil {
		return &CompileError{Code: ErrProfileMismatch, Path: path + ".access", Message: refusal.Error(), cause: refusal}
	}
	return nil
}
