package fleetmember

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// maxMemberRouteHosts bounds the hostnames Home derives for one member; it
// equals the identity join's hostname limit.
const maxMemberRouteHosts = 32

// MemberRouteHosts returns the sorted, unique, non-empty hosts of the plan's
// network routes whose origin nodes include nodeRef: the names Home's own
// compiled plan serves from that member. More than 32 is an error.
func MemberRouteHosts(plan resolvedplan.ResolvedPlan, nodeRef string) ([]string, error) {
	if !memberRefPattern.MatchString(nodeRef) {
		return nil, fmt.Errorf("member node reference %q is not one StackSpec node ID", nodeRef)
	}
	canonical, err := plan.MarshalCanonical()
	if err != nil {
		return nil, err
	}
	var view struct {
		Network struct {
			Routes []struct {
				Host           string   `json:"host"`
				OriginNodeRefs []string `json:"originNodeRefs"`
			} `json:"routes"`
		} `json:"network"`
	}
	if err := json.Unmarshal(canonical, &view); err != nil {
		return nil, fmt.Errorf("decode the plan's network routes: %w", err)
	}
	hosts := []string{}
	for _, route := range view.Network.Routes {
		if route.Host != "" && slices.Contains(route.OriginNodeRefs, nodeRef) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	if len(hosts) > maxMemberRouteHosts {
		return nil, errors.New("the plan routes more than 32 hostnames from this member")
	}
	slices.Sort(hosts)
	return hosts, nil
}
