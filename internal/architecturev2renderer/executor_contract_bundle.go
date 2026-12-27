package architecturev2renderer

import "github.com/kombifyio/stackkits/internal/productkits"

// Fast Gate may batch this package with ./internal/resolvedplan in one go test process.
const (
	executorContractBundleUnitID      = "executor-contract"
	executorContractBundleRendererRef = "stackkit"
	executorContractBundleToken       = "@@PLAN_INPUTS@@"

	coreRuntimeModuleID      = "stackkits-core-runtime"
	coreRuntimeModuleVersion = "2.0.0"
	coreRuntimeTemplateRef   = "builtin://foundation/runtime/executor-contract/v1.json"
	coreRuntimeOutputRef     = "foundation/runtime/executor-contract.json"

	localRuntimeModuleID      = "stackkits-local-runtime"
	localRuntimeModuleVersion = "2.0.0"
	localRuntimeTemplateRef   = "builtin://local/runtime/executor-contract/v1.json"
	localRuntimeOutputRef     = "local/runtime/executor-contract.json"

	homePrivateRemoteAccessModuleID       = "stackkits-home-private-remote-access-runtime"
	homePrivateRemoteAccessTemplateRef    = "builtin://home/remote-access/executor-contract/v1.json"
	homePrivateRemoteAccessOutputRef      = "home/remote-access/executor-contract.json"
	homePublicPublishEgressModuleID       = "stackkits-home-public-publish-egress-runtime"
	homePublicPublishEgressTemplateRef    = "builtin://home/publication/executor-contract/v1.json"
	homePublicPublishEgressOutputRef      = "home/publication/executor-contract.json"
	homeEncryptedOffsiteBackupModuleID    = "stackkits-home-encrypted-offsite-backup-runtime"
	homeEncryptedOffsiteBackupTemplateRef = "builtin://home/backup/offsite-executor-contract/v1.json"
	homeEncryptedOffsiteBackupOutputRef   = "home/backup/offsite-executor-contract.json"
	homeBackupCapability                  = "encrypted-offsite-backup"
	homeExtensionRuntimeModuleVersion     = "1.0.0"

	cloudPrivateAdminMeshModuleID      = "stackkits-cloud-private-admin-mesh-runtime"
	cloudPrivateAdminMeshModuleVersion = "1.0.0"
	cloudPrivateAdminMeshTemplateRef   = "builtin://cloud/admin-mesh/executor-contract/v1.json"
	cloudPrivateAdminMeshOutputRef     = "cloud/admin-mesh/executor-contract.json"

	modernHomeRuntimeModuleID      = "stackkits-modern-home-runtime"
	modernHomeRuntimeModuleVersion = "1.0.0"
	modernHomeRuntimeTemplateRef   = "builtin://modern/home-runtime/executor-contract/v1.json"
	modernHomeRuntimeOutputRef     = "modern/home-runtime/executor-contract.json"

	cloudHostSecurityModuleID      = "stackkits-cloud-host-security-runtime"
	cloudHostSecurityModuleVersion = "1.1.0"
	cloudHostSecurityTemplateRef   = "builtin://cloud/host-security/executor-contract/v2.json"
	cloudHostSecurityOutputRef     = "cloud/host-security/executor-contract.json"

	cloudPublicEdgeModuleID      = "stackkits-cloud-public-edge-runtime"
	cloudPublicEdgeModuleVersion = "1.1.0"
	cloudPublicEdgeTemplateRef   = "builtin://cloud/public-edge/executor-contract/v2.json"
	cloudPublicEdgeOutputRef     = "cloud/public-edge/executor-contract.json"

	cloudOffsiteBackupModuleID      = "stackkits-cloud-offsite-backup-runtime"
	cloudOffsiteBackupModuleVersion = "1.1.0"
	cloudOffsiteBackupTemplateRef   = "builtin://cloud/backup/executor-contract/v2.json"
	cloudOffsiteBackupOutputRef     = "cloud/backup/executor-contract.json"
	cloudBackupTargetCapability     = "offsite-object-backup"

	federationLinkModuleID             = "stackkits-federation-link-runtime"
	federationLinkModuleVersion        = "1.1.0"
	federationControlAgentModuleID     = "stackkits-federation-control-agent-runtime"
	federationBackupModuleID           = "stackkits-federation-backup-runtime"
	federationObservabilityModuleID    = "stackkits-federation-observability-runtime"
	federationRuntimeModuleVersion     = "1.0.0"
	federationLinkTemplateRef          = "builtin://modern/federation/link/executor-contract/v1.json"
	federationControlTemplateRef       = "builtin://modern/federation/control-agent/executor-contract/v1.json"
	federationBackupTemplateRef        = "builtin://modern/federation/backup/executor-contract/v1.json"
	federationObservabilityTemplateRef = "builtin://modern/federation/observability/executor-contract/v1.json"
	federationLinkOutputRef            = "modern/federation/link/executor-contract.json"
	federationLinkCapability           = "inter-site-link"
	federationControlOutputRef         = "modern/federation/control-agent/executor-contract.json"
	federationBackupOutputRef          = "modern/federation/backup/executor-contract.json"
	federationObservabilityOutputRef   = "modern/federation/observability/executor-contract.json"
	bridgePublicationModuleID          = "stackkits-bridge-publication-runtime"
	bridgePublicationModuleVersion     = "1.2.0"
	bridgePublicationTemplateRef       = "builtin://modern/federation/publication/executor-contract/v1.json"
	bridgePublicationOutputRef         = "modern/federation/publication/executor-contract.json"
	bridgeOriginMTLSModuleID           = "stackkits-bridge-origin-mtls-runtime"
	bridgeOriginMTLSModuleVersion      = "1.1.0"
	bridgeOriginMTLSTemplateRef        = "builtin://modern/federation/origin-mtls/executor-contract/v1.json"
	bridgeOriginMTLSOutputRef          = "modern/federation/origin-mtls/executor-contract.json"
)

const executorContractBundleContract = `"contract":{"apply":"not-implemented","credentials":"not-included","generation":"supported","providerLifecycle":"not-owned","runtimeEnforcement":"unverified","scope":"generation-only","serverProviderAuthority":"not-owned"}`
const federationLinkExecutorContract = `"contract":{"apply":"typed-local-operations","credentials":"external-owner","endpointDiscovery":"external-owner","fabricLifecycle":"not-owned","generation":"supported","operations":["establish-inter-site-link","remove-inter-site-link","verify-inter-site-link"],"providerLifecycle":"not-owned","routeAuthority":"compiler-owned-declared-flows-only","runtimeEnforcement":"adapter-verified","scope":"federated-site-node","serverProviderAuthority":"not-owned","transportImplementation":"external-owner"}`
const federationControlAgentExecutorContract = `"contract":{"apply":"typed-local-operations","credentials":"external-owner","generation":"supported","inboundAuthority":"forbidden","operations":["bind-outbound-control-agent","remove-outbound-control-agent","verify-outbound-control-agent"],"providerLifecycle":"not-owned","runtimeEnforcement":"adapter-verified","scope":"federated-site-node","serverProviderAuthority":"not-owned","transportImplementation":"external-owner"}`
const cloudPublicEdgeExecutorContract = `"contract":{"apply":"typed-local-operations","certificateIssuance":"not-owned","credentials":"not-included","dnsMutation":"not-owned","generation":"supported","operations":["apply-public-edge","remove-obsolete-public-edge","verify-public-edge","commit-cloud-public-edge-evidence"],"providerLifecycle":"not-owned","routeAuthority":"compiler-owned-exact","runtimeEnforcement":"adapter-verified","scope":"cloud-edge-node","serverProviderAuthority":"not-owned"}`
const cloudOffsiteBackupExecutorContract = `"contract":{"apply":"typed-local-operations","backupTargetAuthority":"external-binding-exact","credentials":"external-owner","generation":"supported","operations":["bind-offsite-backup-target","remove-obsolete-offsite-backup-binding","verify-offsite-backup-target","commit-cloud-offsite-backup-evidence"],"providerLifecycle":"not-owned","providerSelection":"external-owner","restoreVerification":"required","runtimeEnforcement":"adapter-verified","scope":"cloud-backup-node","serverProviderAuthority":"not-owned","targetLifecycle":"not-owned","transportImplementation":"external-owner"}`
const bridgePublicationExecutorContract = `"contract":{"apply":"typed-local-operations","certificateIssuance":"not-owned","credentials":"not-included","dnsMutation":"not-owned","generation":"supported","operations":["apply-service-publication","remove-service-publication","verify-service-publication"],"providerLifecycle":"not-owned","publicationAuthority":"compiler-owned-exact","runtimeEnforcement":"adapter-verified","scope":"cloud-edge-node","serverProviderAuthority":"not-owned","transportImplementation":"external-owner"}`
const bridgeOriginMTLSExecutorContract = `"contract":{"apply":"typed-local-operations","credentials":"external-owner","generation":"supported","operations":["bind-origin-mtls-proxy","remove-origin-mtls-proxy","verify-origin-mtls"],"providerLifecycle":"not-owned","reverseTrust":"forbidden","runtimeEnforcement":"adapter-verified","scope":"home-origin-node","serverProviderAuthority":"not-owned","transportImplementation":"external-owner"}`

var executorContractBundleSpecs = []executorContractBundleSpec{
	{
		moduleID: coreRuntimeModuleID, moduleVersion: coreRuntimeModuleVersion,
		templateRef: coreRuntimeTemplateRef, outputRef: coreRuntimeOutputRef,
		planInputRefs: []string{"controlPlane", "data", "failurePolicy", "hostRuntimePolicy", "identity", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId", "storagePolicy"},
		allowedKits:   productkits.Slugs(),
		allowedCapabilities: []string{
			"backup-core", "lifecycle-update", "observability-evidence", "secrets-recovery",
		},
		requiredCapabilities: []string{
			"backup-core", "lifecycle-update", "observability-evidence", "secrets-recovery",
		},
		decodePlan: decodeCoreRuntimeExecutorPlan,
	},
	{
		moduleID: localRuntimeModuleID, moduleVersion: localRuntimeModuleVersion,
		templateRef: localRuntimeTemplateRef, outputRef: localRuntimeOutputRef,
		planInputRefs: []string{"controlPlane", "data", "failurePolicy", "kit", "localNetworkPolicy", "localReachability", "moduleCapabilities", "moduleTargets", "sites", "stackId", "storagePolicy"},
		allowedKits:   []string{productkits.Basement, productkits.Modern}, siteKind: "home",
		allowedCapabilities: []string{
			"encrypted-offsite-backup", "lan-dns",
			"private-remote-access", "public-publish-egress",
		},
		requiredCapabilities: []string{},
		decodePlan:           decodeLocalRuntimeExecutorPlan,
	},
	{
		moduleID: cloudPrivateAdminMeshModuleID, moduleVersion: cloudPrivateAdminMeshModuleVersion,
		templateRef: cloudPrivateAdminMeshTemplateRef, outputRef: cloudPrivateAdminMeshOutputRef,
		planInputRefs: []string{"cloudAdminMesh", "controlPlane", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Cloud, productkits.Modern}, siteKind: "cloud",
		allowedCapabilities:  []string{"private-admin-mesh"},
		requiredCapabilities: []string{"private-admin-mesh"},
		decodePlan:           decodeCloudRuntimeExecutorPlan,
	},
	{
		moduleID: modernHomeRuntimeModuleID, moduleVersion: modernHomeRuntimeModuleVersion,
		templateRef: modernHomeRuntimeTemplateRef, outputRef: modernHomeRuntimeOutputRef,
		planInputRefs: []string{"controlPlane", "data", "failurePolicy", "kit", "localNetworkPolicy", "localReachability", "moduleCapabilities", "moduleTargets", "sites", "stackId", "storagePolicy"},
		allowedKits:   []string{"modern-homelab"}, siteKind: "home",
		allowedCapabilities:  []string{"modern-home-workload-runtime"},
		requiredCapabilities: []string{"modern-home-workload-runtime"},
		decodePlan:           decodeLocalRuntimeExecutorPlan,
	},
	{
		moduleID: cloudHostSecurityModuleID, moduleVersion: cloudHostSecurityModuleVersion,
		templateRef: cloudHostSecurityTemplateRef, outputRef: cloudHostSecurityOutputRef,
		planInputRefs: []string{"controlPlane", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Cloud, productkits.Modern}, siteKind: "cloud",
		allowedCapabilities:  []string{"host-local-internet-firewall", "internet-host-hardening"},
		requiredCapabilities: []string{"host-local-internet-firewall", "internet-host-hardening"},
		decodePlan:           decodeCloudRuntimeExecutorPlan,
	},
	{
		moduleID: cloudPublicEdgeModuleID, moduleVersion: cloudPublicEdgeModuleVersion,
		templateRef: cloudPublicEdgeTemplateRef, outputRef: cloudPublicEdgeOutputRef,
		contractJSON:  cloudPublicEdgeExecutorContract,
		planInputRefs: []string{"controlPlane", "kit", "moduleCapabilities", "moduleTargets", "publicEdge", "sites", "stackId"},
		allowedKits:   []string{productkits.Cloud, productkits.Modern}, siteKind: "cloud",
		allowedCapabilities:  []string{"public-edge"},
		requiredCapabilities: []string{"public-edge"},
		decodePlan:           decodeCloudRuntimeExecutorPlan,
	},
	{
		moduleID: cloudOffsiteBackupModuleID, moduleVersion: cloudOffsiteBackupModuleVersion,
		templateRef: cloudOffsiteBackupTemplateRef, outputRef: cloudOffsiteBackupOutputRef,
		contractJSON:  cloudOffsiteBackupExecutorContract,
		planInputRefs: []string{"cloudOffsiteBackup", "controlPlane", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Cloud, productkits.Modern}, siteKind: "cloud",
		allowedCapabilities:  []string{"offsite-object-backup"},
		requiredCapabilities: []string{"offsite-object-backup"},
		decodePlan:           decodeCloudRuntimeExecutorPlan,
	},
	{
		moduleID: federationLinkModuleID, moduleVersion: federationLinkModuleVersion,
		rendererVersion: "1.0.0",
		templateRef:     federationLinkTemplateRef, outputRef: federationLinkOutputRef,
		contractJSON:        federationLinkExecutorContract,
		planInputRefs:       []string{"controlPlane", "externalFederationLinkBindings", "federationLinkPolicy", "federationLinkRequirements", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:         []string{"modern-homelab"},
		allowedCapabilities: []string{"inter-site-link"}, requiredCapabilities: []string{"inter-site-link"},
		decodePlan: decodeFederationRuntimeExecutorPlan,
	},
	{
		moduleID: federationControlAgentModuleID, moduleVersion: federationLinkModuleVersion,
		rendererVersion: "1.0.0",
		templateRef:     federationControlTemplateRef, outputRef: federationControlOutputRef,
		contractJSON:        federationControlAgentExecutorContract,
		planInputRefs:       []string{"controlPlane", "federationControlActions", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:         []string{"modern-homelab"},
		allowedCapabilities: []string{"outbound-control-agent"}, requiredCapabilities: []string{"outbound-control-agent"},
		decodePlan: decodeFederationRuntimeExecutorPlan,
	},
	{
		moduleID: federationBackupModuleID, moduleVersion: federationRuntimeModuleVersion,
		templateRef: federationBackupTemplateRef, outputRef: federationBackupOutputRef,
		planInputRefs:       []string{"controlPlane", "federationBackupPolicy", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:         []string{"modern-homelab"},
		allowedCapabilities: []string{"cross-site-backup"}, requiredCapabilities: []string{"cross-site-backup"},
		decodePlan: decodeFederationRuntimeExecutorPlan,
	},
	{
		moduleID: federationObservabilityModuleID, moduleVersion: federationRuntimeModuleVersion,
		templateRef: federationObservabilityTemplateRef, outputRef: federationObservabilityOutputRef,
		planInputRefs:       []string{"controlPlane", "federationObservability", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:         []string{"modern-homelab"},
		allowedCapabilities: []string{"bridge-observability"}, requiredCapabilities: []string{"bridge-observability"},
		decodePlan: decodeFederationRuntimeExecutorPlan,
	},
	{
		moduleID: homePrivateRemoteAccessModuleID, moduleVersion: homeExtensionRuntimeModuleVersion,
		templateRef: homePrivateRemoteAccessTemplateRef, outputRef: homePrivateRemoteAccessOutputRef,
		planInputRefs: []string{"controlPlane", "homeAccessHandoff", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Basement, productkits.Modern}, siteKind: "home",
		allowedCapabilities: []string{"private-remote-access"}, requiredCapabilities: []string{"private-remote-access"},
		decodePlan: decodeHomeAccessExecutorPlan,
	},
	{
		moduleID: homePublicPublishEgressModuleID, moduleVersion: homeExtensionRuntimeModuleVersion,
		templateRef: homePublicPublishEgressTemplateRef, outputRef: homePublicPublishEgressOutputRef,
		planInputRefs: []string{"controlPlane", "homeAccessHandoff", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Basement}, siteKind: "home",
		allowedCapabilities: []string{"public-publish-egress"}, requiredCapabilities: []string{"public-publish-egress"},
		decodePlan: decodeHomeAccessExecutorPlan,
	},
	{
		moduleID: homeEncryptedOffsiteBackupModuleID, moduleVersion: homeExtensionRuntimeModuleVersion,
		templateRef: homeEncryptedOffsiteBackupTemplateRef, outputRef: homeEncryptedOffsiteBackupOutputRef,
		planInputRefs: []string{"controlPlane", "homeOffsiteBackup", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{productkits.Basement}, siteKind: "home",
		allowedCapabilities: []string{"encrypted-offsite-backup"}, requiredCapabilities: []string{"encrypted-offsite-backup"},
		decodePlan: decodeLocalRuntimeExecutorPlan,
	},
	{
		moduleID: bridgePublicationModuleID, moduleVersion: bridgePublicationModuleVersion,
		rendererVersion: "1.1.0",
		templateRef:     bridgePublicationTemplateRef, outputRef: bridgePublicationOutputRef,
		contractJSON:  bridgePublicationExecutorContract,
		planInputRefs: []string{"bridgePublications", "controlPlane", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{"modern-homelab"}, siteKind: "cloud",
		allowedCapabilities: []string{"service-publication"}, requiredCapabilities: []string{"service-publication"},
		decodePlan: decodeBridgePublicationExecutorPlan,
	},
	{
		moduleID: bridgeOriginMTLSModuleID, moduleVersion: bridgeOriginMTLSModuleVersion,
		rendererVersion: "1.0.0",
		templateRef:     bridgeOriginMTLSTemplateRef, outputRef: bridgeOriginMTLSOutputRef,
		contractJSON:  bridgeOriginMTLSExecutorContract,
		planInputRefs: []string{"bridgeOriginMTLS", "controlPlane", "kit", "moduleCapabilities", "moduleTargets", "sites", "stackId"},
		allowedKits:   []string{"modern-homelab"}, siteKind: "home",
		allowedCapabilities: []string{"service-publication"}, requiredCapabilities: []string{"service-publication"},
		decodePlan: decodeBridgeOriginMTLSExecutorPlan,
	},
}

// executorContractBundleSpecFor returns the bundle spec of one module. The
// module must be in executorContractBundleSpecs.
func executorContractBundleSpecFor(moduleID string) executorContractBundleSpec {
	for _, spec := range executorContractBundleSpecs {
		if spec.moduleID == moduleID {
			return spec
		}
	}
	panic("architecturev2renderer: no executor contract bundle for " + moduleID)
}

type executorContractBundleSpec struct {
	moduleID             string
	moduleVersion        string
	rendererVersion      string
	templateRef          string
	outputRef            string
	contractJSON         string
	planInputRefs        []string
	allowedKits          []string
	siteKind             string
	allowedCapabilities  []string
	requiredCapabilities []string
	decodePlan           func([]byte, string, executorContractBundleSpec) (executorContractPlan, error)
}
