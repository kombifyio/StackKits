package architecturev2renderer

import "reflect"

const vaultwardenWorkloadRendererSchema = `stackkit.workload-bundle/v2|VaultwardenWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:vaultwarden|release:` +
	vaultwardenRelease + `|secret-material:not-included|native-oidc:pocketid-pkce-v1|admission:owners-admins`

func validateVaultwardenRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 || components[0].ID != "vaultwarden" {
		return fail(ErrInvalidPlan, path, "Vaultwarden requires its exact application component")
	}
	component := components[0]
	access, client := component.HomeIdentityAccess, component.PocketIDClient
	if access == nil || access.CABundleTarget != "/etc/stackkit/ca-bundle.pem" ||
		!exactStringList(access.CABundleEnvironment, []string{"SSL_CERT_FILE"}) || client == nil ||
		client.CallbackPath != "" || !exactStringList(client.CallbackURLs, []string{"{{origin}}/identity/connect/oidc-signin"}) ||
		client.Configuration != nil || !reflect.DeepEqual(client.Environment, vaultwardenSSOEnvironment) ||
		component.Environment["SIGNUPS_ALLOWED"] != "false" || component.SecretEnvironment["ADMIN_TOKEN"] != "admin-token" {
		return fail(ErrInvalidPlan, path, "Vaultwarden requires governed SSO, private CA trust, closed signup and local recovery")
	}
	return validateHomeIdentityRights(vaultwardenWorkloadModuleID, component, path)
}

var vaultwardenSSOEnvironment = map[string]string{
	"DOMAIN":      "{{origin}}",
	"SSO_ENABLED": "true", "SSO_ONLY": "false", "SSO_PKCE": "true",
	"SSO_CLIENT_ID": "{{clientId}}", "SSO_CLIENT_SECRET": "{{clientSecret}}", "SSO_AUTHORITY": "{{issuer}}",
	"SSO_SCOPES": "email profile", "SSO_AUTH_ONLY_NOT_SESSION": "true",
	"SSO_SIGNUPS_MATCH_EMAIL": "true", "SSO_ALLOW_UNKNOWN_EMAIL_VERIFICATION": "false",
}

const (
	vaultwardenWorkloadModuleID = "stackkits-vaultwarden-runtime"
	vaultwardenWorkloadUnitID   = "vaultwarden"
)

func vaultwardenWorkload() governedWorkload {
	return governedWorkload{
		kind: "VaultwardenWorkloadBundle", name: "Vaultwarden", slug: "vaultwarden", workloadRef: "vault",
		release: vaultwardenRelease, imageRef: vaultwardenImageRef, imageDigest: vaultwardenImageDigest, schema: vaultwardenWorkloadRendererSchema,
		endpoint:              governedWorkloadEndpoint{port: 80, privilege: "vault", dataClasses: []string{"secret"}},
		secretSlots:           []string{"admin-token"},
		admitsEarlierContract: true,
		healthPin:             &ApplicationHealthPin{Port: 80, Path: "/alive", Blocking: true},
		components:            validateVaultwardenRuntimeComponents,
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.AdminTokenRef = bundle.SecretRefs["admin-token"]
		},
	}.closed()
}

func ParseVaultwardenWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return vaultwardenWorkload().parse(data)
}

func init() { registerGovernedApplication(vaultwardenWorkload) }
