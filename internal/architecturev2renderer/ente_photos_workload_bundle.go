package architecturev2renderer

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/enteorigins"
)

const (
	entePhotosWorkloadModuleID  = engine.EntePhotosModuleRef
	entePhotosHTTPPort          = 8080
	entePhotosGatewayConfigPath = "/etc/nginx/conf.d/default.conf"

	// EntePhotosDisableRegistrationSettingRef is the governed boolean workload
	// setting that locks new account registration after initial enrollment.
	EntePhotosDisableRegistrationSettingRef = engine.EntePhotosDisableRegistrationSettingRef
	entePhotosDisableRegistrationEnvVar     = engine.EntePhotosDisableRegistrationEnvVar
)

const entePhotosWorkloadRendererSchema = `stackkit.workload-bundle/v2|EntePhotosWorkloadBundle|application-adapter|route:authority-bound-module-route-v1:multi-endpoint:web,accounts,api,s3:private-only|provider-lifecycle:not-owned|components:ente-gateway,ente-web,ente-museum,ente-postgres,ente-s3|health:http-stackkit-healthz-8080|secret-material:not-included|custody-files:museum,s3|cors:same-domain|registration:disable-registration:owner-setting-bool:default-false`

// EntePhotosEndpoints holds the authoritative hosts derived from the primary
// Photos delivery route for Web Photos, Web Accounts, Museum API, and S3.
type EntePhotosEndpoints struct {
	PhotosHost   string
	AccountsHost string
	APIHost      string
	S3Host       string
}

// EntePhotosEndpointsForHost derives the sibling hosts on the same authoritative
// base domain from the primary Photos route host (e.g. photos.example.test ->
// photos-accounts.example.test, photos-api.example.test, photos-s3.example.test).
// All validation and lowercase normalization live in internal/enteorigins.
func EntePhotosEndpointsForHost(host string) (EntePhotosEndpoints, error) {
	origins, err := enteorigins.DeriveHosts(host)
	if err != nil {
		return EntePhotosEndpoints{}, fail(ErrInvalidPlan, "ente-photos.deliveryRoute.host", "%v", err)
	}
	return EntePhotosEndpoints{
		PhotosHost:   origins.PhotosHost,
		AccountsHost: origins.AccountsHost,
		APIHost:      origins.APIHost,
		S3Host:       origins.S3Host,
	}, nil
}

var (
	entePhotosSecretSlots = []string{
		"database-password",
		"encryption-key",
		"hash-key",
		"jwt-secret",
		"s3-access-key",
		"s3-secret-key",
	}
	enteMuseumEntrypoint = []string{"/bin/sh", "-ec"}
	enteMuseumCommand    = []string{
		`export ENTE_DB_PASSWORD="$(cat "$STACKKIT_DB_PASSWORD_FILE")"; export ENTE_KEY_ENCRYPTION="$(cat "$STACKKIT_ENCRYPTION_KEY_FILE")"; export ENTE_KEY_HASH="$(cat "$STACKKIT_HASH_KEY_FILE")"; export ENTE_JWT_SECRET="$(cat "$STACKKIT_JWT_SECRET_FILE")"; export ENTE_S3_B2_EU_CEN_KEY="$(cat "$STACKKIT_S3_ACCESS_KEY_FILE")"; export ENTE_S3_B2_EU_CEN_SECRET="$(cat "$STACKKIT_S3_SECRET_KEY_FILE")"; exec ./museum`,
	}
	enteMuseumSecretFiles = []selectedPaaSSecretFile{
		custodyFile("database-password", "STACKKIT_DB_PASSWORD_FILE"),
		custodyFile("encryption-key", "STACKKIT_ENCRYPTION_KEY_FILE"),
		custodyFile("hash-key", "STACKKIT_HASH_KEY_FILE"),
		custodyFile("jwt-secret", "STACKKIT_JWT_SECRET_FILE"),
		custodyFile("s3-access-key", "STACKKIT_S3_ACCESS_KEY_FILE"),
		custodyFile("s3-secret-key", "STACKKIT_S3_SECRET_KEY_FILE"),
	}
	enteS3Entrypoint = []string{"/bin/sh", "-ec"}
	enteS3Command    = []string{
		`mkdir -p /data/s3/ente-photos; export ROOT_ACCESS_KEY="$(cat "$STACKKIT_S3_ACCESS_KEY_FILE")"; export ROOT_SECRET_KEY="$(cat "$STACKKIT_S3_SECRET_KEY_FILE")"; exec /app/versitygw --port :7070 --region eu-central-1 posix /data/s3`,
	}
	enteS3SecretFiles = []selectedPaaSSecretFile{
		custodyFile("s3-access-key", "STACKKIT_S3_ACCESS_KEY_FILE"),
		custodyFile("s3-secret-key", "STACKKIT_S3_SECRET_KEY_FILE"),
	}
)

func entePhotosWorkload() governedWorkload {
	return governedWorkload{
		kind: "EntePhotosWorkloadBundle", name: "Ente Photos", slug: "ente-photos", workloadRef: "photos",
		release: enteMuseumRelease, imageRef: enteGatewayImageRef, imageDigest: enteGatewayImageDigest, schema: entePhotosWorkloadRendererSchema,
		unitID: "ente-gateway", templateRef: "builtin://workloads/ente-photos/bundle/v1.json", version: "1.0.0",
		endpoint: governedWorkloadEndpoint{
			port: entePhotosHTTPPort, ingressAuth: "native", dataClasses: []string{"personal"},
			protocols: []string{"https"}, exposures: []string{"local", "remote-private"},
		},
		secretSlots: entePhotosSecretSlots, routeRequired: true,
		inputs:      governedSettingInputs(EntePhotosDisableRegistrationSettingRef),
		components:  validateEntePhotosRuntimeComponents,
		materialize: materializeEntePhotos,
		rendered:    validateRenderedEntePhotos,
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			for _, component := range bundle.Components {
				descriptor.DisableRegistration = descriptor.DisableRegistration || component.Environment[entePhotosDisableRegistrationEnvVar] == "true"
			}
		},
	}.closed()
}

// ParseEntePhotosWorkloadBundle validates the closed artifact before a runtime
// owner may consume it. Secret values remain opaque references.
func ParseEntePhotosWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return entePhotosWorkload().parse(data)
}

func materializeEntePhotos(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
	disableRegistration, err := parseOptionalBoolSetting(inputs.settings, EntePhotosDisableRegistrationSettingRef, path+".inputs")
	if err != nil {
		return err
	}
	endpoints, err := entePhotosRouteEndpoints(inputs.route)
	if err != nil {
		return err
	}
	route := *inputs.route
	route.Host, route.Path = endpoints.PhotosHost, enteorigins.RequiredPath
	bundle.DeliveryRoute, bundle.ConfigFiles = &route, entePhotosGatewayConfigFiles(endpoints)
	if err := validateEntePhotosPlacement(*bundle, path+".instances"); err != nil {
		return err
	}
	derived := entePhotosRouteEnvironment(endpoints)
	for index := range bundle.Components {
		component := &bundle.Components[index]
		if component.Environment == nil && len(derived[component.ID]) != 0 {
			component.Environment = map[string]string{}
		}
		maps.Copy(component.Environment, derived[component.ID])
		if component.ID == "ente-museum" {
			component.Environment[entePhotosDisableRegistrationEnvVar] = strconv.FormatBool(disableRegistration)
		}
	}
	return nil
}

// validateRenderedEntePhotos admits the normalized route and its projections
// and returns the component graph to the form the plan declares.
func validateRenderedEntePhotos(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
	if bundle.Workload.ReleaseOverride != nil {
		return fail(ErrInvalidPlan, path+".workload.releaseOverride", "Ente Photos runs only its catalog release")
	}
	if err := validateEntePhotosPlacement(*bundle, path+".target"); err != nil {
		return err
	}
	endpoints, err := entePhotosRouteEndpoints(bundle.DeliveryRoute)
	if err != nil {
		return err
	}
	if bundle.DeliveryRoute.Host != endpoints.PhotosHost {
		return fail(ErrInvalidPlan, path+".deliveryRoute.host", "Ente Photos rendered delivery route host must be lowercase normalized")
	}
	if !reflect.DeepEqual(bundle.ConfigFiles, entePhotosGatewayConfigFiles(endpoints)) {
		return fail(ErrInvalidPlan, path+".configFiles", "Ente Photos gateway configuration differs from the governed route projection")
	}
	bundle.ConfigFiles = nil
	derived := entePhotosRouteEnvironment(endpoints)
	for _, component := range components {
		for name, value := range derived[component.ID] {
			if component.Environment[name] != value {
				return fail(ErrInvalidPlan, path+".components", "%s %s differs from the delivery route", component.ID, name)
			}
			delete(component.Environment, name)
		}
		if component.ID == "ente-museum" {
			if value := component.Environment[entePhotosDisableRegistrationEnvVar]; value != "false" && value != "true" {
				return fail(ErrInvalidPlan, path+".components", "Ente Museum requires exact %s=false or true", entePhotosDisableRegistrationEnvVar)
			}
			component.Environment[entePhotosDisableRegistrationEnvVar] = "false"
		}
	}
	return nil
}

// validateEntePhotosPlacement keeps the bundle on the origin of its route.
func validateEntePhotosPlacement(bundle selectedPaaSWorkloadBundle, path string) error {
	for _, ref := range []string{bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef} {
		if ref == "" || strings.TrimSpace(ref) != ref {
			return fail(ErrInvalidPlan, path, "Ente Photos requires an exact site, node, and instance target")
		}
	}
	if !slices.Contains(bundle.DeliveryRoute.OriginSiteRefs, bundle.Target.SiteRef) || !slices.Contains(bundle.DeliveryRoute.OriginNodeRefs, bundle.Target.NodeRef) {
		return fail(ErrInvalidPlan, path, "Ente Photos target drifted from delivery route origin placement")
	}
	return nil
}

// entePhotosRouteEnvironment is the environment each component takes from the
// delivery route, by component.
func entePhotosRouteEnvironment(endpoints EntePhotosEndpoints) map[string]map[string]string {
	return map[string]map[string]string{
		"ente-web": {"ENTE_API_ORIGIN": "https://" + endpoints.APIHost},
		"ente-museum": {
			"ENTE_S3_B2_EU_CEN_ENDPOINT": "https://" + endpoints.S3Host,
			"ENTE_APPS_ACCOUNTS":         "https://" + endpoints.AccountsHost,
			"ENTE_WEBAUTHN_RPID":         endpoints.AccountsHost,
			"ENTE_WEBAUTHN_RPORIGINS":    "https://" + endpoints.AccountsHost,
		},
	}
}

func entePhotosRouteEndpoints(route *applicationDeliveryRoute) (EntePhotosEndpoints, error) {
	origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
		Host:        route.Host,
		Path:        route.Path,
		Port:        route.Port,
		Protocol:    route.Protocol,
		Exposure:    route.Exposure,
		IngressAuth: route.IngressAuth,
		TLSRequired: route.TLS.Required,
		TLSMode:     route.TLS.Mode,
	})
	if err != nil {
		return EntePhotosEndpoints{}, fail(ErrInvalidPlan, "ente-photos.deliveryRoute", "%v", err)
	}
	if err := validateEntePhotosDeliveryRouteAccess(route.Access, "ente-photos.deliveryRoute.access"); err != nil {
		return EntePhotosEndpoints{}, err
	}
	return EntePhotosEndpoints{
		PhotosHost:   origins.PhotosHost,
		AccountsHost: origins.AccountsHost,
		APIHost:      origins.APIHost,
		S3Host:       origins.S3Host,
	}, nil
}

func validateEntePhotosDeliveryRouteAccess(raw json.RawMessage, path string) error {
	var access map[string]any
	if err := json.Unmarshal(raw, &access); err != nil || access == nil {
		return fail(ErrInvalidPlan, path, "Ente Photos route access must be a JSON object")
	}
	if rawPolicy, exists := access["policyExposure"]; exists {
		policy, ok := rawPolicy.(string)
		if !ok || !enteorigins.IsAllowedPolicyExposure(policy) {
			return fail(ErrInvalidPlan, path+".policyExposure", "Ente Photos only admits local-only or remote-private policy exposure")
		}
	}
	if rawExposure, exists := access["exposure"]; exists {
		exposure, ok := rawExposure.(string)
		if !ok || !enteorigins.IsAllowedExposure(exposure) {
			return fail(ErrInvalidPlan, path+".exposure", "Ente Photos only admits local or remote-private exposure")
		}
	}
	if rawMode, exists := access["mode"]; exists {
		mode, ok := rawMode.(string)
		if !ok || (!enteorigins.IsAllowedExposure(mode) && !enteorigins.IsAllowedPolicyExposure(mode)) {
			return fail(ErrInvalidPlan, path+".mode", "Ente Photos only admits private access modes")
		}
	}
	return nil
}

func entePhotosGatewayConfigFiles(endpoints EntePhotosEndpoints) []selectedPaaSConfigFile {
	return []selectedPaaSConfigFile{{
		Path: entePhotosGatewayConfigPath,
		Body: renderEntePhotosGatewayNginxConf(endpoints),
	}}
}

func renderEntePhotosGatewayNginxConf(endpoints EntePhotosEndpoints) string {
	return engine.EntePhotosGatewayNginxConf(enteorigins.Origins(endpoints))
}

func validateEntePhotosRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 5 {
		return fail(ErrInvalidPlan, path, "requires ente-gateway, ente-web, ente-museum, ente-postgres and ente-s3")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"ente-internal"}) || c.HomeIdentityAccess != nil || c.PocketIDClient != nil {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "ente-gateway":
			if c.Role != "application" || c.Egress || len(c.Entrypoint) != 0 || len(c.Command) != 0 ||
				c.Image.Ref != enteGatewayImageRef || c.Image.Digest != enteGatewayImageDigest ||
				!sameStringSet(c.DependsOn, []string{"ente-web", "ente-museum", "ente-s3"}) ||
				len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 || len(c.SecretFiles) != 0 ||
				c.Health.Kind != "http" || c.Health.Path != "/stackkit-healthz" || c.Health.Port != entePhotosHTTPPort || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || c.Volumes[0].ID != "config" || c.Volumes[0].Target != "/etc/nginx/conf.d" || c.Volumes[0].Class != "cache" || c.Volumes[0].Backup || c.Volumes[0].ReadOnly || c.Volumes[0].HostPath != "" || c.Volumes[0].SelfPath || c.Volumes[0].SharedFrom != nil {
				return fail(ErrInvalidPlan, path, "Ente Photos gateway image, dependencies, health or config mount differs")
			}
		case "ente-web":
			if c.Role != "application" || c.Egress || len(c.Entrypoint) != 0 || len(c.Command) != 0 ||
				c.Image.Ref != enteWebImageRef || c.Image.Digest != enteWebImageDigest ||
				!exactStringList(c.DependsOn, []string{"ente-museum"}) ||
				len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 || len(c.SecretFiles) != 0 ||
				c.Health.Kind != "http" || c.Health.Path != "/" || c.Health.Port != 3000 || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 0 {
				return fail(ErrInvalidPlan, path, "Ente Web image or health differs")
			}
		case "ente-museum":
			expectedEnv := map[string]string{
				"ENTE_DB_HOST":                      "ente-postgres",
				"ENTE_DB_PORT":                      "5432",
				"ENTE_DB_NAME":                      "ente_db",
				"ENTE_DB_USER":                      "pguser",
				"ENTE_DB_SSLMODE":                   "disable",
				entePhotosDisableRegistrationEnvVar: "false",
				"ENTE_S3_ARE_LOCAL_BUCKETS":         "false",
				"ENTE_S3_USE_PATH_STYLE_URLS":       "true",
				"ENTE_S3_B2_EU_CEN_REGION":          "eu-central-1",
				"ENTE_S3_B2_EU_CEN_BUCKET":          "ente-photos",
			}
			if c.Role != "application" || !c.Egress || !slices.Equal(c.Entrypoint, enteMuseumEntrypoint) || !slices.Equal(c.Command, enteMuseumCommand) ||
				c.Image.Ref != enteMuseumImageRef || c.Image.Digest != enteMuseumImageDigest ||
				!exactStringList(c.DependsOn, []string{"ente-postgres", "ente-s3"}) ||
				!maps.Equal(c.Environment, expectedEnv) || len(c.SecretEnvironment) != 0 ||
				!slices.Equal(c.SecretFiles, enteMuseumSecretFiles) ||
				c.Health.Kind != "http" || c.Health.Path != "/ping" || c.Health.Port != 8080 || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "data", "/data", true) {
				return fail(ErrInvalidPlan, path, "Ente Museum image, secrets, database, S3 or persistence differs")
			}
		case "ente-postgres":
			if c.Role != "database" || c.Egress || len(c.Entrypoint) != 0 || len(c.Command) != 0 ||
				c.Image.Ref != entePostgresImageRef || c.Image.Digest != entePostgresImageDigest || len(c.DependsOn) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "ente_db", "POSTGRES_USER": "pguser"}) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password"}) ||
				len(c.SecretFiles) != 0 ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "pguser", "-d", "ente_db"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql/data", true) {
				return fail(ErrInvalidPlan, path, "Ente PostgreSQL image, credentials or persistent data differs")
			}
		case "ente-s3":
			if c.Role != "application" || c.Egress || !slices.Equal(c.Entrypoint, enteS3Entrypoint) || !slices.Equal(c.Command, enteS3Command) ||
				c.Image.Ref != enteS3ImageRef || c.Image.Digest != enteS3ImageDigest || len(c.DependsOn) != 0 ||
				len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 ||
				!slices.Equal(c.SecretFiles, enteS3SecretFiles) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"sh", "-c", "nc -z 127.0.0.1 7070"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "objects", "/data/s3", true) {
				return fail(ErrInvalidPlan, path, "Ente S3 object storage image, credentials or persistence differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown Ente Photos component")
		}
	}
	return nil
}

func parseOptionalBoolSetting(settings map[string]json.RawMessage, key, path string) (bool, error) {
	raw, set := settings[key]
	if !set {
		return false, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "true" && trimmed != "false" {
		return false, fail(ErrInvalidPlan, path+"."+key, "setting %q must be a boolean", key)
	}
	return trimmed == "true", nil
}

func init() {
	governedCustodyNodeRights[entePhotosWorkloadModuleID] = governedEntrypointSecretFiles(map[string][]selectedPaaSSecretFile{
		"ente-museum": enteMuseumSecretFiles,
		"ente-s3":     enteS3SecretFiles,
	})
	nativeDockerSecretReaders[entePhotosWorkloadModuleID] = map[string]nativeDockerSecretReader{
		"ente-postgres": {FileSuffix: true},
	}
}

func init() { registerGovernedApplication(entePhotosWorkload) }
