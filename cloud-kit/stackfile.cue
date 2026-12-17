// =============================================================================
// STACKKIT: cloud-kit - Cloud single-environment homelab
// =============================================================================
//
// The legacy v1 rollout shape below still derives from foundation.#StackBase and
// pins cloud context for one-minor compatibility. The additive v2 Definition
// is the architecture authority for new work: cloud Sites, externally supplied
// host admission, edge/DNS/TLS intent, host-local hardening, and default-closed service publication
// (ADR-0029). It is not Modern Homelab.
//
// Installer: https://cloud.stackkit.cc
// =============================================================================

package cloud_kit

import (
	"github.com/kombifyio/stackkits/foundation"
	"list"
)

// #CloudKitStack is the legacy v1 compatibility projection. Do not add new
// product semantics here; add them to Definition/capability contracts.
#CloudKitStack: foundation.#StackBase & {
	context: "cloud"
}

// Definition is the additive v2 architecture profile. Public-capable does not
// mean publicly open: service publications remain default-closed.
Definition: foundation.#ProductKitDefinition & {
	apiVersion: "stackkit/v2alpha1"
	kind:       "KitDefinition"
	metadata: {
		slug:        "cloud-kit"
		version:     "5.1.0"
		displayName: "Cloud Kit"
		description: "Cloud-only StackKit for one or more externally supplied cloud hosts"
	}
	topology: {
		allowedSiteKinds: ["cloud"]
		requiredSiteKinds: ["cloud"]
		minSites:  1
		maxSites:  1
		multiNode: true
		controlPlane: {
			defaultMode: "single"
			allowedModes: ["single", "warm-standby", "quorum"]
			allowedAuthorityKinds: ["cloud"]
		}
	}
	availability: policies: {
		"warm-standby": {
			policyRef:      "cloud-ha-warm-standby-policy"
			realizationRef: "cloud-ha-warm-standby-v1"
			providerRef:    "stackkits-ha-cloud-warm"
			moduleRef:      "stackkits-ha-cloud-warm-runtime"
			selector:       "control-plane-members"
			defaults: {rpoSeconds: 60, rtoSeconds: 300, failureDomainSpread: 2, fencing: "automatic"}
			limits: {
				maxRpoSeconds:          300, maxRtoSeconds:        900
				minFailureDomainSpread: 2, maxFailureDomainSpread: 3
				allowedFencing: ["automatic"]
			}
			failureModel: {
				basis:             "failure-domain", memberSiteScope: "control-member-sites"
				partitionBehavior: "failure-domain-failover"
			}
			healthAcceptance: {
				requiredGateRefs: [
					"provider-stackkits-ha-cloud-warm-ha-cloud-warm-contract",
					"module-stackkits-ha-cloud-warm-runtime-ha-cloud-warm-contract",
				]
				memberReadiness: "all"
			}
			evidenceAcceptance: requiredRefs: ["ha-availability-runtime-contract", "ha-cloud-warm-standby-failure-domain-proof"]
		}
		quorum: {
			policyRef:      "cloud-ha-quorum-policy"
			realizationRef: "cloud-ha-quorum-v1"
			providerRef:    "stackkits-ha-cloud-quorum"
			moduleRef:      "stackkits-ha-cloud-quorum-runtime"
			selector:       "control-plane-members"
			defaults: {rpoSeconds: 15, rtoSeconds: 120, failureDomainSpread: 3, fencing: "automatic"}
			limits: {
				maxRpoSeconds:          60, maxRtoSeconds:         300
				minFailureDomainSpread: 3, maxFailureDomainSpread: 7
				allowedFencing: ["automatic"]
			}
			failureModel: {
				basis:             "failure-domain", memberSiteScope: "control-member-sites"
				partitionBehavior: "failure-domain-failover"
			}
			healthAcceptance: {
				requiredGateRefs: [
					"provider-stackkits-ha-cloud-quorum-ha-cloud-quorum-contract",
					"module-stackkits-ha-cloud-quorum-runtime-ha-cloud-quorum-contract",
				]
				memberReadiness: "majority"
			}
			evidenceAcceptance: requiredRefs: ["ha-availability-runtime-contract", "ha-cloud-quorum-failure-domain-majority-proof"]
		}
	}
	capabilities: {
		required: list.Concat([foundation.#CommonCapabilityIDs, [
			"site-cloud",
			"cloud-core-runtime",
			"host-local-internet-firewall",
			"public-edge",
			"public-dns",
			"public-tls",
			"internet-host-hardening",
			"remote-owner-bootstrap",
			"cloud-control-authority",
		]])
		defaults: []
		optional: ["private-admin-mesh", "offsite-object-backup", "failure-domain-placement", "telemetry-collection", "availability-ha"]
		forbidden: ["site-local", "lan-discovery", "local-ingress", "lan-access-policy", "device-enrollment-home"]
	}
	workloads: {required: ["cloud-core"], defaults: [], optional: ["files", "photos", "vault", "media", "smart-home", "ai", "dev", "documents", "game", "mail", "marketplace", "mail-server", "media-music", "media-audiobooks", "smart-home-esphome", "files-office", "smart-home-mqtt", "smart-home-zigbee", "automation-workflows", "automation-notifications", "photos-share", "photos-kiosk", "photos-tools", "ai-search", "ai-documents", "ai-image-video", "ai-assistant", "ai-speech", "ai-harness", "ai-control-plane", "ai-gateway", "ai-vectors", "dev-workbench", "dev-test-devices", "dev-browser-testing"], forbidden: []}
	accessDefaults: {
		publicRoutesDefaultClosed: true
		lanLocationIsIdentity:     false
		privilegedStepUpRequired:  true
		deviceEnrollment:          "none"
		deviceBoundSessions:       true
	}
	reachability: {
		accessPolicies: {
			allowedExposures: ["remote-private", "public"]
		}
		routes: {
			local: {
				allowed: true
				requiredRealizations: []
				allowedOriginKinds: ["cloud"]
			}
			"remote-private": {
				allowed: true
				requiredRealizations: [{capabilityRef: "private-admin-mesh", role: "access"}]
				allowedOriginKinds: ["cloud"]
			}
			public: {
				allowed: true
				requiredRealizations: [{capabilityRef: "public-edge", role: "edge"}]
				allowedOriginKinds: ["cloud"]
			}
		}
	}
	dataDefaults: {
		authority:               "cloud"
		cloudCopyRequiresPolicy: true
	}
	deviceEnrollment: {
		required: false
		mode:     "disabled"
		authorityKinds: []
	}
	partitionPolicy: {
		onCloudLoss:                     "fail-closed"
		onLinkLoss:                      "not-applicable"
		cloudEdge:                       "fail-closed"
		localIdentityAuthorityAvailable: false
		maxStaleVerificationSeconds:     0
		denyNewCrossSiteSessions:        true
	}
	identityTrust: {
		authorities: [
			{id: "cloud-human-authority", principal: "human", trustDomainRef: "cloud-stackkit-trust", placement: {selector: "control-authority-site"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}},
			{id: "owner-device-authority", principal: "device", trustDomainRef: "owner-bound-device-trust", placement: {selector: "external", contractRef: "owner-bound-device-authority"}, owner: {kind: "external", contractRef: "owner-bound-device-authority"}},
			{id: "cloud-workload-authority", principal: "workload", trustDomainRef: "cloud-stackkit-trust", placement: {selector: "control-authority-site"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}},
		]
		credentialIssuers: [
			{id: "cloud-human-credential-issuer", authorityRef: "cloud-human-authority", principal: "human", issuerRef: "cloud-human-issuer", audienceRefs: ["stackkit-human-session"], verificationKeySetRef: "cloud-human-verification-keys", placement: {selector: "control-authority-site"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}, issuanceWithinStackKit: true, credentialTTLSeconds: 86400, sessionTTLSeconds: 900, proofOfPossessionRequired: false, revocationSupported: true, revocationMaxStalenessSeconds: 0, enrollment: {mode: "none", exposure: "none"}},
			{id: "owner-device-credential-issuer", authorityRef: "owner-device-authority", principal: "device", issuerRef: "owner-bound-device-issuer", audienceRefs: ["stackkit-device-session"], verificationKeySetRef: "owner-bound-device-verification-keys", placement: {selector: "external", contractRef: "owner-bound-device-authority"}, owner: {kind: "external", contractRef: "owner-bound-device-authority"}, issuanceWithinStackKit: false, credentialTTLSeconds: 3600, sessionTTLSeconds: 900, proofOfPossessionRequired: true, revocationSupported: true, revocationMaxStalenessSeconds: 0, enrollment: {mode: "none", exposure: "none"}},
			{id: "cloud-workload-credential-issuer", authorityRef: "cloud-workload-authority", principal: "workload", issuerRef: "cloud-workload-issuer", audienceRefs: ["stackkit-workload"], verificationKeySetRef: "cloud-workload-verification-keys", placement: {selector: "control-authority-site"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}, issuanceWithinStackKit: true, credentialTTLSeconds: 300, sessionTTLSeconds: 300, proofOfPossessionRequired: true, revocationSupported: true, revocationMaxStalenessSeconds: 0, enrollment: {mode: "none", exposure: "none"}},
		]
		verifierPlacements: [
			{id: "cloud-human-verifier", issuerRef: "cloud-human-issuer", principal: "human", audienceRefs: ["stackkit-human-session"], verificationKeySetRef: "cloud-human-verification-keys", placement: {selector: "cloud-sites"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}, proofOfPossessionRequired: false, revocationMaxStalenessSeconds: 0},
			{id: "cloud-device-verifier", issuerRef: "owner-bound-device-issuer", principal: "device", audienceRefs: ["stackkit-device-session"], verificationKeySetRef: "owner-bound-device-verification-keys", placement: {selector: "cloud-sites"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}, proofOfPossessionRequired: true, revocationMaxStalenessSeconds: 0},
			{id: "cloud-workload-verifier", issuerRef: "cloud-workload-issuer", principal: "workload", audienceRefs: ["stackkit-workload"], verificationKeySetRef: "cloud-workload-verification-keys", placement: {selector: "cloud-sites"}, owner: {kind: "catalog", providerRef: "stackkits-cloud-identity-trust-policy", moduleRef: "stackkits-cloud-identity-trust-policy-manifest"}, proofOfPossessionRequired: true, revocationMaxStalenessSeconds: 0},
		]
		verifierDistributions: []
	}
	generation: {
		defaultStrategy: "kit-template"
		allowedStrategies: ["kit-template", "module-fragments"]
		defaultTarget: "compose"
		// Cloud core renders Compose and its Stage 1 OpenTofu wrapper
		// (ADR-0045); Terramate orchestrates the OpenTofu variant.
		allowedTargets: ["compose", "opentofu", "terramate"]
		contractVersion: "1.0.0"
	}
	hostRequirements: {
		minCpuCores:          2
		minRamGB:             4
		minStorageGB:         20
		recommendedCpuCores:  4
		recommendedRamGB:     4
		recommendedStorageGB: 20
	}
	computeTierGraphs: {
		standard: {
			platformManagement: "selected-provider"
			hostRequirements: {
				minCpuCores:          2
				minRamGB:             4
				minStorageGB:         20
				recommendedCpuCores:  4
				recommendedRamGB:     4
				recommendedStorageGB: 20
			}
		}
		high: {
			platformManagement: "selected-provider"
			hostRequirements: {
				minCpuCores:          2
				minRamGB:             4
				minStorageGB:         20
				recommendedCpuCores:  4
				recommendedRamGB:     4
				recommendedStorageGB: 20
			}
			enableCapabilities: ["telemetry-collection"]
		}
	}
	upgradePolicy: {
		support:                    "preview"
		ownerApprovalRequired:      true
		snapshotRequired:           true
		rollbackAnchorRequired:     true
		liveVolumeCutoverAvailable: false
	}
	network: {
		mode:           "public-capable"
		domainRequired: true
		defaultTLSMode: "public"
	}
	authoring: {
		contractVersion:   "1.0.0"
		initialSpecStatus: "supported"
		requiredOverrides: ["network.domain.base"]
		selectedWorkloadAccess: {
			// Every selectable application gets its initial HTTPS route and data binding.
			// Private AI add-ons are reached only by Open WebUI over the private
			// AI network; they get no initial route.
			// ComfyUI has no sign-in of its own, the Hermes dashboard runs the
			// owner's agent, OpenHands signs its browser session in by itself and
			// Paperclip runs the owner's agents; this kit's routes are public, so
			// none of them gets a route here. Open WebUI reaches ComfyUI privately.
			// The model router's endpoint is never public, so it gets none either.
			// The ntfy live relay, visual workflow editors, Dev workbench/emulators and browser test grids stay private and never get an automatic public route.
			workloadRefs: [for ref in workloads.optional if !list.Contains(foundation.ArchitectureV2RoutelessAddOnWorkloadRefs, ref) && ref != "ai-image-video" && ref != "ai-assistant" && ref != "ai-harness" && ref != "ai-control-plane" && ref != "ai-gateway" && ref != "automation-notifications" && ref != "automation-workflows" && ref != "dev-workbench" && ref != "dev-test-devices" && ref != "dev-browser-testing" {ref}]
			enableCapabilities: []
			route: {exposure: "public", protocol: "https", port: 443, path: "/"}
			accessPolicies: {
				user: {
					exposure:               "public", authentication: "human+device", privilege: "user"
					enrolledDeviceRequired: true
				}
				// A Cloud Kit has no LAN listener; its Owner's choice of a cloud
				// server is the opt-in that reaches administration consoles and the
				// vault remotely.
				admin: {
					exposure:               "public", authentication:  "human+device", privilege: "admin"
					enrolledDeviceRequired: true, ownerStepUpRequired: true, ownerRemoteOptIn:    true
				}
				vault: {
					exposure:               "public", authentication:  "human+device", privilege: "vault"
					enrolledDeviceRequired: true, ownerStepUpRequired: true, ownerRemoteOptIn:    true
				}
			}
		}
		standaloneOwner: {
			source:               "local"
			siteRef:              "cloud"
			nodeRef:              "cloud-main"
			executionChannelRef:  "host-channel-cloud-main"
			identityProvider:     "pocketid"
			certificateAuthority: "step-ca"
			humanAuthorityRef:    "cloud-human-authority"
			humanIssuerRef:       "cloud-human-credential-issuer"
			trustDomainRef:       "cloud-stackkit-trust"
		}
		initialSpec: {
			apiVersion: "stackkit/v2alpha1"
			kind:       "StackSpec"
			metadata: name: "my-cloud-homelab"
			source: kind:   "native-v2"
			kit: slug:      "cloud-kit"
			install: {
				mode:                 "bootstrapped"
				runtime:              "docker"
				bootstrapLevel:       "tailored"
				bootstrapLevelSource: "system_default"
				platform: {
					management:      "standalone"
					fallbackAllowed: false
					setupPolicy: {platform: "automatic"}
				}
			}
			generation: {
				strategy: "kit-template"
				target:   Definition.generation.defaultTarget
			}
			system: {}
			storage: {}
			container: {}
			network: {
				mode: "public-capable"
				domain: base: "example.invalid"
				transport: {}
				dns: {}
				tls: defaultMode: "public"
			}
			// Cloud standalone core declares three default-closed public service routes. They
			// are intent, not an implicit allow-all: the resolved plan binds each
			// route to the exact Cloud core endpoint and the public-edge/TLS owners.
			// The Access Gate is in front of every route on the public listener;
			// the sign-in routes stay open so login can complete.
			access: {
				// A Cloud Kit has no LAN listener: server administration is
				// reached through the public edge by the Owner's opt-in.
				"cloud-public-admin": {
					exposure:               "public"
					privilege:              "admin"
					authentication:         "human+device"
					enrolledDeviceRequired: true
					ownerStepUpRequired:    true
					ownerRemoteOptIn:       true
				}
				// The sign-in surfaces; the opt-in reaches the identity
				// administration on the Pocket ID host for the same reason.
				"cloud-public-identity": {
					exposure:               "public"
					privilege:              "sign-in"
					authentication:         "human"
					enrolledDeviceRequired: false
					ownerRemoteOptIn:       true
				}
			}
			routes: {
				"cloud-hub-public": {
					serviceRef:      "base"
					moduleRef:       "stackkits-cloud-core-standalone-runtime"
					exposure:        "public"
					protocol:        "https"
					port:            443
					host:            "base.example.invalid"
					path:            "/"
					accessPolicyRef: "cloud-public-admin"
				}
				"cloud-pocketid-public": {
					serviceRef:      "id"
					moduleRef:       "stackkits-cloud-core-standalone-runtime"
					exposure:        "public"
					protocol:        "https"
					port:            443
					host:            "id.example.invalid"
					path:            "/"
					accessPolicyRef: "cloud-public-identity"
				}
				"cloud-tinyauth-public": {
					serviceRef:      "auth"
					moduleRef:       "stackkits-cloud-core-standalone-runtime"
					exposure:        "public"
					protocol:        "https"
					port:            443
					host:            "auth.example.invalid"
					path:            "/"
					accessPolicyRef: "cloud-public-identity"
				}
			}
			sites: [{
				id:            "cloud"
				kind:          "cloud"
				failureDomain: "cloud-primary"
			}]
			nodes: [{
				id:      "cloud-main"
				siteRef: "cloud"
				roles: ["controller", "worker", "edge"]
				hardware: {}
				failureDomain: "node-cloud-main"
			}]
			controlPlane: {
				mode:             "single"
				authoritySiteRef: "cloud"
				members: ["cloud-main"]
			}
			capabilities: {enable: [], disable: []}
			availability: {}
			partitionPolicy: {
				onCloudLoss:                     "fail-closed"
				onLinkLoss:                      "not-applicable"
				cloudEdge:                       "fail-closed"
				localIdentityAuthorityAvailable: false
				maxStaleVerificationSeconds:     0
				denyNewCrossSiteSessions:        true
			}
			data: defaultAuthority: "cloud"
		}
	}
	bridge: {required: false, sourceKinds: [], edgeKinds: []}
	evidenceScenarios: ["SK-S2", "SK-S3"]
}

#CloudKitStackV2: foundation.#KitSpecBinding & {definition: Definition}

#CloudKitAuthoringBinding: foundation.#KitSpecBinding & {
	definition: Definition
	spec:       Definition.authoring.initialSpec
}
