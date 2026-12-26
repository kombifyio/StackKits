package architecturev2renderer

// Schema identity is independent of the upstream release. Exact image/release
// validation below uses the generated catalog projection, so an image update
// has one source and does not require a second manual render-contract update.
const forgejoWorkloadRendererSchema = `stackkit.workload-bundle/v2|ForgejoWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:forgejo|secret-material:not-included|companions:dev-ci/forgejo-runner`

const forgejoWorkloadModuleID = "stackkits-forgejo-runtime"

func validateForgejoRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	command, err := pinnedStringListReadOnly(forgejoCommandJSON)
	if err != nil {
		return err
	}
	return governedComponentGraph{
		moduleID: forgejoWorkloadModuleID, name: "Forgejo", release: forgejoRelease,
		allowAnyResources: true, ignoreCompanionDecls: true,
		components: []selectedPaaSRuntimeComponent{{
			ID: "forgejo", Role: "application", Lifecycle: "daemon",
			Image:            selectedPaaSRuntimeImage{Ref: forgejoImageRef, Digest: forgejoImageDigest},
			NetworkRefs:      []string{"forgejo-internal"},
			Command:          command,
			OwnerEnvironment: map[string]string{"STACKKITS_OWNER_EMAIL": "email"},
			Environment: map[string]string{
				"FORGEJO__database__DB_TYPE": "sqlite3", "FORGEJO__database__PATH": "/var/lib/gitea/data/forgejo.db",
				"FORGEJO__security__INSTALL_LOCK": "true", "FORGEJO__service__DISABLE_REGISTRATION": "true",
				"FORGEJO__service__REQUIRE_SIGNIN_VIEW": "true", "FORGEJO__repository__FORCE_PRIVATE": "true",
				"FORGEJO__repository__DEFAULT_PRIVATE": "private", "FORGEJO__server__DISABLE_SSH": "true",
				"FORGEJO__actions__ENABLED": "false", "FORGEJO__security__REVERSE_PROXY_LIMIT": "0",
			},
			SecretFiles: []selectedPaaSSecretFile{forgejoOwnerPasswordFile},
			Volumes:     []selectedPaaSRuntimeVolume{governedVolume("data", "/var/lib/gitea", true)},
			Health:      selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/healthz", Port: 3000},
		}},
	}.validate(components, path)
}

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
