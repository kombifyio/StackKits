package nativehost

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/kombifynotify"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// standaloneComposeHostFacts are the node facts a render needs beyond the
// bundle. They are observed or read by prepare, never carried in a plan.
type standaloneComposeHostFacts struct {
	activation *localevidence.IssuedSecretSlot
	dockerRoot string
	notify     *homeAssistantNotifyFacts
	// applicationPassword is the password the Access Gate presents to this
	// application (accessgatetable.ApplicationToolSignIn).
	applicationPassword string
	// libraryFolder replaces the library volume of an application whose photos
	// lie on a drive (libraryFolder).
	libraryFolder string
}

// homeAssistantNotifyFacts is the container-network gateway the agent binds
// and the node-held bearer token Home Assistant presents.
type homeAssistantNotifyFacts struct {
	gateway netip.Addr
	token   string
}

const standaloneComposeNetworkGatewayFormat = "{{range .IPAM.Config}}{{.Gateway}}{{println}}{{end}}"

// standaloneComposeNetworkGatewayArgs is the second read-only non-Compose query
// the runner admits: the gateway of one core routing network.
func standaloneComposeNetworkGatewayArgs(network string) []string {
	return []string{"network", "inspect", "--format", standaloneComposeNetworkGatewayFormat, network}
}

func validNetworkGatewayQuery(args []string) bool {
	if len(args) != 5 || args[0] != "network" || args[1] != "inspect" || args[2] != "--format" || args[3] != standaloneComposeNetworkGatewayFormat {
		return false
	}
	return slices.Contains([]string{"stackkit-basement-core", "stackkit-cloud-core", "stackkit-cloud-core-standalone"}, args[4])
}

func homeAssistantNotifyComponent(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) (architecturev2renderer.ApplicationDeliveryComponentDescriptor, bool) {
	for _, component := range bundle.Components {
		if component.HomeAssistantNotify != nil {
			return component, true
		}
	}
	return architecturev2renderer.ApplicationDeliveryComponentDescriptor{}, false
}

// resolveHomeAssistantNotify derives the facts of the opt-in kombify notify
// right. The agent can reach Home Assistant only through the gateway address
// of the core routing network the container joins, so that observed address
// is the one the agent binds. Only Apply can issue, replace or revoke
// the credential during preparation. Removal revokes only after it
// confirms the workload is absent.
func (o *osStandaloneComposeWorkloadOperations) resolveHomeAssistantNotify(
	ctx context.Context,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	options composePreparation,
) (*homeAssistantNotifyFacts, error) {
	ensure := options.activateIssued && !options.removing
	if _, enabled := homeAssistantNotifyComponent(bundle); !enabled {
		if ensure && !o.preview && bundle.ModuleRef == homeAssistantWorkloadModuleRef {
			return nil, kombifynotify.Disable(o.workspaceRoot)
		}
		return nil, nil
	}
	if bundle.Route.ID == "" {
		return nil, errors.New("kombify notify needs the routed Smart Home: its container reaches the node agent through the core routing network")
	}
	network, err := standaloneComposeCoreNetwork(bundle.Route.CoreModuleRef)
	if err != nil {
		return nil, err
	}
	raw, err := o.runner.Run(ctx, standaloneComposeNetworkGatewayArgs(network), o.workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("observe the %s network gateway for kombify notify: %w", network, err)
	}
	gateway, err := firstIPv4Gateway(raw)
	if err != nil {
		return nil, fmt.Errorf("kombify notify on network %s: %w", network, err)
	}
	var token string
	if ensure && !o.preview {
		token, err = kombifynotify.Ensure(o.workspaceRoot, gateway)
	} else {
		token, err = kombifynotify.Load(o.workspaceRoot)
		if options.removing && bundle.ModuleRef == homeAssistantWorkloadModuleRef && errors.Is(err, kombifynotify.ErrCustodyMissing) {
			token, err = o.removedNotifyAuthorization(bundle)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("kombify notify custody: %w", err)
	}
	return &homeAssistantNotifyFacts{gateway: gateway, token: token}, nil
}

// A crash can happen after revocation but before the removal receipt is
// durable. Only removal may read the former mount to reproduce the project
// for verification. Never issue, install or reactivate a credential here.
func (o *osStandaloneComposeWorkloadOperations) removedNotifyAuthorization(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) (string, error) {
	root, err := confinedfs.Open(o.workspaceRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer tx.Close()
	dir := standaloneComposeProjectDirectory(".", standaloneComposeProjectName(bundle))
	key := architecturev2renderer.StandaloneComposeConfigRelPath(kombifynotify.HomeAssistantAuthorizationPath)
	data, info, err := tx.ReadStableBounded(filepath.ToSlash(filepath.Join(dir, key)), 128)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return "", errors.New("removed Smart Home notification header unavailable")
	}
	return kombifynotify.RemovedAuthorization(data)
}

func (o *osStandaloneComposeWorkloadOperations) revokeRemovedNotify(project standaloneComposeProject) (bool, error) {
	if _, enabled := homeAssistantNotifyComponent(project.bundle); !enabled || project.bundle.ModuleRef != homeAssistantWorkloadModuleRef {
		return false, nil
	}
	key := architecturev2renderer.StandaloneComposeConfigRelPath(kombifynotify.HomeAssistantAuthorizationPath)
	return true, kombifynotify.RevokeRemoved(o.workspaceRoot, project.configFiles[key])
}

func firstIPv4Gateway(raw []byte) (netip.Addr, error) {
	for _, line := range strings.Split(string(raw), "\n") {
		address, err := netip.ParseAddr(strings.TrimSpace(line))
		if err == nil && address.Is4() {
			if err := kombifynotify.ValidateGateway(address); err != nil {
				return netip.Addr{}, err
			}
			return address, nil
		}
	}
	return netip.Addr{}, errors.New("the container network has no private IPv4 gateway")
}

// applyHomeAssistantNotify keeps the platform in the managed configuration
// and its private header outside the tree Home Assistant backs up.
func applyHomeAssistantNotify(
	descriptor *architecturev2renderer.HomeAssistantNotifyDescriptor,
	facts *homeAssistantNotifyFacts,
	service *standaloneComposeService,
	configFiles map[string][]byte,
) error {
	if descriptor == nil {
		return nil
	}
	if facts == nil {
		return errors.New("kombify notify requires the observed gateway and its token custody")
	}
	platform, err := kombifynotify.HomeAssistantPlatformYAML(facts.gateway)
	if err != nil {
		return err
	}
	return mountServiceFiles(service, configFiles, map[string][]byte{
		descriptor.Target + "/notify.yaml":           []byte(platform),
		kombifynotify.HomeAssistantAuthorizationPath: []byte(kombifynotify.HomeAssistantAuthorizationYAML(facts.token)),
	}, "kombify notify shadows a governed runtime file")
}
