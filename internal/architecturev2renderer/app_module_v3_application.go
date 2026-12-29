package architecturev2renderer

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
)

// ParseWorkloadBundleByModule validates data against the closed contract of
// the registered application for moduleRef.
func ParseWorkloadBundleByModule(moduleRef string, data []byte) (WorkloadBundleDescriptor, error) {
	application, known := ApplicationByModule(moduleRef)
	if !known {
		return WorkloadBundleDescriptor{}, fail(ErrInvalidPlan, "workloadBundle."+moduleRef, "module %q is not a registered application workload", moduleRef)
	}
	return application.Parse(data)
}

// ParseImmichWorkloadBundle validates a full or lite Immich bundle against the
// AppModuleV3-derived contract of its module.
func ParseImmichWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	var head struct {
		Workload struct {
			ModuleRef string `json:"moduleRef"`
		} `json:"workload"`
	}
	if json.Unmarshal(data, &head) == nil && head.Workload.ModuleRef == immichLiteWorkloadModuleID {
		return ParseWorkloadBundleByModule(immichLiteWorkloadModuleID, data)
	}
	return ParseWorkloadBundleByModule(immichWorkloadModuleID, data)
}

// AppModuleV3Application derives a complete, fail-closed Application (renderer
// contract, bundle renderer, and bundle parser) purely from one validated
// engine.AppModuleV3 declaration — requiring zero per-app Go deployment graph.
//
//nolint:gocyclo // Single closed derivation boundary from #AppModuleV3 to governedWorkload.
func AppModuleV3Application(module engine.AppModuleV3) (Application, error) {
	if err := engine.ValidateAppModuleV3(module); err != nil {
		return Application{}, err
	}
	entryIdx := slices.IndexFunc(module.Components, func(c engine.AppModuleV3Component) bool { return c.ID == module.EntryComponent })
	if entryIdx < 0 {
		return Application{}, fail(ErrInvalidPlan, "appModuleV3."+module.ModuleRef, "entry component %q is absent", module.EntryComponent)
	}
	entry := module.Components[entryIdx]
	catalog := appModuleV3Catalog(module)
	effects := engine.ComputeAppModuleV3Effects(module)
	slug := appModuleV3Slug(module, catalog)
	name := cmp.Or(catalog.DisplayName, module.AlternativeRef)
	kind := cmp.Or(catalog.BundleKind, appModuleDefaultBundleKind(slug))
	unitID := cmp.Or(catalog.UnitRef, slug)
	templateRef, version := appModuleV3Template(slug, catalog)
	artifactRef := cmp.Or(catalog.ArtifactRef, slug+"-workload-bundle")

	// Render pure governed config files from the closed engine.ConfigRenderer registry.
	var staticConfigFiles []selectedPaaSConfigFile
	if len(module.ConfigFiles) > 0 {
		staticConfigFiles = make([]selectedPaaSConfigFile, 0, len(module.ConfigFiles))
		for _, file := range module.ConfigFiles {
			renderer, ok := engine.LookupConfigRenderer(file.ConfigRendererRef)
			if !ok {
				return Application{}, fail(ErrInvalidPlan, "appModuleV3."+module.ModuleRef+".configFiles", "unknown config renderer %q", file.ConfigRendererRef)
			}
			if !renderer.Static {
				return Application{}, fail(ErrInvalidPlan, "appModuleV3."+module.ModuleRef+".configFiles", "renderer %q requires plan inputs", file.ConfigRendererRef)
			}
			body, err := renderer.Render(engine.ConfigRenderInput{})
			if err != nil {
				return Application{}, wrap(ErrInvalidPlan, "appModuleV3."+module.ModuleRef+".configFiles", "render "+file.ConfigRendererRef, err)
			}
			staticConfigFiles = append(staticConfigFiles, selectedPaaSConfigFile{Path: file.Target, Body: body})
		}
	}

	schema := appModuleV3RendererSchema(module, entry, staticConfigFiles, kind, catalog)

	secretSlots := make([]string, 0, len(module.Secrets))
	for slot := range module.Secrets {
		secretSlots = append(secretSlots, slot)
	}
	sort.Strings(secretSlots)

	endpoint := governedWorkloadEndpoint{
		originSelector: cmp.Or(catalog.OriginSelector, "control-authority-site"),
		protocols:      slices.Clone(catalog.RouteProtocols),
		dataClasses:    slices.Clone(effects.DataClasses),
		unbound:        catalog.DataBinding == "none" || (catalog.DataBinding == "" && len(effects.DataClasses) == 0),
	}
	if len(endpoint.protocols) == 0 {
		endpoint.protocols = []string{"https"}
	}
	if module.Route != nil {
		endpoint.port = module.Route.TargetPort
		endpoint.upstreamProtocol = module.Route.UpstreamProtocol
		endpoint.healthRef = module.Route.HealthRef
		endpoint.privilege = module.Route.RequiredPrivilege
		endpoint.exposures = slices.Clone(module.Route.AllowedExposures)
		// IngressAuth is a default for routes with configurable authentication.
		// Only the catalog's pinned policies constrain the delivered route.
		if catalog.RouteAuthRequired || catalog.RouteNativeOnly || catalog.RoutePrivateOnly ||
			module.Route.IngressAuth == "native" && catalog.RouteRequired {
			endpoint.ingressAuth = module.Route.IngressAuth
		}
	}

	var healthPin *ApplicationHealthPin
	if catalog.HealthPin != nil {
		healthPin = &ApplicationHealthPin{
			Port:     catalog.HealthPin.Port,
			Path:     catalog.HealthPin.Path,
			Blocking: catalog.HealthPin.Blocking,
		}
	}

	// Encoded files need a governed reference-file binding. Never reduce
	// them to plain files or drop them from the expected component graph.
	for _, component := range module.Components {
		for _, file := range component.SecretFiles {
			if file.Encoding == "" {
				continue
			}
			ref, ok := GovernedWorkloadSecretReferenceFile(module.ModuleRef, component.ID, file.PathEnvironment)
			if file.Encoding != "bcrypt-base64" || !ok || !ref.BcryptBase64 || ref.Target != file.Target || ref.UID != file.UID || ref.GID != file.GID {
				return Application{}, fail(ErrInvalidPlan, "appModuleV3."+module.ModuleRef+".components."+component.ID+".secretFiles", "unsupported secret file encoding %q", file.Encoding)
			}
		}
	}
	expectedComponents, hasMediaLibrary, networkSettings := appModuleV3ExpectedComponents(module)
	profiled := catalog.SchemaFormat == profileBundleFormat
	// The input graph must omit a renderer-owned command, even when a plan
	// supplies exactly the same bytes. Capture the module's private copy.
	var startup []string
	if catalog.RenderEntrypoint {
		startup = expectedComponents[entryIdx].Entrypoint
		expectedComponents[entryIdx].Entrypoint = nil
	}
	wiring, err := appModuleCompanionWiring(entry)
	if err != nil {
		return Application{}, err
	}
	expectedComponents[entryIdx].CompanionEnvironment = wiring
	routeEnvMappings := maps.Clone(entry.EnvironmentFromRoute)

	routeRule := appModuleV3RouteRule(name, catalog, endpoint)

	useRouteEnv := len(routeEnvMappings) > 0

	w := governedWorkload{
		kind:                  kind,
		name:                  name,
		slug:                  slug,
		workloadRef:           module.WorkloadRef,
		moduleID:              module.ModuleRef,
		unitID:                unitID,
		entry:                 module.EntryComponent,
		alternativeRef:        module.AlternativeRef,
		release:               module.Release,
		imageRef:              entry.Image.Ref,
		imageDigest:           entry.Image.Digest,
		templateRef:           templateRef,
		version:               version,
		schema:                schema,
		endpoint:              endpoint,
		secretSlots:           secretSlots,
		secretRefPins:         maps.Clone(catalog.SecretRefPins),
		routeRequired:         catalog.RouteRequired,
		routeRule:             routeRule,
		artifactRef:           artifactRef,
		expectedStatuses:      slices.Clone(catalog.ExpectedStatuses),
		admitsEarlierContract: catalog.AdmitsEarlierContract,
		healthPin:             healthPin,
		maxBundleBytes:        catalog.MaxBundleBytes,
	}
	if len(staticConfigFiles) > 0 {
		filesCopy := slices.Clone(staticConfigFiles)
		w.configFiles = func() []selectedPaaSConfigFile { return slices.Clone(filesCopy) }
	}
	if module.Route == nil && module.ServicePort > 0 {
		w.healthKind = "tcp"
	}

	// Component graph validation derived directly from module.Components.
	w.components = func(components []selectedPaaSRuntimeComponent, path string) error {
		if err := validateAppModuleV3ComponentGraph(module, expectedComponents, catalog, routeEnvMappings, components, path); err != nil {
			return err
		}
		return nil
	}

	// Standard secret-ref extraction into WorkloadBundleDescriptor.
	w.describe = func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
		if ref, ok := bundle.SecretRefs["admin-token"]; ok {
			descriptor.AdminTokenRef = ref
		}
		if ref, ok := bundle.SecretRefs["owner-password"]; ok {
			descriptor.OwnerPasswordRef = ref
		}
		if ref, ok := bundle.SecretRefs["admin-password"]; ok {
			descriptor.AdminPasswordRef = ref
		}
		if ref, ok := bundle.SecretRefs["jwt-secret"]; ok {
			descriptor.JWTSecretRef = ref
		}
		if entryComp := w.entryIn(bundle.Components); entryComp != nil {
			if rawPort := entryComp.Environment["FTLCONF_dns_port"]; rawPort != "" {
				if port, err := strconv.Atoi(rawPort); err == nil && port > 0 && port <= 65535 {
					descriptor.DNSPort = port
				}
			}
			if webPort := entryComp.Environment["FTLCONF_webserver_port"]; webPort != "" {
				descriptor.WebPort = webPort
			}
			// The existing Mosquitto and AdGuard Home wire contracts expose
			// listeners only on the delivery descriptor.
			if module.ModuleRef != mosquittoWorkloadModuleID && module.ModuleRef != adguardHomeWorkloadModuleID {
				for _, listener := range entryComp.LANListeners {
					descriptor.LANListeners = append(descriptor.LANListeners, ApplicationDeliveryLANListener{
						Port: listener.Port, Protocol: listener.Protocol,
					})
				}
			}
			if module.ModuleRef == adguardHomeWorkloadModuleID {
				_ = json.Unmarshal([]byte(entryComp.Environment["STACKKITS_DNS_POLICY"]), &descriptor.DNSPolicy)
				descriptor.LocalDomain = entryComp.Environment["STACKKITS_DOMAIN"]
			}
		}
		if module.ModuleRef == immichWorkloadModuleID || module.ModuleRef == immichLiteWorkloadModuleID {
			for index := range descriptor.Components {
				descriptor.Components[index].HealthFailure = cmp.Or(bundle.Components[index].HealthFailure, "blocking")
			}
			slices.SortStableFunc(descriptor.Components, func(a, b SelectedPaaSWorkloadComponentDescriptor) int {
				return strings.Compare(a.ID, b.ID)
			})
		}
		if catalog.OmitDescriptorComponents {
			descriptor.Components = nil
		}
	}

	if catalog.SchemaFormat != "" {
		w.apiVersion = "stackkit." + catalog.SchemaFormat
	}
	w = w.closed()
	if hasMediaLibrary {
		w = w.withMediaLibrary()
	}

	// Chain inputs/materialize/rendered for LAN listeners, route-derived
	// environments, OIDC route requirement, and Immich canonical component sort.
	prevMaterialize := w.materialize
	prevRendered := w.rendered

	if module.ModuleRef == adguardHomeWorkloadModuleID && !slices.Contains(networkSettings, "dns-policy") {
		networkSettings = append(networkSettings, "dns-policy")
		sort.Strings(networkSettings)
	}
	if profiled {
		if len(wiring) > 0 || hasMediaLibrary {
			return Application{}, fail(ErrInvalidPlan, "appModuleV3."+module.ModuleRef, "compute profile inputs cannot replace companion or media inputs")
		}
		w.inputs = governedProfileInputs(networkSettings...)
	} else if len(wiring) > 0 {
		w.inputs = governedCompanionInputs(networkSettings...)
	} else if len(networkSettings) > 0 {
		w.inputs = governedSettingInputs(networkSettings...)
	}
	if catalog.ForbidAccelerator {
		w.inputs = governedInputsWithoutAccelerator(name+" admits no accelerator profile", w.inputs)
	}

	w.materialize = func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
		if prevMaterialize != nil {
			if err := prevMaterialize(unit, inputs, bundle, path); err != nil {
				return err
			}
		}
		if startup != nil {
			component := w.entryIn(bundle.Components)
			if component == nil || len(component.Entrypoint) != 0 {
				return fail(ErrInvalidPlan, path+".runtime.components", "%s startup belongs to the renderer", name)
			}
			component.Entrypoint = slices.Clone(startup)
		}
		if catalog.RouteRequiredOnOIDC {
			if entryComp := w.entryIn(bundle.Components); entryComp != nil && entryComp.PocketIDClient != nil && inputs.route == nil {
				return fail(ErrInvalidPlan, path+".inputs", "%s OIDC requires a declared HTTPS delivery route; initialize the selected kit with its application routes", name)
			}
		}
		if len(networkSettings) > 0 {
			for index := range bundle.Components {
				if err := materializeAppModulePeers(module, &bundle.Components[index], inputs.settings, path+".inputs"); err != nil {
					return err
				}
				if len(bundle.Components[index].LANListeners) == 0 {
					continue
				}
				if err := validateDeclaredLANRights(module.ModuleRef, bundle.Components[index], path); err != nil {
					return err
				}
				if err := materializeLANRights(&bundle.Components[index], inputs.settings, path+".inputs"); err != nil {
					return err
				}
			}
		}
		var trusted []string
		if len(wiring) > 0 {
			hosts, err := materializeAppModuleCompanions(entry, w.entryIn(bundle.Components), inputs.companions, path+".runtime.components")
			if err != nil {
				return err
			}
			trusted = hosts
		}
		if useRouteEnv && (inputs.route != nil || !catalog.OriginOptional) {
			entryComp := w.entryIn(bundle.Components)
			if entryComp == nil {
				return fail(ErrInvalidPlan, path+".runtime.components", "%s entry component is absent", name)
			}
			if err := materializeAppModuleRouteEnv(entryComp, routeEnvMappings, inputs.route, path+".runtime.components", trusted...); err != nil {
				return err
			}
		}
		if module.ModuleRef == adguardHomeWorkloadModuleID {
			if err := materializeAdguardHomeDNSPolicy(unit, inputs.settings, bundle.Components, path); err != nil {
				return err
			}
		}
		if module.ModuleRef == immichWorkloadModuleID || module.ModuleRef == immichLiteWorkloadModuleID {
			slices.SortStableFunc(bundle.Components, func(a, b selectedPaaSRuntimeComponent) int {
				return strings.Compare(a.ID, b.ID)
			})
			for index := range bundle.Components {
				bundle.Components[index].HealthFailure = cmp.Or(bundle.Components[index].HealthFailure, "blocking")
			}
		}
		return nil
	}

	w.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		if startup != nil {
			component := w.entryIn(components)
			if component == nil || !slices.Equal(component.Entrypoint, startup) {
				return fail(ErrInvalidPlan, path+".components", "%s startup differs from its declared bootstrap", name)
			}
			component.Entrypoint = nil
		}
		if prevRendered != nil {
			if err := prevRendered(bundle, components, path); err != nil {
				return err
			}
		}
		if module.ModuleRef == adguardHomeWorkloadModuleID {
			if err := verifyAndStripAdguardHomeDNSPolicy(components, path+".components"); err != nil {
				return err
			}
		}
		if len(networkSettings) > 0 {
			choices := make(map[string]bool)
			for index := range components {
				expectedIdx := slices.IndexFunc(expectedComponents, func(c selectedPaaSRuntimeComponent) bool { return c.ID == components[index].ID })
				if expectedIdx < 0 {
					return fail(ErrInvalidPlan, path+".components", "unknown component %q", components[index].ID)
				}
				if err := restoreAppModulePeers(module.Components[expectedIdx], &components[index], expectedComponents[expectedIdx], choices, path+".components"); err != nil {
					return err
				}
				if len(expectedComponents[expectedIdx].LANListeners) > 0 && len(components[index].LANListeners) == 0 {
					components[index].LANListeners = slices.Clone(expectedComponents[expectedIdx].LANListeners)
				}
			}
		}
		if len(wiring) > 0 {
			if err := verifyAppModuleCompanions(entry, wiring, w.entryIn(components), bundle.DeliveryRoute, catalog, path+".components"); err != nil {
				return err
			}
		} else if useRouteEnv && (bundle.DeliveryRoute != nil || !catalog.OriginOptional) {
			entryComp := w.entryIn(components)
			if entryComp == nil {
				return fail(ErrInvalidPlan, path+".components", "%s entry component is absent", name)
			}
			if err := verifyAndStripAppModuleRouteEnv(entryComp, routeEnvMappings, bundle.DeliveryRoute, catalog.OriginUnsetAdmitted, path+".components"); err != nil {
				return err
			}
		}
		return nil
	}

	if module.ModuleRef == adguardHomeWorkloadModuleID && !slices.Contains(networkSettings, "dns-policy") {
		networkSettings = append(networkSettings, "dns-policy")
		sort.Strings(networkSettings)
	}
	if profiled {
		return profiledAppModuleApplication(w, module, expectedComponents)
	}
	return governedApplication(w), nil
}

func appModuleV3Catalog(module engine.AppModuleV3) engine.AppModuleV3CatalogMeta {
	if module.Catalog == nil {
		return engine.AppModuleV3CatalogMeta{}
	}
	return *module.Catalog
}

func appModuleV3Template(slug string, catalog engine.AppModuleV3CatalogMeta) (string, string) {
	return cmp.Or(catalog.TemplateRef, "builtin://workloads/"+slug+"/bundle/v2.json"), cmp.Or(catalog.TemplateVersion, "2.0.0")
}

// Specialized renderers retain their own schema checks. Their template
// identity comes from the same released declaration as the generic renderer.
func embeddedWorkloadContract(moduleRef, unitID, schema string) RendererContract {
	module := registeredAppModule(moduleRef)
	catalog := appModuleV3Catalog(module)
	if catalog.UnitRef != "" && catalog.UnitRef != unitID {
		panic("architecturev2renderer: registered unit " + unitID + " differs from AppModuleV3 " + moduleRef + " unit " + catalog.UnitRef)
	}
	ref, version := appModuleV3Template(appModuleV3Slug(module, catalog), catalog)
	return workloadBundleContract(ref, version, schema)
}

func registeredAppModule(moduleRef string) engine.AppModuleV3 {
	module, ok, err := engine.EmbeddedAppModuleV3(moduleRef)
	if err != nil {
		panic("architecturev2renderer: invalid registered AppModuleV3 " + moduleRef + ": " + err.Error())
	}
	if !ok {
		panic("architecturev2renderer: missing registered AppModuleV3 " + moduleRef)
	}
	return module
}

func appModuleV3Slug(module engine.AppModuleV3, catalog engine.AppModuleV3CatalogMeta) string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(module.ModuleRef, "stackkits-"), "-runtime")
	if trimmed == module.AlternativeRef {
		return trimmed
	}
	if catalog.UnitRef != "" && trimmed == catalog.UnitRef && module.AlternativeRef != "" {
		return module.AlternativeRef
	}
	return trimmed
}

func appModuleDefaultBundleKind(slug string) string {
	var b strings.Builder
	for _, part := range strings.Split(slug, "-") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	b.WriteString("WorkloadBundle")
	return b.String()
}

// appModuleV3RouteRule checks the delivered route separately from its catalog
// endpoint. An absent delivery is governed by RouteRequired.
func appModuleV3RouteRule(name string, catalog engine.AppModuleV3CatalogMeta, endpoint governedWorkloadEndpoint) func(*applicationDeliveryRoute, string) error {
	return func(route *applicationDeliveryRoute, path string) error {
		if catalog.RoutePrivateOnly && route.Exposure == "public" {
			return fail(ErrInvalidPlan, path, "%s is never published", name)
		}
		if catalog.RouteAuthRequired && route.IngressAuth != endpoint.ingressAuth ||
			catalog.RouteNativeOnly && route.IngressAuth != "" && route.IngressAuth != "native" {
			return fail(ErrInvalidPlan, path+".ingressAuth", "%s requires %s ingress authentication", name, endpoint.ingressAuth)
		}
		if (catalog.RouteAuthRequired || catalog.RoutePrivateOnly && endpoint.ingressAuth != "") &&
			(!slices.Contains(endpoint.protocols, route.Protocol) || route.UpstreamProtocol != endpoint.upstreamProtocol ||
				route.Protocol == "https" && !route.TLS.Required) {
			return fail(ErrInvalidPlan, path, "%s route differs from its authenticated delivery protocol", name)
		}
		if catalog.RouteRequired && catalog.RouteNativeOnly {
			_, err := applicationHTTPSRootURL(route)
			return err
		}
		return nil
	}
}

func appModuleV3RendererSchema(module engine.AppModuleV3, entry engine.AppModuleV3Component, files []selectedPaaSConfigFile, kind string, catalog engine.AppModuleV3CatalogMeta) string {
	if catalog.SchemaFormat != "" {
		return "stackkit." + catalog.SchemaFormat + "|" + kind + "|application-adapter|route:" + applicationDeliveryRouteValueType + "|" + catalog.SchemaBoundary
	}
	schema := "stackkit.app-module/v3|" + module.ModuleRef + "|" + module.WorkloadRef + "|" + module.AlternativeRef + "|" + module.Release + "|" + entry.Image.Digest
	if len(files) > 0 {
		schema += "|files:" + governedConfigFilesDigest(files)
	}
	if catalog.SchemaBoundary != "" {
		schema += "|" + catalog.SchemaBoundary
	}
	return schema
}

// standardAppModuleComponent selects the trusted declaration for components
// handled by the generic renderer. A missing component in that declaration
// receives no rights.
func standardAppModuleComponent(moduleRef, componentID string) (engine.AppModuleV3Component, bool) {
	app, ok := ApplicationByModule(moduleRef)
	if !ok || !app.appModuleV3 {
		return engine.AppModuleV3Component{}, false
	}
	for _, component := range registeredAppModule(moduleRef).Components {
		if component.ID == componentID {
			return component, true
		}
	}
	return engine.AppModuleV3Component{}, true
}

func appModuleV3ExpectedComponents(module engine.AppModuleV3) (components []selectedPaaSRuntimeComponent, hasMediaLibrary bool, networkSettings []string) {
	components = make([]selectedPaaSRuntimeComponent, 0, len(module.Components))
	settingSet := map[string]struct{}{}
	for _, c := range module.Components {
		comp := selectedPaaSRuntimeComponent{
			ID:                c.ID,
			Role:              c.Role,
			Lifecycle:         c.Lifecycle,
			Image:             selectedPaaSRuntimeImage{Ref: c.Image.Ref, Digest: c.Image.Digest},
			DependsOn:         slices.Clone(c.DependsOn),
			NetworkRefs:       slices.Clone(c.Networks),
			Egress:            c.Egress,
			OwnerEnvironment:  maps.Clone(c.OwnerEnvironment),
			Command:           slices.Clone(c.Command),
			Entrypoint:        slices.Clone(c.Entrypoint),
			Environment:       maps.Clone(c.Environment),
			SecretEnvironment: maps.Clone(c.SecretEnvironment),
			Health: selectedPaaSRuntimeHealth{
				Kind:    c.Health.Kind,
				Path:    c.Health.Path,
				Port:    c.Health.Port,
				Command: slices.Clone(c.Health.Command),
			},
		}
		comp.StopSignal = c.StopSignal
		comp.Init = c.Init != nil && *c.Init
		if c.HealthFailure != "" && c.HealthFailure != "blocking" {
			comp.HealthFailure = c.HealthFailure
		}
		if c.Resources != nil {
			comp.Resources = &selectedPaaSRuntimeLimits{
				MemoryLimit:       c.Resources.MemoryLimit,
				MemoryReservation: c.Resources.MemoryReservation,
				CPUs:              c.Resources.CPUs,
			}
		}
		if c.Traits.SandboxRuntime != nil {
			comp.SandboxRuntime = c.Traits.SandboxRuntime.Runtime
		}
		if len(c.Traits.HostKernelCapabilities) > 0 {
			comp.HostKernelCapabilities = slices.Clone(c.Traits.HostKernelCapabilities)
		}
		for _, peer := range c.Traits.PeerNetworks {
			if peer.SettingRef != "" {
				settingSet[peer.SettingRef] = struct{}{}
			}
			comp.PeerNetworks = append(comp.PeerNetworks, selectedPaaSPeerNetwork{
				WorkloadRef: peer.WorkloadRef,
				NetworkRef:  peer.NetworkRef,
			})
		}
		for _, listener := range c.Traits.LANListeners {
			comp.LANListeners = append(comp.LANListeners, selectedPaaSLANListener{
				Port:       listener.Port,
				Protocol:   listener.Protocol,
				SettingRef: listener.SettingRef,
			})
			if listener.SettingRef != "" {
				settingSet[listener.SettingRef] = struct{}{}
			}
		}
		for _, vol := range c.Volumes {
			if vol.OwnerSource == engine.AppModuleV3OwnerSourceMediaLibrary {
				hasMediaLibrary = true
			}
			v := selectedPaaSRuntimeVolume{
				ID:       vol.ID,
				Target:   vol.Target,
				Class:    vol.Class,
				Backup:   vol.Backup,
				ReadOnly: vol.ReadOnly,
				SelfPath: vol.SelfPath,
			}
			if vol.SharedFrom != nil {
				v.SharedFrom = &selectedPaaSVolumeSource{
					ComponentRef: vol.SharedFrom.ComponentRef,
					VolumeRef:    vol.SharedFrom.VolumeRef,
				}
			}
			comp.Volumes = append(comp.Volumes, v)
		}
		for _, sf := range c.SecretFiles {
			if sf.Encoding == "bcrypt-base64" {
				if comp.SecretEnvironment == nil {
					comp.SecretEnvironment = map[string]string{}
				}
				comp.SecretEnvironment[sf.PathEnvironment] = sf.Slot
				continue
			}
			comp.SecretFiles = append(comp.SecretFiles, selectedPaaSSecretFile{
				Slot:            sf.Slot,
				Target:          sf.Target,
				PathEnvironment: sf.PathEnvironment,
				UID:             sf.UID,
				GID:             sf.GID,
			})
		}
		if len(c.RestoreActivationEnvironment) > 0 {
			comp.RestoreActivationEnvironment = make(map[string]string, len(c.RestoreActivationEnvironment))
			for _, name := range c.RestoreActivationEnvironment {
				comp.RestoreActivationEnvironment[name] = "restore-activation"
			}
		}
		comp.HomeIdentityAccess, comp.PocketIDClient = appModuleIdentityTraits(c.Traits)
		if plugin := c.Traits.BundledPlugin; plugin != nil && plugin.Kind == "jellyfin-sso" {
			comp.JellyfinSSOPlugin = &JellyfinSSOPluginDescriptor{
				Version:   plugin.Version,
				SHA256:    plugin.SHA256,
				SourceURL: plugin.SourceURL,
			}
		}
		components = append(components, comp)
	}
	for setting := range settingSet {
		networkSettings = append(networkSettings, setting)
	}
	sort.Strings(networkSettings)
	return components, hasMediaLibrary, networkSettings
}

func validateAppModuleV3ComponentGraph(
	module engine.AppModuleV3,
	expected []selectedPaaSRuntimeComponent,
	catalog engine.AppModuleV3CatalogMeta,
	routeEnv map[string]string,
	components []selectedPaaSRuntimeComponent,
	path string,
) error {
	// Refuse any route-derived environment variable statically placed into the catalog graph.
	for _, component := range components {
		if component.ID == module.EntryComponent {
			for envName := range routeEnv {
				if _, exists := component.Environment[envName]; exists {
					return fail(ErrInvalidPlan, path, "%s comes only from the delivery route", envName)
				}
			}
		}
	}
	// Preserve Immich's explicit credential-key hygiene check and blocking-default normalization.
	normalizedActual := cloneWorkloadComponents(components)
	normalizedExpected := cloneWorkloadComponents(expected)
	if catalog.AllowAnyResources {
		for index := range normalizedExpected {
			normalizedExpected[index].Resources = nil
		}
	}
	for index := range normalizedActual {
		// Docker uses SIGTERM when a legacy workload bundle omits stopSignal.
		if normalizedActual[index].StopSignal == "" {
			id := normalizedActual[index].ID
			wantIndex := slices.IndexFunc(expected, func(c selectedPaaSRuntimeComponent) bool { return c.ID == id })
			if wantIndex >= 0 && expected[wantIndex].StopSignal == "SIGTERM" {
				normalizedExpected[wantIndex].StopSignal = ""
			}
		}
		if normalizedActual[index].HealthFailure == "blocking" {
			normalizedActual[index].HealthFailure = ""
		}
		if module.ModuleRef == immichWorkloadModuleID || module.ModuleRef == immichLiteWorkloadModuleID {
			for key := range normalizedActual[index].Environment {
				lower := strings.ToLower(key)
				if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "key") {
					return fail(ErrInvalidPlan, path+"["+normalizedActual[index].ID+"].environment."+key, "credential-like values must use secretEnvironment")
				}
			}
		}
		// Validate home identity rights through the shared validator when declared or present.
		if normalizedActual[index].HomeIdentityAccess != nil || normalizedActual[index].PocketIDClient != nil || normalizedActual[index].JellyfinSSOPlugin != nil {
			if err := validateHomeIdentityRights(module.ModuleRef, normalizedActual[index], path); err != nil {
				return err
			}
		}
	}
	// For Jellyfin and Audiobookshelf, legacy fixtures may omit optional OIDC traits
	// when the component matches without them; align optional identity traits only
	// when both are absent together.
	if module.ModuleRef == jellyfinWorkloadModuleID || module.ModuleRef == audiobookshelfWorkloadModuleID {
		if len(normalizedActual) == 1 && len(normalizedExpected) == 1 &&
			normalizedActual[0].HomeIdentityAccess == nil && normalizedActual[0].PocketIDClient == nil && normalizedActual[0].JellyfinSSOPlugin == nil {
			normalizedExpected[0].HomeIdentityAccess = nil
			normalizedExpected[0].PocketIDClient = nil
			normalizedExpected[0].JellyfinSSOPlugin = nil
		}
	}
	return governedComponentGraph{
		moduleID:           module.ModuleRef,
		name:               cmp.Or(catalog.DisplayName, module.AlternativeRef),
		release:            module.Release,
		components:         normalizedExpected,
		allowAnyResources:  catalog.AllowAnyResources,
		forbidAccelerator:  catalog.ForbidAccelerator,
		unorderedDependsOn: catalog.UnorderedDependsOn,
	}.validate(normalizedActual, path)
}

func appModuleRouteEnvValue(source string, route *applicationDeliveryRoute, trusted ...string) (string, error) {
	if route == nil {
		return "", fail(ErrInvalidPlan, "deliveryRoute", "route-derived environment requires a delivery route")
	}
	value, err := engine.AppModuleRouteValue(source, engine.AppModuleRoute{
		Host: route.Host, Port: route.Port, Path: route.Path, Protocol: route.Protocol,
		TLSRequired: route.TLS.Required, AdditionalHosts: route.additionalHosts(),
	}, trusted...)
	if err != nil {
		return "", wrap(ErrInvalidPlan, "deliveryRoute", "derive route value", err)
	}
	return value, nil
}

func materializeAppModuleRouteEnv(entry *selectedPaaSRuntimeComponent, mappings map[string]string, route *applicationDeliveryRoute, path string, trusted ...string) error {
	keys := make([]string, 0, len(mappings))
	for k := range mappings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, envName := range keys {
		if _, declared := entry.Environment[envName]; declared {
			return fail(ErrInvalidPlan, path, "%s comes only from the delivery route", envName)
		}
		value, err := appModuleRouteEnvValue(mappings[envName], route, trusted...)
		if err != nil {
			return err
		}
		if entry.Environment == nil {
			entry.Environment = map[string]string{}
		}
		entry.Environment[envName] = value
	}
	return nil
}

func verifyAndStripAppModuleRouteEnv(entry *selectedPaaSRuntimeComponent, mappings map[string]string, route *applicationDeliveryRoute, unsetAdmitted bool, path string, trusted ...string) error {
	keys := make([]string, 0, len(mappings))
	for k := range mappings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, envName := range keys {
		want, err := appModuleRouteEnvValue(mappings[envName], route, trusted...)
		if err != nil {
			return err
		}
		got, present := entry.Environment[envName]
		if got != want && (present || !unsetAdmitted) {
			return fail(ErrInvalidPlan, path, "%s differs from its delivery route", envName)
		}
		delete(entry.Environment, envName)
	}
	return nil
}
