package architecturev2renderer

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/coreimages"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// The joined Cloud core of a Modern Homelab (brief M2b): on the Cloud member
// only Traefik, the socket proxy, stackkit-server with the remote Access
// Gate and, since brief B1, this server's own Kopia run. Home is the identity
// authority, so the core has no Pocket ID, TinyAuth, hub, MCP router or PaaS,
// claims none of Home's names and serves no route of its own: every Cloud
// application route reaches its application only through the remote gate.
// The artifact names no domain; the plan's hosts appear only in the gate's
// route table and launch routers.
const (
	cloudJoinedCoreModuleID               = accessgatetable.JoinedCloudCoreModuleID
	cloudJoinedCoreDisplayName            = "Cloud joined core"
	cloudJoinedCoreVersion                = "1.0.0"
	cloudJoinedCoreComposeTemplate        = "builtin://cloud/core-joined/compose/v1.yaml"
	cloudJoinedCoreComposeOutputRef       = "platform/cloud-core-joined/compose.yaml"
	cloudJoinedCoreOpenTofuTemplateRef    = "builtin://cloud/core-joined/opentofu/v1.tf"
	cloudJoinedCoreOpenTofuOutputRef      = "platform/cloud-core-joined/main.tf"
	cloudJoinedCoreTerramateTemplateRef   = "builtin://cloud/core-joined/terramate/v1"
	cloudJoinedCoreTerramateStackRef      = "platform/cloud-core-joined/stack.tm.hcl"
	cloudJoinedCoreComposeProjectName     = "stackkit-cloud-core-joined"
	cloudJoinedCoreOpenTofuResourcePrefix = "cloud_core_joined"
	cloudJoinedCoreImageRef               = coreimages.ServerBaseRef
	cloudJoinedCoreImageDigest            = coreimages.ServerBaseDigest
	cloudJoinedCoreComposeSchema          = `stackkit.cloud-core-joined-compose/v1|artifact-revision:2|resolved-network-domain:not-rendered|resolved-subdomain-prefix:refused|runtime-listeners:catalog-bound,direct-loopback-only|services:router,socket-proxy,stackkit-server,kopia-agent|networks:cloud-core-joined-host-reachable,cloud-control-joined-internal,cloud-backup-outbound-no-peer|volumes:public-tls-acme,kopia-repository,kopia-config,kopia-cache,kopia-restore-staging|kopia:member-local-source-policy,node-application-volumes|public-routes:declared-default-closed|access-gate:remote-only,joined-trust,no-core-routes,browser-session-user-routes-only,no-lan-listener|joined-state:link-relay-only,host-gateway-18087|tls:acme-http01-only|launch-routers:websecure-remote-gate,container-read-only-with-routes,closed-reconstruction|mcp:none|service-lifecycle:stackkits-local|server-provider-lifecycle:not-owned|mem-limit:catalog-resources|access-gate-headers:app-oidc-stripped`
	cloudJoinedCoreOpenTofuSchema         = `stackkit.cloud-core-joined-opentofu/v1|artifact-revision:2|compose-payload:byte-identical,runtime-dir-root,up-replace-without-down,down-on-destroy-only,project-stackkit-cloud-core-joined,local-provider-2.9.1,opentofu-1.12|payload:` + cloudJoinedCoreComposeSchema
	cloudJoinedCoreTerramateSchema        = `stackkit.cloud-core-joined-terramate/v1|artifact-revision:1|engine:terramate|underlay:opentofu|outputs:main.tf,stack.tm.hcl|stack:terramatestackgraph-core,project-root-per-host|tls:acme-http01-only,no-origin-ca|root:` + cloudJoinedCoreOpenTofuSchema
)

// CloudJoinedCoreComposeRendererContract carries no TinyAuth salt: the joined
// core renders no TinyAuth ACL. Neither do its OpenTofu and Terramate
// contracts.
func CloudJoinedCoreComposeRendererContract() RendererContract {
	return RendererContract{
		Kind: "compose", RendererRef: cloudCoreRendererRef, TemplateRef: cloudJoinedCoreComposeTemplate,
		Version: cloudJoinedCoreVersion, ContractHash: "sha256:" + sha256Bytes([]byte(cloudJoinedCoreComposeSchema)),
	}
}

func CloudJoinedCoreOpenTofuRendererContract() RendererContract {
	return RendererContract{
		Kind: "opentofu", RendererRef: cloudCoreRendererRef, TemplateRef: cloudJoinedCoreOpenTofuTemplateRef,
		Version: cloudJoinedCoreVersion, ContractHash: "sha256:" + sha256Bytes([]byte(cloudJoinedCoreOpenTofuSchema)),
	}
}

func CloudJoinedCoreTerramateRendererContract() RendererContract {
	return RendererContract{
		Kind: "terramate", RendererRef: cloudCoreRendererRef, TemplateRef: cloudJoinedCoreTerramateTemplateRef,
		Version: cloudJoinedCoreVersion, ContractHash: "sha256:" + sha256Bytes([]byte(cloudJoinedCoreTerramateSchema)),
	}
}

var cloudJoinedCoreComponentsJSON = sync.OnceValue(func() string {
	return withCloudKopiaComponent(filterCloudCoreComponentsJSON(cloudCoreComponentsJSON, map[string]struct{}{
		"pocketid": {},
		"tinyauth": {},
		"hub":      {},
	}))
})

// cloudJoinedKopiaComposeService is the Cloud server's own Kopia (brief B1):
// idle until a backup command, on the outbound backup network only, with the
// volumes of the applications placed on this server mounted read-only by
// renderKopiaSourceVolumeBinds before its repository line.
const cloudJoinedKopiaComposeService = `  kopia-agent:
    image: ` + localbackuppolicy.ImageRef + `@` + localbackuppolicy.ImageDigest + `
    hostname: stackkit-cloud-backup
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: 300
    mem_limit: 1g
    entrypoint: ["/bin/sh", "-c"]
    command: ["trap : TERM INT; sleep infinity & wait"]
    volumes:
      - kopia-repository:/app/repository
      - kopia-config:/app/config
      - kopia-cache:/app/cache
      - kopia-restore-staging:/restore-staging
    healthcheck:
      test: ["CMD", "kopia", "--version"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 5s
    networks: [cloud-backup]
`

var cloudJoinedCoreCompose = sync.OnceValue(buildCloudJoinedCoreCompose)

// buildCloudJoinedCoreCompose keeps the router and the socket proxy of the
// full Cloud core and adds the joined stackkit-server. The router loses the
// insecure API (its admin port then serves only /ping on loopback) and the
// id. alias, which names Home's identity origin. Every replacement must apply
// exactly once, so a template change cannot silently leave a Home name or a
// shared project name behind.
func buildCloudJoinedCoreCompose() string {
	compose := filterCloudComposeMapping(cloudCoreCompose, "services", map[string]struct{}{
		"pocketid":        {},
		"tinyauth":        {},
		"hub":             {},
		"stackkit-server": {},
	})
	compose = filterCloudComposeMapping(compose, "volumes", map[string]struct{}{
		"pocketid-data":  {},
		"pocketid-cache": {},
		"tinyauth-data":  {},
	})
	for _, replacement := range []struct{ old, new string }{
		{"name: stackkit-cloud-core\n", "name: " + cloudJoinedCoreComposeProjectName + "\n"},
		{"      - --api.insecure=true\n", ""},
		{"    networks:\n      cloud-core:\n        aliases: [\"id.{{STACKKIT_DOMAIN}}\"]\n      cloud-control: {}\n", "    networks: [cloud-core, cloud-control]\n"},
		{"networks:\n  cloud-core: {name: stackkit-cloud-core}\n", cloudJoinedStackKitServerComposeService + "networks:\n  cloud-core: {name: stackkit-cloud-core-joined}\n"},
		{"  cloud-control: {name: stackkit-cloud-control, internal: true}\n", "  cloud-control: {name: stackkit-cloud-control-joined, internal: true}\n" +
			"  cloud-backup: {name: stackkit-cloud-backup}\n"},
		{"\nnetworks:\n  cloud-core: {name: stackkit-cloud-core-joined}\n", "\n" + cloudJoinedKopiaComposeService + "networks:\n  cloud-core: {name: stackkit-cloud-core-joined}\n"},
		{"  public-tls-acme: {}\n", "  public-tls-acme: {}\n  kopia-repository: {}\n  kopia-config: {}\n  kopia-cache: {}\n  kopia-restore-staging: {}\n"},
	} {
		if strings.Count(compose, replacement.old) != 1 {
			panic("architecturev2renderer: the joined Cloud core cannot be derived from the Cloud core template: " + strings.TrimSpace(replacement.old))
		}
		compose = strings.Replace(compose, replacement.old, replacement.new, 1)
	}
	if strings.Contains(compose, "{{STACKKIT_DOMAIN}}") || strings.Contains(compose, "stackkit-mcp") {
		panic("architecturev2renderer: the joined Cloud core template names a domain or the MCP router")
	}
	return compose
}

// RenderCloudJoinedCoreCompose renders the joined Cloud core without plan
// routes: no gated host, so no launch router and no gate route table.
func RenderCloudJoinedCoreCompose() []byte {
	return []byte(cloudJoinedCoreCompose())
}

// RenderCloudJoinedCoreComposeForDomain is the base artifact for an
// admissible domain and nothing otherwise. The artifact names no domain; the
// domain is checked so a caller's address fails closed like every other core.
func RenderCloudJoinedCoreComposeForDomain(domain string) []byte {
	if !basementDomainPattern.MatchString(domain) {
		return nil
	}
	return RenderCloudJoinedCoreCompose()
}

// ExpectedCloudJoinedCoreComposeArtifact returns the immutable artifact used
// by the engine and executor contract tests.
func ExpectedCloudJoinedCoreComposeArtifact() []byte {
	return RenderCloudJoinedCoreCompose()
}

// ValidateCloudJoinedCoreComposeArtifact admits exactly the artifacts the
// joined renderer produces. The bare artifact has no route table. Any other
// has one table the gate accepts, without a LAN listener and with only routes
// the joined core admits; the expected artifact is rebuilt from that table
// (the table line, every launch router with its full tuple and host, and the
// Traefik switch) and compared byte for byte.
func ValidateCloudJoinedCoreComposeArtifact(content []byte) bool {
	core, err := localbackuppolicy.GovernedSourceForCoreModule(cloudJoinedCoreModuleID)
	if err != nil {
		return false
	}
	base := alignKopiaSourceVolumeBinds(content, RenderCloudJoinedCoreCompose(), core)
	if base == nil {
		return false
	}
	table, _, found, ok := accessGateRoutesFromArtifact(content)
	if !ok {
		return false
	}
	if !found {
		return bytes.Equal(content, base)
	}
	if joinedCloudRoutesRefusal(table, "renderer.access-gate-routes") != nil {
		return false
	}
	expected, err := renderCloudJoinedGateArtifact(table, base)
	return err == nil && bytes.Equal(content, expected)
}

// renderCloudJoinedGateArtifact writes one computed table and its launch
// routers into the joined artifact.
func renderCloudJoinedGateArtifact(table accessgatetable.Table, compose []byte) ([]byte, error) {
	compose, err := insertAccessGateRoutes(table, compose)
	if err != nil {
		return nil, err
	}
	return renderJoinedGateLaunchRouters(table, compose)
}

// joinedCloudRoutesRefusal refuses a table the joined Cloud core cannot
// serve before the member identity join: a LAN listener, which a Cloud
// server does not have, or any route accessgatetable.JoinedCloudRouteRefusal
// refuses (the rule the plan compiler applies too).
func joinedCloudRoutesRefusal(table accessgatetable.Table, path string) error {
	if table.LANListener {
		return fail(ErrInvalidPlan, path, "%s has no LAN listener", cloudJoinedCoreDisplayName)
	}
	for _, route := range table.Routes {
		if err := accessgatetable.JoinedCloudRouteRefusal(route); err != nil {
			return wrap(ErrInvalidPlan, path, "route "+route.ID+" cannot be served by the "+cloudJoinedCoreDisplayName+" before joined trust", err)
		}
	}
	return nil
}

var cloudJoinedCoreServiceContracts = sync.OnceValue(func() []BasementCoreServiceContract {
	return coreServiceContractsFromComponents(cloudJoinedCoreComponentsJSON(), "Cloud joined core")
})

// coreServiceContractsFromComponents decodes a built-in core component
// contract into its pinned services in stable ID order.
func coreServiceContractsFromComponents(componentsJSON, core string) []BasementCoreServiceContract {
	var components []struct {
		ID     string                       `json:"id"`
		Image  struct{ Ref, Digest string } `json:"image"`
		Health struct {
			Kind string `json:"kind"`
		} `json:"health"`
	}
	if err := json.Unmarshal([]byte(componentsJSON), &components); err != nil {
		panic("invalid built-in " + core + " component contract: " + err.Error())
	}
	result := make([]BasementCoreServiceContract, len(components))
	for index, component := range components {
		result[index] = BasementCoreServiceContract{Ref: component.ID, ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest, HealthRequired: component.Health.Kind != "image"}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Ref < result[j].Ref })
	return result
}

// CloudJoinedCoreServiceContracts returns the pinned services in stable ID
// order.
func CloudJoinedCoreServiceContracts() []BasementCoreServiceContract {
	return slices.Clone(cloudJoinedCoreServiceContracts())
}

// CloudJoinedCoreRuntimeImage is the module runtime image the joined unit
// pins (the stackkit-server component's base image).
func CloudJoinedCoreRuntimeImage() (ref, digest string) {
	return cloudJoinedCoreImageRef, cloudJoinedCoreImageDigest
}

// renderCloudJoinedCoreUnit is the one joined Compose pipeline behind the
// Compose unit and its OpenTofu and Terramate twins. It never runs the Cloud
// session topology or TinyAuth projections; it mounts the volumes of this
// server's applications into its Kopia.
//
//nolint:gocyclo // One closed check per field of the governed unit.
func renderCloudJoinedCoreUnit(ctx context.Context, unit RenderUnit, contract RendererContract, unitID, outputRef string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := "resolvedPlan.modules." + cloudJoinedCoreModuleID + ".renderUnits." + unitID
	if unit.ModuleID() != cloudJoinedCoreModuleID || unit.ID() != unitID || unit.Kind() != contract.Kind ||
		unit.RendererRef() != contract.RendererRef || unit.TemplateRef() != contract.TemplateRef ||
		unit.Version() != contract.Version || unit.ContractHash() != contract.ContractHash {
		return nil, fail(ErrInvalidPlan, path, "renderer accepts only the exact %s contract", cloudJoinedCoreDisplayName)
	}
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "stackkit" {
		return nil, fail(ErrInvalidPlan, path+".runtime", "%s requires exact container/stackkit delivery", cloudJoinedCoreDisplayName)
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if !hasEngine || engine != "docker" || !hasImage || imageRef != cloudJoinedCoreImageRef || !hasDigest ||
		imageDigest != cloudJoinedCoreImageDigest || !hasEntry || entry != StackKitServerComponentRef {
		return nil, fail(ErrInvalidPlan, path+".runtime", "runtime identity differs from the governed %s graph", cloudJoinedCoreDisplayName)
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode || unit.InstanceID() != unitID+"-node-"+nodeRef ||
		!containsExact(unit.LogicalSiteRefs(), siteRef) || !containsExact(unit.LogicalNodeRefs(), nodeRef) {
		return nil, fail(ErrInvalidPlan, path+".instances", "%s requires one exact node-local target", cloudJoinedCoreDisplayName)
	}
	if prefix, _ := unit.NetworkSubdomainPrefix(); prefix != "" {
		return nil, fail(ErrInvalidPlan, path+".network.subdomainPrefix", "%s serves no core host, so it admits no subdomain prefix", cloudJoinedCoreDisplayName)
	}
	// The compiler-owned route list and, since B1, the compiler-owned backup
	// source of this server's Kopia; no secret and no caller plan material.
	if err := validateClosedLocalCoreInputs(unit, path, cloudJoinedCoreDisplayName, cloudJoinedCoreModuleID, true, false); err != nil {
		return nil, err
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) ||
		!exactStringList(unit.DeclaredOutputs(), []string{outputRef}) {
		return nil, fail(ErrInvalidPlan, path, "%s receives no provider or privileged host authority and emits one governed artifact", cloudJoinedCoreDisplayName)
	}
	if err := validateClosedLocalCoreComponents(unit.RuntimeComponentsJSON(), cloudJoinedCoreComponentsJSON(), path+".runtime.components", cloudJoinedCoreDisplayName); err != nil {
		return nil, err
	}
	var endpoints []rawModuleServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return nil, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires the exact %s gate endpoint", cloudJoinedCoreDisplayName)
	}
	gate := endpoints[0]
	if gate.ServiceRef != "gate" || gate.UpstreamProtocol != "http" || gate.TargetPort != 8083 || gate.RequiredPrivilege != "sign-in" ||
		gate.IngressAuth != "none" || gate.OriginSelector != "single-site" || gate.HealthRef != "cloud-stackkit-server-http" ||
		!exactStringList(gate.AllowedIngressProtocols, []string{"https"}) || !exactStringList(gate.AllowedExposures, []string{"remote-private"}) {
		return nil, fail(ErrInvalidPlan, path+".serviceEndpoints", "%s gate endpoint differs from the closed contract", cloudJoinedCoreDisplayName)
	}
	output := renderSiteListenerBindings(unit, RenderCloudJoinedCoreCompose())
	if err := validateRuntimeListenerComposeParity(unit.RuntimeListenersJSON(), output, path+".runtimeListeners"); err != nil {
		return nil, err
	}
	output = renderKopiaSourceVolumeBinds(unit, output)
	table, err := accessGateRoutes(unit)
	if err != nil {
		return nil, err
	}
	return renderCloudJoinedGateArtifact(table, output)
}

type cloudJoinedCoreComposeRenderer struct {
	contract RendererContract
}

func newCloudJoinedCoreComposeRenderer() cloudJoinedCoreComposeRenderer {
	return cloudJoinedCoreComposeRenderer{contract: CloudJoinedCoreComposeRendererContract()}
}

func (r cloudJoinedCoreComposeRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	output, err := renderCloudJoinedCoreUnit(ctx, unit, r.contract, cloudCoreComposeUnitID, cloudJoinedCoreComposeOutputRef)
	if err != nil {
		return nil, err
	}
	return []UnitOutput{{Ref: cloudJoinedCoreComposeOutputRef, Bytes: output}}, nil
}

// newCloudJoinedCoreOpenTofuRenderer wraps the byte-identical joined Compose
// artifact. The joined core always keeps ACME: it never takes the Origin CA
// profile, also not on a managed kombify.me domain.
func newCloudJoinedCoreOpenTofuRenderer() composePayloadOpenTofuRenderer {
	contract := CloudJoinedCoreOpenTofuRendererContract()
	return composePayloadOpenTofuRenderer{
		contract: contract, outputRef: cloudJoinedCoreOpenTofuOutputRef,
		resourcePrefix: cloudJoinedCoreOpenTofuResourcePrefix, projectName: cloudJoinedCoreComposeProjectName,
		compose: func(ctx context.Context, unit RenderUnit) ([]byte, error) {
			return renderCloudJoinedCoreUnit(ctx, unit, contract, cloudCoreOpenTofuUnitID, cloudJoinedCoreOpenTofuOutputRef)
		},
	}
}

func newCloudJoinedCoreTerramateRenderer() cloudCoreTerramateRenderer {
	contract := CloudJoinedCoreTerramateRendererContract()
	return cloudCoreTerramateRenderer{
		contract: contract, openTofuOutput: cloudJoinedCoreOpenTofuOutputRef, stackOutput: cloudJoinedCoreTerramateStackRef,
		root: composePayloadOpenTofuRenderer{
			contract: contract, outputRef: cloudJoinedCoreOpenTofuOutputRef,
			resourcePrefix: cloudJoinedCoreOpenTofuResourcePrefix, projectName: cloudJoinedCoreComposeProjectName,
			compose: func(ctx context.Context, unit RenderUnit) ([]byte, error) {
				// The pipeline proves one governed output; the Terramate unit
				// owns the root and the stack, so the pipeline sees the root.
				payloadUnit := unit
				payloadUnit.declaredOutputRef = []string{cloudJoinedCoreOpenTofuOutputRef}
				return renderCloudJoinedCoreUnit(ctx, payloadUnit, contract, cloudCoreTerramateUnitID, cloudJoinedCoreOpenTofuOutputRef)
			},
		},
	}
}

var _ UnitRenderer = cloudJoinedCoreComposeRenderer{}
