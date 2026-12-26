package architecturev2renderer

import "strings"

const paperlessWorkloadRendererSchema = `stackkit.workload-bundle/v2|PaperlessWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:paperless,postgres,valkey|health:http-root-8000|release:` + paperlessRelease + `|secret-material:not-included|identity:pocketid-oidc-native`

// paperlessCSRFTrustedOrigins trusts the primary origin first, then every
// additional address, comma-separated as Django expects.
func paperlessCSRFTrustedOrigins(primaryOrigin string, additionalOrigins []string) string {
	return strings.Join(append([]string{primaryOrigin}, additionalOrigins...), ",")
}

func validatePaperlessRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	return governedComponentGraph{
		moduleID: paperlessWorkloadModuleID, name: "Paperless", release: paperlessRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{
			{
				ID: "paperless", Role: "application", Lifecycle: "daemon",
				Image:       selectedPaaSRuntimeImage{Ref: paperlessImageRef, Digest: paperlessImageDigest},
				DependsOn:   []string{"paperless-postgres", "paperless-valkey"},
				NetworkRefs: []string{"paperless-internal"},
				Environment: map[string]string{
					"PAPERLESS_REDIS":      "redis://paperless-valkey:6379",
					"PAPERLESS_DBHOST":     "paperless-postgres",
					"PAPERLESS_DBENGINE":   "postgresql",
					"PAPERLESS_DBNAME":     "paperless",
					"PAPERLESS_DBUSER":     "paperless",
					"PAPERLESS_ADMIN_USER": "owner",
				},
				SecretEnvironment: map[string]string{
					"PAPERLESS_DBPASS":         "database-password",
					"PAPERLESS_ADMIN_PASSWORD": "owner-password",
					"PAPERLESS_SECRET_KEY":     "session-key",
				},
				Volumes: []selectedPaaSRuntimeVolume{
					governedVolume("data", "/usr/src/paperless/data", true),
					governedVolume("media", "/usr/src/paperless/media", true),
					governedVolume("consume", "/usr/src/paperless/consume", true),
					governedVolume("export", "/usr/src/paperless/export", false),
				},
				Health:             selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 8000},
				HomeIdentityAccess: paperlessHomeIdentityAccess,
				PocketIDClient:     paperlessPocketIDClient,
			},
			governedPostgresComponent(postgresSidecarSpec{
				id: "paperless-postgres", network: "paperless-internal",
				imageRef: paperlessPostgresImageRef, imageDigest: paperlessPostgresImageDigest,
				db: "paperless", user: "paperless",
			}),
			governedValkeyComponent("paperless-valkey", "paperless-internal", paperlessValkeyImageRef, paperlessValkeyImageDigest, nil),
		},
	}.validate(components, path)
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
