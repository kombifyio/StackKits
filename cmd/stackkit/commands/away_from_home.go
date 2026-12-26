package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"gopkg.in/yaml.v3"
)

// homeReachedFromOutside reports whether this workspace is a home with a way in
// from outside that opens its applications: one at its own registered
// kombify.me address, or one on its own domain whose Owner switched that way in
// on and whose connectors were started. The remote reach owner accepts both, so
// a remote-private route is never written for a home whose Apply would refuse
// it. A home on its own domain that runs a tunnel without that decision, as an
// earlier release started it, keeps its applications as they are.
func homeReachedFromOutside(wd, domain string) bool {
	return homeAtRegisteredAddress(wd, domain) || remotereach.Host{Workspace: wd}.Opens(domain)
}

// homeAtRegisteredAddress reports whether domain is the kombify.me address
// kombify Me registered for this home.
func homeAtRegisteredAddress(wd, domain string) bool {
	registration, err := mereach.LoadRegistration(wd)
	return err == nil && strings.EqualFold(strings.Trim(strings.TrimSpace(domain), "."), registration.Base+"."+stackspecintent.KombifyMeParentDomain)
}

// intentServedAwayFromHome gives an intent of this home its applications away
// from home (Service.ServeAwayFromHome), except those the Owner decided to keep
// at home. Nothing changes for a home nobody
// reaches from outside, a local-only home, one that has them already and a
// joined server, which runs exactly the plan its Home admitted. An intent it
// cannot read stays as it is: the command that uses it reports what is wrong,
// and opening the applications never stops an update.
func intentServedAwayFromHome(service *architecturev2.Service, wd string, raw []byte) ([]byte, bool) {
	var intent struct {
		Network struct {
			Domain struct {
				Base string `yaml:"base"`
			} `yaml:"domain"`
		} `yaml:"network"`
	}
	if yaml.Unmarshal(raw, &intent) != nil || !homeReachedFromOutside(wd, intent.Network.Domain.Base) || architectureV2WorkspaceIsMember(wd) {
		return raw, false
	}
	if service == nil {
		var err error
		if service, err = architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version)); err != nil {
			return raw, false
		}
	}
	keptHome, err := identity.PoliciesKeptHome(wd)
	if err != nil {
		return raw, false
	}
	served, changed, err := service.ServeAwayFromHome(raw, keptHome...)
	if err != nil || !changed {
		return raw, false
	}
	return served.CanonicalStackSpec, true
}

// servedAwayFrom reports whether after is what Apply made of before when it
// opened the applications away from home, with nothing else changed.
func servedAwayFrom(wd string, before, after []byte) bool {
	served, changed := intentServedAwayFromHome(nil, wd, before)
	return changed && bytes.Equal(served, after)
}

// storeIntentServedAwayFromHome replaces the stored intent with the one the
// generated plan was resolved from. The caller holds the lifecycle mutation.
func storeIntentServedAwayFromHome(wd string, before, after []byte) error {
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	if err := stackspecintent.ReplaceHeld(wd, specPath, before, after); err != nil {
		return fmt.Errorf("store the homelab setup that serves its applications away from home: %w", err)
	}
	noteHomeOpened(wd, before, after)
	if err := localowner.NoteDomainChangeServed(wd, before, after); err != nil {
		printWarning("Giving up the change of the address would keep the setup as it is now: %v", err)
	}
	return nil
}

// homeReach is what a StackSpec says about where its applications answer.
type homeReach struct {
	Capabilities struct {
		Enable []string `yaml:"enable"`
	} `yaml:"capabilities"`
	Access map[string]struct {
		Exposure string `yaml:"exposure"`
	} `yaml:"access"`
	Routes map[string]struct {
		ModuleRef       string `yaml:"moduleRef"`
		ServiceRef      string `yaml:"serviceRef"`
		AccessPolicyRef string `yaml:"accessPolicyRef"`
		Host            string `yaml:"host"`
		Exposure        string `yaml:"exposure"`
	} `yaml:"routes"`
	Workloads map[string]struct {
		Placement any `yaml:"placement"`
	} `yaml:"workloads"`
}

func readHomeReach(spec []byte) (homeReach, error) {
	var reach homeReach
	err := yaml.Unmarshal(spec, &reach)
	return reach, err
}

// opened reports whether the applications of this setup were opened away from
// home already. From then on the setup itself says which ones stay at home.
func (r homeReach) opened() bool {
	return slices.Contains(r.Capabilities.Enable, architecturev2.PrivateRemoteAccessCapability)
}

// noteHomeOpened has the Hub tell the people of this home, after the next
// Apply, when after opens an application that before kept at home.
func noteHomeOpened(wd string, before, after []byte) {
	from, fromErr := readHomeReach(before)
	to, toErr := readHomeReach(after)
	if fromErr != nil || toErr != nil || from.opened() || !to.opened() {
		return
	}
	for ref, route := range from.Routes {
		if route.Exposure == "local" && to.Routes[ref].Exposure == "remote-private" {
			if err := identity.NoteHomeOpened(wd); err != nil {
				printWarning("The Hub cannot tell that the applications now open away from home too: %v", err)
			}
			return
		}
	}
}

// policiesClosedBy are the access policies a candidate narrows to the home
// network on a home whose applications were not opened yet: the Owner decided
// it. The setup cannot tell that from what every earlier setup said, so it is
// recorded beside it.
func policiesClosedBy(current, candidate []byte) ([]string, error) {
	from, err := readHomeReach(current)
	if err != nil {
		return nil, fmt.Errorf("read the current setup: %w", err)
	}
	to, err := readHomeReach(candidate)
	if err != nil {
		return nil, fmt.Errorf("read the candidate setup: %w", err)
	}
	var closed []string
	if from.opened() {
		return nil, nil
	}
	for ref, policy := range to.Access {
		if held, stored := from.Access[ref]; stored && held.Exposure != "local-only" && policy.Exposure == "local-only" {
			closed = append(closed, ref)
		}
	}
	return closed, nil
}

// candidateServedAwayFromHome gives a candidate that replaces the current
// setup its applications away from home. What somebody set back to the home
// network on this server stays there: whoever built the candidate may not know.
func candidateServedAwayFromHome(service *architecturev2.Service, wd string, current, candidate []byte) ([]byte, error) {
	served, _ := intentServedAwayFromHome(service, wd, candidate)
	from, err := readHomeReach(current)
	if err != nil {
		return nil, fmt.Errorf("read the current setup: %w", err)
	}
	to, err := readHomeReach(served)
	if err != nil {
		return nil, fmt.Errorf("read the candidate setup: %w", err)
	}
	if !from.opened() {
		return served, nil
	}
	var home []string
	for ref, route := range from.Routes {
		next, exists := to.Routes[ref]
		if !exists || route.Exposure != "local" || next.Exposure != "remote-private" ||
			!reflect.DeepEqual(from.Workloads[route.ServiceRef], to.Workloads[next.ServiceRef]) {
			continue
		}
		if next.Exposure = route.Exposure; next == route {
			home = append(home, ref)
		}
	}
	if len(home) == 0 {
		return served, nil
	}
	var document map[string]any
	if err := yaml.Unmarshal(served, &document); err != nil {
		return nil, fmt.Errorf("read the candidate setup: %w", err)
	}
	routes, _ := document["routes"].(map[string]any)
	for _, ref := range home {
		route, _ := routes[ref].(map[string]any)
		route["exposure"] = "local"
	}
	return json.Marshal(document)
}

// planServesAwayFromHome reports whether the plan has the remote reach of a
// home, through which its applications answer away from home.
func planServesAwayFromHome(canonicalPlan []byte) bool {
	var plan struct {
		Capabilities []struct {
			ID string `json:"id"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(canonicalPlan, &plan) != nil {
		return false
	}
	for _, capability := range plan.Capabilities {
		if capability.ID == architecturev2.PrivateRemoteAccessCapability {
			return true
		}
	}
	return false
}
