package architecturev2renderer

import "reflect"

// Schema identity is independent of the upstream release. Exact image/release
// validation below uses the generated catalog projection, so an image update
// has one source and does not require a second manual render-contract update.
const forgejoWorkloadRendererSchema = `stackkit.workload-bundle/v2|ForgejoWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:forgejo|secret-material:not-included|companions:dev-ci/forgejo-runner`

func validateForgejoRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "requires the single Forgejo writer")
	}
	c := components[0]
	command, err := pinnedStringListReadOnly(forgejoCommandJSON)
	if err != nil {
		return err
	}
	if c.ID != "forgejo" || c.Role != "application" || c.Lifecycle != "daemon" || c.Egress || len(c.DependsOn) != 0 || len(c.Entrypoint) != 0 || !exactStringList(c.NetworkRefs, []string{"forgejo-internal"}) || !exactStringList(c.Command, command) || c.Image.Ref != forgejoImageRef || c.Image.Digest != forgejoImageDigest {
		return fail(ErrInvalidPlan, path, "Forgejo runtime differs from its catalog authority")
	}
	expected := map[string]string{
		"FORGEJO__database__DB_TYPE": "sqlite3", "FORGEJO__database__PATH": "/var/lib/gitea/data/forgejo.db",
		"FORGEJO__security__INSTALL_LOCK": "true", "FORGEJO__service__DISABLE_REGISTRATION": "true",
		"FORGEJO__service__REQUIRE_SIGNIN_VIEW": "true", "FORGEJO__repository__FORCE_PRIVATE": "true",
		"FORGEJO__repository__DEFAULT_PRIVATE": "private", "FORGEJO__server__DISABLE_SSH": "true",
		"FORGEJO__actions__ENABLED": "false", "FORGEJO__security__REVERSE_PROXY_LIMIT": "0",
	}
	if !reflect.DeepEqual(c.Environment, expected) || !reflect.DeepEqual(c.OwnerEnvironment, map[string]string{"STACKKITS_OWNER_EMAIL": "email"}) || len(c.SecretEnvironment) != 0 || !reflect.DeepEqual(c.SecretFiles, []selectedPaaSSecretFile{forgejoOwnerPasswordFile}) || c.Health.Kind != "http" || c.Health.Port != 3000 || c.Health.Path != "/api/healthz" || len(c.Health.Command) != 0 {
		return fail(ErrInvalidPlan, path, "Forgejo owner, private repository or SQLite boundary differs")
	}
	if len(c.Volumes) != 1 {
		return fail(ErrInvalidPlan, path, "repositories, SQLite and app.ini persist in the single data volume")
	}
	seen := map[string]bool{}
	for _, v := range c.Volumes {
		target := map[string]string{"data": "/var/lib/gitea"}[v.ID]
		if target == "" || seen[v.ID] || v.Target != target || v.Class != "persistent" || !v.Backup || v.ReadOnly || v.HostPath != "" {
			return fail(ErrInvalidPlan, path, "Forgejo data backup scope differs")
		}
		seen[v.ID] = true
	}
	return nil
}

const forgejoWorkloadModuleID = "stackkits-forgejo-runtime"

func forgejoWorkload() governedWorkload {
	return governedWorkload{
		kind: "ForgejoWorkloadBundle", name: "Forgejo", slug: "forgejo", workloadRef: "dev",
		release: forgejoRelease, imageRef: forgejoImageRef, imageDigest: forgejoImageDigest, schema: forgejoWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 3000, originSelector: "single-site", dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"owner-password"},
		originEnv:   "FORGEJO__server__ROOT_URL",
		inputs:      governedCompanionInputs(),
		components:  validateForgejoRuntimeComponents,
		// The governed Forgejo Actions Runner companion on this node releases
		// the standalone FORGEJO__actions__ENABLED=false default, so companion
		// materialization activates Forgejo Actions cleanly.
		materialize: func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			forgejo := &bundle.Components[0]
			for _, companion := range inputs.companions {
				if companion.WorkloadRef == "dev-ci" && companion.AlternativeRef == "forgejo-runner" {
					delete(forgejo.Environment, "FORGEJO__actions__ENABLED")
					break
				}
			}
			return materializeCompanionEnvironment(forgejoWorkloadModuleID, forgejo, inputs.companions, path+".runtime.components")
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
			for _, c := range components {
				if len(c.CompanionEnvironment) != 0 || len(c.CompanionSecretEnvironment) != 0 {
					return fail(ErrInvalidPlan, path+".components", "rendered Forgejo bundle carries only materialized companion wiring")
				}
				if c.Environment["FORGEJO__actions__ENABLED"] == "true" {
					c.Environment["FORGEJO__actions__ENABLED"] = "false"
				}
			}
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
	}.closed()
}

func ParseForgejoWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return forgejoWorkload().parse(data)
}

func init() { registerGovernedApplication(forgejoWorkload) }
