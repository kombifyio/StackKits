package architecturev2renderer

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Agent-first Dev workloads (D-2026-12-16-02):
//   - OpenCode Server (`opencode`): gVisor-sandboxed alternative in `dev-workbench`
//   - Woodpecker CI (`woodpecker`): host-Docker-socket-free CI control plane + gVisor local-backend agent in `dev-ci`
//   - Forgejo Actions Runner (`forgejo-runner`): gVisor-sandboxed host-mode runner (`docker_host: "-"`) in `dev-ci`
//   - Redroid (`redroid`): ephemeral Android 16 KVM+binder container in `dev-test-devices`
//   - dockur/windows (`dockur-windows`): ephemeral KVM Windows test VM in `dev-test-devices`
//   - Browserless (`browserless`): stateless headless Chromium/Playwright grid (no /dev/kvm) in `dev-browser-testing`
const (
	opencodeWorkloadModuleID      = "stackkits-opencode-runtime"
	woodpeckerWorkloadModuleID    = "stackkits-woodpecker-runtime"
	forgejoRunnerWorkloadModuleID = "stackkits-forgejo-runner-runtime"
	redroidWorkloadModuleID       = "stackkits-redroid-runtime"
	dockurWindowsWorkloadModuleID = "stackkits-dockur-windows-runtime"
	browserlessWorkloadModuleID   = "stackkits-browserless-runtime"

	woodpeckerWorkloadUnitID      = "woodpecker"
	woodpeckerWorkloadRef         = "dev-ci"
	woodpeckerWorkloadTemplateRef = "builtin://workloads/woodpecker/bundle/v2.json"
	woodpeckerWorkloadVersion     = "2.0.0"
	woodpeckerWorkloadOutputRef   = "workloads/woodpecker/bundle.json"
	woodpeckerServerPort          = 8000
	woodpeckerAgentHealthPort     = 3000

	redroidWorkloadUnitID      = "redroid"
	redroidWorkloadRef         = "dev-test-devices"
	redroidWorkloadTemplateRef = "builtin://workloads/redroid/bundle/v2.json"
	redroidWorkloadVersion     = "2.0.0"
	redroidWorkloadOutputRef   = "workloads/redroid/bundle.json"
	redroidADBPort             = 5555
)

func opencodeWorkload() singleContainerWorkload {
	command, err := pinnedStringListClone(opencodeCommandJSON)
	if err != nil {
		panic(err)
	}
	return singleContainerWorkload{
		kind: "OpenCodeWorkloadBundle", name: "OpenCode", moduleID: opencodeWorkloadModuleID, unitID: "opencode",
		workloadRef: "dev-workbench", alternativeRef: "opencode", release: opencodeRelease,
		imageRef: opencodeImageRef, imageDigest: opencodeImageDigest, port: 4096,
		dataBinding:       "dev-workbench",
		schemaBoundary:    "|sandbox:runsc|docker-socket:none|init:true|peer:none",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "opencode", Role: "application", Lifecycle: "daemon", Egress: true, Init: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: opencodeImageRef, Digest: opencodeImageDigest},
			DependsOn:      []string{}, NetworkRefs: []string{"opencode-internal"},
			Command: command,
			Environment: map[string]string{
				"XDG_DATA_HOME":   "/var/lib/opencode/data",
				"XDG_CONFIG_HOME": "/var/lib/opencode/config",
				"XDG_STATE_HOME":  "/var/lib/opencode/state",
				"XDG_CACHE_HOME":  "/var/cache/opencode",
			},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "state", Target: "/var/lib/opencode", Class: "persistent", Backup: true},
				{ID: "workspace", Target: "/workspace", Class: "persistent", Backup: true},
				{ID: "cache", Target: "/var/cache/opencode", Class: "cache", Backup: false},
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/global/health", Port: 4096},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

func forgejoRunnerWorkload() singleContainerWorkload {
	command, err := pinnedStringListClone(forgejoRunnerCommandJSON)
	if err != nil {
		panic(err)
	}
	return singleContainerWorkload{
		kind: "ForgejoRunnerWorkloadBundle", name: "Forgejo Runner", moduleID: forgejoRunnerWorkloadModuleID, unitID: "forgejo-runner",
		workloadRef: "dev-ci", alternativeRef: "forgejo-runner", release: forgejoRunnerRelease,
		imageRef: forgejoRunnerImageRef, imageDigest: forgejoRunnerImageDigest, port: 8088,
		secretRefs: []string{"registration-token"}, dataBinding: "dev-ci",
		schemaBoundary:    "|sandbox:runsc|docker-socket:none|executor:host-in-gvisor|peer:dev/forgejo-internal|bootstrap:register-if-absent|volume-init:chown-1000",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "forgejo-runner", Role: "application", Lifecycle: "daemon", Egress: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: forgejoRunnerImageRef, Digest: forgejoRunnerImageDigest},
			DependsOn:      []string{}, NetworkRefs: []string{"forgejo-runner-internal"},
			PeerNetworks:      []selectedPaaSPeerNetwork{{WorkloadRef: "dev", NetworkRef: "forgejo-internal"}},
			Command:           command,
			SecretEnvironment: map[string]string{"FORGEJO_RUNNER_REGISTRATION_TOKEN": "registration-token"},
			Volumes: []selectedPaaSRuntimeVolume{
				{ID: "data", Target: "/data", Class: "persistent", Backup: true},
				{ID: "cache", Target: "/data/cache", Class: "cache", Backup: false},
			},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8088},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

func dockurWindowsWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "DockurWindowsWorkloadBundle", name: "dockur/windows", moduleID: dockurWindowsWorkloadModuleID, unitID: "dockur-windows",
		workloadRef: "dev-test-devices", alternativeRef: "dockur-windows", release: dockurWindowsRelease,
		imageRef: dockurWindowsImageRef, imageDigest: dockurWindowsImageDigest, port: 8006,
		schemaBoundary:    "|host-kernel:kvm,tun|storage:ephemeral-no-backup|peer:none",
		requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "dockur-windows", Role: "application", Lifecycle: "daemon", Egress: true,
			HostKernelCapabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityTun},
			Image:                  selectedPaaSRuntimeImage{Ref: dockurWindowsImageRef, Digest: dockurWindowsImageDigest},
			DependsOn:              []string{}, NetworkRefs: []string{"dockur-windows-internal"},
			Environment: map[string]string{
				"VERSION":   "11",
				"RAM_SIZE":  "4G",
				"CPU_CORES": "2",
				"DISK_SIZE": "32G",
			},
			Volumes:   []selectedPaaSRuntimeVolume{{ID: "storage", Target: "/storage", Class: "cache", Backup: false}},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8006},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "6g", MemoryReservation: "4g", CPUs: 2},
		},
	}
}

func browserlessWorkload() singleContainerWorkload {
	return singleContainerWorkload{
		kind: "BrowserlessWorkloadBundle", name: "Browserless", moduleID: browserlessWorkloadModuleID, unitID: "browserless",
		workloadRef: "dev-browser-testing", alternativeRef: "browserless", release: browserlessRelease,
		imageRef: browserlessImageRef, imageDigest: browserlessImageDigest, port: 3000,
		secretRefs:     []string{"token"},
		schemaBoundary: "|kvm:not-required|storage:ephemeral-no-backup|ingress:native|health:devtools-well-known-200|peer:none",
		ingressAuth:    "native",
		component: selectedPaaSRuntimeComponent{
			ID: "browserless", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:     selectedPaaSRuntimeImage{Ref: browserlessImageRef, Digest: browserlessImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"browserless-internal"},
			Environment: map[string]string{
				"HOST":       "0.0.0.0",
				"PORT":       "3000",
				"CONCURRENT": "4",
				"TIMEOUT":    "60000",
			},
			SecretEnvironment: map[string]string{"TOKEN": "token"},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/.well-known/appspecific/com.chrome.devtools.json", Port: 3000},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "1g", CPUs: 2},
		},
	}
}

func ParseOpenCodeWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return opencodeWorkload().parse(data)
}

func ParseForgejoRunnerWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return forgejoRunnerWorkload().parse(data)
}

func ParseDockurWindowsWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return dockurWindowsWorkload().parse(data)
}

func ParseBrowserlessWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return browserlessWorkload().parse(data)
}

// --- Woodpecker CI (2-component bundle: server + gVisor local-backend agent) ---

var woodpeckerSecretSlots = []string{"agent-secret", "forge-client", "forge-secret"}

func woodpeckerWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|WoodpeckerWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:woodpecker-server,woodpecker-agent|agent-sandbox:runsc|agent-git:alpine-apk|backend:local|docker-socket:none|forge:gitea-or-forgejo-https-oauth|host:delivery-route|data:dev-ci|release:` +
		woodpeckerRelease + `|secret-material:references-only`
}

func WoodpeckerWorkloadBundleRendererContract() RendererContract {
	return workloadBundleContract(woodpeckerWorkloadTemplateRef, woodpeckerWorkloadVersion, woodpeckerWorkloadRendererSchema())
}

type woodpeckerWorkloadBundleRenderer struct{ contract RendererContract }

func newWoodpeckerWorkloadBundleRenderer() woodpeckerWorkloadBundleRenderer {
	return woodpeckerWorkloadBundleRenderer{contract: WoodpeckerWorkloadBundleRendererContract()}
}

func (r woodpeckerWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateWoodpeckerWorkloadUnit(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.woodpecker-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: woodpeckerWorkloadOutputRef, Bytes: append(data, '\n')}}, nil
}

func ParseWoodpeckerWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	path := "woodpeckerWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed Woodpecker workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "WoodpeckerWorkloadBundle" ||
		bundle.Workload.Ref != woodpeckerWorkloadRef || bundle.Workload.AlternativeRef != "woodpecker" ||
		bundle.Workload.ModuleRef != woodpeckerWorkloadModuleID || bundle.Workload.Release != woodpeckerRelease ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != "woodpecker-server" ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed Woodpecker "+woodpeckerRelease+" contract")
	}
	if !validWoodpeckerSecretRefs(bundle.SecretRefs) || len(bundle.ConfigFiles) != 0 {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".secretRefs", "Woodpecker requires only the declared agent-secret, forge-client, and forge-secret references")
	}
	if bundle.DeliveryRoute == nil {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".deliveryRoute", "Woodpecker CI requires a declared HTTPS delivery route for OAuth callbacks")
	}
	if err := validateParsedApplicationDeliveryRoute(*bundle.DeliveryRoute, woodpeckerWorkloadModuleID, woodpeckerWorkloadRef, woodpeckerServerPort, path+".deliveryRoute"); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	if bundle.DeliveryRoute.Exposure == "public" || bundle.DeliveryRoute.IngressAuth != "forward-auth" {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".deliveryRoute", "Woodpecker CI stays private behind forward-auth")
	}
	if err := validateWoodpeckerRuntimeComponents(bundle.Components, bundle.DeliveryRoute, true, path+".components"); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	if err := validateWoodpeckerServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	descriptor := SingleContainerWorkloadBundleDescriptor{
		WorkloadRef: woodpeckerWorkloadRef, ModuleRef: woodpeckerWorkloadModuleID, Release: woodpeckerRelease,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		Components: make([]SelectedPaaSWorkloadComponentDescriptor, len(bundle.Components)),
	}
	if bundle.DeliveryRoute != nil {
		descriptor.Route = bundle.DeliveryRoute.descriptor()
	}
	for index, component := range bundle.Components {
		descriptor.Components[index] = SelectedPaaSWorkloadComponentDescriptor{
			ID: component.ID, Lifecycle: component.Lifecycle,
			ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest,
		}
	}
	return descriptor, nil
}

//nolint:gocyclo // One closed-contract check per render-unit field.
func validateWoodpeckerWorkloadUnit(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + woodpeckerWorkloadModuleID + ".renderUnits." + woodpeckerWorkloadUnitID
	if unit.ModuleID() != woodpeckerWorkloadModuleID || unit.ID() != woodpeckerWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", woodpeckerWorkloadModuleID, woodpeckerWorkloadUnitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef ||
		unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version ||
		unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered Woodpecker workload contract")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" ||
		!hasEngine || engine != "docker" || !hasImage || imageRef != woodpeckerImageRef ||
		!hasDigest || imageDigest != woodpeckerImageDigest || !hasEntry || entry != "woodpecker-server" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity must match the exact Woodpecker "+woodpeckerRelease+" contract")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
		!exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) ||
		!exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Woodpecker requires one exact node-local target")
	}
	// Neither the server nor the gVisor agent receives the host Docker daemon.
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Woodpecker receives no host Docker daemon or socket authority")
	}
	deliveryRoute, settings, err := validateApplicationDeliveryInputsWithSettings(unit, woodpeckerWorkloadModuleID, woodpeckerWorkloadRef, woodpeckerServerPort, []string{"forge-type", "forge-url"}, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if deliveryRoute == nil {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Woodpecker CI requires a declared HTTPS delivery route for OAuth callbacks")
	}
	if deliveryRoute.Exposure == "public" || deliveryRoute.IngressAuth != "forward-auth" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Woodpecker CI stays private behind forward-auth")
	}
	rootURL, err := applicationHTTPSRootURL(deliveryRoute)
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	woodpeckerHost := strings.TrimRight(rootURL, "/")
	forgeType, forgeURL, err := resolveWoodpeckerForgeSettings(settings, deliveryRoute, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	secretRefs := map[string]string{}
	if err := decodeStrict(unit.SecretRefsJSON(), &secretRefs); err != nil || !validWoodpeckerSecretRefs(secretRefs) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".secretRefs", "requires the declared Woodpecker opaque secret references")
	}
	if !sameStringSet(unit.SecretInputRefs(), woodpeckerSecretSlots) ||
		!emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Woodpecker bundle accepts no free inputs or host authority")
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil ||
		placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != woodpeckerWorkloadOutputRef {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", woodpeckerWorkloadOutputRef)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return selectedPaaSWorkloadBundle{}, wrap(ErrInvalidPlan, path+".runtime.components", "decode closed Woodpecker component graph", err)
	}
	if err := validateWoodpeckerRuntimeComponents(components, deliveryRoute, false, path+".runtime.components"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	for index := range components {
		if components[index].ID != "woodpecker-server" {
			continue
		}
		env := maps.Clone(components[index].Environment)
		secretEnv := maps.Clone(components[index].SecretEnvironment)
		env["WOODPECKER_HOST"] = woodpeckerHost
		switch forgeType {
		case "gitea":
			env["WOODPECKER_GITEA"] = "true"
			env["WOODPECKER_GITEA_URL"] = forgeURL
			secretEnv["WOODPECKER_GITEA_CLIENT"] = "forge-client"
			secretEnv["WOODPECKER_GITEA_SECRET"] = "forge-secret"
		case "forgejo":
			env["WOODPECKER_FORGEJO"] = "true"
			env["WOODPECKER_FORGEJO_URL"] = forgeURL
			secretEnv["WOODPECKER_FORGEJO_CLIENT"] = "forge-client"
			secretEnv["WOODPECKER_FORGEJO_SECRET"] = "forge-secret"
		}
		components[index].Environment = env
		components[index].SecretEnvironment = secretEnv
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact Woodpecker endpoint")
	}
	if err := validateWoodpeckerServiceEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	bundle := selectedPaaSWorkloadBundle{
		APIVersion: "stackkit.workload-bundle/v2", Kind: "WoodpeckerWorkloadBundle",
		SecretRefs: secretRefs, Components: components, Route: endpoints[0], DeliveryRoute: deliveryRoute,
	}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = woodpeckerWorkloadRef, "woodpecker"
	bundle.Workload.ModuleRef, bundle.Workload.Release = woodpeckerWorkloadModuleID, woodpeckerRelease
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter = "selected-application-adapter"
	bundle.Ownership.ProviderLifecycle = "not-owned"
	bundle.Ownership.Credentials = "opaque-references-only"
	return bundle, nil
}

func validWoodpeckerSecretRefs(refs map[string]string) bool {
	if len(refs) != len(woodpeckerSecretSlots) {
		return false
	}
	for _, slot := range woodpeckerSecretSlots {
		if !validSecretReference(refs[slot]) {
			return false
		}
	}
	return true
}

func resolveWoodpeckerForgeSettings(settings map[string]json.RawMessage, route *applicationDeliveryRoute, path string) (string, string, error) {
	forgeType := "gitea"
	if raw, ok := settings["forge-type"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var value string
		if err := decodeStrict(raw, &value); err != nil {
			return "", "", wrap(ErrInvalidPlan, path+".forge-type", "decode Woodpecker forge-type", err)
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "gitea" && value != "forgejo" {
			return "", "", fail(ErrInvalidPlan, path+".forge-type", "Woodpecker forge-type must be \"gitea\" or \"forgejo\"")
		}
		forgeType = value
	}
	if raw, ok := settings["forge-url"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var value string
		if err := decodeStrict(raw, &value); err != nil {
			return "", "", wrap(ErrInvalidPlan, path+".forge-url", "decode Woodpecker forge-url", err)
		}
		validated, err := validateWoodpeckerForgeURL(value, path+".forge-url")
		if err != nil {
			return "", "", err
		}
		return forgeType, validated, nil
	}
	derived, err := deriveSiblingDevForgeURL(route, path+".forge-url")
	if err != nil {
		return "", "", err
	}
	return forgeType, derived, nil
}

func validateWoodpeckerForgeURL(raw, path string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") || (parsed.RawPath != "" && parsed.RawPath != "/") {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge URL must be an HTTPS origin (no path, credentials, query, or fragment)")
	}
	return (&url.URL{Scheme: "https", Host: parsed.Host}).String(), nil
}

func deriveSiblingDevForgeURL(route *applicationDeliveryRoute, path string) (string, error) {
	if route == nil || route.Host == "" {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge-url is required when no dotted delivery host exists")
	}
	dot := strings.IndexByte(route.Host, '.')
	if dot <= 0 || dot >= len(route.Host)-1 {
		return "", fail(ErrInvalidPlan, path, "Woodpecker forge-url is required when delivery route host %q has no parent domain", route.Host)
	}
	host := "dev" + route.Host[dot:]
	if route.Port != 0 && route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(route.Port))
	}
	return (&url.URL{Scheme: "https", Host: host}).String(), nil
}

func woodpeckerExpectedComponents() []selectedPaaSRuntimeComponent {
	return []selectedPaaSRuntimeComponent{
		{
			ID: "woodpecker-server", Role: "application", Lifecycle: "daemon", Egress: true,
			Image:     selectedPaaSRuntimeImage{Ref: woodpeckerImageRef, Digest: woodpeckerImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"woodpecker-internal"},
			Environment: map[string]string{
				"WOODPECKER_OPEN":          "false",
				"WOODPECKER_ADMIN":         "owner",
				"WOODPECKER_DB_DRIVER":     "sqlite3",
				"WOODPECKER_DB_DATASOURCE": "/var/lib/woodpecker/woodpecker.sqlite",
			},
			SecretEnvironment: map[string]string{
				"WOODPECKER_AGENT_SECRET": "agent-secret",
			},
			Volumes:   []selectedPaaSRuntimeVolume{{ID: "data", Target: "/var/lib/woodpecker", Class: "persistent", Backup: true}},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: woodpeckerServerPort},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "128m"},
		},
		{
			ID: "woodpecker-agent", Role: "application", Lifecycle: "daemon", Egress: true,
			SandboxRuntime: SandboxRuntimeRunsc,
			Image:          selectedPaaSRuntimeImage{Ref: woodpeckerAgentImageRef, Digest: woodpeckerAgentImageDigest},
			DependsOn:      []string{"woodpecker-server"}, NetworkRefs: []string{"woodpecker-internal"},
			Entrypoint: []string{"/bin/sh", "-ec", "command -v git >/dev/null 2>&1 || apk add --no-cache git >/dev/null; exec /bin/woodpecker-agent"},
			Environment: map[string]string{
				"WOODPECKER_SERVER":        "woodpecker-server:9000",
				"WOODPECKER_BACKEND":       "local",
				"WOODPECKER_HEALTHCHECK":   "true",
				"WOODPECKER_MAX_WORKFLOWS": "2",
			},
			SecretEnvironment: map[string]string{"WOODPECKER_AGENT_SECRET": "agent-secret"},
			Volumes:           []selectedPaaSRuntimeVolume{{ID: "workspace", Target: "/tmp/woodpecker", Class: "cache", Backup: false}},
			Health:            selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthz", Port: woodpeckerAgentHealthPort},
			Resources:         &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m", CPUs: 2},
		},
	}
}

func validateWoodpeckerRuntimeComponents(components []selectedPaaSRuntimeComponent, deliveryRoute *applicationDeliveryRoute, rendered bool, path string) error {
	expected := woodpeckerExpectedComponents()
	if len(components) != len(expected) {
		return fail(ErrInvalidPlan, path, "Woodpecker runtime graph differs from the closed "+woodpeckerRelease+" contract")
	}
	byID := map[string]selectedPaaSRuntimeComponent{}
	for _, component := range components {
		byID[component.ID] = component
	}
	for _, want := range expected {
		actual, exists := byID[want.ID]
		if !exists {
			return fail(ErrInvalidPlan, path, "Woodpecker runtime graph is missing component %q", want.ID)
		}
		if err := validateSandboxRuntime(woodpeckerWorkloadModuleID, actual, path+"."+want.ID); err != nil {
			return err
		}
		actualEnv := maps.Clone(actual.Environment)
		actualSecretEnv := maps.Clone(actual.SecretEnvironment)
		if want.ID == "woodpecker-server" && rendered {
			rootURL, err := applicationHTTPSRootURL(deliveryRoute)
			if err != nil {
				return err
			}
			expectedHost := strings.TrimRight(rootURL, "/")
			if actualEnv["WOODPECKER_HOST"] != expectedHost {
				return fail(ErrInvalidPlan, path+".woodpecker-server", "WOODPECKER_HOST must match the validated HTTPS delivery route")
			}
			delete(actualEnv, "WOODPECKER_HOST")
			hasGitea := actualEnv["WOODPECKER_GITEA"] == "true"
			hasForgejo := actualEnv["WOODPECKER_FORGEJO"] == "true"
			if hasGitea == hasForgejo {
				return fail(ErrInvalidPlan, path+".woodpecker-server", "Woodpecker must bind exactly one of Gitea or Forgejo")
			}
			if hasGitea {
				if _, err := validateWoodpeckerForgeURL(actualEnv["WOODPECKER_GITEA_URL"], path+".woodpecker-server.WOODPECKER_GITEA_URL"); err != nil {
					return err
				}
				if actualSecretEnv["WOODPECKER_GITEA_CLIENT"] != "forge-client" || actualSecretEnv["WOODPECKER_GITEA_SECRET"] != "forge-secret" {
					return fail(ErrInvalidPlan, path+".woodpecker-server", "Woodpecker Gitea OAuth secret bindings differ from the closed contract")
				}
				delete(actualEnv, "WOODPECKER_GITEA")
				delete(actualEnv, "WOODPECKER_GITEA_URL")
				delete(actualSecretEnv, "WOODPECKER_GITEA_CLIENT")
				delete(actualSecretEnv, "WOODPECKER_GITEA_SECRET")
			} else {
				if _, err := validateWoodpeckerForgeURL(actualEnv["WOODPECKER_FORGEJO_URL"], path+".woodpecker-server.WOODPECKER_FORGEJO_URL"); err != nil {
					return err
				}
				if actualSecretEnv["WOODPECKER_FORGEJO_CLIENT"] != "forge-client" || actualSecretEnv["WOODPECKER_FORGEJO_SECRET"] != "forge-secret" {
					return fail(ErrInvalidPlan, path+".woodpecker-server", "Woodpecker Forgejo OAuth secret bindings differ from the closed contract")
				}
				delete(actualEnv, "WOODPECKER_FORGEJO")
				delete(actualEnv, "WOODPECKER_FORGEJO_URL")
				delete(actualSecretEnv, "WOODPECKER_FORGEJO_CLIENT")
				delete(actualSecretEnv, "WOODPECKER_FORGEJO_SECRET")
			}
		}
		if !sameEnvironment(actualEnv, want.Environment) || !sameEnvironment(actualSecretEnv, want.SecretEnvironment) {
			return fail(ErrInvalidPlan, path+"."+want.ID, "Woodpecker environment differs from the closed "+woodpeckerRelease+" contract")
		}
		actual.Environment, actual.SecretEnvironment = maps.Clone(want.Environment), maps.Clone(want.SecretEnvironment)
		if !reflect.DeepEqual(actual, want) {
			return fail(ErrInvalidPlan, path+"."+want.ID, "Woodpecker runtime graph differs from the closed "+woodpeckerRelease+" contract")
		}
	}
	return nil
}

func validateWoodpeckerServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != woodpeckerWorkloadRef || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != woodpeckerServerPort ||
		endpoint.RequiredPrivilege != "user" || endpoint.OriginSelector != "control-authority-site" ||
		endpoint.HealthRef != "woodpecker-http" || endpoint.IngressAuth != "forward-auth" ||
		endpoint.Data.BindingRef != woodpeckerWorkloadRef || endpoint.Data.Locality != "primary-site" ||
		!exactStringList(endpoint.Data.RequiredClasses, []string{"personal"}) ||
		!exactStringList(endpoint.AllowedIngressProtocols, []string{"https"}) ||
		!sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private"}) {
		return fail(ErrInvalidPlan, path, "route authority differs from the governed private Woodpecker endpoint")
	}
	return nil
}

// --- Redroid (ephemeral Linux KVM + Android binder container, ADB TCP 5555) ---

func redroidWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|RedroidWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:redroid|host-kernel:kvm,android-binder|android-init:privileged|health:boot-completed-and-adb-tcp-5555|storage:ephemeral-no-backup|release:` +
		redroidRelease + `|secret-material:not-included`
}

func RedroidWorkloadBundleRendererContract() RendererContract {
	return workloadBundleContract(redroidWorkloadTemplateRef, redroidWorkloadVersion, redroidWorkloadRendererSchema())
}

type redroidWorkloadBundleRenderer struct{ contract RendererContract }

func newRedroidWorkloadBundleRenderer() redroidWorkloadBundleRenderer {
	return redroidWorkloadBundleRenderer{contract: RedroidWorkloadBundleRendererContract()}
}

func (r redroidWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateRedroidWorkloadUnit(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.redroid-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: redroidWorkloadOutputRef, Bytes: append(data, '\n')}}, nil
}

func ParseRedroidWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	path := "redroidWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed Redroid workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "RedroidWorkloadBundle" ||
		bundle.Workload.Ref != redroidWorkloadRef || bundle.Workload.AlternativeRef != "redroid" ||
		bundle.Workload.ModuleRef != redroidWorkloadModuleID || bundle.Workload.Release != redroidRelease ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != redroidWorkloadUnitID ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed Redroid "+redroidRelease+" contract")
	}
	if len(bundle.SecretRefs) != 0 || len(bundle.ConfigFiles) != 0 {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "Redroid receives no secret or mounted config file")
	}
	if bundle.DeliveryRoute != nil {
		return SingleContainerWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".deliveryRoute", "Redroid is accessed privately over ADB and is never HTTP-routed")
	}
	if err := validateRedroidRuntimeComponents(bundle.Components, path+".components"); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	if err := validateRedroidServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	descriptor := SingleContainerWorkloadBundleDescriptor{
		WorkloadRef: redroidWorkloadRef, ModuleRef: redroidWorkloadModuleID, Release: redroidRelease,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		Components: make([]SelectedPaaSWorkloadComponentDescriptor, len(bundle.Components)),
	}
	for index, component := range bundle.Components {
		descriptor.Components[index] = SelectedPaaSWorkloadComponentDescriptor{
			ID: component.ID, Lifecycle: component.Lifecycle,
			ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest,
		}
	}
	return descriptor, nil
}

//nolint:gocyclo // One closed-contract check per render-unit field.
func validateRedroidWorkloadUnit(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + redroidWorkloadModuleID + ".renderUnits." + redroidWorkloadUnitID
	if unit.ModuleID() != redroidWorkloadModuleID || unit.ID() != redroidWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", redroidWorkloadModuleID, redroidWorkloadUnitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef ||
		unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version ||
		unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered Redroid workload contract")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" ||
		!hasEngine || engine != "docker" || !hasImage || imageRef != redroidImageRef ||
		!hasDigest || imageDigest != redroidImageDigest || !hasEntry || entry != redroidWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity must match the exact Redroid "+redroidRelease+" contract")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
		!exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) ||
		!exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Redroid requires one exact node-local target")
	}
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Redroid receives no host Docker daemon or socket authority")
	}
	deliveryRoute, err := validateApplicationDeliveryRouteInput(unit, redroidWorkloadModuleID, redroidWorkloadRef, redroidADBPort, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if deliveryRoute != nil {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Redroid is accessed privately over ADB and is never HTTP-routed")
	}
	if !emptyJSONObject(unit.SecretRefsJSON()) || len(unit.SecretInputRefs()) != 0 ||
		!emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "Redroid bundle accepts no secret, free input or host authority")
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil ||
		placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != redroidWorkloadOutputRef {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", redroidWorkloadOutputRef)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return selectedPaaSWorkloadBundle{}, wrap(ErrInvalidPlan, path+".runtime.components", "decode closed Redroid component graph", err)
	}
	if err := validateRedroidRuntimeComponents(components, path+".runtime.components"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact Redroid endpoint")
	}
	if err := validateRedroidServiceEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	bundle := selectedPaaSWorkloadBundle{
		APIVersion: "stackkit.workload-bundle/v2", Kind: "RedroidWorkloadBundle",
		SecretRefs: map[string]string{}, Components: components, Route: endpoints[0],
	}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = redroidWorkloadRef, "redroid"
	bundle.Workload.ModuleRef, bundle.Workload.Release = redroidWorkloadModuleID, redroidRelease
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter = "selected-application-adapter"
	bundle.Ownership.ProviderLifecycle = "not-owned"
	bundle.Ownership.Credentials = "opaque-references-only"
	return bundle, nil
}

func redroidExpectedComponent() selectedPaaSRuntimeComponent {
	command, err := pinnedStringListClone(redroidCommandJSON)
	if err != nil {
		panic(err)
	}
	return selectedPaaSRuntimeComponent{
		ID: "redroid", Role: "application", Lifecycle: "daemon", Egress: true,
		HostKernelCapabilities: []string{HostKernelCapabilityKVM, HostKernelCapabilityAndroidBinder},
		Image:                  selectedPaaSRuntimeImage{Ref: redroidImageRef, Digest: redroidImageDigest},
		DependsOn:              []string{}, NetworkRefs: []string{"redroid-internal"},
		Command:   command,
		Volumes:   []selectedPaaSRuntimeVolume{{ID: "data", Target: "/data", Class: "cache", Backup: false}},
		Health:    selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"/system/bin/sh", "-ec", `[ "$(/system/bin/getprop sys.boot_completed)" = "1" ]`}},
		Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "2g", CPUs: 2},
	}
}

func validateRedroidRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "Redroid runtime graph differs from the closed "+redroidRelease+" contract")
	}
	actual := components[0]
	if err := validateHostKernelCapabilities(redroidWorkloadModuleID, actual, path); err != nil {
		return err
	}
	expected := redroidExpectedComponent()
	byID := func(a, b selectedPaaSRuntimeVolume) int { return strings.Compare(a.ID, b.ID) }
	actual.Volumes = slices.SortedFunc(slices.Values(actual.Volumes), byID)
	expected.Volumes = slices.SortedFunc(slices.Values(expected.Volumes), byID)
	if !reflect.DeepEqual(actual, expected) {
		return fail(ErrInvalidPlan, path, "Redroid runtime graph differs from the closed "+redroidRelease+" contract")
	}
	return nil
}

func validateRedroidServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != redroidWorkloadRef || endpoint.UpstreamProtocol != "tcp" || endpoint.TargetPort != redroidADBPort ||
		endpoint.RequiredPrivilege != "admin" || endpoint.OriginSelector != "control-authority-site" ||
		endpoint.HealthRef != "redroid-adb" || endpoint.IngressAuth != "forward-auth" ||
		endpoint.Data.BindingRef != "" || len(endpoint.Data.RequiredClasses) != 0 ||
		!exactStringList(endpoint.AllowedIngressProtocols, []string{"tcp"}) ||
		!sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private"}) {
		return fail(ErrInvalidPlan, path, "route authority differs from the governed private Redroid ADB endpoint")
	}
	return nil
}

func init() { registerSingleContainerApplication("OpenCode", opencodeWorkload) }

func init() {
	registerApplication(func() Application {
		renderer := newWoodpeckerWorkloadBundleRenderer()
		return Application{
			Slug: "woodpecker", Name: "Woodpecker CI", WorkloadRef: "dev-ci",
			EntryComponent: "woodpecker-server",
			contract:       renderer.contract, renderer: renderer, parse: ParseWoodpeckerWorkloadBundle,
		}
	})
}

func init() {
	registerApplication(func() Application {
		application := singleContainerApplication("Forgejo Runner", forgejoRunnerWorkload())
		application.ExpectedStatuses = []int{200, 404}
		return application
	})
}

func init() {
	registerApplication(func() Application {
		renderer := newRedroidWorkloadBundleRenderer()
		return Application{
			Slug: "redroid", Name: "Redroid", WorkloadRef: "dev-test-devices",
			HealthRef: "redroid-adb", HealthKind: "tcp",
			contract: renderer.contract, renderer: renderer, parse: ParseRedroidWorkloadBundle,
		}
	})
}

func init() { registerSingleContainerApplication("dockur/windows", dockurWindowsWorkload) }

func init() { registerSingleContainerApplication("Browserless", browserlessWorkload) }
