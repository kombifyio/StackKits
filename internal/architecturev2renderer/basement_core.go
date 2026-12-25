package architecturev2renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	basementCoreComposeUnitID = "compose"

	basementCoreOpenTofuUnitID = "opentofu"

	basementCoreRendererRef = "stackkit"
	basementCoreVersion     = "1.0.0"

	// basementCoreComposeProjectName names the runtime directory basement-core
	// and its Compose project in the native executor.
	basementCoreComposeProjectName     = "stackkit-basement-core"
	basementCoreOpenTofuResourcePrefix = "basement_core"
)

// basementCoreComponentsJSON is the closed component graph accepted by both
// target-specific renderers. It mirrors the CUE catalog and intentionally
// contains image identities and runtime topology, but no credential material.
const basementCoreComponentsJSON = `[
{"id":"router","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/traefik/traefik:v3","digest":"sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"},"dependsOn":["socket-proxy","lan-dns","step-ca"],"networkRefs":["basement-core","basement-control"],"health":{"kind":"http","path":"/ping","port":8080},"resources":{"memoryLimit":"256m"}},
{"id":"router-remote","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/traefik/traefik:v3","digest":"sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"},"dependsOn":["socket-proxy","stackkit-server"],"networkRefs":["basement-core","basement-control","remote-connector"],"health":{"kind":"http","path":"/ping","port":8080},"resources":{"memoryLimit":"128m"}},
{"id":"socket-proxy","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tecnativa/docker-socket-proxy:v0.4.2","digest":"sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"},"dependsOn":[],"networkRefs":["basement-control"],"health":{"kind":"image"},"resources":{"memoryLimit":"128m"}},
{"id":"pocketid","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091","digest":"sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c"},"dependsOn":[],"networkRefs":["basement-core"],"volumes":[{"id":"pocketid-data","target":"/app/data","class":"persistent","backup":true},{"id":"pocketid-cache","target":"/app/cache","class":"cache","backup":false}],"health":{"kind":"command","command":["/app/pocket-id","healthcheck"]},"resources":{"memoryLimit":"512m"}},
{"id":"tinyauth","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tinyauthapp/tinyauth:v5.1.2","digest":"sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"},"dependsOn":["pocketid"],"networkRefs":["basement-core"],"volumes":[{"id":"tinyauth-data","target":"/data","class":"persistent","backup":true}],"health":{"kind":"command","command":["tinyauth","healthcheck"]},"resources":{"memoryLimit":"256m"}},
{"id":"step-ca","role":"application","lifecycle":"daemon","image":{"ref":"smallstep/step-ca:0.30.2","digest":"sha256:a2b17872915c193259b75a5474c398326f41bd199f0842093e52cf4182bc8270"},"dependsOn":[],"networkRefs":["basement-core"],"volumes":[{"id":"step-ca-db","target":"/home/step/db","class":"persistent","backup":true}],"health":{"kind":"http","path":"/health","port":9000},"resources":{"memoryLimit":"256m"}},
{"id":"lan-dns","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/klutchell/unbound:1.26.1","digest":"sha256:9a3939ca33d6d3b42b81a70391bb8e43f0a08d2bd7a3fdffb43d427493345c36"},"dependsOn":[],"networkRefs":["basement-core"],"health":{"kind":"command","command":["drill","@127.0.0.1","localhost","A"]},"resources":{"memoryLimit":"256m"}},
{"id":"kopia-agent","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/kopia/kopia:0.18.2","digest":"sha256:b6cb1f09a5fa832a320ee06d7803e82cdd7f69ac6f61d76a0d55fbbf1495c043"},"dependsOn":[],"networkRefs":["basement-backup"],"volumes":[{"id":"kopia-repository","target":"/app/repository","class":"persistent","backup":false},{"id":"kopia-config","target":"/app/config","class":"persistent","backup":false},{"id":"kopia-cache","target":"/app/cache","class":"cache","backup":false},{"id":"kopia-restore-staging","target":"/restore-staging","class":"persistent","backup":false}],"health":{"kind":"command","command":["kopia","--version"]},"resources":{"memoryLimit":"1g"}},
{"id":"hub","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/library/nginx:alpine","digest":"sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"},"dependsOn":["tinyauth"],"networkRefs":["basement-core"],"health":{"kind":"http","path":"/healthz","port":80},"resources":{"memoryLimit":"256m"}},
{"id":"stackkit-server","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/library/alpine:3.24","digest":"sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6"},"dependsOn":[],"networkRefs":["basement-core"],"health":{"kind":"http","path":"/health","port":8082},"resources":{"memoryLimit":"256m"}}
]`

// basementCoreRouteCertResolver is the ACME resolver the Basement core routes
// name: the runtime executor interpolates "stackkits" (step-ca), or nothing
// while the public-names certificate of a public identity origin serves the
// node. That certificate covers every core host (one label under the domain),
// and a route without a resolver orders no exact-name leaf that would shadow
// it, whichever of the router's providers loads first. Set but empty is
// allowed; unset fails the interpolation.
const basementCoreRouteCertResolver = "${STACKKIT_ROUTER_CERT_RESOLVER?}"

const basementCoreCompose = `name: stackkit-basement-core
services:
  socket-proxy:
    image: ghcr.io/tecnativa/docker-socket-proxy:v0.4.2@sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -500
    mem_limit: 128m
    environment:
      CONTAINERS: "1"
      EVENTS: "1"
      INFO: "1"
      NETWORKS: "1"
      PING: "1"
      VERSION: "1"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
    networks: [basement-control]
  router:
    image: ghcr.io/traefik/traefik:v3@sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -800
    mem_limit: 256m
    # Traefik starts ordering certificates as soon as it sees the routes.
    # step-ca must be serving HTTPS and able to resolve HTTP-01 names first.
    depends_on:
      socket-proxy:
        condition: service_started
      lan-dns:
        condition: service_healthy
      step-ca:
        condition: service_healthy
    command:
      - --api.insecure=true
      - --entrypoints.traefik.address=127.0.0.1:8080
      - --ping=true
      - --providers.docker.endpoint=tcp://socket-proxy:2375
      - --providers.docker.exposedbydefault=false
      # The policy directory, not the file: tls-options.yaml is replaced
      # atomically, and a single-file mount would keep the old inode.
      - --providers.file.directory=/stackkits-security
      - --providers.file.watch=true
      - --entrypoints.komodo-control.address=:8443
      - --entrypoints.web.address=:80
      - --entrypoints.websecure.address=:443
      - --entrypoints.web.http.redirections.entrypoint.to=websecure
      - --entrypoints.web.http.redirections.entrypoint.scheme=https
      - --entrypoints.web.http.redirections.entrypoint.priority=1
      # step-ca serves its own TLS name ca.<domain>: on a joined server its
      # intermediate permits only this server's names.
      - --certificatesresolvers.stackkits.acme.caserver=https://ca.{{STACKKIT_DOMAIN}}:9000/acme/acme/directory
      # Resolved from owner custody by the runtime executor; never a placeholder.
      - --certificatesresolvers.stackkits.acme.email=${STACKKIT_OWNER_EMAIL:?}
      - --certificatesresolvers.stackkits.acme.certificatesduration=24
      # acme.json, or acme-public.json once the public-names certificate of a
      # public identity origin serves the node: leaves ordered before it would
      # shadow it for their exact names (runtime executor decides). The same
      # decision drops this resolver from the core routes (it covers all of
      # them), so no provider start order lets a step-ca leaf shadow it.
      - --certificatesresolvers.stackkits.acme.storage=/letsencrypt/${STACKKIT_ROUTER_ACME_STORE:?}
      - --certificatesresolvers.stackkits.acme.httpchallenge=true
      - --certificatesresolvers.stackkits.acme.httpchallenge.entrypoint=web
      - --certificatesresolvers.stackkits.acme.caCertificates=/step-ca/root.crt
    volumes:
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/step-ca/certs/root_ca.crt:/step-ca/root.crt:ro
      - ./router-tls:/stackkits-security:ro
      # The public-names certificate (stackkit reach public-certificate);
      # tls-options.yaml lists it only while it serves the identity host.
      - ${STACKKIT_CUSTODY_DIR:?}/public-tls/live:/public-tls:ro
      - basement-tls-acme:/letsencrypt
    ports: ["0.0.0.0:80:80", "0.0.0.0:443:443"]
    healthcheck:
      test: ["CMD", "traefik", "healthcheck", "--ping"]
      interval: 5s
      timeout: 3s
      retries: 12
      start_period: 5s
    networks:
      basement-core:
        aliases: ["komodo-control.{{STACKKIT_DOMAIN}}"]
      basement-control: {}
  # The remote listener (homelab identity target §7): a separate router whose
  # only entrypoint binds the Access Gate at /v1/gate/remote, refuses
  # forwarded headers and never consults TinyAuth. It publishes no host port;
  # relay and tunnel connectors reach it only on the remote-connector network.
  router-remote:
    image: ghcr.io/traefik/traefik:v3@sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -800
    mem_limit: 128m
    depends_on: [socket-proxy, stackkit-server]
    command:
      - --ping=true
      - --global.checknewversion=false
      - --entrypoints.traefik.address=127.0.0.1:8080
      - --providers.docker.endpoint=tcp://socket-proxy:2375
      - --providers.docker.exposedbydefault=false
      # Only containers StackKits marks for the remote listener: a container
      # deployed outside the plan cannot add a router here.
      - --providers.docker.constraints=Label(` + "`io.stackkit.remote-listener`,`true`" + `)
      - --entrypoints.remote.address=:8000
      - --entrypoints.remote.forwardedheaders.insecure=false
      - --entrypoints.remote.http.middlewares=stackkit-access-gate-remote@docker,stackkit-remote-scheme@docker
    healthcheck:
      test: ["CMD", "traefik", "healthcheck", "--ping"]
      interval: 5s
      timeout: 3s
      retries: 12
      start_period: 5s
    # Every relay and tunnel ingress names this alias on the connector
    # network (kombify.me tunnel mode: http://stackkit-remote-listener.internal:8000).
    networks:
      basement-core: {}
      basement-control: {}
      remote-connector:
        aliases: ["stackkit-remote-listener.internal"]
  # Pocket ID runs only on the homelab's Authority (identity target §4): a
  # joined server's core leaves the identity-authority profile inactive and
  # its TinyAuth signs in against the Authority's Pocket ID.
  pocketid:
    profiles: ["identity-authority"]
    image: ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091@sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -600
    mem_limit: 512m
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/basement-runtime/pocketid.env"]
    user: "65532:65532"
    volumes: [pocketid-data:/app/data, pocketid-cache:/app/cache]
    ports: ["127.0.0.1:1411:1411"]
    healthcheck:
      test: ["CMD", "/app/pocket-id", "healthcheck"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 10s
    labels:
      - traefik.enable=true
      - traefik.http.routers.pocketid.rule=Host(` + "`id.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.pocketid.entrypoints=websecure
      - traefik.http.routers.pocketid.tls=true
      - traefik.http.routers.pocketid.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.pocketid.middlewares=stackkit-passkey-guard@docker
      # The sign-in surface on the remote listener; for the identity
      # administration on this host the Access Gate asks for the browser
      # session or proof of an Owner's or admin's device.
      - traefik.http.routers.pocketid-remote.rule=Host(` + "`id.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.pocketid-remote.entrypoints=remote
      - traefik.http.routers.pocketid-remote.middlewares=stackkit-passkey-guard@docker
      - traefik.http.routers.pocketid-remote.service=pocketid
` + pocketIDPasskeyGuardMiddleware + `      - traefik.http.routers.pocketid-proof.rule=` + pocketIDProofRule + `
      - traefik.http.routers.pocketid-proof.entrypoints=websecure
      - traefik.http.routers.pocketid-proof.tls=true
      - traefik.http.routers.pocketid-proof.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.pocketid-proof.service=stackkit-gate
      - traefik.http.routers.pocketid-proof-remote.rule=` + pocketIDProofRule + `
      - traefik.http.routers.pocketid-proof-remote.entrypoints=remote
      - traefik.http.routers.pocketid-proof-remote.service=stackkit-gate
      - io.stackkit.remote-listener=true
      - traefik.http.services.pocketid.loadbalancer.server.port=1411
    networks: [basement-core]
  tinyauth:
    image: ghcr.io/tinyauthapp/tinyauth:v5.1.2@sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -500
    mem_limit: 256m
    # No depends_on Pocket ID: a joined core has no Pocket ID service, and
    # TinyAuth reaches its provider only at sign-in.
    # On a joined server the Authority's Pocket ID host answers at the
    # Owner-signed LAN address of its trust bundle; an Authority maps nothing.
    extra_hosts:
      - "${STACKKIT_IDENTITY_AUTHORITY_HOST:-authority.invalid}=${STACKKIT_IDENTITY_AUTHORITY_ADDRESS:-127.0.0.1}"
    env_file:
      - path: "${STACKKIT_CUSTODY_DIR:?}/basement-runtime/tinyauth.env"
      - path: "${STACKKIT_CUSTODY_DIR:?}/tinyauth-pocketid/tinyauth.env"
        required: false
    environment:
      # Go honors SSL_CERT_FILE, so provider TLS verifies against the kit
      # step-ca root alongside the system pool.
      SSL_CERT_FILE: /step-ca/root.crt
      TINYAUTH_AUTH_ACLS_POLICY: deny
      # Use renews a session, so only this ends a removed person's open one.
      TINYAUTH_AUTH_SESSIONMAXLIFETIME: "3600"
      # Login admission is separate from exact-host application group ACLs.
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_WHITELIST: "/.*/"
      TINYAUTH_LABELPROVIDER: none
      # stackkit-tinyauth-route-acls
    volumes:
      - tinyauth-data:/data
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/step-ca/certs/root_ca.crt:/step-ca/root.crt:ro
    ports: ["127.0.0.1:4000:3000"]
    healthcheck:
      test: ["CMD", "tinyauth", "healthcheck"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 10s
    labels:
      - traefik.enable=true
      - traefik.http.routers.tinyauth.rule=Host(` + "`auth.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.tinyauth.entrypoints=websecure
      - traefik.http.routers.tinyauth.tls=true
      - traefik.http.routers.tinyauth.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.services.tinyauth.loadbalancer.server.port=3000
      # TinyAuth runs on the LAN listener only, after the Access Gate; its
      # parent-domain cookie is never a remote credential.
      - traefik.http.middlewares.stackkit-forward-auth.forwardauth.address=http://tinyauth:3000/api/auth/traefik
      - traefik.http.middlewares.stackkit-forward-auth.forwardauth.trustForwardHeader=false
      - traefik.http.middlewares.stackkit-forward-auth.forwardauth.authResponseHeaders=remote-user,remote-sub,remote-name,remote-email,remote-groups
    networks: [basement-core]
  step-ca:
    image: smallstep/step-ca:0.30.2@sha256:a2b17872915c193259b75a5474c398326f41bd199f0842093e52cf4182bc8270
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -700
    mem_limit: 256m
    user: "0:0"
    command: ["/usr/local/bin/step-ca", "--password-file", "/home/step/secrets/password", "/home/step/config/ca.json"]
    volumes:
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/step-ca:/home/step:ro
      - step-ca-db:/home/step/db
    ports: ["127.0.0.1:9000:9000"]
    dns: ["0.0.0.0"]
    healthcheck:
      test: ["CMD", "step", "ca", "health", "--ca-url", "https://ca.{{STACKKIT_DOMAIN}}:9000", "--root", "/home/step/certs/root_ca.crt"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 10s
    networks:
      basement-core:
        aliases: ["ca.{{STACKKIT_DOMAIN}}"]
  lan-dns:
    image: docker.io/klutchell/unbound:1.26.1@sha256:9a3939ca33d6d3b42b81a70391bb8e43f0a08d2bd7a3fdffb43d427493345c36
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -700
    mem_limit: 256m
    volumes:
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/lan-dns/a-records.conf:/etc/unbound/custom.conf.d/a-records.conf:ro
    ports: ["0.0.0.0:53:53/udp", "0.0.0.0:53:53"]
    healthcheck:
      test: ["CMD", "drill", "@127.0.0.1", "localhost", "A"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s
    networks: [basement-core]
  kopia-agent:
    image: docker.io/kopia/kopia:0.18.2@sha256:b6cb1f09a5fa832a320ee06d7803e82cdd7f69ac6f61d76a0d55fbbf1495c043
    hostname: ` + localbackuppolicy.Hostname + `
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
      - /var/lib/docker/volumes/stackkit-basement-core_pocketid-data/_data:/source/docker-volumes/stackkit-basement-core_pocketid-data/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_step-ca-db/_data:/source/docker-volumes/stackkit-basement-core_step-ca-db/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_tinyauth-data/_data:/source/docker-volumes/stackkit-basement-core_tinyauth-data/_data:ro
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
    networks: [basement-backup]
  hub:
    image: docker.io/library/nginx:alpine@sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -300
    mem_limit: 256m
    depends_on: [tinyauth]
    command:
      - /bin/sh
      - -ec
      - |
        printf '%s\n' '<!doctype html><title>StackKit Basement Hub</title><h1>StackKit Basement</h1><p>Adding a phone or laptop? Public-domain and kombify.me names use this HTTPS Hub directly without custom DNS or CA setup; enroll each device at <a href="/device/">/device/</a> to reach private apps. For explicit local-only home names, <a href="/device/setup">open second-device setup</a> for the LAN address and DNS/CA instructions.</p><ul><li><a href="https://id.{{STACKKIT_DOMAIN}}/settings/admin/users">People and groups</a></li></ul>' > /usr/share/nginx/html/index.html
        printf '%s\n' '{"status":"ok","service":"basement-hub"}' > /usr/share/nginx/html/healthz
        printf '%s\n' '{"apiVersion":"stackkit.service-verification/v1","status":"pending","authority":"stackkit verify"}' > /usr/share/nginx/html/verification
        exec nginx -g 'daemon off;'
    labels:
      - traefik.enable=true
      - traefik.http.routers.hub.rule=Host(` + "`base.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.hub.entrypoints=websecure
      - traefik.http.routers.hub.tls=true
      - traefik.http.routers.hub.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.hub.middlewares=stackkit-access-gate-lan@docker,stackkit-forward-auth@docker
      # Server administration away from home: the Access Gate of the remote
      # entrypoint asks for the same person, device and group.
      - traefik.http.routers.hub-remote.rule=Host(` + "`base.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.hub-remote.entrypoints=remote
      - traefik.http.routers.hub-remote.service=hub
      - io.stackkit.remote-listener=true
      - traefik.http.services.hub.loadbalancer.server.port=80
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1/healthz | grep '\"status\":\"ok\"'"]
      interval: 5s
      timeout: 2s
      retries: 12
      start_period: 5s
    networks: [basement-core]
` + basementStackKitServerComposeService + `networks:
  basement-core:
    name: stackkit-basement-core
  basement-control:
    name: stackkit-basement-control
    internal: true
  basement-backup:
    name: stackkit-basement-backup
    internal: true
  # Relay and tunnel connectors join only this network: it holds the remote
  # router and nothing else, and the Home firewall drops everything the
  # bridge sends to the host or a private address.
  remote-connector:
    name: stackkit-remote-connector
    driver_opts:
      com.docker.network.bridge.name: skremote0
volumes:
  pocketid-data: {}
  pocketid-cache: {}
  tinyauth-data: {}
  step-ca-db: {}
  kopia-repository: {}
  kopia-config: {}
  kopia-cache: {}
  kopia-restore-staging: {}
  basement-tls-acme: {}
`

type basementCoreRenderer struct {
	contract  RendererContract
	unitID    string
	outputRef string
	render    func(RenderUnit) []byte
}

type closedLocalCoreEndpoint struct {
	port        int
	healthRef   string
	privilege   string
	ingressAuth string
}

type closedLocalCoreProfile struct {
	displayName      string
	moduleID         string
	runtimeEngine    string
	imageRef         string
	imageDigest      string
	entryComponent   string
	componentsJSON   string
	serviceEndpoints map[string]closedLocalCoreEndpoint
	renderCompose    func(string) []byte
}

// basementDefaultDomain mirrors basement-kit/stackfile.cue. Enrolled devices
// resolve this private domain through the scoped LAN-DNS profile.
const basementDefaultDomain = "lab.home"

// Two or more labels: the login session cookie is scoped to the domain, so a
// single label (a public suffix under the default rule) cannot carry a login.
var basementDomainPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+)$`)

// ValidateBasementCoreLiteComposeArtifact validates the Lite artifact against
// the same immutable renderer family while preserving Lite's reduced service
// graph and output contract.
func ValidateBasementCoreLiteComposeArtifact(content []byte) bool {
	return validateBasementCoreComposeArtifact(content, RenderBasementCoreLiteComposeForDomain, basementCoreLiteModuleID)
}

var basementCoreIDHostPattern = regexp.MustCompile("id\\.([a-z0-9.-]+)`")

func validateBasementCoreComposeArtifact(content []byte, render func(string) []byte, coreModuleRef string) bool {
	match := basementCoreIDHostPattern.FindSubmatch(content)
	if len(match) != 2 {
		return false
	}
	expected := render(string(match[1]))
	var document struct {
		Services map[string]struct {
			Ports []string `yaml:"ports"`
			DNS   []string `yaml:"dns"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(content, &document) != nil {
		return false
	}
	boundAddress := ""
	for _, binding := range document.Services["lan-dns"].Ports {
		value := strings.TrimSuffix(strings.TrimSuffix(binding, "/udp"), ":53:53")
		address, err := netip.ParseAddr(strings.Trim(value, "[]"))
		if err != nil || (!address.IsUnspecified() && (!address.Unmap().IsGlobalUnicast() || address.Unmap().IsLoopback())) {
			return false
		}
		if boundAddress != "" && boundAddress != address.String() {
			return false
		}
		boundAddress = address.String()
		expected = bytes.ReplaceAll(expected, []byte("0.0.0.0:53:53"), []byte(value+":53:53"))
	}
	// The Home device enrollment listener is published on the same site
	// address as the resolver and nowhere else.
	for _, binding := range document.Services["stackkit-server"].Ports {
		value, enroll := strings.CutSuffix(binding, ":9443:9443")
		if !enroll {
			continue
		}
		address, err := netip.ParseAddr(strings.Trim(value, "[]"))
		if err != nil || address.String() != boundAddress {
			return false
		}
		expected = bytes.ReplaceAll(expected, []byte("0.0.0.0:9443:9443"), []byte(value+":9443:9443"))
	}
	if len(document.Services["step-ca"].DNS) != 1 || document.Services["step-ca"].DNS[0] != boundAddress {
		return false
	}
	expected = bytes.ReplaceAll(expected, []byte(`dns: ["0.0.0.0"]`), []byte(`dns: ["`+boundAddress+`"]`))
	core, err := localbackuppolicy.GovernedSourceForCoreModule(coreModuleRef)
	if err != nil {
		return false
	}
	expected = alignKopiaSourceVolumeBinds(content, expected, core)
	stripped, ok := stripTinyAuthRouteACLs(stripCoreJoinedStateListener(content))
	stripped, profileOK := stripStackKitServerDataProfile(stripped)
	return expected != nil && ok && profileOK && bytes.Equal(stripped, expected)
}

// BasementCoreServiceContract is the secret-free, pinned service identity
// enforced again by the local runtime owner before Docker can be reached.
type BasementCoreServiceContract struct {
	Ref         string
	ImageRef    string
	ImageDigest string
	// HealthRequired is false only for image-health components that declare no
	// executable Compose healthcheck. Every command/HTTP health contract must
	// be observed as healthy before readiness can pass.
	HealthRequired bool
}

func basementCoreContract(kind, templateRef, schema string) RendererContract {
	sum := sha256.Sum256([]byte(schema + tinyAuthRouteACLContractSalt + coreDataProfileContractSalt + coreJoinedStateContractSalt))
	return RendererContract{
		Kind: kind, RendererRef: basementCoreRendererRef, TemplateRef: templateRef,
		Version: basementCoreVersion, ContractHash: "sha256:" + hex.EncodeToString(sum[:]),
	}
}

// basementCorePayloadOpenTofuRenderer wraps the exact Compose bytes the
// Basement Compose pipeline emits for the same unit. The runtime directory
// and Compose project are the native ones.
func basementCorePayloadOpenTofuRenderer(inner basementCoreRenderer, compose func(context.Context, RenderUnit) ([]UnitOutput, error)) composePayloadOpenTofuRenderer {
	return composePayloadOpenTofuRenderer{
		contract: inner.contract, outputRef: inner.outputRef,
		resourcePrefix: basementCoreOpenTofuResourcePrefix, projectName: basementCoreComposeProjectName,
		compose: func(ctx context.Context, unit RenderUnit) ([]byte, error) {
			outputs, err := compose(ctx, unit)
			if err != nil {
				return nil, err
			}
			return outputs[0].Bytes, nil
		},
	}
}

func validateClosedLocalCoreUnitOutputs(unit RenderUnit, contract RendererContract, unitID string, outputRefs []string, profile closedLocalCoreProfile) ([]byte, error) {
	path := "resolvedPlan.modules." + profile.moduleID + ".renderUnits." + unitID
	domain, hasDomain := unit.NetworkDomainBase()
	if !hasDomain || !basementDomainPattern.MatchString(domain) {
		return nil, fail(ErrInvalidPlan, "resolvedPlan.network.configuration.domain.base", "%s requires a canonical resolved network domain", profile.displayName)
	}
	if unit.ModuleID() != profile.moduleID || unit.ID() != unitID {
		return nil, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", profile.moduleID, unitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef ||
		unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version ||
		unit.ContractHash() != contract.ContractHash {
		return nil, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered %s contract", profile.displayName)
	}
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "stackkit" {
		return nil, fail(ErrInvalidPlan, path+".runtime", "%s requires exact container/stackkit delivery", profile.displayName)
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entry, hasEntry := unit.RuntimeEntryComponentRef()
	if !hasEngine || engine != profile.runtimeEngine || !hasImage || imageRef != profile.imageRef ||
		!hasDigest || imageDigest != profile.imageDigest || !hasEntry || entry != profile.entryComponent {
		return nil, fail(ErrInvalidPlan, path+".runtime", "runtime identity differs from the governed %s graph", profile.displayName)
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode ||
		unit.InstanceID() != unitID+"-node-"+nodeRef ||
		!containsExact(unit.LogicalSiteRefs(), siteRef) ||
		!containsExact(unit.LogicalNodeRefs(), nodeRef) {
		return nil, fail(ErrInvalidPlan, path+".instances", "%s requires one exact node-local target", profile.displayName)
	}
	if err := validateClosedLocalCoreInputs(unit, path, profile.displayName, profile.moduleID, true, true); err != nil {
		return nil, err
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) ||
		!emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return nil, fail(ErrInvalidPlan, path+".interfaces", "%s renderer receives no provider or privileged host authority", profile.displayName)
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil ||
		placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return nil, fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	if outputs := unit.DeclaredOutputs(); !exactStringList(outputs, outputRefs) {
		return nil, fail(ErrInvalidPlan, path+".outputs", "requires exactly the governed outputs")
	}
	if err := validateClosedLocalCoreComponents(unit.RuntimeComponentsJSON(), profile.componentsJSON, path+".runtime.components", profile.displayName); err != nil {
		return nil, err
	}
	var endpoints []rawModuleServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != len(profile.serviceEndpoints) {
		return nil, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires the exact governed %s service endpoints", profile.displayName)
	}
	expectedEndpoints := make(map[string]closedLocalCoreEndpoint, len(profile.serviceEndpoints))
	for ref, endpoint := range profile.serviceEndpoints {
		expectedEndpoints[ref] = endpoint
	}
	for _, endpoint := range endpoints {
		ingressAuth := endpoint.IngressAuth
		if ingressAuth == "" {
			ingressAuth = "native"
		}
		expected, ok := expectedEndpoints[endpoint.ServiceRef]
		if !ok || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != expected.port ||
			endpoint.RequiredPrivilege != expected.privilege || ingressAuth != expected.ingressAuth ||
			endpoint.OriginSelector != "control-authority-site" ||
			endpoint.HealthRef != expected.healthRef ||
			!exactStringList(endpoint.AllowedIngressProtocols, []string{"http", "https"}) ||
			!exactStringList(endpoint.AllowedExposures, []string{"local", "remote-private"}) {
			return nil, fail(ErrInvalidPlan, path+".serviceEndpoints", "%s service route differs from the closed local contract", profile.displayName)
		}
		delete(expectedEndpoints, endpoint.ServiceRef)
	}
	if len(expectedEndpoints) != 0 {
		return nil, fail(ErrInvalidPlan, path+".serviceEndpoints", "%s service endpoint set is incomplete", profile.displayName)
	}
	siteBound, err := renderCoreJoinedStateListener(unit, renderSiteListenerBindings(unit, profile.renderCompose(domain)))
	if err != nil {
		return nil, err
	}
	if err := validateRuntimeListenerComposeParity(unit.RuntimeListenersJSON(), siteBound, path+".runtimeListeners"); err != nil {
		return nil, err
	}
	return siteBound, nil
}

const (
	maxCachedExpectedCoreComponentEntries = 16
	maxCachedExpectedCoreComponentKeyLen  = 256 * 1024
)

var expectedCoreComponentsCache struct {
	mu      sync.RWMutex
	entries map[string][]byte
}

func canonicalExpectedCoreComponents(expectedJSON, path, displayName string) ([]byte, error) {
	if len(expectedJSON) <= maxCachedExpectedCoreComponentKeyLen {
		expectedCoreComponentsCache.mu.RLock()
		cached, ok := expectedCoreComponentsCache.entries[expectedJSON]
		expectedCoreComponentsCache.mu.RUnlock()
		if ok {
			return cached, nil
		}
	}
	var expected []map[string]any
	if err := json.Unmarshal([]byte(expectedJSON), &expected); err != nil {
		return nil, wrap(ErrRendererFailure, path, "decode built-in "+displayName+" contract", err)
	}
	normalizeBasementCoreComponentSets(expected)
	sort.Slice(expected, func(i, j int) bool {
		return componentSortString(expected[i]["id"]) < componentSortString(expected[j]["id"])
	})
	expectedCanonical, err := json.Marshal(expected)
	if err != nil {
		return nil, wrap(ErrRendererFailure, path, "canonicalize built-in Basement core contract", err)
	}
	if len(expectedJSON) <= maxCachedExpectedCoreComponentKeyLen {
		expectedCoreComponentsCache.mu.Lock()
		if expectedCoreComponentsCache.entries == nil {
			expectedCoreComponentsCache.entries = make(map[string][]byte, 4)
		}
		if len(expectedCoreComponentsCache.entries) < maxCachedExpectedCoreComponentEntries {
			expectedCoreComponentsCache.entries[expectedJSON] = expectedCanonical
		}
		expectedCoreComponentsCache.mu.Unlock()
	}
	return expectedCanonical, nil
}

func validateClosedLocalCoreComponents(data []byte, expectedJSON, path, displayName string) error {
	var actual []map[string]any
	if err := json.Unmarshal(data, &actual); err != nil {
		return wrap(ErrInvalidPlan, path, "decode Basement core components", err)
	}
	expectedCanonical, err := canonicalExpectedCoreComponents(expectedJSON, path, displayName)
	if err != nil {
		return err
	}
	normalizeBasementCoreComponentSets(actual)
	sort.Slice(actual, func(i, j int) bool {
		return componentSortString(actual[i]["id"]) < componentSortString(actual[j]["id"])
	})
	actualCanonical, err := json.Marshal(actual)
	if err != nil {
		return wrap(ErrInvalidPlan, path, "canonicalize Basement core components", err)
	}
	if !bytes.Equal(actualCanonical, expectedCanonical) {
		actualHash := sha256.Sum256(actualCanonical)
		expectedHash := sha256.Sum256(expectedCanonical)
		return fail(
			ErrInvalidPlan, path,
			"component graph digest sha256:%s differs from governed digest sha256:%s",
			hex.EncodeToString(actualHash[:]), hex.EncodeToString(expectedHash[:]),
		)
	}
	return nil
}

func componentSortString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func normalizeBasementCoreComponentSets(components []map[string]any) {
	for _, component := range components {
		for _, field := range []string{"dependsOn", "networkRefs"} {
			values, _ := component[field].([]any)
			sort.Slice(values, func(i, j int) bool { return componentSortString(values[i]) < componentSortString(values[j]) })
		}
		volumes, _ := component["volumes"].([]any)
		sort.Slice(volumes, func(i, j int) bool {
			left, _ := volumes[i].(map[string]any)
			right, _ := volumes[j].(map[string]any)
			return componentSortString(left["id"]) < componentSortString(right["id"])
		})
	}
}
