package architecturev2renderer

import (
	"context"
	"encoding/json"
	"reflect"
)

const (
	n8nWorkloadModuleID    = "stackkits-n8n-runtime"
	n8nWorkloadRef         = "automation-workflows"
	n8nWorkloadUnitID      = "n8n"
	n8nWorkloadTemplateRef = "builtin://workloads/n8n/bundle/v1.json"
	n8nWorkloadVersion     = "1.0.0"
	n8nWorkloadOutputRef   = "workloads/n8n/bundle.json"
	n8nHTTPPort            = 5678
)

const n8nWorkloadRendererSchema = `stackkit.workload-bundle/v2|N8nWorkloadBundle|application-adapter|route:authority-bound-module-route-v1:optional:private-only|provider-lifecycle:not-owned|components:n8n,postgres|health:http-healthz-readiness-5678|release:` +
	n8nRelease + `|secret-material:not-included|encryption-key:custody-file|telemetry:disabled|ingress:native`

// N8nWorkloadBundleDescriptor is the closed, credential-free runtime artifact
// accepted by the selected application adapter for owner-operated n8n.
type N8nWorkloadBundleDescriptor struct {
	WorkloadRef string
	ModuleRef   string
	Release     string
	SiteRef     string
	NodeRef     string
	InstanceRef string
	Components  []SelectedPaaSWorkloadComponentDescriptor
	Route       ApplicationDeliveryRouteDescriptor
}

func N8nWorkloadBundleRendererContract() RendererContract {
	return workloadBundleContract(n8nWorkloadTemplateRef, n8nWorkloadVersion, n8nWorkloadRendererSchema)
}

type n8nWorkloadBundleRenderer struct{ contract RendererContract }

func newN8nWorkloadBundleRenderer() n8nWorkloadBundleRenderer {
	return n8nWorkloadBundleRenderer{contract: N8nWorkloadBundleRendererContract()}
}

func (r n8nWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateN8nWorkloadUnit(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.n8n-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: n8nWorkloadOutputRef, Bytes: append(data, '\n')}}, nil
}

// ParseN8nWorkloadBundle validates the closed artifact before a runtime owner
// may consume it. Secret values remain opaque references.
func ParseN8nWorkloadBundle(data []byte) (N8nWorkloadBundleDescriptor, error) {
	path := "n8nWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return N8nWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed n8n workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "N8nWorkloadBundle" ||
		bundle.Workload.Ref != n8nWorkloadRef || bundle.Workload.AlternativeRef != "n8n" ||
		bundle.Workload.ModuleRef != n8nWorkloadModuleID || bundle.Workload.Release != n8nRelease ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != n8nWorkloadUnitID ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return N8nWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed n8n contract")
	}
	if !validN8nSecretRefs(bundle.SecretRefs) || len(bundle.ConfigFiles) != 0 {
		return N8nWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "requires only the database and encryption-key secrets and no startup file")
	}
	routeHost, webhookURL := "", ""
	if bundle.DeliveryRoute != nil {
		if err := validateN8nDeliveryRoute(*bundle.DeliveryRoute, path+".deliveryRoute"); err != nil {
			return N8nWorkloadBundleDescriptor{}, err
		}
		var err error
		webhookURL, err = applicationHTTPSRootURL(bundle.DeliveryRoute)
		if err != nil {
			return N8nWorkloadBundleDescriptor{}, err
		}
		routeHost = bundle.DeliveryRoute.Host
	}
	components, err := validateN8nRuntimeComponents(bundle.Components, path+".components", routeHost, webhookURL)
	if err != nil {
		return N8nWorkloadBundleDescriptor{}, err
	}
	if err := validateN8nServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return N8nWorkloadBundleDescriptor{}, err
	}
	descriptor := N8nWorkloadBundleDescriptor{
		WorkloadRef: n8nWorkloadRef, ModuleRef: n8nWorkloadModuleID, Release: n8nRelease,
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
func validateN8nWorkloadUnit(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + n8nWorkloadModuleID + ".renderUnits." + n8nWorkloadUnitID
	if unit.ModuleID() != n8nWorkloadModuleID || unit.ID() != n8nWorkloadUnitID ||
		unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef || unit.TemplateRef() != contract.TemplateRef ||
		unit.Version() != contract.Version || unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit identity differs from the registered n8n contract")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" || !hasEngine || engine != "docker" ||
		!hasImage || imageRef != n8nImageRef || !hasDigest || imageDigest != n8nImageDigest || !hasEntry || entry != n8nWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity differs from the pinned n8n image")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode || !exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) || !exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "n8n requires one exact node-local target")
	}
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "application adapter receives no daemon or socket authority")
	}
	deliveryRoute, err := validateApplicationDeliveryRouteInput(unit, n8nWorkloadModuleID, n8nWorkloadRef, n8nHTTPPort, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	routeHost, webhookURL := "", ""
	if deliveryRoute != nil {
		if err := validateN8nDeliveryRoute(*deliveryRoute, path+".inputs"); err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
		webhookURL, err = applicationHTTPSRootURL(deliveryRoute)
		if err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
		routeHost = deliveryRoute.Host
	}
	if !sameStringSet(unit.SecretInputRefs(), []string{"database-password", "encryption-key"}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".inputs", "n8n requires the database and encryption-key secret slots")
	}
	secretRefs := map[string]string{}
	if err := decodeStrict(unit.SecretRefsJSON(), &secretRefs); err != nil || !validN8nSecretRefs(secretRefs) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".secretRefs", "requires declared opaque secret references")
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".interfaces", "n8n receives no host or runtime-network authority")
	}
	var placement struct{ Scope, Cardinality string }
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil || placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != n8nWorkloadOutputRef {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", n8nWorkloadOutputRef)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return selectedPaaSWorkloadBundle{}, wrap(ErrInvalidPlan, path+".runtime.components", "decode component graph", err)
	}
	components, err = validateN8nRuntimeComponents(components, path+".runtime.components", "", "")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact n8n endpoint")
	}
	if err := validateN8nServiceEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if routeHost != "" {
		for index := range components {
			if components[index].ID == n8nWorkloadUnitID {
				components[index].Environment["N8N_HOST"] = routeHost
				components[index].Environment["N8N_WEBHOOK_URL"] = webhookURL
				break
			}
		}
	}
	bundle := selectedPaaSWorkloadBundle{APIVersion: "stackkit.workload-bundle/v2", Kind: "N8nWorkloadBundle", SecretRefs: secretRefs, Components: components, Route: endpoints[0], DeliveryRoute: deliveryRoute}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = n8nWorkloadRef, "n8n"
	bundle.Workload.ModuleRef, bundle.Workload.Release = n8nWorkloadModuleID, n8nRelease
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter, bundle.Ownership.ProviderLifecycle, bundle.Ownership.Credentials = "selected-application-adapter", "not-owned", "opaque-references-only"
	return bundle, nil
}

// The n8n editor stays private by default (local or remote-private HTTPS only)
// and authenticates users natively.
func validateN8nDeliveryRoute(route applicationDeliveryRoute, path string) error {
	if err := validateParsedApplicationDeliveryRoute(route, n8nWorkloadModuleID, n8nWorkloadRef, n8nHTTPPort, path); err != nil {
		return err
	}
	if (route.Exposure != "local" && route.Exposure != "remote-private") || (route.IngressAuth != "" && route.IngressAuth != "native") {
		return fail(ErrInvalidPlan, path, "the n8n editor route must be private and authenticate natively")
	}
	return nil
}

func n8nExpectedEnvironment(routeHost, webhookURL string) map[string]string {
	env := map[string]string{
		"DB_TYPE":                               "postgresdb",
		"DB_POSTGRESDB_HOST":                    "n8n-postgres",
		"DB_POSTGRESDB_PORT":                    "5432",
		"DB_POSTGRESDB_DATABASE":                "n8n",
		"DB_POSTGRESDB_USER":                    "n8n",
		"N8N_PORT":                              "5678",
		"N8N_PROTOCOL":                          "https",
		"N8N_PROXY_HOPS":                        "1",
		"N8N_SECURE_COOKIE":                     "true",
		"N8N_ENFORCE_SETTINGS_FILE_PERMISSIONS": "true",
		"N8N_DIAGNOSTICS_ENABLED":               "false",
		"N8N_VERSION_NOTIFICATIONS_ENABLED":     "false",
		"N8N_PERSONALIZATION_ENABLED":           "false",
		"N8N_HIRING_BANNER_ENABLED":             "false",
	}
	if routeHost != "" {
		env["N8N_HOST"] = routeHost
		env["N8N_WEBHOOK_URL"] = webhookURL
	}
	return env
}

func validateN8nRuntimeComponents(components []selectedPaaSRuntimeComponent, path, routeHost, webhookURL string) ([]selectedPaaSRuntimeComponent, error) {
	if len(components) != 2 {
		return nil, fail(ErrInvalidPlan, path, "requires n8n and PostgreSQL")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || len(c.Entrypoint) != 0 || len(c.Command) != 0 || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"n8n-internal"}) || c.HomeIdentityAccess != nil || c.PocketIDClient != nil ||
			len(c.SecretFiles) != 0 || len(c.RestoreActivationEnvironment) != 0 {
			return nil, fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "n8n":
			if c.Role != "application" || !c.Egress || c.Image.Ref != n8nImageRef || c.Image.Digest != n8nImageDigest ||
				!exactStringList(c.DependsOn, []string{"n8n-postgres"}) ||
				!reflect.DeepEqual(c.Environment, n8nExpectedEnvironment(routeHost, webhookURL)) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"DB_POSTGRESDB_PASSWORD": "database-password", "N8N_ENCRYPTION_KEY": "encryption-key"}) ||
				c.Health.Kind != "http" || c.Health.Path != "/healthz/readiness" || c.Health.Port != n8nHTTPPort || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "data", "/home/node/.n8n", true) {
				return nil, fail(ErrInvalidPlan, path, "n8n image, encryption key, telemetry, database or persistence differs")
			}
		case "n8n-postgres":
			if c.Role != "database" || c.Egress || c.Image.Ref != n8nPostgresImageRef || c.Image.Digest != n8nPostgresImageDigest || len(c.DependsOn) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "n8n", "POSTGRES_USER": "n8n"}) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password"}) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "n8n", "-d", "n8n"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return nil, fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		default:
			return nil, fail(ErrInvalidPlan, path, "unknown n8n component")
		}
	}
	return components, nil
}

func validateN8nServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != n8nWorkloadRef || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != n8nHTTPPort ||
		endpoint.RequiredPrivilege != "user" || endpoint.OriginSelector != "control-authority-site" || endpoint.HealthRef != "n8n-http" ||
		endpoint.IngressAuth != "native" || endpoint.Data.BindingRef != n8nWorkloadRef || endpoint.Data.Locality != "primary-site" ||
		!exactStringList(endpoint.Data.RequiredClasses, []string{"personal"}) || !exactStringList(endpoint.AllowedIngressProtocols, []string{"https"}) ||
		!sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private"}) {
		return fail(ErrInvalidPlan, path, "n8n route authority differs from the private native endpoint")
	}
	return nil
}

func validN8nSecretRefs(refs map[string]string) bool {
	return len(refs) == 2 && validSecretReference(refs["database-password"]) && validSecretReference(refs["encryption-key"])
}

func init() {
	// Both n8n (DB_POSTGRESDB_PASSWORD_FILE, N8N_ENCRYPTION_KEY_FILE) and
	// PostgreSQL (POSTGRES_PASSWORD_FILE) natively read _FILE secret paths.
	nativeDockerSecretReaders[n8nWorkloadModuleID] = map[string]nativeDockerSecretReader{
		"n8n":          {FileSuffix: true},
		"n8n-postgres": {FileSuffix: true},
	}
}
