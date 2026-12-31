package architecturev2renderer

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/internal/coreimages"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
)

const (
	basementCoreLiteModuleID = "stackkits-basement-core-lite-runtime"

	basementCoreLiteComposeTemplateRef   = "builtin://basement/core-lite/compose/v1.yaml"
	basementCoreLiteOpenTofuTemplateRef  = "builtin://basement/core-lite/opentofu/v1.tf"
	basementCoreTerramateUnitID          = "terramate"
	basementCoreLiteTerramateTemplateRef = "builtin://basement/core-lite/terramate/v1"

	basementCoreLiteComposeOutputRef           = "platform/basement-core-lite/compose.yaml"
	basementCoreLiteOpenTofuOutputRef          = "platform/basement-core-lite/main.tf"
	basementCoreLiteTerramateOpenTofuOutputRef = "platform/basement-core-lite/main.tf"
	basementCoreLiteTerramateStackOutputRef    = "platform/basement-core-lite/stack.tm.hcl"
)

const basementCoreLiteComposeSchema = `stackkit.basement-core-lite-compose/v1|artifact-revision:29|resolved-network-domain:required|runtime-listeners:catalog-bound,direct-loopback-only-except-router-lan-dns-and-home-enroll|services:router,socket-proxy,pocketid,tinyauth,step-ca,lan-dns,kopia-agent,hub,stackkit-server|networks:basement-core-host-reachable,basement-control-internal,basement-backup-internal-no-peer|kopia:idle-owner-command,deterministic-source-hostname,read-only-managed-volume-allowlist,owner-local-repository,isolated-restore-staging,internal-no-peer|hub-endpoints:healthz,verification|healthchecks:container-and-module|credentials:service-scoped-owner-signed-runtime-custody|step-ca:owner-rooted-online-intermediate,lan-dns-resolved-acme-challenges|trust:step-ca-root-for-tinyauth|contact:owner-custody-email|ingress:forward-auth-bound,websecure-step-ca|mcp:base-host-path-native-token-file,router-ratelimit,file-credentials,pinned-workspace|service-lifecycle:stackkits-local|server-provider-lifecycle:not-owned|mem-limit:catalog-resources|listener-site-address:inventory-bound|acme-leaf-duration:24h-renew-before6h-health-grace10m|komodo-control:private8443,tls13,kit-ca|home-device-enroll:lan9443,tls13,step-ca-server-leaf|access-gate:lan-gate-before-tinyauth,device-session-without-tinyauth,remote-router-entrypoint-gate,connector-network-remote-listener-only|identity-workspace:verification-custody,site-network-recorded,core-network-pocketid,hub-device-client-8084|identity-signer:host-unix-socket,peer-uid,listener-csr-own-names,recovery-forward|access-gate-headers:app-pass-stripped,app-oidc-stripped,cf-stripped-remote|remote-listener-alias:stackkit-remote-listener.internal|lan-name-tls:custody-mount-read-only|public-name-tls:custody-mount-read-only,acme-store-after-public-certificate,core-routes-no-step-ca-resolver-while-public-certificate,router-policy-directory-atomic|identity-placement:authority-profile-pocketid,joined-tinyauth-authority-issuer-lan-host,step-ca-ca-host-alias|gate-launch-router:per-host-well-known|access-gate-mcp:agent-class-lan-remote|own-application-custody:read-only-public-key-verified,isolated-router-networks|router-diagnostics:container-loopback-node-exec|passkey-guard:forward-auth-every-pocketid-request,proof-routes-through-gate,welcome-page`
const basementCoreLiteOpenTofuSchema = `stackkit.basement-core-lite-opentofu/v1|artifact-revision:33|compose-payload:byte-identical,runtime-dir-root,up-replace-without-down,down-on-destroy-only,project-stackkit-basement-core,local-provider-2.9.1,opentofu-1.12|resolved-network-domain:required|runtime-listeners:catalog-bound,direct-loopback-only-except-router-lan-dns-and-home-enroll|local-file:compose|terraform-data:docker-compose-up-wait|networks:basement-core-host-reachable,basement-control-internal,basement-backup-internal-no-peer|kopia:idle-owner-command,deterministic-source-hostname,read-only-managed-volume-allowlist,owner-local-repository,isolated-restore-staging,internal-no-peer|healthchecks:docker-compose-wait|credentials:service-scoped-owner-signed-runtime-custody|step-ca:owner-rooted-online-intermediate,lan-dns-resolved-acme-challenges|trust:step-ca-root-for-tinyauth|contact:owner-custody-email|ingress:forward-auth-bound,websecure-step-ca|mcp:base-host-path-native-token-file,router-ratelimit,file-credentials,pinned-workspace|service-lifecycle:stackkits-local|server-provider-lifecycle:not-owned|mem-limit:catalog-resources|listener-site-address:inventory-bound|acme-leaf-duration:24h-renew-before6h-health-grace10m|komodo-control:private8443,tls13,kit-ca|home-device-enroll:lan9443,tls13,step-ca-server-leaf|access-gate:lan-gate-before-tinyauth,device-session-without-tinyauth,remote-router-entrypoint-gate,connector-network-remote-listener-only|identity-workspace:verification-custody,site-network-recorded,core-network-pocketid,hub-device-client-8084|identity-signer:host-unix-socket,peer-uid,listener-csr-own-names,recovery-forward|access-gate-headers:app-pass-stripped,app-oidc-stripped,cf-stripped-remote|remote-listener-alias:stackkit-remote-listener.internal|lan-name-tls:custody-mount-read-only|public-name-tls:custody-mount-read-only,acme-store-after-public-certificate,core-routes-no-step-ca-resolver-while-public-certificate,router-policy-directory-atomic|identity-placement:authority-profile-pocketid,joined-tinyauth-authority-issuer-lan-host,step-ca-ca-host-alias|gate-launch-router:per-host-well-known|access-gate-mcp:agent-class-lan-remote|own-application-custody:read-only-public-key-verified,isolated-router-networks|router-diagnostics:container-loopback-node-exec|passkey-guard:forward-auth-every-pocketid-request,proof-routes-through-gate,welcome-page`
const basementCoreLiteTerramateSchema = `stackkit.basement-core-lite-terramate/v1|artifact-revision:33|compose-payload:byte-identical,runtime-dir-root,up-replace-without-down,down-on-destroy-only,project-stackkit-basement-core,local-provider-2.9.1,opentofu-1.12|runtime-listeners:catalog-bound,direct-loopback-only-except-router-lan-dns-and-home-enroll|engine:terramate|underlay:opentofu|outputs:main.tf,stack.tm.hcl|stack:terramatestackgraph-core,project-root-per-host|execution-instance:node-local|credentials:none|cloud:none|coolify:omitted|listener-site-address:inventory-bound|acme-leaf-duration:24h-renew-before6h-health-grace10m|komodo-control:private8443,tls13,kit-ca|home-device-enroll:lan9443,tls13,step-ca-server-leaf|access-gate:lan-gate-before-tinyauth,device-session-without-tinyauth,remote-router-entrypoint-gate,connector-network-remote-listener-only|identity-workspace:verification-custody,site-network-recorded,core-network-pocketid,hub-device-client-8084|identity-signer:host-unix-socket,peer-uid,listener-csr-own-names,recovery-forward|access-gate-headers:app-pass-stripped,app-oidc-stripped,cf-stripped-remote|remote-listener-alias:stackkit-remote-listener.internal|lan-name-tls:custody-mount-read-only|public-name-tls:custody-mount-read-only,acme-store-after-public-certificate,core-routes-no-step-ca-resolver-while-public-certificate,router-policy-directory-atomic|identity-placement:authority-profile-pocketid,joined-tinyauth-authority-issuer-lan-host,step-ca-ca-host-alias|gate-launch-router:per-host-well-known|access-gate-mcp:agent-class-lan-remote|own-application-custody:read-only-public-key-verified,isolated-router-networks|router-diagnostics:container-loopback-node-exec|passkey-guard:forward-auth-every-pocketid-request,proof-routes-through-gate,welcome-page`

var basementCoreLiteServiceContractsOnce = sync.OnceValue(func() []BasementCoreServiceContract {
	return coreServiceContractsFromComponents(basementCoreComponentsJSON, "Basement core")
})

// BasementCoreLiteServiceContracts returns the exact service graph emitted by
// the Lite renderer. It is projected from the component graph so
// local Apply and Verify cannot grow a second service list.
func BasementCoreLiteServiceContracts() []BasementCoreServiceContract {
	return slices.Clone(basementCoreLiteServiceContractsOnce())
}

func basementClosedLocalCoreLiteProfile() closedLocalCoreProfile {
	return closedLocalCoreProfile{
		displayName: "Basement core lite", moduleID: basementCoreLiteModuleID, runtimeEngine: "docker",
		imageRef:       coreimages.HubRef,
		imageDigest:    coreimages.HubDigest,
		entryComponent: "hub", componentsJSON: basementCoreComponentsJSON,
		serviceEndpoints: map[string]closedLocalCoreEndpoint{
			"basement-hub": {port: 80, healthRef: "basement-hub-http", privilege: "admin", ingressAuth: "forward-auth"},
			"id":           {port: 1411, healthRef: "pocketid-http", privilege: "sign-in", ingressAuth: "none"},
			"auth":         {port: 3000, healthRef: "tinyauth-http", privilege: "sign-in", ingressAuth: "none"},
		},
		renderCompose: func(domain string) []byte { return RenderBasementCoreLiteComposeForDomain(domain) },
	}
}

func BasementCoreLiteComposeRendererContract() RendererContract {
	return basementCoreContract("compose", basementCoreLiteComposeTemplateRef, basementCoreLiteComposeSchema)
}

func BasementCoreLiteOpenTofuRendererContract() RendererContract {
	return basementCoreContract("opentofu", basementCoreLiteOpenTofuTemplateRef, basementCoreLiteOpenTofuSchema)
}

func BasementCoreLiteTerramateRendererContract() RendererContract {
	return basementCoreContract("terramate", basementCoreLiteTerramateTemplateRef, basementCoreLiteTerramateSchema)
}

func RenderBasementCoreLiteComposeForDomain(domain string) []byte {
	if !basementDomainPattern.MatchString(domain) {
		return nil
	}
	return []byte(strings.ReplaceAll(basementCoreCompose, "{{STACKKIT_DOMAIN}}", domain))
}

func newBasementCoreLiteComposeRenderer() basementCoreRenderer {
	return basementCoreRenderer{
		contract: BasementCoreLiteComposeRendererContract(), unitID: basementCoreComposeUnitID,
		outputRef: basementCoreLiteComposeOutputRef,
		render: func(unit RenderUnit) []byte {
			domain, _ := unit.NetworkDomainBase()
			return RenderBasementCoreLiteComposeForDomain(domain)
		},
	}
}

func newBasementCoreLiteOpenTofuRenderer() basementCoreRenderer {
	return basementCoreRenderer{
		contract: BasementCoreLiteOpenTofuRendererContract(), unitID: basementCoreOpenTofuUnitID,
		outputRef: basementCoreLiteOpenTofuOutputRef, render: func(unit RenderUnit) []byte {
			domain, _ := unit.NetworkDomainBase()
			return RenderBasementCoreLiteComposeForDomain(domain)
		},
	}
}

type basementCoreLiteTerramateRenderer struct {
	contract RendererContract
}

func newBasementCoreLiteTerramateRenderer() basementCoreLiteTerramateRenderer {
	return basementCoreLiteTerramateRenderer{contract: BasementCoreLiteTerramateRendererContract()}
}

func (r basementCoreLiteTerramateRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	siteBound, err := validateClosedLocalCoreUnitOutputs(unit, r.contract, basementCoreTerramateUnitID, []string{
		basementCoreLiteTerramateOpenTofuOutputRef,
		basementCoreLiteTerramateStackOutputRef,
	}, basementClosedLocalCoreLiteProfile())
	if err != nil {
		return nil, err
	}
	compose, err := renderTinyAuthRouteACLs(unit, renderKopiaSourceVolumeBinds(unit, siteBound))
	if err != nil {
		return nil, err
	}
	compose, err = renderStackKitServerDataProfile(unit, compose)
	if err != nil {
		return nil, err
	}
	root, err := RenderComposePayloadOpenTofu(ComposePayloadSpec{
		ResourcePrefix: basementCoreOpenTofuResourcePrefix, ProjectName: basementCoreComposeProjectName,
		Compose: compose,
	})
	if err != nil {
		return nil, err
	}
	stack, err := renderTerramateStackForUnit(unit, terramatestackgraph.RoleCore)
	if err != nil {
		return nil, err
	}
	return []UnitOutput{
		{Ref: basementCoreLiteTerramateOpenTofuOutputRef, Bytes: root},
		{Ref: basementCoreLiteTerramateStackOutputRef, Bytes: stack},
	}, nil
}

func (r basementCoreRenderer) renderLiteUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	siteBound, err := validateClosedLocalCoreUnitOutputs(unit, r.contract, r.unitID, []string{r.outputRef}, basementClosedLocalCoreLiteProfile())
	if err != nil {
		return nil, err
	}
	compose, err := renderTinyAuthRouteACLs(unit, renderKopiaSourceVolumeBinds(unit, siteBound))
	if err != nil {
		return nil, err
	}
	compose, err = renderStackKitServerDataProfile(unit, compose)
	if err != nil {
		return nil, err
	}
	return []UnitOutput{{Ref: r.outputRef, Bytes: compose}}, nil
}

func newBasementCoreLiteComposeBoundRenderer() liteBoundRenderer {
	inner := newBasementCoreLiteComposeRenderer()
	return liteBoundRenderer{inner: inner}
}

func newBasementCoreLiteOpenTofuBoundRenderer() composePayloadOpenTofuRenderer {
	inner := newBasementCoreLiteOpenTofuRenderer()
	return basementCorePayloadOpenTofuRenderer(inner, inner.renderLiteUnit)
}

type liteBoundRenderer struct {
	inner basementCoreRenderer
}

func (r liteBoundRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	return r.inner.renderLiteUnit(ctx, unit)
}

var _ UnitRenderer = liteBoundRenderer{}
var _ UnitRenderer = basementCoreLiteTerramateRenderer{}
