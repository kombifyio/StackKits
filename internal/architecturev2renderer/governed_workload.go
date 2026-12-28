package architecturev2renderer

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
)

const workloadCredentialCustody = "opaque-references-only"

// governedWorkload is the closed contract of one application bundle. The plan
// carries the component graph; the workload admits it and wraps it with its
// target, route and opaque secret references. Everything an application does
// not name here is refused.
type governedWorkload struct {
	kind, name, slug, workloadRef  string
	release, imageRef, imageDigest string
	// closed derives these from the slug unless the application names them.
	moduleID, unitID, entry, alternativeRef     string
	apiVersion, templateRef, version, outputRef string
	// schema identifies the bundle contract; changing it changes the
	// contract hash and re-resolves every plan.
	schema string
	// The parser still reads bundles of this earlier apiVersion, at
	// earlierRelease when it names one.
	earlierAPIVersion, earlierRelease string

	endpoint      governedWorkloadEndpoint
	secretSlots   []string
	secretRefPins map[string]string
	// secretRefsRule validates bundle.SecretRefs during parse when optional
	// components or add-ons dynamically extend the declared secret slots.
	secretRefsRule func(map[string]string, []selectedPaaSRuntimeComponent, string) error
	// resolveRelease derives the entry image and release when an application
	// admits an owner-selected image pin instead of a static catalog pin.
	resolveRelease func(*RenderUnit, governedWorkloadInputs, []selectedPaaSRuntimeComponent, string) (imageRef, imageDigest, release string, err error)
	// routeRequired refuses a bundle without a delivery route.
	routeRequired bool
	// routeRule further restricts a declared delivery route.
	routeRule func(*applicationDeliveryRoute, string) error
	// private pins forward-auth ingress, the local and remote-private
	// exposures and a delivery route that is never public.
	private bool
	// configFiles are the governed read-only files every bundle carries.
	configFiles func() []selectedPaaSConfigFile
	// companionSecrets admits, in a rendered bundle, the secret references
	// of the companion wiring next to the declared slots.
	companionSecrets bool
	// originEnv is the entry component's variable that receives the HTTPS
	// origin of the delivery route, with a trailing slash unless originBare.
	originEnv  string
	originBare bool
	// originOptional sets the origin only when a delivery route is declared.
	originOptional bool
	// originUnsetAdmitted lets the parser read a routed bundle of an earlier
	// release that carries no origin; an origin it does carry must still match.
	originUnsetAdmitted bool

	// inputs reads the unit's public inputs; the default is the delivery
	// route alone.
	inputs governedInputReader
	// components admits the component graph in the form the plan declares it.
	components func([]selectedPaaSRuntimeComponent, string) error
	// materialize adds what only the inputs know to a freshly built bundle.
	materialize func(RenderUnit, governedWorkloadInputs, *selectedPaaSWorkloadBundle, string) error
	// rendered admits what materialize added to a rendered bundle and removes
	// it from the given copies of the bundle and of its component graph. A
	// configuration file or a host, daemon, compute or data projection that
	// remains is refused.
	rendered func(*selectedPaaSWorkloadBundle, []selectedPaaSRuntimeComponent, string) error
	// These carry the catalog identity where it differs from the default of
	// the same Application field.
	artifactRef           string
	healthKind            string
	expectedStatuses      []int
	admitsEarlierContract bool
	healthPin             *ApplicationHealthPin
	maxBundleBytes        int

	// describe adds application fields to the parsed descriptor.
	describe func(selectedPaaSWorkloadBundle, *WorkloadBundleDescriptor)
}

// governedWorkloadEndpoint is the one service endpoint of an application; its
// service and data binding are the workload. The health ref defaults to
// "<slug>-http", the privilege to "user", the origin selector to
// "control-authority-site", the protocols to http and https, the exposures to
// every exposure.
type governedWorkloadEndpoint struct {
	port                 int
	upstreamProtocol     string
	healthRef, privilege string
	originSelector       string
	// ingressAuth pins the endpoint's ingress authentication.
	ingressAuth string
	// unbound endpoints carry no data binding.
	unbound              bool
	dataClasses          []string
	protocols, exposures []string
}

type governedInputReader func(governedWorkload, RenderUnit, string) (governedWorkloadInputs, error)

type governedWorkloadInputs struct {
	route          *applicationDeliveryRoute
	mediaRoot      string
	computeProfile json.RawMessage
	settings       map[string]json.RawMessage
	companions     []workloadCompanion
}

func (w governedWorkload) closed() governedWorkload {
	for field, value := range map[*string]string{
		&w.moduleID: "stackkits-" + w.slug + "-runtime", &w.unitID: w.slug, &w.alternativeRef: w.slug,
		&w.apiVersion: "stackkit.workload-bundle/v2", &w.outputRef: "workloads/" + w.slug + "/bundle.json",
		&w.endpoint.healthRef: w.slug + "-http", &w.endpoint.privilege: "user",
		&w.endpoint.originSelector: "control-authority-site", &w.endpoint.upstreamProtocol: "http",
	} {
		if *field == "" {
			*field = value
		}
	}
	if w.entry == "" {
		w.entry = w.unitID
	}
	if w.endpoint.protocols == nil {
		w.endpoint.protocols = []string{"http", "https"}
	}
	if w.private {
		w.endpoint.ingressAuth, w.routeRule = "forward-auth", w.neverPublic
		w.endpoint.exposures = []string{"local", "remote-private"}
	}
	if w.endpoint.exposures == nil {
		w.endpoint.exposures = []string{"local", "remote-private", "public"}
	}
	return w
}

func (w governedWorkload) contract() RendererContract {
	if w.templateRef == "" && w.version == "" {
		return embeddedWorkloadContract(w.moduleID, w.unitID, w.schema)
	}
	return workloadBundleContract(w.templateRef, w.version, w.schema)
}

type governedWorkloadRenderer struct {
	workload governedWorkload
	contract RendererContract
}

func (r governedWorkloadRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := r.workload.build(unit, r.contract)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer."+r.workload.unitID+"-workload", "marshal governed workload bundle", err)
	}
	return []UnitOutput{{Ref: r.workload.outputRef, Bytes: append(data, '\n')}}, nil
}

func (w governedWorkload) build(unit RenderUnit, contract RendererContract) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + w.moduleID + ".renderUnits." + w.unitID
	var none selectedPaaSWorkloadBundle
	if unit.ModuleID() != w.moduleID || unit.ID() != w.unitID {
		return none, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", w.moduleID, w.unitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef ||
		unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version ||
		unit.ContractHash() != contract.ContractHash {
		return none, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered %s workload contract", w.name)
	}
	siteRef, nodeRef, err := w.validateRuntime(unit, path)
	if err != nil {
		return none, err
	}
	readInputs := w.inputs
	if readInputs == nil {
		readInputs = governedRouteInputs
	}
	inputs, err := readInputs(w, unit, path+".inputs")
	if err != nil {
		return none, err
	}
	if w.resolveRelease != nil {
		ref, digest, release, err := w.resolveRelease(&unit, inputs, nil, path)
		if err != nil {
			return none, err
		}
		unitRef, _ := unit.ContainerImageRef()
		unitDigest, _ := unit.ContainerImageDigest()
		if ref != unitRef || digest != unitDigest {
			return none, fail(ErrInvalidPlan, path+".runtime.image", "runtime image differs from the validated owner selection")
		}
		w.imageRef, w.imageDigest, w.release = ref, digest, release
	}
	if w.routeRequired && inputs.route == nil {
		return none, fail(ErrInvalidPlan, path+".inputs", "%s requires its declared delivery route", w.name)
	}
	if inputs.route != nil && w.routeRule != nil {
		if err := w.routeRule(inputs.route, path+".inputs.delivery-route"); err != nil {
			return none, err
		}
	}
	secretRefs := map[string]string{}
	if err := decodeStrict(unit.SecretRefsJSON(), &secretRefs); err != nil || secretRefs == nil ||
		!sameStringSet(unit.SecretInputRefs(), w.secretSlots) || !w.validSecretRefs(secretRefs) {
		return none, fail(ErrInvalidPlan, path+".secretRefs", "%s requires exactly its declared opaque secret references", w.name)
	}
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(unit.RuntimeComponentsJSON(), &components); err != nil {
		return none, wrap(ErrInvalidPlan, path+".runtime.components", "decode closed component graph", err)
	}
	if err := w.components(components, path+".runtime.components"); err != nil {
		return none, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return none, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact %s endpoint", w.name)
	}
	if err := w.validateEndpoint(endpoints[0], path+".serviceEndpoints"); err != nil {
		return none, err
	}
	bundle := selectedPaaSWorkloadBundle{
		APIVersion: w.apiVersion, Kind: w.kind,
		SecretRefs: secretRefs, Components: components, Route: endpoints[0], DeliveryRoute: inputs.route,
	}
	bundle.Workload.Ref, bundle.Workload.AlternativeRef = w.workloadRef, w.alternativeRef
	bundle.Workload.ModuleRef, bundle.Workload.Release = w.moduleID, w.release
	bundle.Workload.Delivery, bundle.Workload.EntryComponent = "application-adapter", w.entry
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter = "selected-application-adapter"
	bundle.Ownership.ProviderLifecycle = "not-owned"
	bundle.Ownership.Credentials = workloadCredentialCustody
	if w.configFiles != nil {
		bundle.ConfigFiles = w.configFiles()
	}
	if w.originEnv != "" && (inputs.route != nil || !w.originOptional) {
		origin, err := w.origin(inputs.route)
		if err != nil {
			return none, err
		}
		entry := w.entryIn(components)
		if entry == nil {
			return none, fail(ErrInvalidPlan, path+".runtime.components", "%s entry component is absent", w.name)
		}
		if _, declared := entry.Environment[w.originEnv]; declared {
			return none, fail(ErrInvalidPlan, path+".runtime.components", "%s comes only from the delivery route", w.originEnv)
		}
		if entry.Environment == nil {
			entry.Environment = map[string]string{}
		}
		entry.Environment[w.originEnv] = origin
	}
	if w.materialize != nil {
		if err := w.materialize(unit, inputs, &bundle, path); err != nil {
			return none, err
		}
	}
	return bundle, nil
}

// A bundle must identify the same kind of concrete target on creation and
// when it is read back from disk, even when no delivery route is present.
func completeWorkloadTarget(site, node, instance string) bool {
	return strings.TrimSpace(site) != "" && strings.TrimSpace(node) != "" && strings.TrimSpace(instance) != ""
}

// validateRuntime admits one container on one exact node with no daemon,
// socket, interface or runtime-network authority.
func (w governedWorkload) validateRuntime(unit RenderUnit, path string) (siteRef, nodeRef string, err error) {
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" ||
		!hasEngine || engine != "docker" || !hasImage || !hasDigest || !hasEntry || entry != w.entry ||
		(w.resolveRelease == nil && (imageRef != w.imageRef || imageDigest != w.imageDigest)) {
		return "", "", fail(ErrInvalidPlan, path+".runtime", "runtime identity must match the exact %s %s contract", w.name, w.release)
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
		!completeWorkloadTarget(siteRef, nodeRef, unit.InstanceID()) ||
		!exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) ||
		!exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return "", "", fail(ErrInvalidPlan, path+".instances", "%s requires one exact node-local target", w.name)
	}
	if selectedPaaSUnitHasDaemonAuthority(unit) {
		return "", "", fail(ErrInvalidPlan, path+".instances", "selected-PaaS workload receives no daemon or socket authority")
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return "", "", fail(ErrInvalidPlan, path+".interfaces", "%s receives no host, socket or runtime-network authority", w.name)
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil ||
		placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return "", "", fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != w.outputRef {
		return "", "", fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", w.outputRef)
	}
	return siteRef, nodeRef, nil
}

func (w governedWorkload) parse(data []byte) (WorkloadBundleDescriptor, error) {
	path := w.unitID + "WorkloadBundle"
	var none WorkloadBundleDescriptor
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return none, wrap(ErrInvalidPlan, path, "decode closed "+w.name+" workload bundle", err)
	}
	if !completeWorkloadTarget(bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef) {
		return none, fail(ErrInvalidPlan, path+".target", "%s requires an exact site, node, and instance target", w.name)
	}
	if w.earlierAPIVersion != "" && bundle.APIVersion == w.earlierAPIVersion {
		w.apiVersion = w.earlierAPIVersion
		if w.earlierRelease != "" {
			w.release = w.earlierRelease
		}
	}
	if w.resolveRelease != nil {
		ref, digest, release, err := w.resolveRelease(nil, governedWorkloadInputs{}, bundle.Components, path)
		if err != nil {
			return none, err
		}
		w.imageRef, w.imageDigest, w.release = ref, digest, release
	}
	if bundle.APIVersion != w.apiVersion || bundle.Kind != w.kind ||
		bundle.Workload.Ref != w.workloadRef || bundle.Workload.AlternativeRef != w.alternativeRef ||
		bundle.Workload.ModuleRef != w.moduleID || bundle.Workload.Release != w.release ||
		bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != w.entry ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != workloadCredentialCustody {
		return none, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed %s %s contract", w.name, w.release)
	}
	if w.configFiles != nil && !slices.Equal(bundle.ConfigFiles, w.configFiles()) {
		return none, fail(ErrInvalidPlan, path+".configFiles", "%s files differ from the governed renderer output", w.name)
	}
	if w.secretRefsRule != nil {
		if err := w.secretRefsRule(bundle.SecretRefs, bundle.Components, path+".secretRefs"); err != nil {
			return none, err
		}
	} else {
		checked := w
		if w.companionSecrets {
			slots, err := companionSecretSlotsOf(w.moduleID, bundle.Components)
			if err != nil {
				return none, fail(ErrInvalidPlan, path+".secretRefs", "%s companion secret wiring differs from its governed add-ons", w.name)
			}
			checked.secretSlots = append(slices.Clone(w.secretSlots), slots...)
		}
		if !checked.validSecretRefs(bundle.SecretRefs) {
			return none, fail(ErrInvalidPlan, path+".secretRefs", "%s requires exactly its declared opaque secret references", w.name)
		}
	}
	if err := w.validateEndpoint(bundle.Route, path+".route"); err != nil {
		return none, err
	}
	if bundle.DeliveryRoute != nil {
		if err := validateParsedApplicationDeliveryRoute(*bundle.DeliveryRoute, w.moduleID, w.workloadRef, w.endpoint.port, path+".deliveryRoute"); err != nil {
			return none, err
		}
		if w.routeRule != nil {
			if err := w.routeRule(bundle.DeliveryRoute, path+".deliveryRoute"); err != nil {
				return none, err
			}
		}
	} else if w.routeRequired {
		return none, fail(ErrInvalidPlan, path+".deliveryRoute", "%s requires its declared delivery route", w.name)
	}
	declared := cloneWorkloadComponents(bundle.Components)
	if w.originEnv != "" && (bundle.DeliveryRoute != nil || !w.originOptional) {
		origin, err := w.origin(bundle.DeliveryRoute)
		if err != nil {
			return none, err
		}
		entry := w.entryIn(declared)
		if entry == nil {
			return none, fail(ErrInvalidPlan, path+".components", "%s entry component is absent", w.name)
		}
		configured, present := entry.Environment[w.originEnv]
		if configured != origin && (present || !w.originUnsetAdmitted) {
			return none, fail(ErrInvalidPlan, path+".components", "%s origin differs from its delivery route", w.name)
		}
		delete(entry.Environment, w.originEnv)
	}
	projected := bundle
	if w.configFiles != nil {
		projected.ConfigFiles = nil
	}
	if w.rendered != nil {
		if err := w.rendered(&projected, declared, path); err != nil {
			return none, err
		}
	}
	if len(projected.ConfigFiles) != 0 || projected.DaemonSocketPath != "" || len(projected.ComputeProfile) != 0 ||
		projected.OfflineBundle != nil || projected.LocalNetwork != nil || projected.DataProfile != "" {
		return none, fail(ErrInvalidPlan, path, "%s carries a projection outside its closed contract", w.name)
	}
	if err := w.components(declared, path+".components"); err != nil {
		return none, err
	}
	descriptor := WorkloadBundleDescriptor{
		WorkloadRef: w.workloadRef, ModuleRef: w.moduleID, Release: w.release,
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
	if err := applySelectedPaaSReleaseOverride(descriptor.ModuleRef, bundle.Workload.EntryComponent, &descriptor.Release, descriptor.Components, bundle.Workload.ReleaseOverride, path+".workload.releaseOverride"); err != nil {
		return none, err
	}
	if err := applySelectedPaaSCompanionOverrides(descriptor.ModuleRef, bundle.Workload.EntryComponent, descriptor.Components, bundle.Workload.ComponentReleaseOverrides, path+".workload.componentReleaseOverrides"); err != nil {
		return none, err
	}
	if w.describe != nil {
		w.describe(bundle, &descriptor)
	}
	return descriptor, nil
}

func (w governedWorkload) validSecretRefs(refs map[string]string) bool {
	if len(refs) != len(w.secretSlots) {
		return false
	}
	for slot, pin := range w.secretRefPins {
		if refs[slot] != pin {
			return false
		}
	}
	for _, slot := range w.secretSlots {
		if !validSecretReference(refs[slot]) {
			return false
		}
	}
	return true
}

func (w governedWorkload) validateEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	binding, locality := w.workloadRef, "primary-site"
	if w.endpoint.unbound {
		binding, locality = "", ""
	}
	if endpoint.ServiceRef != w.workloadRef || endpoint.UpstreamProtocol != w.endpoint.upstreamProtocol || endpoint.TargetPort != w.endpoint.port ||
		endpoint.RequiredPrivilege != w.endpoint.privilege || endpoint.OriginSelector != w.endpoint.originSelector ||
		endpoint.HealthRef != w.endpoint.healthRef || !validBundleApplicationIngressAuth(endpoint.IngressAuth) ||
		(w.endpoint.ingressAuth != "" && endpoint.IngressAuth != w.endpoint.ingressAuth) ||
		endpoint.Data.BindingRef != binding || endpoint.Data.Locality != locality ||
		!exactStringList(endpoint.Data.RequiredClasses, w.endpoint.dataClasses) ||
		!exactStringList(endpoint.AllowedIngressProtocols, w.endpoint.protocols) || !sameStringSet(endpoint.AllowedExposures, w.endpoint.exposures) {
		return fail(ErrInvalidPlan, path, "route authority differs from the governed %s endpoint", w.name)
	}
	return nil
}

func (w governedWorkload) neverPublic(route *applicationDeliveryRoute, path string) error {
	if route.Exposure == "public" {
		return fail(ErrInvalidPlan, path, "%s is never published", w.name)
	}
	return nil
}

// privateNativeRoute admits only a local or remote-private route on which the
// application signs people in itself.
func privateNativeRoute(route *applicationDeliveryRoute, path string) error {
	if (route.Exposure != "local" && route.Exposure != "remote-private") || (route.IngressAuth != "" && route.IngressAuth != "native") {
		return fail(ErrInvalidPlan, path, "the delivery route must be private and authenticate natively")
	}
	return nil
}

func (w governedWorkload) origin(route *applicationDeliveryRoute) (string, error) {
	origin, err := applicationHTTPSRootURL(route)
	if err == nil && w.originBare {
		origin = strings.TrimSuffix(origin, "/")
	}
	return origin, err
}

func (w governedWorkload) entryIn(components []selectedPaaSRuntimeComponent) *selectedPaaSRuntimeComponent {
	index := slices.IndexFunc(components, func(component selectedPaaSRuntimeComponent) bool { return component.ID == w.entry })
	if index < 0 {
		return nil
	}
	return &components[index]
}

// cloneWorkloadComponents copies what a workload removes again before it
// admits the declared graph: environments, volumes and LAN listeners.
func cloneWorkloadComponents(components []selectedPaaSRuntimeComponent) []selectedPaaSRuntimeComponent {
	cloned := slices.Clone(components)
	for index := range cloned {
		cloned[index].Environment = maps.Clone(cloned[index].Environment)
		cloned[index].SecretEnvironment = maps.Clone(cloned[index].SecretEnvironment)
		cloned[index].Volumes = slices.Clone(cloned[index].Volumes)
		cloned[index].LANListeners = slices.Clone(cloned[index].LANListeners)
	}
	return cloned
}

func governedRouteInputs(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
	route, err := validateApplicationDeliveryRouteInput(unit, w.moduleID, w.workloadRef, w.endpoint.port, path)
	return governedWorkloadInputs{route: route}, err
}

// governedSettingInputs admits the delivery route and the named owner settings.
func governedSettingInputs(settings ...string) func(governedWorkload, RenderUnit, string) (governedWorkloadInputs, error) {
	return func(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
		route, values, err := validateApplicationDeliveryInputsWithSettings(unit, w.moduleID, w.workloadRef, w.endpoint.port, settings, path)
		return governedWorkloadInputs{route: route, settings: values}, err
	}
}

// governedCompanionInputs admits the delivery route, the workload companions
// and the named owner settings.
func governedCompanionInputs(settings ...string) func(governedWorkload, RenderUnit, string) (governedWorkloadInputs, error) {
	return func(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
		route, companions, values, err := validateApplicationDeliveryInputsWithCompanions(unit, w.moduleID, w.workloadRef, w.endpoint.port, settings, path)
		return governedWorkloadInputs{route: route, companions: companions, settings: values}, err
	}
}

// governedProfileInputs admits the selected module compute profile, the
// delivery route and the named owner settings.
func governedProfileInputs(settings ...string) func(governedWorkload, RenderUnit, string) (governedWorkloadInputs, error) {
	return func(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
		routeUnit, profile, err := consumeModuleComputeProfile(unit, path+".compute-profile")
		if err != nil {
			return governedWorkloadInputs{}, err
		}
		inputs, err := governedSettingInputs(settings...)(w, routeUnit, path)
		inputs.computeProfile = profile
		return inputs, err
	}
}

// governedRouteInputsWithoutAccelerator admits the delivery route alone and
// refuses a selected accelerator profile.
func governedRouteInputsWithoutAccelerator(reason string) governedInputReader {
	return governedInputsWithoutAccelerator(reason, governedRouteInputs)
}

// Check the selected profile as well as the component-level grants.
func governedInputsWithoutAccelerator(reason string, read governedInputReader) governedInputReader {
	if read == nil {
		read = governedRouteInputs
	}
	return func(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
		if _, selected := unit.ModuleAccelerator(); selected {
			return governedWorkloadInputs{}, fail(ErrInvalidPlan, strings.TrimSuffix(path, ".inputs")+".acceleratorProfile", "%s", reason)
		}
		return read(w, unit, path)
	}
}

// withMediaLibrary mounts the owner's media root read-only as the "library"
// volume of a single-container media application.
func (w governedWorkload) withMediaLibrary() governedWorkload {
	w.inputs = governedMediaInputs
	w.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, _ string) error {
		for index := range bundle.Components[0].Volumes {
			if volume := &bundle.Components[0].Volumes[index]; volume.ID == "library" {
				volume.HostPath = inputs.mediaRoot
			}
		}
		return nil
	}
	w.rendered = func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		for _, component := range components {
			for index := range component.Volumes {
				volume := &component.Volumes[index]
				if volume.ID != "library" || volume.HostPath == "" {
					continue
				}
				if !safeCoreHostBootstrapStoragePath(volume.HostPath) {
					return fail(ErrInvalidPlan, path+".components.volumes", "media source must be a clean path beneath a governed storage root")
				}
				volume.HostPath = ""
			}
		}
		return nil
	}
	return w
}

func governedMediaInputs(w governedWorkload, unit RenderUnit, path string) (governedWorkloadInputs, error) {
	if !exactStringList(unit.PublicInputRefs(), []string{"delivery-route", "storage-roots"}) || len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return governedWorkloadInputs{}, fail(ErrInvalidPlan, path, "requires the exact delivery route and host storage bindings")
	}
	var bindings []rawModuleRenderInputBinding
	if err := decodeStrict(unit.InputBindingsJSON(), &bindings); err != nil || !reflect.DeepEqual(bindings, []rawModuleRenderInputBinding{
		{TargetRef: "delivery-route", SourceRef: "network.moduleRoute", ValueType: "authority-bound-module-route-v1", Cardinality: "single", DefaultValue: json.RawMessage("null")},
		{TargetRef: "storage-roots", SourceRef: "storage.hostRoots", ValueType: "host-storage-roots-v1", Cardinality: "single", Required: true},
	}) {
		return governedWorkloadInputs{}, fail(ErrInvalidPlan, path, "media bindings differ from the compiler-owned contract")
	}
	var values struct {
		Route   *applicationDeliveryRoute `json:"delivery-route"`
		Storage coreHostStorageRootsInput `json:"storage-roots"`
	}
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return governedWorkloadInputs{}, wrap(ErrInvalidPlan, path, "decode media delivery inputs", err)
	}
	storage, err := decodeCoreHostStorageRootsJSON(values.Storage, path+".storage-roots")
	if err != nil {
		return governedWorkloadInputs{}, err
	}
	if values.Route != nil {
		if err := validateParsedApplicationDeliveryRoute(*values.Route, w.moduleID, w.workloadRef, w.endpoint.port, path+".delivery-route"); err != nil {
			return governedWorkloadInputs{}, err
		}
	}
	return governedWorkloadInputs{route: values.Route, mediaRoot: storage.MediaRoot}, nil
}

// selectedPaaSUnitHasDaemonAuthority reports whether a render unit carries any
// daemon or socket authority, which selected application workloads never get.
func selectedPaaSUnitHasDaemonAuthority(unit RenderUnit) bool {
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	return hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket
}

func registerGovernedApplication(workload func() governedWorkload) {
	registerApplication(func() Application { return governedApplication(workload()) })
}

func governedApplication(w governedWorkload) Application {
	renderer := governedWorkloadRenderer{workload: w, contract: w.contract()}
	return Application{
		Slug: w.slug, Name: w.name, WorkloadRef: w.workloadRef, ModuleRef: w.moduleID,
		UnitRef: w.unitID, HealthRef: w.endpoint.healthRef, EntryComponent: w.entry,
		ArtifactRef: w.artifactRef, HealthKind: w.healthKind, ExpectedStatuses: w.expectedStatuses, AdmitsEarlierContract: w.admitsEarlierContract,
		HealthPin: w.healthPin, MaxBundleBytes: w.maxBundleBytes,
		contract: renderer.contract, renderer: renderer, parse: w.parse,
	}
}
