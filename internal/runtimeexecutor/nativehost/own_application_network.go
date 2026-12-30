package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const ownEgressLabel = "io.stackkit.own-egress"
const ownNetworkLabel = "io.stackkit.own-network"

var ownNetworkName = regexp.MustCompile(`^stackkit-own-[a-z][a-z0-9-]{0,39}-[a-z][a-z0-9-]*_private$`)
var ownContainerID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

func ownApplicationNetworkName(workload, node string) string {
	return "stackkit-" + workload + "-" + node + "_private"
}

type ownNetwork struct {
	ID           string `json:"Id"`
	Name, Driver string
	Internal     bool
	EnableIPv6   bool
	Options      map[string]string
	Labels       map[string]string
	Containers   map[string]struct {
		IPv4Address string
		MacAddress  string
	}
}

func validOwnNetworkQuery(a []string) bool {
	if len(a) == 5 && a[0] == "network" && a[1] == "ls" && a[2] == "--format" && a[3] == "{{.Name}}" && a[4] == "--filter=label="+ownNetworkLabel+"=v1" {
		return true
	}
	if len(a) == 3 && a[0] == "network" && (a[1] == "inspect" || a[1] == "rm") && ownNetworkName.MatchString(a[2]) {
		return true
	}

	if len(a) == 9 && a[0] == "ps" && a[1] == "--all" && a[2] == "--filter" && a[3] == "label=com.docker.compose.project=stackkit-basement-core" && a[4] == "--filter" && (a[5] == "label=com.docker.compose.service=router" || a[5] == "label=com.docker.compose.service=router-remote") && a[6] == "--format" && a[7] == "{{.ID}}" && a[8] == "--no-trunc" {
		return true
	}
	if len(a) == 7 && a[0] == "ps" && a[1] == "--all" && a[2] == "--filter" {
		return validOwnNetworkQuery(slices.Delete(slices.Clone(a), 1, 2))
	}
	if len(a) == 6 && a[0] == "ps" && a[1] == "--filter" && strings.HasPrefix(a[2], "label=com.docker.compose.project=") && ownNetworkName.MatchString(strings.TrimPrefix(a[2], "label=com.docker.compose.project=")+"_private") && a[3] == "--format" && a[4] == "{{.ID}}" && a[5] == "--no-trunc" {
		return true
	}
	return false
}
func (o *osStandaloneComposeWorkloadOperations) inspectOwnNetwork(ctx context.Context, name string) (ownNetwork, error) {
	raw, e := o.runner.Run(ctx, []string{"network", "inspect", name}, o.workspaceRoot)
	if e != nil {
		return ownNetwork{}, errors.New("own application private network unavailable")
	}
	var observed []ownNetwork
	if json.Unmarshal(raw, &observed) != nil || len(observed) != 1 {
		return ownNetwork{}, errors.New("invalid own application network observation")
	}
	n := observed[0]
	validMode := n.Internal && len(n.Options) == 0 && n.Labels[ownEgressLabel] == ""
	if n.Labels[ownEgressLabel] == "v1" {
		validMode = !n.Internal && !n.EnableIPv6 && len(n.Options) == 1 && n.Options["com.docker.network.bridge.name"] == ownappfirewall.Bridge(name)
	}
	if n.Name != name || n.Driver != "bridge" || !validMode || n.Labels[ownNetworkLabel] != "v1" || n.Labels["com.docker.compose.project"]+"_private" != name {
		return n, errors.New("own application network is not its admitted internal bridge")
	}
	return n, nil
}

// bridge is the interface Docker makes for a network without a name for it.
func (n ownNetwork) bridge() string { return "br-" + n.ID[:min(len(n.ID), 12)] }

// protectHostFrom closes the host to an application on an internal network. A
// firewalled one has rules of its own (internal/ownappfirewall).
func protectHostFrom(ctx context.Context, n ownNetwork) error {
	if !n.Internal {
		return nil
	}
	return ownappfirewall.ProtectInternal(ctx, n.Name, n.bridge())
}

// AdmitHostProtection refuses to start an application on an internal network
// when this host could not keep its ports closed to it. It changes nothing.
func AdmitHostProtection(ctx context.Context, a ownapplication.Application) error {
	if a.Firewalled() {
		return nil
	}
	return ownappfirewall.AdmitInternal(ctx)
}

func (o *osStandaloneComposeWorkloadOperations) ownRouter(ctx context.Context, service string) (string, error) {
	raw, e := o.runner.Run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=stackkit-basement-core", "--filter", "label=com.docker.compose.service=" + service, "--format", "{{.ID}}", "--no-trunc"}, o.workspaceRoot)
	if e != nil {
		return "", errors.New("core router observation unavailable")
	}
	id := string(raw)
	for len(id) > 0 && (id[len(id)-1] == '\n' || id[len(id)-1] == '\r') {
		id = id[:len(id)-1]
	}
	if id != "" && !ownContainerID.MatchString(id) {
		return "", errors.New("exact running core router required")
	}
	return id, nil
}
func (o *osStandaloneComposeWorkloadOperations) connectOwnRouter(ctx context.Context, name string) error {
	n, e := o.inspectOwnNetwork(ctx, name)
	if e != nil {
		return e
	}
	for _, service := range []string{"router", "router-remote"} {
		id, e := o.ownRouter(ctx, service)
		if e != nil {
			return e
		}
		if id == "" {
			return errors.New("exact core ingress router required")
		}
		if _, ok := n.Containers[id]; ok {
			continue
		}
		if _, e = o.runner.Run(ctx, []string{"network", "connect", name, id}, o.workspaceRoot); e != nil {
			return errors.New("attach ingress router to own application private network")
		}
	}

	return nil
}
func (o *osStandaloneComposeWorkloadOperations) completeOwnApplication(ctx context.Context, p standaloneComposeProject) error {
	n, e := o.inspectOwnNetwork(ctx, ownApplicationNetworkName(p.bundle.WorkloadRef, p.bundle.NodeRef))
	if e != nil {
		return e
	}
	if n.Internal == p.bundle.OwnApplicationFirewalled {
		return errors.New("own application observed network does not match its reviewed firewall grant")
	}
	raw, e := o.runner.Run(ctx, standaloneComposeArgs(p, "ps"), p.directory)
	if e != nil {
		return e
	}
	statuses, e := parseStandaloneComposeStatuses(raw)
	if e != nil {
		return e
	}
	ids, e := standaloneComposeContainerIdentities(p.bundle.Components, statuses, true)
	if e != nil {
		return e
	}
	// Use the admitted container's private address, never a published host port.
	// A project keeps every service on this network, so the readiness probe
	// addresses the routed service only.
	entryID, admitted := ids[p.bundle.EntryComponent]
	if !admitted {
		return errors.New("own application entry container identity unavailable")
	}
	if _, attached := n.Containers[entryID]; !attached && !p.bundle.OwnApplicationProject {
		return errors.New("own application private readiness address unavailable")
	}
	if p.bundle.OwnApplicationFirewalled {
		if e = ownEndpointMACs(p.bundle, n, ids); e != nil {
			return e
		}
	}
	ready := func(status int) bool { return status >= http.StatusOK && status < 400 }
	if e = o.awaitOwnHTTP(ctx, p, n, entryID, p.entry.HealthPort, ready); e != nil {
		return e
	}
	// A further address may answer its root with an error by design (a storage
	// API without credentials), so any HTTP answer below 500 proves it serves.
	for _, own := range p.bundle.OwnApplicationRoutes {
		answers := func(status int) bool { return status >= http.StatusOK && status < 500 }
		if e = o.awaitOwnHTTP(ctx, p, n, ids[own.Component], own.Route.TargetPort, answers); e != nil {
			return e
		}
	}
	if p.firewall != nil {
		if err := p.firewall.VerifyWatcher(ctx); err != nil {
			return err
		}
	}
	return o.connectOwnRouter(ctx, n.Name)
}

// ownEndpointMACs requires the reviewed address of every firewalled container.
// A member the watcher is restarting has no endpoint for a moment; the entry
// container always needs one, because its readiness is probed there.
func ownEndpointMACs(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, n ownNetwork, ids map[string]string) error {
	for _, component := range bundle.Components {
		expected := ownappfirewall.MAC(n.Name)
		if bundle.OwnApplicationProject {
			expected = ownappfirewall.MemberMAC(n.Name, component.ID)
		}
		if endpoint, ok := n.Containers[ids[component.ID]]; ok && !strings.EqualFold(endpoint.MacAddress, expected) {
			return errors.New("own application endpoint MAC differs from reviewed firewall identity")
		}
	}
	return nil
}

// awaitOwnHTTP waits until the container answers on its private address. A
// service of a project may still be restarting because another one was not
// ready, and may come back with another address, so that is read again.
func (o *osStandaloneComposeWorkloadOperations) awaitOwnHTTP(ctx context.Context, p standaloneComposeProject, n ownNetwork, id string, port int, ready func(int) bool) error {
	for {
		ip, _, err := net.ParseCIDR(n.Containers[id].IPv4Address)
		if err != nil || ip == nil {
			if !p.bundle.OwnApplicationProject {
				return errors.New("own application private readiness address unavailable")
			}
		} else {
			url := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port)) + "/"
			status, probeErr := o.prober.Probe(ctx, url, nil)
			if probeErr == nil && ready(status) {
				return nil
			}
		}
		if p.bundle.OwnApplicationProject {
			if n, err = o.inspectOwnNetwork(ctx, n.Name); err != nil && ctx.Err() == nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("own application HTTP readiness did not complete; route remains closed")
		case <-time.After(time.Second):
		}
	}
}

// Core recreation loses manual Docker network attachments. Reattach only the
// closed, labelled internal bridges, through the same fixed native runner.
func reconnectOwnApplicationNetworks(ctx context.Context, workspace string) error {
	if _, e := os.Lstat(filepath.Join(workspace, ".stackkit/own-applications/state.json")); os.IsNotExist(e) {
		return nil
	}
	runtime, e := NewOwnApplicationRuntime(workspace)
	if e != nil {
		return e
	}
	raw, e := runtime.ops.runner.Run(ctx, []string{"network", "ls", "--format", "{{.Name}}", "--filter=label=" + ownNetworkLabel + "=v1"}, workspace)
	if e != nil {
		return e
	}
	for _, name := range regexp.MustCompile(`\s+`).Split(string(raw), -1) {
		if name == "" {
			continue
		}
		if !ownNetworkName.MatchString(name) {
			return fmt.Errorf("foreign own-application network")
		}
		project := strings.TrimSuffix(name, "_private")
		running, err := runtime.ops.runner.Run(ctx, []string{"ps", "--filter", "label=com.docker.compose.project=" + project, "--format", "{{.ID}}", "--no-trunc"}, workspace)
		if err != nil {
			return err
		}
		ids := strings.Fields(string(running))
		if len(ids) == 0 {
			continue
		}
		admitted := false
		for _, id := range ids {
			if ownContainerID.MatchString(id) {
				admitted = true
				break
			}
		}
		if !admitted {
			return errors.New("exact own application container required")
		}
		n, err := runtime.ops.inspectOwnNetwork(ctx, name)
		if err != nil {
			return err
		}
		// An application an earlier release started gets its protection here,
		// without a restart. One that cannot get it keeps running as it did.
		if err = protectHostFrom(ctx, n); err != nil {
			fmt.Fprintf(os.Stderr, "kombify own applications: %s: %v\n", project, err)
		}
		if e = runtime.ops.connectOwnRouter(ctx, name); e != nil {
			return e
		}
	}
	return nil
}

// Network mutations are admitted separately from read queries: the native
// runner re-observes the exact core router IDs immediately before execution.
func ownRouterNetworkMutation(a []string) bool {
	return len(a) == 4 && a[0] == "network" && (a[1] == "connect" || a[1] == "disconnect") && ownNetworkName.MatchString(a[2]) && ownContainerID.MatchString(a[3])
}
func (r osStandaloneComposeProcessRunner) admitOwnRouterNetworkMutation(ctx context.Context, a []string, directory string) error {
	if !ownRouterNetworkMutation(a) {
		return errors.New("invalid own router network mutation")
	}
	for _, service := range []string{"router", "router-remote"} {
		raw, e := r.Run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=stackkit-basement-core", "--filter", "label=com.docker.compose.service=" + service, "--format", "{{.ID}}", "--no-trunc"}, directory)
		if e != nil {
			return e
		}
		if id := strings.TrimSpace(string(raw)); ownContainerID.MatchString(id) && id == a[3] {
			return nil
		}
	}
	return errors.New("network connect/disconnect permits only exact core router containers")
}
func (o *osStandaloneComposeWorkloadOperations) detachOwnRouters(ctx context.Context, name string, remove bool) error {
	// Listing proves absence without treating a failed inspect as absence.
	raw, e := o.runner.Run(ctx, []string{"network", "ls", "--format", "{{.Name}}", "--filter=label=" + ownNetworkLabel + "=v1"}, o.workspaceRoot)
	if e != nil {
		return e
	}
	found := false
	for _, candidate := range strings.Fields(string(raw)) {
		if candidate == name {
			found = true
		}
	}
	if !found {
		return nil
	}
	n, e := o.inspectOwnNetwork(ctx, name)
	if e != nil {
		return e
	}
	for _, service := range []string{"router", "router-remote"} {
		id, e := o.ownRouter(ctx, service)
		if e != nil {
			return e
		}
		if _, attached := n.Containers[id]; !attached || id == "" {
			continue
		}
		if _, e = o.runner.Run(ctx, []string{"network", "disconnect", name, id}, o.workspaceRoot); e != nil {
			return e
		}
	}
	n, e = o.inspectOwnNetwork(ctx, name)
	if e != nil {
		return e
	}
	for _, service := range []string{"router", "router-remote"} {
		id, e := o.ownRouter(ctx, service)
		if e != nil {
			return e
		}
		if _, attached := n.Containers[id]; attached && id != "" {
			return errors.New("own router detachment unverified")
		}
	}
	if !remove {
		return nil
	}
	if len(n.Containers) != 0 {
		return errors.New("own network still has container endpoints")
	}
	if _, e = o.runner.Run(ctx, []string{"network", "rm", name}, o.workspaceRoot); e != nil {
		return e
	}
	raw, e = o.runner.Run(ctx, []string{"network", "ls", "--format", "{{.Name}}", "--filter=label=" + ownNetworkLabel + "=v1"}, o.workspaceRoot)
	if e != nil {
		return e
	}
	for _, candidate := range strings.Fields(string(raw)) {
		if candidate == name {
			return errors.New("own network removal unverified")
		}
	}
	return nil
}
