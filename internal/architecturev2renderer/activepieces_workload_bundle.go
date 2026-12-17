package architecturev2renderer

import (
	"context"
	"encoding/json"
	"reflect"
)

const (
	activepiecesWorkloadModuleID    = "stackkits-activepieces-runtime"
	activepiecesWorkloadRef         = "automation-workflows"
	activepiecesWorkloadUnitID      = "activepieces"
	activepiecesWorkloadTemplateRef = "builtin://workloads/activepieces/bundle/v1.json"
	activepiecesWorkloadVersion     = "1.0.0"
	activepiecesWorkloadOutputRef   = "workloads/activepieces/bundle.json"
	activepiecesHTTPPort            = 80

	activepiecesEntrypointCommand = `pw="$(cat "$STACKKIT_DB_PASSWORD_FILE")"; jwt="$(cat "$STACKKIT_JWT_SECRET_FILE")"; hash="$(sha256sum "$STACKKIT_ENCRYPTION_KEY_FILE")"; key="$(printf '%s' "$hash" | cut -c1-32)"; [ -n "$pw" ] && [ -n "$jwt" ] && [ "${#key}" -eq 32 ]; export AP_POSTGRES_PASSWORD="$pw" AP_JWT_SECRET="$jwt" AP_ENCRYPTION_KEY="$key"; exec tini -- ./docker-entrypoint.sh`
)

var activepiecesSecretFiles = []selectedPaaSSecretFile{
	custodyFile("database-password", "STACKKIT_DB_PASSWORD_FILE"),
	custodyFile("encryption-key", "STACKKIT_ENCRYPTION_KEY_FILE"),
	custodyFile("jwt-secret", "STACKKIT_JWT_SECRET_FILE"),
}

var activepiecesPostgresSecretFiles = []selectedPaaSSecretFile{
	custodyFile("database-password", "POSTGRES_PASSWORD_FILE"),
}

const activepiecesWorkloadRendererSchema = `stackkit.workload-bundle/v2|ActivepiecesWorkloadBundle|application-adapter|route:authority-bound-module-route-v1:optional:private-only|provider-lifecycle:not-owned|components:activepieces,postgres,valkey|health:http-api-v1-health-80|release:` +
	activepiecesRelease + `|secret-material:not-included|encryption-key:custody-sha256-32hex|sandbox:code-only|edition:ce|telemetry:disabled|ingress:native`

// ActivepiecesWorkloadBundleDescriptor is the closed, credential-free runtime
// artifact accepted by the selected application adapter for MIT-core Activepieces.
type ActivepiecesWorkloadBundleDescriptor struct {
	WorkloadRef string
	ModuleRef   string
	Release     string
	SiteRef     string
	NodeRef     string
	InstanceRef string
	Components  []SelectedPaaSWorkloadComponentDescriptor
	Route       ApplicationDeliveryRouteDescriptor
}

func ActivepiecesWorkloadBundleRendererContract() RendererContract {
	return workloadBundleContract(activepiecesWorkloadTemplateRef, activepiecesWorkloadVersion, activepiecesWorkloadRendererSchema)
}

type activepiecesWorkloadBundleRenderer struct{ contract RendererContract }

func newActivepiecesWorkloadBundleRenderer() activepiecesWorkloadBundleRenderer {
	return activepiecesWorkloadBundleRenderer{contract: ActivepiecesWorkloadBundleRendererContract()}
}

func (r activepiecesWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateActivepiecesWorkloadUnit(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.activepieces-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: activepiecesWorkloadOutputRef, Bytes: append(data, '\n')}}, nil
}

// ParseActivepiecesWorkloadBundle validates the closed artifact before a
// runtime owner may consume it. Secret values remain opaque references.
func ParseActivepiecesWorkloadBundle(data []byte) (ActivepiecesWorkloadBundleDescriptor, error) {
	path := "activepiecesWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return ActivepiecesWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed activepieces workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "ActivepiecesWorkloadBundle" ||
		bundle.Workload.Ref != activepiecesWorkloadRef || bundle.Workload.AlternativeRef != "activepieces" ||
		bundle.Workload.ModuleRef != activepiecesWorkloadModuleID || bundle.Workload.Release != activepiecesRelease ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != activepiecesWorkloadUnitID ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return ActivepiecesWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed activepieces contract")
	}
	if !validActivepiecesSecretRefs(bundle.SecretRefs) || len(bundle.ConfigFiles) != 0 {
		return ActivepiecesWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "requires only database-password, encryption-key and jwt-secret and no startup file")
	}
	frontendURL := ""
	if bundle.DeliveryRoute != nil {
		if err := validateActivepiecesDeliveryRoute(*bundle.DeliveryRoute, path+".deliveryRoute"); err != nil {
			return ActivepiecesWorkloadBundleDescriptor{}, err
		}
		var err error
		frontendURL, err = applicationHTTPSRootURL(bundle.DeliveryRoute)
		if err != nil {
			return ActivepiecesWorkloadBundleDescriptor{}, err
		}
	}
	components, err := validateActivepiecesRuntimeComponents(bundle.Components, path+".components", frontendURL)
	if err != nil {
		return ActivepiecesWorkloadBundleDescriptor{}, err
	}
	if err := validateActivepiecesServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return ActivepiecesWorkloadBundleDescriptor{}, err
	}
	descriptor := ActivepiecesWorkloadBundleDescriptor{
		WorkloadRef: activepiecesWorkloadRef, ModuleRef: activepiecesWorkloadModuleID, Release: activepiecesRelease,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		Components: make([]SelectedPaaSWorkloadComponentDescriptor, len(components)),
	}
	if bundle.DeliveryRoute != nil {
		descriptor.Route = bundle.DeliveryRoute.descriptor()
	}
	for index, component := range components {
		descriptor.Components[index] = SelectedPaaSWorkloadComponentDescriptor{
			ID: component.ID, Lifecycle: component.Lifecycle, ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest,
		}
	}
	return descriptor, nil
}

//nolint:gocyclo // One boundary validates the complete governed service graph.
func validateActivepiecesWorkloadUnit(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + activepiecesWorkloadModuleID + ".renderUnits." + activepiecesWorkloadUnitID
	if unit.ModuleID() != activepiecesWorkloadModuleID || unit.ID() != activepiecesWorkloadUnitID ||
		unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef || unit.TemplateRef() != contract.TemplateRef ||
		unit.Version() != contract.Version || unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit identity differs from the registered activepieces contract")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" || !hasEngine || engine != "docker" ||
		!hasImage || imageRef != activepiecesImageRef || !hasDigest || imageDigest != activepiecesImageDigest || !hasEntry || entry != activepiecesWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity differs from the pinned activepieces image")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode || !exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) || !exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "activepieces requires one exact node-local target")
	}
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "application adapter receives no daemon or socket authority")
	}
	deliveryRoute, err := validateApplicationDeliveryRouteInput(unit, activepiecesWorkloadModuleID, activepiecesWorkloadRef, activepiecesHTTPPort, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	frontendURL := ""
	if deliveryRoute != nil {
		if err := validateActivepiecesDeliveryRoute(*deliveryRoute, path+".inputs"); err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
		frontendURL, err = applicationHTTPSRootURL(deliveryRoute)
		if err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
	}
	if !sameStringSet(unit.SecretInputRefs(), []string{"database-password", "encryption-key", "jwt-secret"}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "activepieces requires database-password, encryption-key and jwt-secret slots")
	}
	secretRefs := map[string]string{}
	if err := decodeStrict(unit.SecretRefsJSON(), &secretRefs); err != nil || !validActivepiecesSecretRefs(secretRefs) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".secretRefs", "requires declared opaque secret references")
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".interfaces", "activepieces receives no host or runtime-network authority")
	}
	var placement struct{ Scope, Cardinality string }
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil || placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != activepiecesWorkloadOutputRef {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", activepiecesWorkloadOutputRef)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return selectedPaaSWorkloadBundle{}, wrap(ErrInvalidPlan, path+".runtime.components", "decode component graph", err)
	}
	components, err = validateActivepiecesRuntimeComponents(components, path+".runtime.components", "")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact activepieces endpoint")
	}
	if err := validateActivepiecesServiceEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if frontendURL != "" {
		for index := range components {
			if components[index].ID == activepiecesWorkloadUnitID {
				components[index].Environment["AP_FRONTEND_URL"] = frontendURL
				break
			}
		}
	}
	bundle := selectedPaaSWorkloadBundle{APIVersion: "stackkit.workload-bundle/v2", Kind: "ActivepiecesWorkloadBundle", SecretRefs: secretRefs, Components: components, Route: endpoints[0], DeliveryRoute: deliveryRoute}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = activepiecesWorkloadRef, "activepieces"
	bundle.Workload.ModuleRef, bundle.Workload.Release = activepiecesWorkloadModuleID, activepiecesRelease
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter, bundle.Ownership.ProviderLifecycle, bundle.Ownership.Credentials = "selected-application-adapter", "not-owned", "opaque-references-only"
	return bundle, nil
}

// The Activepieces editor stays private by default (local or remote-private
// HTTPS only) and authenticates users natively.
func validateActivepiecesDeliveryRoute(route applicationDeliveryRoute, path string) error {
	if err := validateParsedApplicationDeliveryRoute(route, activepiecesWorkloadModuleID, activepiecesWorkloadRef, activepiecesHTTPPort, path); err != nil {
		return err
	}
	if (route.Exposure != "local" && route.Exposure != "remote-private") || (route.IngressAuth != "" && route.IngressAuth != "native") {
		return fail(ErrInvalidPlan, path, "the activepieces editor route must be private and authenticate natively")
	}
	return nil
}

func activepiecesExpectedEnvironment(frontendURL string) map[string]string {
	env := map[string]string{
		"AP_CONTAINER_TYPE":        "WORKER_AND_APP",
		"AP_PORT":                  "80",
		"AP_EDITION":               "ce",
		"AP_EXECUTION_MODE":        "SANDBOX_CODE_ONLY",
		"AP_TELEMETRY_ENABLED":     "false",
		"AP_CLOUD_AUTH_ENABLED":    "false",
		"AP_DB_TYPE":               "POSTGRES",
		"AP_POSTGRES_HOST":         "activepieces-postgres",
		"AP_POSTGRES_PORT":         "5432",
		"AP_POSTGRES_DATABASE":     "activepieces",
		"AP_POSTGRES_USERNAME":     "activepieces",
		"AP_REDIS_TYPE":            "STANDALONE",
		"AP_REDIS_HOST":            "activepieces-valkey",
		"AP_REDIS_PORT":            "6379",
		"AP_FILE_STORAGE_LOCATION": "DB",
		"AP_CONFIG_PATH":           "/root/.activepieces",
	}
	if frontendURL != "" {
		env["AP_FRONTEND_URL"] = frontendURL
	}
	return env
}

func validateActivepiecesRuntimeComponents(components []selectedPaaSRuntimeComponent, path, frontendURL string) ([]selectedPaaSRuntimeComponent, error) {
	if len(components) != 3 {
		return nil, fail(ErrInvalidPlan, path, "requires activepieces, PostgreSQL and Valkey")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"activepieces-internal"}) || c.HomeIdentityAccess != nil || c.PocketIDClient != nil ||
			len(c.RestoreActivationEnvironment) != 0 {
			return nil, fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "activepieces":
			if c.Role != "application" || !c.Egress || c.Image.Ref != activepiecesImageRef || c.Image.Digest != activepiecesImageDigest ||
				!exactStringList(c.DependsOn, []string{"activepieces-postgres", "activepieces-valkey"}) ||
				!exactStringList(c.Entrypoint, []string{"/bin/sh", "-ec"}) ||
				!exactStringList(c.Command, []string{activepiecesEntrypointCommand}) ||
				!reflect.DeepEqual(c.Environment, activepiecesExpectedEnvironment(frontendURL)) ||
				len(c.SecretEnvironment) != 0 ||
				!reflect.DeepEqual(c.SecretFiles, activepiecesSecretFiles) ||
				c.Health.Kind != "http" || c.Health.Path != "/api/v1/health" || c.Health.Port != activepiecesHTTPPort || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "data", "/root/.activepieces", true) {
				return nil, fail(ErrInvalidPlan, path, "activepieces image, sandbox, secret files, telemetry, database or persistence differs")
			}
		case "activepieces-postgres":
			if c.Role != "database" || c.Egress || c.Image.Ref != activepiecesPostgresImageRef || c.Image.Digest != activepiecesPostgresImageDigest ||
				len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || len(c.Command) != 0 || len(c.SecretEnvironment) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "activepieces", "POSTGRES_USER": "activepieces"}) ||
				!reflect.DeepEqual(c.SecretFiles, activepiecesPostgresSecretFiles) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "activepieces", "-d", "activepieces"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return nil, fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		case "activepieces-valkey":
			if c.Role != "cache" || c.Egress || c.Image.Ref != activepiecesValkeyImageRef || c.Image.Digest != activepiecesValkeyImageDigest ||
				len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || !exactStringList(c.Command, []string{"valkey-server"}) ||
				len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 || len(c.SecretFiles) != 0 ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"valkey-cli", "ping"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "cache", "/data", false) {
				return nil, fail(ErrInvalidPlan, path, "Valkey image, command or cache volume differs")
			}
		default:
			return nil, fail(ErrInvalidPlan, path, "unknown activepieces component")
		}
	}
	return components, nil
}

func validateActivepiecesServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != activepiecesWorkloadRef || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != activepiecesHTTPPort ||
		endpoint.RequiredPrivilege != "user" || endpoint.OriginSelector != "control-authority-site" || endpoint.HealthRef != "activepieces-http" ||
		endpoint.IngressAuth != "native" || endpoint.Data.BindingRef != activepiecesWorkloadRef || endpoint.Data.Locality != "primary-site" ||
		!exactStringList(endpoint.Data.RequiredClasses, []string{"personal"}) || !exactStringList(endpoint.AllowedIngressProtocols, []string{"https"}) ||
		!sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private"}) {
		return fail(ErrInvalidPlan, path, "activepieces route authority differs from the private native endpoint")
	}
	return nil
}

func validActivepiecesSecretRefs(refs map[string]string) bool {
	return len(refs) == 3 &&
		validSecretReference(refs["database-password"]) &&
		validSecretReference(refs["encryption-key"]) &&
		validSecretReference(refs["jwt-secret"])
}
