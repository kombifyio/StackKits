package architecturev2renderer

import "strings"

// Schema identity is independent of the upstream release; exact images come
// from the generated catalog projection.
const passboltWorkloadRendererSchema = `stackkit.workload-bundle/v2|PassboltWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:passbolt,mariadb|health:http-status-8080|secret-material:not-included`

// passboltCommand waits for MariaDB before Passbolt's install and migrations.
var passboltCommand = []string{"/usr/bin/wait-for.sh", "-t", "0", "passbolt-mariadb:3306", "--", "/docker-entrypoint.sh"}

const passboltWorkloadModuleID = "stackkits-passbolt-runtime"

func validatePassboltRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	return governedComponentGraph{
		moduleID: passboltWorkloadModuleID, name: "Passbolt", release: passboltRelease,
		allowAnyResources: true,
		components: []selectedPaaSRuntimeComponent{
			{
				ID: "passbolt", Role: "application", Lifecycle: "daemon",
				Image:       selectedPaaSRuntimeImage{Ref: passboltImageRef, Digest: passboltImageDigest},
				DependsOn:   []string{"passbolt-mariadb"},
				NetworkRefs: []string{"passbolt-internal"},
				Command:     passboltCommand,
				Environment: map[string]string{
					"DATASOURCES_DEFAULT_HOST":                   "passbolt-mariadb",
					"DATASOURCES_DEFAULT_USERNAME":               "passbolt",
					"DATASOURCES_DEFAULT_DATABASE":               "passbolt",
					"PASSBOLT_SSL_FORCE":                         "false",
					"PASSBOLT_PLUGINS_SELF_REGISTRATION_ENABLED": "false",
				},
				SecretEnvironment: map[string]string{"DATASOURCES_DEFAULT_PASSWORD": "database-password"},
				Volumes: []selectedPaaSRuntimeVolume{
					governedVolume("gpg", "/etc/passbolt/gpg", true),
					governedVolume("jwt", "/etc/passbolt/jwt", true),
				},
				Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/healthcheck/status.json", Port: 8080},
			},
			governedMariaDBComponent("passbolt-mariadb", "passbolt-internal", passboltMariaDBImageRef, passboltMariaDBImageDigest, "passbolt", "passbolt", nil),
		},
	}.validate(components, path)
}

func passboltWorkload() governedWorkload {
	return governedWorkload{
		kind: "PassboltWorkloadBundle", name: "Passbolt", slug: "passbolt", workloadRef: "vault",
		release: passboltRelease, imageRef: passboltImageRef, imageDigest: passboltImageDigest, schema: passboltWorkloadRendererSchema,
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"secret"}, protocols: []string{"https"}},
		secretSlots: []string{"database-password", "database-root-password"},
		// Passbolt builds links by appending paths to the bare origin.
		routeRequired: true, originEnv: "APP_FULL_BASE_URL", originBare: true,
		components: validatePassboltRuntimeComponents,
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			if strings.TrimSpace(bundle.Target.SiteRef) == "" || strings.TrimSpace(bundle.Target.NodeRef) == "" || strings.TrimSpace(bundle.Target.InstanceRef) == "" {
				return fail(ErrInvalidPlan, path+".target", "Passbolt requires an exact site, node, and instance target")
			}
			return nil
		},
	}.closed()
}

func ParsePassboltWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return passboltWorkload().parse(data)
}

func init() { registerGovernedApplication(passboltWorkload) }
