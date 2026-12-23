package architecturev2renderer

import (
	"reflect"
	"strings"
)

const paperlessWorkloadRendererSchema = `stackkit.workload-bundle/v2|PaperlessWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:paperless,postgres,valkey|health:http-root-8000|release:` + paperlessRelease + `|secret-material:not-included|identity:pocketid-oidc-native`

// paperlessCSRFTrustedOrigins trusts the primary origin first, then every
// additional address, comma-separated as Django expects.
func paperlessCSRFTrustedOrigins(primaryOrigin string, additionalOrigins []string) string {
	return strings.Join(append([]string{primaryOrigin}, additionalOrigins...), ",")
}

func validatePaperlessRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 3 {
		return fail(ErrInvalidPlan, path, "requires Paperless, PostgreSQL and Valkey")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || c.Egress || len(c.Entrypoint) != 0 || !exactStringList(c.NetworkRefs, []string{"paperless-internal"}) {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		if c.ID != "paperless" && (c.HomeIdentityAccess != nil || c.PocketIDClient != nil) {
			return fail(ErrInvalidPlan, path, "only the Paperless application signs in through Pocket ID")
		}
		switch c.ID {
		case "paperless":
			expected := map[string]string{"PAPERLESS_REDIS": "redis://paperless-valkey:6379", "PAPERLESS_DBHOST": "paperless-postgres", "PAPERLESS_DBENGINE": "postgresql", "PAPERLESS_DBNAME": "paperless", "PAPERLESS_DBUSER": "paperless", "PAPERLESS_ADMIN_USER": "owner"}
			if c.Role != "application" || c.Image.Ref != paperlessImageRef || c.Image.Digest != paperlessImageDigest || !exactStringList(c.DependsOn, []string{"paperless-postgres", "paperless-valkey"}) || len(c.Command) != 0 || !reflect.DeepEqual(c.Environment, expected) || len(c.OwnerEnvironment) != 0 || !reflect.DeepEqual(c.SecretEnvironment, map[string]string{"PAPERLESS_DBPASS": "database-password", "PAPERLESS_ADMIN_PASSWORD": "owner-password", "PAPERLESS_SECRET_KEY": "session-key"}) || c.Health.Kind != "http" || c.Health.Path != "/" || c.Health.Port != 8000 || len(c.Health.Command) != 0 {
				return fail(ErrInvalidPlan, path, "Paperless image, owner bootstrap, database or route configuration differs")
			}
			if !reflect.DeepEqual(c.HomeIdentityAccess, paperlessHomeIdentityAccess) || !reflect.DeepEqual(c.PocketIDClient, paperlessPocketIDClient) {
				return fail(ErrInvalidPlan, path, "Paperless Pocket ID sign-in differs from the closed contract")
			}
			if !paperlessVolumesValid(c.Volumes) {
				return fail(ErrInvalidPlan, path, "Paperless data, media, consume and export persistence differs")
			}
		case "paperless-postgres":
			if c.Role != "database" || c.Image.Ref != paperlessPostgresImageRef || c.Image.Digest != paperlessPostgresImageDigest || len(c.DependsOn) != 0 || len(c.Command) != 0 || !reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "paperless", "POSTGRES_USER": "paperless"}) || len(c.OwnerEnvironment) != 0 || !reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password"}) || c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "paperless", "-d", "paperless"}) || len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		case "paperless-valkey":
			if c.Role != "cache" || c.Image.Ref != paperlessValkeyImageRef || c.Image.Digest != paperlessValkeyImageDigest || len(c.DependsOn) != 0 || !exactStringList(c.Command, []string{"valkey-server"}) || len(c.Environment) != 0 || len(c.OwnerEnvironment) != 0 || len(c.SecretEnvironment) != 0 || c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"valkey-cli", "ping"}) || len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "cache", "/data", false) {
				return fail(ErrInvalidPlan, path, "Valkey cache contract differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown Paperless component")
		}
	}
	return nil
}

func paperlessVolumesValid(volumes []selectedPaaSRuntimeVolume) bool {
	if len(volumes) != 4 {
		return false
	}
	expected := map[string]struct {
		target string
		backup bool
	}{"data": {"/usr/src/paperless/data", true}, "media": {"/usr/src/paperless/media", true}, "consume": {"/usr/src/paperless/consume", true}, "export": {"/usr/src/paperless/export", false}}
	seen := map[string]bool{}
	for _, volume := range volumes {
		want, ok := expected[volume.ID]
		if !ok || seen[volume.ID] || !volumeMatches(volume, volume.ID, want.target, want.backup) {
			return false
		}
		seen[volume.ID] = true
	}
	return true
}

func volumeMatches(volume selectedPaaSRuntimeVolume, id, target string, backup bool) bool {
	class := "persistent"
	if id == "cache" {
		class = "cache"
	}
	return volume.ID == id && volume.Target == target && volume.Class == class && volume.Backup == backup && !volume.ReadOnly && volume.HostPath == "" && !volume.SelfPath && volume.SharedFrom == nil
}

// Paperless signs in through Pocket ID with django-allauth's OpenID Connect
// provider; the owner group maps to the Paperless superuser.
var (
	paperlessHomeIdentityAccess = &selectedPaaSHomeIdentityAccess{
		CABundleTarget: "/etc/stackkit/ca-bundle.pem", CABundleEnvironment: []string{"REQUESTS_CA_BUNDLE", "SSL_CERT_FILE"},
	}
	paperlessPocketIDClient = &selectedPaaSPocketIDClient{
		CallbackPath: "/accounts/oidc/pocketid/login/callback/",
		Environment: map[string]string{
			"PAPERLESS_APPS":                                "allauth.socialaccount.providers.openid_connect",
			"PAPERLESS_SOCIALACCOUNT_PROVIDERS":             `{"openid_connect":{"SCOPE":["openid","profile","email","groups"],"OAUTH_PKCE_ENABLED":true,"APPS":[{"provider_id":"pocketid","name":"Pocket ID","client_id":"{{clientId}}","secret":"{{clientSecret}}","settings":{"server_url":"{{issuer}}"}}]}}`,
			"PAPERLESS_SOCIALACCOUNT_ALLOW_SIGNUPS":         "true",
			"PAPERLESS_SOCIAL_AUTO_SIGNUP":                  "true",
			"PAPERLESS_SOCIAL_ACCOUNT_SYNC_GROUPS":          "true",
			"PAPERLESS_SOCIAL_ACCOUNT_SYNC_SUPERUSER_GROUP": "owners",
		},
	}
)

const paperlessWorkloadModuleID = "stackkits-paperless-runtime"

func paperlessWorkload() governedWorkload {
	csrf := func(origin string, route *applicationDeliveryRoute) string {
		return paperlessCSRFTrustedOrigins(origin, additionalRouteOrigins(route))
	}
	w := governedWorkload{
		kind: "PaperlessWorkloadBundle", name: "Paperless-ngx", slug: "paperless-ngx", workloadRef: "documents",
		release: paperlessRelease, imageRef: paperlessImageRef, imageDigest: paperlessImageDigest, schema: paperlessWorkloadRendererSchema,
		moduleID: paperlessWorkloadModuleID, unitID: "paperless", templateRef: "builtin://workloads/paperless-ngx/bundle/v1.json", version: "1.0.0",
		endpoint:      governedWorkloadEndpoint{port: 8000, healthRef: "paperless-http", dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots:   []string{"database-password", "owner-password", "session-key"},
		routeRequired: true,
		// Django refuses an origin that carries a path, even "/".
		originEnv: "PAPERLESS_URL", originBare: true,
		components:       validatePaperlessRuntimeComponents,
		artifactRef:      "paperless-workload-bundle",
		expectedStatuses: []int{200, 302},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
	}.closed()
	w.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, _ string) error {
		entry := w.entryIn(bundle.Components)
		entry.Environment["PAPERLESS_CSRF_TRUSTED_ORIGINS"] = csrf(entry.Environment["PAPERLESS_URL"], inputs.route)
		return nil
	}
	w.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		origin, err := w.origin(bundle.DeliveryRoute)
		if err != nil {
			return err
		}
		entry := w.entryIn(components)
		if entry == nil || entry.Environment["PAPERLESS_CSRF_TRUSTED_ORIGINS"] != csrf(origin, bundle.DeliveryRoute) {
			return fail(ErrInvalidPlan, path+".components", "Paperless trusted origins differ from its delivery route")
		}
		delete(entry.Environment, "PAPERLESS_CSRF_TRUSTED_ORIGINS")
		return nil
	}
	return w
}

func ParsePaperlessWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return paperlessWorkload().parse(data)
}

func init() { registerGovernedApplication(paperlessWorkload) }
