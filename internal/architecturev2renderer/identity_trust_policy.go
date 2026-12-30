package architecturev2renderer

import ()

const (
	identityTrustPolicyUnitID      = "policy-bundle"
	identityTrustPolicyRendererRef = "stackkit"
	identityTrustPolicyVersion     = "1.0.0"
	identityTrustPolicyToken       = "@@PLAN_INPUTS@@"

	homeDeviceAuthorityPolicyModuleID    = "stackkits-home-device-authority-policy-manifest"
	homeDeviceAuthorityPolicyTemplateRef = "builtin://home/device-authority-policy/v1.json"
	homeDeviceAuthorityPolicyOutputRef   = "local/identity/device-authority-policy.json"
	homeDeviceAuthorityProviderRef       = "stackkits-home-device-authority"
	homeDeviceAuthorityContractRef       = "home-device-authority-policy-contract"

	basementIdentityTrustPolicyModuleID    = "stackkits-basement-identity-trust-policy-manifest"
	basementIdentityTrustPolicyTemplateRef = "builtin://basement/identity-trust-policy/v1.json"
	basementIdentityTrustPolicyOutputRef   = "local/identity/trust-policy.json"
	basementIdentityTrustProviderRef       = "stackkits-basement-identity-trust-policy"
	basementIdentityTrustContractRef       = "basement-identity-trust-policy-contract"

	cloudIdentityTrustPolicyModuleID    = "stackkits-cloud-identity-trust-policy-manifest"
	cloudIdentityTrustPolicyTemplateRef = "builtin://cloud/identity-trust-policy/v1.json"
	cloudIdentityTrustPolicyOutputRef   = "cloud/identity/trust-policy.json"
	cloudIdentityTrustProviderRef       = "stackkits-cloud-identity-trust-policy"
	cloudIdentityTrustContractRef       = "cloud-identity-trust-policy-contract"
)
