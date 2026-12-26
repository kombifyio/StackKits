package architecturev2renderer

// Schema identity is independent of the upstream release. Exact image/release
// validation below uses the generated catalog projection, so an image update
// has one source and does not require a second manual render-contract update.
const giteaWorkloadRendererSchema = `stackkit.workload-bundle/v2|GiteaWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:gitea|secret-material:not-included`

const giteaWorkloadModuleID = "stackkits-gitea-runtime"

func validateGiteaRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	command, err := pinnedStringListReadOnly(giteaCommandJSON)
	if err != nil {
		return err
	}
	return governedComponentGraph{
		moduleID: giteaWorkloadModuleID, name: "Gitea", release: giteaRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "gitea", Role: "application", Lifecycle: "daemon",
			Image:            selectedPaaSRuntimeImage{Ref: giteaImageRef, Digest: giteaImageDigest},
			NetworkRefs:      []string{"gitea-internal"},
			Command:          command,
			OwnerEnvironment: map[string]string{"STACKKITS_OWNER_EMAIL": "email"},
			Environment: map[string]string{
				"GITEA__database__DB_TYPE": "sqlite3", "GITEA__database__PATH": "/var/lib/gitea/data/gitea.db",
				"GITEA__security__INSTALL_LOCK": "true", "GITEA__service__DISABLE_REGISTRATION": "true",
				"GITEA__service__REQUIRE_SIGNIN_VIEW": "true", "GITEA__repository__FORCE_PRIVATE": "true",
				"GITEA__repository__DEFAULT_PRIVATE": "private", "GITEA__server__DISABLE_SSH": "true",
				"GITEA__actions__ENABLED": "false", "GITEA__security__REVERSE_PROXY_LIMIT": "0",
			},
			SecretFiles: []selectedPaaSSecretFile{giteaOwnerPasswordFile},
			Volumes: []selectedPaaSRuntimeVolume{
				governedVolume("data", "/var/lib/gitea", true),
				governedVolume("config", "/etc/gitea", true),
			},
			Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/healthz", Port: 3000},
		}},
	}.validate(components, path)
}

func giteaWorkload() governedWorkload {
	return governedWorkload{
		kind: "GiteaWorkloadBundle", name: "Gitea", slug: "gitea", workloadRef: "dev",
		release: giteaRelease, imageRef: giteaImageRef, imageDigest: giteaImageDigest, schema: giteaWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 3000, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"owner-password"},
		originEnv:   "GITEA__server__ROOT_URL",
		components:  validateGiteaRuntimeComponents,
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
	}.closed()
}

func ParseGiteaWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return giteaWorkload().parse(data)
}

func init() { registerGovernedApplication(giteaWorkload) }
