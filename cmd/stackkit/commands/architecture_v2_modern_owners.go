package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/federationcontrol"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
)

// architectureV2ModernSpecFacts reads the two facts the Modern node-local
// owners need from the StackSpec this Apply resolves its plan from: whether
// it is a Modern Homelab, and whether a route asks for remote-private
// exposure. Without a StackSpec the plan is not Modern: only callers that
// remove workloads open the authority without one. A StackSpec that is
// present but does not decode is an error.
func architectureV2ModernSpecFacts(raw []byte) (modern, remotePrivateRoute bool, err error) {
	if len(raw) == 0 {
		return false, false, nil
	}
	var spec struct {
		Kit struct {
			Slug string `yaml:"slug"`
		} `yaml:"kit"`
		Routes map[string]struct {
			Exposure string `yaml:"exposure"`
		} `yaml:"routes"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		return false, false, fmt.Errorf("read the kit and route exposures of the StackSpec: %w", err)
	}
	if spec.Kit.Slug != productkits.Modern {
		return false, false, nil
	}
	for _, route := range spec.Routes {
		if route.Exposure == "remote-private" {
			return true, true, nil
		}
	}
	return true, false, nil
}

// architectureV2ModernCloudIdentityStop is why the Cloud identity verifier
// stops a member's Apply. Before the person confirmed the member at Home it
// waits for that; once confirmed, the verifier's host side is what is missing.
func architectureV2ModernCloudIdentityStop(workspaceRoot string, now time.Time) error {
	custody, err := fleetmember.LoadCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("%s: this server is not a certified member of the homelab: %w", nativehost.ModernIdentityUnavailableCode, err)
	}
	if _, err := identity.LoadHomeMemberJoinedStatus(workspaceRoot, custody, now); errors.Is(err, fs.ErrNotExist) {
		return errors.New(memberIdentityWaiting + ": this server has not been confirmed at Home yet, so it opens no application; this release cannot confirm a Cloud server yet (member identity join)")
	}
	return errors.New(nativehost.ModernIdentityUnavailableCode + ": this release does not yet apply the Home sign-in trust on the Cloud server; that comes with the member identity join")
}

// architectureV2ModernNodeLocalRegistrations are the Modern Homelab owners
// each node runs on its own Site and node under an Inventory execution
// channel; every other kit keeps them dispatched. The control agent and
// publication keep their OpenTofu contract root as on the Advanced path, so
// under an OpenTofu or Terramate target their roots exist on their own node,
// as the Apply root admission and per-stack convergence expect. The identity
// owners refuse with the reason the node is waiting for; their host side
// comes with the member identity join. Neither they nor private remote
// access have an OpenTofu root, so convergence tolerates their missing root.
func architectureV2ModernNodeLocalRegistrations(workspaceRoot, runtimeVersion string, openTofuRuntime opentofu.Runtime, modern, remotePrivateRoute bool) ([]architecturev2.ProductRuntimeOwnerRegistration, error) {
	if !modern {
		return nil, nil
	}
	controlAgent, err := architecturev2.NewProductFederationControlAgentRegistration(runtimeVersion, federationcontrol.NewControlAgentOperations(workspaceRoot))
	if err == nil {
		controlAgent, err = architecturev2.WithProductOpenTofuContractRoot(controlAgent, openTofuRuntime)
	}
	if err != nil {
		return nil, fmt.Errorf("register the Modern control-agent owner: %w", err)
	}
	publication, err := architecturev2.NewProductBridgePublicationRegistration(runtimeVersion, nativehost.NewNoBridgePublicationOperations())
	if err == nil {
		publication, err = architecturev2.WithProductOpenTofuContractRoot(publication, openTofuRuntime)
	}
	if err != nil {
		return nil, fmt.Errorf("register the Modern publication owner: %w", err)
	}
	registrations := []architecturev2.ProductRuntimeOwnerRegistration{controlAgent, publication}
	homeIdentity, err := architecturev2.NewProductModernHomeIdentityRegistration(runtimeVersion, nativehost.NewPendingModernHomeIdentityOperations(func() error {
		return errors.New(nativehost.ModernIdentityUnavailableCode + ": this release does not yet hand the Home sign-in trust to the Cloud server; that comes with the member identity join")
	}))
	if err != nil {
		return nil, fmt.Errorf("register the Modern Home identity owner: %w", err)
	}
	cloudIdentity, err := architecturev2.NewProductModernCloudIdentityRegistration(runtimeVersion, nativehost.NewPendingModernCloudIdentityOperations(func() error {
		return architectureV2ModernCloudIdentityStop(workspaceRoot, time.Now())
	}))
	if err != nil {
		return nil, fmt.Errorf("register the Modern Cloud identity owner: %w", err)
	}
	registrations = append(registrations, homeIdentity, cloudIdentity)
	remoteAccess, err := architecturev2.NewProductHomePrivateRemoteAccessRegistration(runtimeVersion, nativehost.NewModernHomePrivateRemoteAccessOperations(workspaceRoot, remotePrivateRoute))
	if err != nil {
		return nil, fmt.Errorf("register the Modern private-remote-access owner: %w", err)
	}
	registrations = append(registrations, remoteAccess)
	return registrations, nil
}
