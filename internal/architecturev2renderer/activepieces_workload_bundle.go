package architecturev2renderer

import "reflect"

const (
	activepiecesWorkloadModuleID = "stackkits-activepieces-runtime"
	activepiecesWorkloadRef      = "automation-workflows"
	activepiecesHTTPPort         = 80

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

func validateActivepiecesRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 3 {
		return fail(ErrInvalidPlan, path, "requires activepieces, PostgreSQL and Valkey")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"activepieces-internal"}) || c.HomeIdentityAccess != nil || c.PocketIDClient != nil ||
			len(c.RestoreActivationEnvironment) != 0 {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "activepieces":
			if c.Role != "application" || !c.Egress || c.Image.Ref != activepiecesImageRef || c.Image.Digest != activepiecesImageDigest ||
				!exactStringList(c.DependsOn, []string{"activepieces-postgres", "activepieces-valkey"}) ||
				!exactStringList(c.Entrypoint, []string{"/bin/sh", "-ec"}) ||
				!exactStringList(c.Command, []string{activepiecesEntrypointCommand}) ||
				!reflect.DeepEqual(c.Environment, activepiecesExpectedEnvironment("")) ||
				len(c.SecretEnvironment) != 0 ||
				!reflect.DeepEqual(c.SecretFiles, activepiecesSecretFiles) ||
				c.Health.Kind != "http" || c.Health.Path != "/api/v1/health" || c.Health.Port != activepiecesHTTPPort || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "data", "/root/.activepieces", true) {
				return fail(ErrInvalidPlan, path, "activepieces image, sandbox, secret files, telemetry, database or persistence differs")
			}
		case "activepieces-postgres":
			if c.Role != "database" || c.Egress || c.Image.Ref != activepiecesPostgresImageRef || c.Image.Digest != activepiecesPostgresImageDigest ||
				len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || len(c.Command) != 0 || len(c.SecretEnvironment) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "activepieces", "POSTGRES_USER": "activepieces"}) ||
				!reflect.DeepEqual(c.SecretFiles, activepiecesPostgresSecretFiles) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-U", "activepieces", "-d", "activepieces"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		case "activepieces-valkey":
			if c.Role != "cache" || c.Egress || c.Image.Ref != activepiecesValkeyImageRef || c.Image.Digest != activepiecesValkeyImageDigest ||
				len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || !exactStringList(c.Command, []string{"valkey-server"}) ||
				len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 || len(c.SecretFiles) != 0 ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"valkey-cli", "ping"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "cache", "/data", false) {
				return fail(ErrInvalidPlan, path, "Valkey image, command or cache volume differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown activepieces component")
		}
	}
	return nil
}

func activepiecesWorkload() governedWorkload {
	return governedWorkload{
		kind: "ActivepiecesWorkloadBundle", name: "Activepieces workflows", slug: "activepieces", workloadRef: activepiecesWorkloadRef,
		release: activepiecesRelease, imageRef: activepiecesImageRef, imageDigest: activepiecesImageDigest, schema: activepiecesWorkloadRendererSchema,
		templateRef: "builtin://workloads/activepieces/bundle/v1.json", version: "1.0.0",
		endpoint: governedWorkloadEndpoint{
			port: activepiecesHTTPPort, ingressAuth: "native", dataClasses: []string{"personal"},
			protocols: []string{"https"}, exposures: []string{"local", "remote-private"},
		},
		secretSlots: []string{"database-password", "encryption-key", "jwt-secret"},
		routeRule:   privateNativeRoute, originEnv: "AP_FRONTEND_URL", originOptional: true,
		components: validateActivepiecesRuntimeComponents,
	}.closed()
}

func ParseActivepiecesWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return activepiecesWorkload().parse(data)
}

func init() { registerGovernedApplication(activepiecesWorkload) }
