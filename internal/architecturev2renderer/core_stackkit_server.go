package architecturev2renderer

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/coreimages"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"gopkg.in/yaml.v3"
)

const coreDataProfileContractSalt = "|data-profile:hash-bound-full-local,selfhost-oss,optional-readonly-offline-bundle-v1" + fullLocalNetworkContractSalt

const (
	coreProfileAnchor = "      STACKKITS_RUNTIME_PROFILE: production\n"
	coreBundleAnchor  = "        target: /run/stackkit-server\n        read_only: true\n"
)

// renderStackKitServerDataProfile receives only the verified plan selection.
// Standard output remains byte-identical. Apply verifies the source bundle
// before a generated readonly mount can be used.
func renderStackKitServerDataProfile(unit RenderUnit, compose []byte) ([]byte, error) {
	if !unit.DataProfile().FullLocal() {
		return compose, nil
	}
	bundle, hasBundle := unit.OfflineBundle()
	if hasBundle {
		if err := bundle.Validate(); err != nil {
			return nil, err
		}
	}
	environment, volume := stackKitServerDataProfileFragments(bundle, hasBundle)
	if bytes.Count(compose, []byte(coreProfileAnchor)) != 1 ||
		(hasBundle && bytes.Count(compose, []byte(coreBundleAnchor)) != 1) {
		return nil, fail(ErrOutputChanged, "renderer.stackkit-server.dataProfile", "missing unique governed server insertion point")
	}
	compose = bytes.Replace(compose, []byte(coreProfileAnchor), []byte(coreProfileAnchor+environment), 1)
	if hasBundle {
		compose = bytes.Replace(compose, []byte(coreBundleAnchor), []byte(coreBundleAnchor+volume), 1)
	}
	return renderFullLocalCoreNetwork(unit, compose)
}

func stackKitServerDataProfileFragments(bundle runtimeprofile.OfflineBundleRef, hasBundle bool) (string, string) {
	environment := "      KOMBIFY_DATA_PROFILE: full-local\n      KOMBIFY_EDITION: selfhost-oss\n"
	if !hasBundle {
		return environment, ""
	}
	environment += fmt.Sprintf("      STACKKIT_OFFLINE_BUNDLE_PATH: %q\n      STACKKIT_OFFLINE_BUNDLE_MANIFEST_SHA256: %q\n", bundle.Path, bundle.ManifestSHA256)
	volume := fmt.Sprintf("      - type: bind\n        source: %q\n        target: %q\n        read_only: true\n        bind:\n          create_host_path: false\n", bundle.Path, bundle.Path)
	return environment, volume
}

// Strip only the exact governed projection for closed artifact comparison.
// This validates rendering shape; it does not authenticate a bundle's bytes.
func stripStackKitServerDataProfile(content []byte) ([]byte, bool) {
	var networkOK bool
	content, networkOK = stripFullLocalCoreNetwork(content)
	if !networkOK {
		return nil, false
	}
	var document struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(content, &document) != nil {
		return nil, false
	}
	env := document.Services[StackKitServerComponentRef].Environment
	profile, hasProfile := env["KOMBIFY_DATA_PROFILE"]
	_, hasEdition := env["KOMBIFY_EDITION"]
	refPath, hasPath := env["STACKKIT_OFFLINE_BUNDLE_PATH"]
	hash, hasHash := env["STACKKIT_OFFLINE_BUNDLE_MANIFEST_SHA256"]
	if !hasProfile && !hasEdition && !hasPath && !hasHash {
		return content, true
	}
	if profile != "full-local" || env["KOMBIFY_EDITION"] != "selfhost-oss" || hasPath != hasHash {
		return nil, false
	}
	bundle := runtimeprofile.OfflineBundleRef{Path: refPath, ManifestSHA256: hash}
	if hasPath && bundle.Validate() != nil {
		return nil, false
	}
	environment, volume := stackKitServerDataProfileFragments(bundle, hasPath)
	if bytes.Count(content, []byte(coreProfileAnchor+environment)) != 1 {
		return nil, false
	}
	content = bytes.Replace(content, []byte(coreProfileAnchor+environment), []byte(coreProfileAnchor), 1)
	if hasPath {
		if bytes.Count(content, []byte(coreBundleAnchor+volume)) != 1 {
			return nil, false
		}
		content = bytes.Replace(content, []byte(coreBundleAnchor+volume), []byte(coreBundleAnchor), 1)
	}
	return content, true
}

// The joined-state listener of a Modern Home core (design 6.1, d2): the one
// route a Cloud node reads over the inter-site link, published on the node's
// loopback, where Home's relay reaches it. The catalog declares the listener
// for the Modern Homelab only, so a Basement Kit plan has none and its core
// stays byte-identical.
const (
	// StackKitServerJoinedStateListenerID is its catalog listener.
	StackKitServerJoinedStateListenerID = "stackkit-server-joined-state"

	coreJoinedStateContractSalt = "|joined-state:plan-listener-conditional,loopback-18087,get-only-v1"

	coreJoinedStateCommandAnchor  = `"/run/stackkit-server/hub-lan-credential"]` + "\n"
	coreJoinedStateCommand        = `"/run/stackkit-server/hub-lan-credential", "--joined-state-listen", "0.0.0.0:18087"]` + "\n"
	coreJoinedStatePortsAnchor    = `    ports: ["127.0.0.1:8082:8082", `
	coreJoinedStatePortsPublished = coreJoinedStatePortsAnchor + `"127.0.0.1:18087:18087", `
)

// renderCoreJoinedStateListener adds the listener exactly when the plan
// declares it for this unit; the parity check then holds the published port
// to the declaration.
func renderCoreJoinedStateListener(unit RenderUnit, compose []byte) ([]byte, error) {
	var listeners []rawModuleRuntimeListener
	if err := decodeStrict(unit.RuntimeListenersJSON(), &listeners); err != nil {
		return nil, wrap(ErrInvalidPlan, "renderer.stackkit-server.joinedState", "decode runtime listeners", err)
	}
	for _, listener := range listeners {
		if listener.ID != StackKitServerJoinedStateListenerID {
			continue
		}
		if bytes.Count(compose, []byte(coreJoinedStateCommandAnchor)) != 1 || bytes.Count(compose, []byte(coreJoinedStatePortsAnchor)) != 1 {
			return nil, fail(ErrOutputChanged, "renderer.stackkit-server.joinedState", "missing unique governed server insertion point")
		}
		compose = bytes.Replace(compose, []byte(coreJoinedStateCommandAnchor), []byte(coreJoinedStateCommand), 1)
		return bytes.Replace(compose, []byte(coreJoinedStatePortsAnchor), []byte(coreJoinedStatePortsPublished), 1), nil
	}
	return compose, nil
}

// stripCoreJoinedStateListener removes the whole fragment for the closed
// artifact comparison. A part of it, or another shape, stays and fails there.
func stripCoreJoinedStateListener(content []byte) []byte {
	if bytes.Count(content, []byte(coreJoinedStateCommand)) != 1 || bytes.Count(content, []byte(coreJoinedStatePortsPublished)) != 1 {
		return content
	}
	content = bytes.Replace(content, []byte(coreJoinedStateCommand), []byte(coreJoinedStateCommandAnchor), 1)
	return bytes.Replace(content, []byte(coreJoinedStatePortsPublished), []byte(coreJoinedStatePortsAnchor), 1)
}

// Every v2 Core runs stackkit-server so the installation's existing router can
// publish the StackKits MCP on the base host (ADR-0044). The pinned image is
// only a runtime base: the executable is the stackkit-server binary of the
// release that applied, which the local executor stages next to compose.yaml.
//
// The route is the base host plus the exact /mcp path. It carries no
// forward-auth middleware because agents cannot complete a browser login; the
// server's dedicated MCP token is the only credential. The router rate limit
// damps brute force per client address before a request reaches the server.
const (
	// StackKitServerComponentRef is the Core component and Compose service.
	StackKitServerComponentRef = "stackkit-server"
	// StackKitServerStagedBinary is the executable the local executor stages
	// in the Compose project directory; Compose mounts it read-only.
	StackKitServerStagedBinary = "stackkit-server"
	// StackKitServerMCPRouter is the Traefik router that publishes /mcp.
	StackKitServerMCPRouter = "stackkit-mcp"
	// HubLANListenerMiddleware is the core router's file-provider middleware
	// that presents the per-install Hub LAN credential. Apply writes it into
	// the router's private policy directory. Only LAN-gated routers that end at
	// stackkit-server name it (the Hub's and the first page of an
	// application), so both refuse every other caller, including the host and
	// core-network peers.
	HubLANListenerMiddleware = accessgatetable.HubLANListenerMiddleware
)

const (
	stackKitServerComposeServiceHead = `  stackkit-server:
    image: ` + coreimages.ServerBase + `
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -300
    mem_limit: 256m
    # Runs as the account that owns the 0700/0600 credentials, so reading
    # them needs no capability; Apply supplies the value.
    user: "${STACKKIT_SERVER_USER:?stackkit-server credentials are missing; run stackkit apply}"
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
`
	stackKitServerComposeServiceEnvironmentHead = `    environment:
      STACKKITS_RUNTIME_PROFILE: production
      # Credentials arrive as files, never as environment values that
      # container inspection would expose.
      STACKKITS_API_KEY_FILE: /run/stackkit-server/api-key
      STACKKIT_MCP_TOKEN_FILE: /run/stackkit-server/mcp/token
      # The router's per-client rate limit governs /mcp; behind the router
      # every request shares its address, so a server limit would throttle
      # all agents together.
      STACKKITS_RATE_LIMIT: "0"
      # Tools serve only the configured workspace, never a caller path.
      STACKKIT_MCP_PIN_BASE_DIR: "true"
`
	stackKitServerComposeServiceVolumes = `    volumes:
      - type: bind
        source: ./stackkit-server
        target: /usr/local/bin/stackkit-server
        read_only: true
      - type: bind
        source: ${STACKKIT_CUSTODY_DIR:?}/stackkit-server
        target: /run/stackkit-server
        read_only: true
`
	// The Basement core is the Authority (homelab identity target §4). Its
	// enrollment listener, Access Gate verifier and Hub work on the
	// Authority's verification custody only (StackKits enpy): the device
	// registry, device issuer, Home trust, sessions and app passes the host
	// CLI shares (read-write), and the public Authority record (read-only).
	// The Owner key, the step-ca root, the Pocket ID admin key and the
	// recovery state stay on the host with the identity signer, which the
	// core reaches only through its socket (read-only mount; the signer
	// answers the core server's account only). The applied plan (device
	// enrollment policy) is read-only. Pocket ID is reached on the core
	// network for the Hub's code exchange. The API and MCP keep their empty
	// workspace.
	basementStackKitServerIdentityEnvironment = `      STACKKIT_POCKETID_LOCAL_API: http://pocketid:1411
`
	authorityStackKitServerIdentityVolumes = `      - type: bind
        source: ${STACKKIT_WORKSPACE_DIR:?}/.stackkit/own-applications
        target: /var/lib/stackkit-identity/.stackkit/own-applications
        read_only: true
        bind:
          create_host_path: false
      - type: bind
        source: ${STACKKIT_CUSTODY_DIR:?}/home-verifier
        target: /var/lib/stackkit-identity/.stackkit/custody/home-verifier
        bind:
          create_host_path: false
      - type: bind
        source: ${STACKKIT_CUSTODY_DIR:?}/home-authority
        target: /var/lib/stackkit-identity/.stackkit/custody/home-authority
        read_only: true
        bind:
          create_host_path: false
      - type: bind
        source: ${STACKKIT_WORKSPACE_DIR:?}/.stackkit/identity-signer
        target: /run/stackkit-identity-signer
        read_only: true
        bind:
          create_host_path: false
      - type: bind
        source: ${STACKKIT_WORKSPACE_DIR:?}/deploy/.stackkit
        target: /var/lib/stackkit-identity/deploy/.stackkit
        read_only: true
        bind:
          create_host_path: false
`
	stackKitServerIdentityTmpfs           = "    tmpfs: [/var/lib/stackkit-server, /var/lib/stackkit-identity, /tmp]\n"
	basementStackKitServerIdentityVolumes = authorityStackKitServerIdentityVolumes + `      - type: bind
        source: ${STACKKIT_CUSTODY_DIR:?}/lan-tls/live
        target: /var/lib/stackkit-identity/.stackkit/custody/lan-tls/live
        read_only: true
        bind:
          create_host_path: false
` + stackKitServerIdentityTmpfs
	// The standalone Cloud core is its own Authority too: the same
	// verification custody, without the LAN-name certificate, because it has
	// no LAN listener.
	cloudStackKitServerComposeServiceEnvironment = stackKitServerComposeServiceEnvironmentHead + basementStackKitServerIdentityEnvironment +
		stackKitServerComposeServiceVolumes + authorityStackKitServerIdentityVolumes + stackKitServerIdentityTmpfs
	basementStackKitServerComposeServiceEnvironment = stackKitServerComposeServiceEnvironmentHead + basementStackKitServerIdentityEnvironment +
		stackKitServerComposeServiceVolumes + basementStackKitServerIdentityVolumes
	stackKitServerComposeServiceHealthcheck = `    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8082/health"]
      interval: 5s
      timeout: 3s
      retries: 12
      start_period: 5s
`
	stackKitServerComposeServiceTailHead = stackKitServerComposeServiceHealthcheck + `    labels:
      - traefik.enable=true
      - traefik.http.routers.stackkit-mcp.rule=Host(` + "`base.{{STACKKIT_DOMAIN}}`" + `) && Path(` + "`/mcp`" + `)
      - traefik.http.routers.stackkit-mcp.priority=1000
      - traefik.http.routers.stackkit-mcp.entrypoints=websecure
      - traefik.http.routers.stackkit-mcp.tls=true
`
	stackKitServerMCPRouterService       = "      - traefik.http.routers.stackkit-mcp.service=stackkit-mcp\n"
	stackKitServerComposeServiceTailRest = `      - traefik.http.middlewares.stackkit-mcp-ratelimit.ratelimit.average=5
      - traefik.http.middlewares.stackkit-mcp-ratelimit.ratelimit.burst=20
      - traefik.http.services.stackkit-mcp.loadbalancer.server.port=8082
` + stackKitServerRemoteGateMiddleware
	stackKitServerRemoteGateMiddleware = `      # The Access Gate (homelab identity target §7). Each listener calls its
      # own gate path; trustForwardHeader is off, so the gate reads the method,
      # host and URI of the request itself, and every authResponseHeaders name
      # is removed from the request before the gate's value is copied, so
      # neither identity nor listener class can be spoofed.
      - traefik.http.middlewares.stackkit-access-gate-remote.forwardauth.address=http://stackkit-server:8083/v1/gate/remote
      - traefik.http.middlewares.stackkit-access-gate-remote.forwardauth.trustForwardHeader=false
      - traefik.http.middlewares.stackkit-access-gate-remote.forwardauth.authResponseHeaders=` + accessGateResponseHeaders + `
`
	// Only a Home core has a LAN listener: a Cloud core defines no LAN gate,
	// and its gate refuses the LAN path as well.
	stackKitServerComposeServiceTailLAN = `      - traefik.http.middlewares.stackkit-access-gate-lan.forwardauth.address=http://stackkit-server:8083/v1/gate/lan
      - traefik.http.middlewares.stackkit-access-gate-lan.forwardauth.trustForwardHeader=false
      - traefik.http.middlewares.stackkit-access-gate-lan.forwardauth.authResponseHeaders=` + accessGateResponseHeaders + `
      - traefik.http.middlewares.stackkit-access-gate-lan-session.forwardauth.address=http://stackkit-server:8083/v1/gate/lan-session
      - traefik.http.middlewares.stackkit-access-gate-lan-session.forwardauth.trustForwardHeader=false
      - traefik.http.middlewares.stackkit-access-gate-lan-session.forwardauth.authResponseHeaders=` + accessGateResponseHeaders + `
      # Relay and tunnel paths end TLS at the edge; the remote listener sets
      # the scheme itself instead of trusting a forwarded one.
      - traefik.http.middlewares.stackkit-remote-scheme.headers.customrequestheaders.X-Forwarded-Proto=https
` + stackKitServerRemoteGateEdgeHeaderStrip + `      # The Homelab Hub (the device client PWA) and the device-facing
      # identity routes on the Hub host. They are a sign-in surface: the shell
      # grants nothing and every identity route verifies the device proof or
      # the passkey sign-in itself, so neither TinyAuth nor a device proof
      # stands before them; the gate still enforces the listener and exposure.
      # Only this LAN-gated router presents the Hub LAN credential (a
      # file-provider middleware Apply writes); the Hub's LAN-only routes and
      # the client setup on the Hub host refuse a request without it, so a
      # host process or a core-network peer cannot claim the LAN listener.
      - traefik.http.routers.stackkit-hub.rule=` + "Host(`base.{{STACKKIT_DOMAIN}}`) && (PathPrefix(`/device/`) || PathPrefix(`/api/v1/identity/`))" + `
      - traefik.http.routers.stackkit-hub.priority=900
      - traefik.http.routers.stackkit-hub.entrypoints=websecure
      - traefik.http.routers.stackkit-hub.tls=true
      - traefik.http.routers.stackkit-hub.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.stackkit-hub.middlewares=stackkit-access-gate-lan@docker,` + HubLANListenerMiddleware + `@file
      - traefik.http.routers.stackkit-hub.service=stackkit-hub
      - traefik.http.routers.stackkit-hub-remote.rule=` + "Host(`base.{{STACKKIT_DOMAIN}}`) && (PathPrefix(`/device/`) || PathPrefix(`/api/v1/identity/`))" + `
      - traefik.http.routers.stackkit-hub-remote.priority=900
      - traefik.http.routers.stackkit-hub-remote.entrypoints=remote
      - traefik.http.routers.stackkit-hub-remote.service=stackkit-hub
      - traefik.http.services.stackkit-hub.loadbalancer.server.port=8084
      # Public setup material only, over HTTP before client DNS/CA trust.
      # The handler admits only the node site IP; remote entrypoints have no route.
      - traefik.http.routers.stackkit-client-setup.rule=PathPrefix(` + "`/device/setup`" + `)
      - traefik.http.routers.stackkit-client-setup.entrypoints=web
      - traefik.http.routers.stackkit-client-setup.priority=10000
      - traefik.http.routers.stackkit-client-setup.middlewares=stackkit-client-setup-lan@docker
      - traefik.http.routers.stackkit-client-setup.service=stackkit-hub
      - traefik.http.middlewares.stackkit-client-setup-lan.ipallowlist.sourcerange=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7,127.0.0.0/8,::1/128
      # The Gate's own paths (the launch exchange and the browser-native
      # session endpoints under /.well-known/stackkit/) on every gated host:
      # one router per host and listener, inserted by the compiler below,
      # reaches the Gate listener whatever routes the host's workloads own.
      - traefik.http.services.stackkit-gate.loadbalancer.server.port=8083
      # stackkit-gate-launch-routers
      # The remote router reads the gate middlewares from this container.
      - io.stackkit.remote-listener=true
`
	// The guard of Pocket ID's passkey registration (internal/auth/passkeyguard,
	// platform-7rni.10.70) is asked about every request to Pocket ID, and the
	// requests that earn or spend a proof go through it. Its labels are on the
	// Pocket ID container, so a core without one has neither. If the guard does
	// not answer, neither does Pocket ID.
	pocketIDPasskeyGuardMiddleware = `      # A signed-in session alone adds no passkey: the guard asks for a
      # passkey confirmation or a one-time link of this homelab.
      - traefik.http.middlewares.stackkit-passkey-guard.forwardauth.address=http://stackkit-server:8083/v1/gate/passkey
      - traefik.http.middlewares.stackkit-passkey-guard.forwardauth.trustForwardHeader=false
`
	// pocketIDProofRule names exactly the routes of passkeyguard.Register: the
	// welcome page of a new member (platform-5zt06v.2) and the requests that
	// earn or spend a proof.
	pocketIDProofRule = "(Host(`id.{{STACKKIT_DOMAIN}}`)) && (Method(`GET`) && Path(`/welcome`) || Method(`POST`) && (" +
		"Path(`/api/webauthn/reauthenticate`) || Path(`/api/webauthn/register/finish`) || Path(`/api/one-time-access-token`) || " +
		"Path(`/api/signup`) || Path(`/api/admin/signup-tokens`) || PathRegexp(`^/api/admin/users/[^/]+/one-time-access-token`)))"
	stackKitServerRemoteGateEdgeHeaderStrip = `      # A Cloudflare edge adds its CF-* headers to every tunneled request (and
      # True-Client-IP where enabled); no backend behind the remote listener
      # receives one (the gate answers none, so a match only removes them).
      - traefik.http.middlewares.stackkit-access-gate-remote.forwardauth.authResponseHeadersRegex=^(?i)(cf-|true-client-ip$)
`
	// The joined Cloud core of a Modern Homelab (brief M2b): the remote Access
	// Gate is the only middleware and the Gate service the only router target.
	// It routes no /mcp, Hub, client setup or LAN gate, and its routers need no
	// io.stackkit.remote-listener label: the Cloud router reads every
	// container. The per-host Gate launch routers follow the marker.
	//
	// Traefik gives a container it reads and that declares no router a default
	// router (Host of the container name, every entrypoint) to its service,
	// which would reach the Gate listener without the remote gate. The
	// container is therefore read only while it declares a launch router: the
	// compiler enables it together with the first one.
	cloudJoinedStackKitServerComposeServiceTail = stackKitServerComposeServiceHealthcheck + "    labels:\n" + cloudJoinedStackKitServerTraefikDisabled + stackKitServerRemoteGateMiddleware +
		stackKitServerRemoteGateEdgeHeaderStrip + `      # The Gate's own paths (the launch exchange and the browser-native
      # session endpoints under /.well-known/stackkit/) on every gated host,
      # one websecure router per host behind the remote gate, inserted by
      # the compiler below.
      - traefik.http.services.stackkit-gate.loadbalancer.server.port=8083
      # stackkit-gate-launch-routers
`
	cloudJoinedStackKitServerTraefikDisabled = "      - traefik.enable=false\n"
	cloudJoinedStackKitServerTraefikEnabled  = "      - traefik.enable=true\n"
	// The joined core verifies on Home's verification custody only: the
	// home-verifier directory Home's identity join installs (I1) is its only
	// identity mount, read-write for the gate's sessions. No signer, Owner
	// key, Authority record, applied plan or LAN certificate reaches it.
	cloudJoinedStackKitServerIdentityVolumes = `      - type: bind
        source: ${STACKKIT_CUSTODY_DIR:?}/home-verifier
        target: /var/lib/stackkit-identity/.stackkit/custody/home-verifier
        bind:
          create_host_path: false
    tmpfs: [/var/lib/stackkit-server, /var/lib/stackkit-identity, /tmp]
`
	// accessGateResponseHeaders is accessgatetable.ResponseHeaders; init proves it.
	accessGateResponseHeaders = "Stackkit-Access-Listener,Stackkit-Access-Subject,Stackkit-Access-Device,Authorization,DPoP,Stackkit-Agent-Envelope,Stackkit-App-Pass,Stackkit-App-OIDC,Remote-User,Remote-Sub,Remote-Name,Remote-Email,Remote-Groups"
	// The Basement /mcp is behind the Access Gate's agent class (homelab
	// identity target §7, §10) on both listeners: the LAN router calls the
	// LAN gate, where a request without an agent envelope reaches the
	// endpoint's own MCP token check, and the remote router (its entrypoint
	// binds the remote gate) admits only a Gateway-signed agent envelope. On
	// a Cloud Kit the listener is public, so the remote gate is in front of
	// it as of every other route. The Basement LAN router names the step-ca
	// resolver through the Compose interpolation (none while the public-names
	// certificate serves the node); a Cloud core always names it.
	basementStackKitServerComposeServiceTail = stackKitServerComposeServiceTailHead +
		"      - traefik.http.routers.stackkit-mcp.tls.certresolver=" + basementCoreRouteCertResolver + "\n" + stackKitServerMCPRouterService +
		"      - traefik.http.routers.stackkit-mcp.middlewares=stackkit-mcp-ratelimit@docker,stackkit-access-gate-lan@docker\n" +
		"      - traefik.http.routers.stackkit-mcp-remote.rule=Host(`base.{{STACKKIT_DOMAIN}}`) && Path(`/mcp`)\n" +
		"      - traefik.http.routers.stackkit-mcp-remote.priority=1000\n" +
		"      - traefik.http.routers.stackkit-mcp-remote.entrypoints=remote\n" +
		"      - traefik.http.routers.stackkit-mcp-remote.middlewares=stackkit-mcp-ratelimit@docker\n" +
		"      - traefik.http.routers.stackkit-mcp-remote.service=stackkit-mcp\n" + stackKitServerComposeServiceTailRest +
		stackKitServerComposeServiceTailLAN
	cloudStackKitServerComposeServiceTail = stackKitServerComposeServiceTailHead +
		"      - traefik.http.routers.stackkit-mcp.tls.certresolver=stackkits\n" + stackKitServerMCPRouterService +
		"      - traefik.http.routers.stackkit-mcp.middlewares=stackkit-mcp-ratelimit@docker,stackkit-access-gate-remote@docker\n" + stackKitServerComposeServiceTailRest +
		cloudStackKitServerHubLabels
	// The Homelab Hub of a standalone Cloud home, on its one public listener
	// behind the remote gate, and the Gate's own paths on every gated host. No
	// router presents the Hub LAN credential, so every LAN-only Hub route
	// refuses. The compiler inserts one router per gated host after the last
	// line (cloudGateLaunchAnchor).
	cloudStackKitServerHubLabels = `      - traefik.http.routers.stackkit-hub.rule=` + "Host(`base.{{STACKKIT_DOMAIN}}`) && (PathPrefix(`/device/`) || PathPrefix(`/api/v1/identity/`))" + `
      - traefik.http.routers.stackkit-hub.priority=900
      - traefik.http.routers.stackkit-hub.entrypoints=websecure
      - traefik.http.routers.stackkit-hub.tls=true
      - traefik.http.routers.stackkit-hub.tls.certresolver=stackkits
      - traefik.http.routers.stackkit-hub.middlewares=stackkit-access-gate-remote@docker
      - traefik.http.routers.stackkit-hub.service=stackkit-hub
      - traefik.http.services.stackkit-hub.loadbalancer.server.port=8084
      - ` + cloudGateLaunchAnchor + "\n"
	// cloudGateLaunchAnchor is the label the per-host Gate launch routers of
	// the standalone Cloud core follow. Its template is decoded and encoded
	// again (withCloudKopiaCompose), which drops comment markers.
	cloudGateLaunchAnchor = "traefik.http.services.stackkit-gate.loadbalancer.server.port=8083"
)

func init() {
	if accessGateResponseHeaders != strings.Join(accessgatetable.ResponseHeaders, ",") {
		panic("architecturev2renderer: the Access Gate middlewares must list accessgatetable.ResponseHeaders")
	}
}

// The Cloud Core publishes only the loopback API on the host; its Hub (8084) is
// reached through the router alone. The Basement Core adds the Home
// device enrollment listener (catalog listener stackkit-server-home-enroll):
// TLS 1.3 on port 9443, published only on the node site address, which the
// renderer substitutes for 0.0.0.0 from the verified plan. Both run the Access
// Gate on port 8083 inside the core network only; no host port publishes it.
const (
	cloudStackKitServerComposeService = stackKitServerComposeServiceHead +
		`    command: ["/usr/local/bin/stackkit-server", "--port", "8082", "--base-dir", "/var/lib/stackkit-server", "--identity-base-dir", "/var/lib/stackkit-identity", "--identity-signer-socket", "/run/stackkit-identity-signer/signer.sock", "--access-gate-listen", "0.0.0.0:8083", "--hub-listen", "0.0.0.0:8084", "--hub-lan-credential-file", "/run/stackkit-server/hub-lan-credential"]
` + cloudStackKitServerComposeServiceEnvironment + `    ports: ["127.0.0.1:8082:8082"]
` + cloudStackKitServerComposeServiceTail + "    networks: [cloud-core]\n"
	// The joined Cloud core serves the loopback API and the remote Access
	// Gate inside its core network; no host port publishes the gate. That
	// network cannot be internal: Docker publishes no host port, also not the
	// loopback API on 127.0.0.1:8082, from a container on internal networks
	// only, and the router on the same network publishes 80 and 443 and needs
	// egress for ACME. The gate's 8083 stays unpublished on it.
	//
	// It reads Home's verification state only through the node's relay of the
	// inter-site link, which listens on Docker's own host gateway address, port
	// 18087 (internal/federationdataplane, fabric section 6.1).
	cloudJoinedStackKitServerComposeService = stackKitServerComposeServiceHead +
		`    command: ["/usr/local/bin/stackkit-server", "--port", "8082", "--base-dir", "/var/lib/stackkit-server", "--identity-base-dir", "/var/lib/stackkit-identity", "--access-gate-listen", "0.0.0.0:8083", "--joined-state-relay", "stackkit-home-link:18087"]
    extra_hosts: ["stackkit-home-link:host-gateway"]
` + stackKitServerComposeServiceEnvironmentHead + stackKitServerComposeServiceVolumes + cloudJoinedStackKitServerIdentityVolumes + `    ports: ["127.0.0.1:8082:8082"]
` + cloudJoinedStackKitServerComposeServiceTail + "    networks: [cloud-core]\n"
	basementStackKitServerComposeService = stackKitServerComposeServiceHead +
		`    command: ["/usr/local/bin/stackkit-server", "--port", "8082", "--base-dir", "/var/lib/stackkit-server", "--identity-base-dir", "/var/lib/stackkit-identity", "--identity-signer-socket", "/run/stackkit-identity-signer/signer.sock", "--home-enroll-listen", "0.0.0.0:9443", "--access-gate-listen", "0.0.0.0:8083", "--hub-listen", "0.0.0.0:8084", "--hub-lan-credential-file", "/run/stackkit-server/hub-lan-credential"]
` + basementStackKitServerComposeServiceEnvironment + `    ports: ["127.0.0.1:8082:8082", "0.0.0.0:9443:9443"]
` + basementStackKitServerComposeServiceTail + "    networks: [basement-core]\n"
)
