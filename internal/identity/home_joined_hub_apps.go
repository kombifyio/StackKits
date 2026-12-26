package identity

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/householdapps"
)

const (
	// homeJoinedHubAppsPath stores the joined Cloud core's browser application
	// routes derived from the applied plan so the Home Hub lists Cloud-placed
	// applications alongside Home applications without adding Cloud routes to
	// the Home Access Gate table.
	homeJoinedHubAppsPath     = ".stackkit/custody/home-verifier/joined-hub-apps.json"
	homeJoinedHubAppsMaxBytes = 64 << 10
)

type homeJoinedHubApp struct {
	Service string   `json:"service"`
	Host    string   `json:"host"`
	Path    string   `json:"path"`
	Groups  []string `json:"groups,omitempty"`
}

type appliedHomeJoinedAppsPlan struct {
	Workloads []appliedHomeJoinedAppsWorkload `json:"workloads"`
	Network   struct {
		Routes []appliedHomeJoinedAppsRoute `json:"routes"`
	} `json:"network"`
}

type appliedHomeJoinedAppsWorkload struct {
	ID          string   `json:"id"`
	SiteRefs    []string `json:"siteRefs"`
	NodeRefs    []string `json:"nodeRefs"`
	Alternative struct {
		ModuleRef string `json:"moduleRef"`
	} `json:"alternative"`
}

type appliedHomeJoinedAppsRoute struct {
	ID             string   `json:"id"`
	ServiceRef     string   `json:"serviceRef"`
	ModuleRef      string   `json:"moduleRef"`
	OriginSiteRefs []string `json:"originSiteRefs"`
	OriginNodeRefs []string `json:"originNodeRefs"`
	Host           string   `json:"host"`
	Path           string   `json:"path"`
	Access         struct {
		PolicyExposure string `json:"policyExposure"`
		Privilege      string `json:"privilege"`
		Authentication string `json:"authentication"`
	} `json:"access"`
}

// RecordHomeJoinedHubApps derives the browser-openable applications served by
// the joined Cloud core from the applied plan and stores them for the Home Hub.
// It runs on the host at Home Apply time.
func RecordHomeJoinedHubApps(root string) error {
	rawPlan, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if err != nil {
		return err
	}
	var plan appliedHomeJoinedAppsPlan
	if err := json.Unmarshal(rawPlan, &plan); err != nil {
		return err
	}
	apps := make([]homeJoinedHubApp, 0)
	for _, route := range plan.Network.Routes {
		if routeCoreOwner(route, plan.Workloads) != accessgatetable.JoinedCloudCoreModuleID {
			continue
		}
		if route.ModuleRef == accessgatetable.JoinedCloudCoreModuleID {
			continue
		}
		service := strings.TrimSpace(route.ServiceRef)
		host := strings.ToLower(strings.TrimSpace(route.Host))
		if service == "" || host == "" {
			continue
		}
		routePath := strings.TrimSpace(route.Path)
		if routePath == "" {
			routePath = "/"
		}
		gateRoute := accessgatetable.Route{
			ID:             route.ID,
			Host:           host,
			Path:           routePath,
			Exposure:       route.Access.PolicyExposure,
			Privilege:      route.Access.Privilege,
			Authentication: route.Access.Authentication,
		}
		if accessgatetable.JoinedCloudRouteRefusal(gateRoute) != nil {
			continue
		}
		apps = append(apps, homeJoinedHubApp{
			Service: service,
			Host:    host,
			Path:    routePath,
			Groups:  joinedCloudHubAppGroups(service),
		})
	}
	slices.SortFunc(apps, func(a, b homeJoinedHubApp) int {
		return cmp.Or(strings.Compare(a.Host, b.Host), strings.Compare(a.Path, b.Path), strings.Compare(a.Service, b.Service))
	})
	raw, err := json.Marshal(apps)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, homeJoinedHubAppsPath, raw, false)
}

// routeCoreOwner mirrors resolvedplan.bindDeliveryRouteCore: it finds the
// single selected core workload whose nodes and sites cover the route's origins.
func routeCoreOwner(route appliedHomeJoinedAppsRoute, workloads []appliedHomeJoinedAppsWorkload) string {
	if len(route.OriginNodeRefs) == 0 || len(route.OriginSiteRefs) == 0 {
		return ""
	}
	owner := ""
	for _, workload := range workloads {
		if workload.ID != "basement-core" && workload.ID != "cloud-core" {
			continue
		}
		covers := true
		for _, node := range route.OriginNodeRefs {
			if !slices.Contains(workload.NodeRefs, node) {
				covers = false
				break
			}
		}
		for _, site := range route.OriginSiteRefs {
			if !slices.Contains(workload.SiteRefs, site) {
				covers = false
				break
			}
		}
		if !covers {
			continue
		}
		if owner != "" {
			return ""
		}
		owner = workload.Alternative.ModuleRef
	}
	return owner
}

// joinedCloudHubAppGroups mirrors the user-tier group ceiling the joined Cloud
// Access Gate enforces (joined Cloud routes are always public user routes).
func joinedCloudHubAppGroups(service string) []string {
	if householdapps.IsGrantable(service) {
		return []string{"owners", "admins", householdapps.OpenGroup, householdapps.AppGroup(service)}
	}
	return []string{"owners", "admins", "household"}
}

func readHomeJoinedHubApps(root string) []homeJoinedHubApp {
	raw, err := readHomePrivate(root, homeJoinedHubAppsPath, homeJoinedHubAppsMaxBytes)
	if err != nil {
		return nil
	}
	var apps []homeJoinedHubApp
	if err := json.Unmarshal(raw, &apps); err != nil {
		return nil
	}
	return apps
}
