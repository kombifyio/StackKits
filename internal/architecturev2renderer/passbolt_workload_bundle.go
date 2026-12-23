package architecturev2renderer

import (
	"reflect"
	"strings"
)

// Schema identity is independent of the upstream release; exact images come
// from the generated catalog projection.
const passboltWorkloadRendererSchema = `stackkit.workload-bundle/v2|PassboltWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:passbolt,mariadb|health:http-status-8080|secret-material:not-included`

func validatePassboltRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 2 {
		return fail(ErrInvalidPlan, path, "requires Passbolt and MariaDB")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || c.Egress || len(c.Entrypoint) != 0 || len(c.OwnerEnvironment) != 0 ||
			!exactStringList(c.NetworkRefs, []string{"passbolt-internal"}) || passboltComponentHasUnsupportedPrivileges(c) {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		switch c.ID {
		case "passbolt":
			expected := map[string]string{
				"DATASOURCES_DEFAULT_HOST": "passbolt-mariadb", "DATASOURCES_DEFAULT_USERNAME": "passbolt",
				"DATASOURCES_DEFAULT_DATABASE": "passbolt", "PASSBOLT_SSL_FORCE": "false", "PASSBOLT_PLUGINS_SELF_REGISTRATION_ENABLED": "false",
			}
			if c.Role != "application" || c.Image.Ref != passboltImageRef || c.Image.Digest != passboltImageDigest ||
				!exactStringList(c.DependsOn, []string{"passbolt-mariadb"}) || !exactStringList(c.Command, passboltCommand) || !reflect.DeepEqual(c.Environment, expected) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"DATASOURCES_DEFAULT_PASSWORD": "database-password"}) ||
				c.Health.Kind != "http" || c.Health.Path != "/healthcheck/status.json" || c.Health.Port != 8080 || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 2 || !volumeMatches(c.Volumes[0], "gpg", "/etc/passbolt/gpg", true) || !volumeMatches(c.Volumes[1], "jwt", "/etc/passbolt/jwt", true) {
				return fail(ErrInvalidPlan, path, "Passbolt image, database, origin or key persistence differs")
			}
		case "passbolt-mariadb":
			if c.Role != "database" || len(c.Command) != 0 || c.Image.Ref != passboltMariaDBImageRef || c.Image.Digest != passboltMariaDBImageDigest || len(c.DependsOn) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"MARIADB_DATABASE": "passbolt", "MARIADB_USER": "passbolt"}) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"MARIADB_PASSWORD": "database-password", "MARIADB_ROOT_PASSWORD": "database-root-password"}) ||
				c.Health.Kind != "command" || c.Health.Path != "" || c.Health.Port != 0 || !exactStringList(c.Health.Command, []string{"healthcheck.sh", "--connect", "--innodb_initialized"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/mysql", true) {
				return fail(ErrInvalidPlan, path, "MariaDB image, credentials or persistent data differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown Passbolt component")
		}
	}
	return nil
}

// selectedPaaSUnitHasDaemonAuthority reports whether a render unit carries any
// daemon or socket authority, which selected application workloads never get.
func selectedPaaSUnitHasDaemonAuthority(unit RenderUnit) bool {
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	return hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket
}

func passboltComponentHasUnsupportedPrivileges(c selectedPaaSRuntimeComponent) bool {
	return c.StopSignal != "" || c.Init || c.EnabledBySetting != "" || c.SandboxRuntime != "" ||
		c.RouteHostLoopback || c.DockerLifecycleOwner != nil ||
		len(c.PublishedPorts) != 0 || len(c.RouteHostEnvironment) != 0 || c.AcmeTLSALPNPort != 0 ||
		len(c.LANListeners) != 0 || c.HostNetwork || c.DevicePassthrough != nil || len(c.Devices) != 0 ||
		c.Accelerator != nil || len(c.PeerNetworks) != 0 ||
		len(c.CompanionEnvironment) != 0 || len(c.CompanionSecretEnvironment) != 0 ||
		c.HomeIdentityAccess != nil || c.PocketIDClient != nil ||
		c.JellyfinSSOPlugin != nil || c.HomeAssistantOIDC != nil || c.HomeAssistantNotify != nil ||
		len(c.SecretFiles) != 0 || len(c.RestoreActivationEnvironment) != 0
}

// passboltCommand waits for MariaDB before Passbolt's install and migrations.
var passboltCommand = []string{"/usr/bin/wait-for.sh", "-t", "0", "passbolt-mariadb:3306", "--", "/docker-entrypoint.sh"}

const passboltWorkloadModuleID = "stackkits-passbolt-runtime"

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
