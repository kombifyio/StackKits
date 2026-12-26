package architecturev2renderer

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
	return governedComponentGraph{
		moduleID: activepiecesWorkloadModuleID, name: "Activepieces", release: activepiecesRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{
			{
				ID: "activepieces", Role: "application", Lifecycle: "daemon", Egress: true,
				Image:       selectedPaaSRuntimeImage{Ref: activepiecesImageRef, Digest: activepiecesImageDigest},
				DependsOn:   []string{"activepieces-postgres", "activepieces-valkey"},
				NetworkRefs: []string{"activepieces-internal"},
				Entrypoint:  []string{"/bin/sh", "-ec"},
				Command:     []string{activepiecesEntrypointCommand},
				Environment: activepiecesExpectedEnvironment(""),
				SecretFiles: activepiecesSecretFiles,
				Volumes:     []selectedPaaSRuntimeVolume{governedVolume("data", "/root/.activepieces", true)},
				Health:      selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/v1/health", Port: activepiecesHTTPPort},
			},
			governedPostgresComponent(postgresSidecarSpec{
				id: "activepieces-postgres", network: "activepieces-internal",
				imageRef: activepiecesPostgresImageRef, imageDigest: activepiecesPostgresImageDigest,
				db: "activepieces", user: "activepieces", secretFiles: activepiecesPostgresSecretFiles,
			}),
			governedValkeyComponent("activepieces-valkey", "activepieces-internal", activepiecesValkeyImageRef, activepiecesValkeyImageDigest, nil),
		},
	}.validate(components, path)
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
