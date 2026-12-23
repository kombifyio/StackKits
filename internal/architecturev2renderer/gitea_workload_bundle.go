package architecturev2renderer

import "reflect"

// Schema identity is independent of the upstream release. Exact image/release
// validation below uses the generated catalog projection, so an image update
// has one source and does not require a second manual render-contract update.
const giteaWorkloadRendererSchema = `stackkit.workload-bundle/v2|GiteaWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:gitea|secret-material:not-included`

func validateGiteaRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "requires the single Gitea writer")
	}
	c := components[0]
	command, err := pinnedStringListReadOnly(giteaCommandJSON)
	if err != nil {
		return err
	}
	if c.ID != "gitea" || c.Role != "application" || c.Lifecycle != "daemon" || c.Egress || len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || !exactStringList(c.NetworkRefs, []string{"gitea-internal"}) || !exactStringList(c.Command, command) || c.Image.Ref != giteaImageRef || c.Image.Digest != giteaImageDigest {
		return fail(ErrInvalidPlan, path, "Gitea runtime differs from its catalog authority")
	}
	expected := map[string]string{
		"GITEA__database__DB_TYPE": "sqlite3", "GITEA__database__PATH": "/var/lib/gitea/data/gitea.db",
		"GITEA__security__INSTALL_LOCK": "true", "GITEA__service__DISABLE_REGISTRATION": "true",
		"GITEA__service__REQUIRE_SIGNIN_VIEW": "true", "GITEA__repository__FORCE_PRIVATE": "true",
		"GITEA__repository__DEFAULT_PRIVATE": "private", "GITEA__server__DISABLE_SSH": "true",
		"GITEA__actions__ENABLED": "false", "GITEA__security__REVERSE_PROXY_LIMIT": "0",
	}
	if !reflect.DeepEqual(c.Environment, expected) || !reflect.DeepEqual(c.OwnerEnvironment, map[string]string{"STACKKITS_OWNER_EMAIL": "email"}) || len(c.SecretEnvironment) != 0 || !reflect.DeepEqual(c.SecretFiles, []selectedPaaSSecretFile{giteaOwnerPasswordFile}) || c.Health.Kind != "http" || c.Health.Port != 3000 || c.Health.Path != "/api/healthz" || len(c.Health.Command) != 0 {
		return fail(ErrInvalidPlan, path, "Gitea owner, private repository or SQLite boundary differs")
	}
	if len(c.Volumes) != 2 {
		return fail(ErrInvalidPlan, path, "repository data and configuration must persist together")
	}
	seen := map[string]bool{}
	for _, v := range c.Volumes {
		target := map[string]string{"data": "/var/lib/gitea", "config": "/etc/gitea"}[v.ID]
		if target == "" || seen[v.ID] || v.Target != target || v.Class != "persistent" || !v.Backup || v.ReadOnly || v.HostPath != "" {
			return fail(ErrInvalidPlan, path, "Gitea data and config backup scope differs")
		}
		seen[v.ID] = true
	}
	return nil
}

const giteaWorkloadModuleID = "stackkits-gitea-runtime"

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
