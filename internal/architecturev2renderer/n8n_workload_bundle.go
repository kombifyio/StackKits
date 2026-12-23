package architecturev2renderer

import "reflect"

const (
	n8nWorkloadModuleID = "stackkits-n8n-runtime"
	n8nWorkloadRef      = "automation-workflows"
	n8nHTTPPort         = 5678
)

const n8nWorkloadRendererSchema = `stackkit.workload-bundle/v2|N8nWorkloadBundle|application-adapter|route:authority-bound-module-route-v1:optional:private-only|provider-lifecycle:not-owned|components:n8n,postgres|health:http-healthz-readiness-5678|release:` +
	n8nRelease + `|secret-material:not-included|encryption-key:custody-file|telemetry:disabled|ingress:native`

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

func validateN8nRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 2 {
		return fail(ErrInvalidPlan, path, "requires n8n and PostgreSQL")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || len(c.Entrypoint) != 0 || len(c.Command) != 0 || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"n8n-internal"}) || c.HomeIdentityAccess != nil || c.PocketIDClient != nil ||
			len(c.SecretFiles) != 0 || len(c.RestoreActivationEnvironment) != 0 {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "n8n":
			if c.Role != "application" || !c.Egress || c.Image.Ref != n8nImageRef || c.Image.Digest != n8nImageDigest ||
				!exactStringList(c.DependsOn, []string{"n8n-postgres"}) ||
				!reflect.DeepEqual(c.Environment, n8nExpectedEnvironment("", "")) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"DB_POSTGRESDB_PASSWORD": "database-password", "N8N_ENCRYPTION_KEY": "encryption-key"}) ||
				c.Health.Kind != "http" || c.Health.Path != "/healthz/readiness" || c.Health.Port != n8nHTTPPort || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "data", "/home/node/.n8n", true) {
				return fail(ErrInvalidPlan, path, "n8n image, encryption key, telemetry, database or persistence differs")
			}
		case "n8n-postgres":
			if c.Role != "database" || c.Egress || c.Image.Ref != n8nPostgresImageRef || c.Image.Digest != n8nPostgresImageDigest || len(c.DependsOn) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "n8n", "POSTGRES_USER": "n8n"}) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password"}) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "n8n", "-d", "n8n"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown n8n component")
		}
	}
	return nil
}

func init() {
	// Both n8n (DB_POSTGRESDB_PASSWORD_FILE, N8N_ENCRYPTION_KEY_FILE) and
	// PostgreSQL (POSTGRES_PASSWORD_FILE) natively read _FILE secret paths.
	nativeDockerSecretReaders[n8nWorkloadModuleID] = map[string]nativeDockerSecretReader{
		"n8n":          {FileSuffix: true},
		"n8n-postgres": {FileSuffix: true},
	}
}

func n8nWorkload() governedWorkload {
	w := governedWorkload{
		kind: "N8nWorkloadBundle", name: "n8n workflows", slug: "n8n", workloadRef: n8nWorkloadRef,
		release: n8nRelease, imageRef: n8nImageRef, imageDigest: n8nImageDigest, schema: n8nWorkloadRendererSchema,
		templateRef: "builtin://workloads/n8n/bundle/v1.json", version: "1.0.0",
		endpoint: governedWorkloadEndpoint{
			port: n8nHTTPPort, ingressAuth: "native", dataClasses: []string{"personal"},
			protocols: []string{"https"}, exposures: []string{"local", "remote-private"},
		},
		secretSlots: []string{"database-password", "encryption-key"},
		routeRule:   privateNativeRoute, originEnv: "N8N_WEBHOOK_URL", originOptional: true,
		components: validateN8nRuntimeComponents,
	}.closed()
	// A routed n8n also learns its host; the origin check found the entry.
	w.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, _ string) error {
		if inputs.route != nil {
			w.entryIn(bundle.Components).Environment["N8N_HOST"] = inputs.route.Host
		}
		return nil
	}
	w.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		if bundle.DeliveryRoute != nil {
			entry := w.entryIn(components)
			if entry.Environment["N8N_HOST"] != bundle.DeliveryRoute.Host {
				return fail(ErrInvalidPlan, path+".components", "n8n host differs from its delivery route")
			}
			delete(entry.Environment, "N8N_HOST")
		}
		return nil
	}
	return w
}

func ParseN8nWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return n8nWorkload().parse(data)
}

func init() { registerGovernedApplication(n8nWorkload) }
