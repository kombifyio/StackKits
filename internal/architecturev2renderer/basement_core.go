package architecturev2renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"gopkg.in/yaml.v3"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	basementCoreModuleID = "stackkits-basement-core-runtime"

	basementCoreComposeUnitID      = "compose"
	basementCoreComposeTemplateRef = "builtin://basement/core/compose/v1.yaml"
	basementCoreComposeOutputRef   = "platform/basement-core/compose.yaml"

	basementCoreOpenTofuUnitID      = "opentofu"
	basementCoreOpenTofuTemplateRef = "builtin://basement/core/opentofu/v1.tf"
	basementCoreOpenTofuOutputRef   = "platform/basement-core/main.tf"

	basementCoreRendererRef = "stackkit"
	basementCoreVersion     = "1.0.0"

	// basementCoreComposeProjectName and the runtime directory basement-core
	// are shared by Basement core and Lite in the native executor.
	basementCoreComposeProjectName     = "stackkit-basement-core"
	basementCoreOpenTofuResourcePrefix = "basement_core"
)

const basementCoreComposeSchema = `stackkit.basement-core-compose/v1|artifact-revision:42|resolved-network-domain:required|runtime-listeners:catalog-bound,direct-loopback-only-except-router-lan-dns-and-home-enroll|services:router,socket-proxy,pocketid,tinyauth,step-ca,lan-dns,coolify,coolify-postgres,coolify-redis,coolify-realtime,kopia-agent,hub,stackkit-server|networks:basement-core-host-reachable,basement-control-internal,basement-backup-internal-no-peer|coolify-control-plane:owner-signed-local-hub-404|coolify-hosts:closed-dual-stack-sinkholes|kopia:idle-owner-command,deterministic-source-hostname,read-only-managed-volume-allowlist,owner-local-repository,isolated-restore-staging,internal-no-peer|hub-endpoints:healthz,verification|healthchecks:container-and-module|credentials:service-scoped-owner-signed-runtime-custody|step-ca:owner-rooted-online-intermediate,lan-dns-resolved-acme-challenges|trust:step-ca-root-for-tinyauth|contact:owner-custody-email|ingress:forward-auth-bound,websecure-step-ca|mcp:base-host-path-native-token-file,router-ratelimit,file-credentials,pinned-workspace|service-lifecycle:stackkits-local|server-provider-lifecycle:not-owned|mem-limit:catalog-resources|listener-site-address:inventory-bound|acme-leaf-duration:24h-renew-before6h-health-grace10m|komodo-control:private8443,tls13,kit-ca|home-device-enroll:lan9443,tls13,step-ca-server-leaf|access-gate:lan-gate-before-tinyauth,remote-router-entrypoint-gate,connector-network-remote-listener-only|identity-workspace:verification-custody,site-network-recorded,core-network-pocketid,hub-device-client-8084|identity-signer:host-unix-socket,peer-uid,listener-csr-own-names,recovery-forward|access-gate-headers:app-pass-stripped,app-oidc-stripped,cf-stripped-remote|remote-listener-alias:stackkit-remote-listener.internal|lan-name-tls:custody-mount-read-only|public-name-tls:custody-mount-read-only,acme-store-after-public-certificate,core-routes-no-step-ca-resolver-while-public-certificate,router-policy-directory-atomic|identity-placement:authority-profile-pocketid,joined-tinyauth-authority-issuer-lan-host,step-ca-ca-host-alias|gate-launch-router:per-host-well-known|access-gate-mcp:agent-class-lan-remote|own-application-custody:read-only-public-key-verified,isolated-router-networks|router-diagnostics:container-loopback-node-exec`
const basementCoreOpenTofuSchema = `stackkit.basement-core-opentofu/v1|artifact-revision:45|compose-payload:byte-identical,runtime-dir-root,up-replace-without-down,down-on-destroy-only,project-stackkit-basement-core,local-provider-2.5.3,opentofu-1.12|resolved-network-domain:required|runtime-listeners:catalog-bound,direct-loopback-only-except-router-lan-dns-and-home-enroll|local-file:compose|terraform-data:docker-compose-up-wait|networks:basement-core-host-reachable,basement-control-internal,basement-backup-internal-no-peer|coolify-control-plane:owner-signed-local-hub-404|coolify-hosts:closed-dual-stack-sinkholes|kopia:idle-owner-command,deterministic-source-hostname,read-only-managed-volume-allowlist,owner-local-repository,isolated-restore-staging,internal-no-peer|healthchecks:docker-compose-wait|credentials:service-scoped-owner-signed-runtime-custody|step-ca:owner-rooted-online-intermediate,lan-dns-resolved-acme-challenges|trust:step-ca-root-for-tinyauth|contact:owner-custody-email|ingress:forward-auth-bound,websecure-step-ca|mcp:base-host-path-native-token-file,router-ratelimit,file-credentials,pinned-workspace|service-lifecycle:stackkits-local|server-provider-lifecycle:not-owned|mem-limit:catalog-resources|listener-site-address:inventory-bound|acme-leaf-duration:24h-renew-before6h-health-grace10m|komodo-control:private8443,tls13,kit-ca|home-device-enroll:lan9443,tls13,step-ca-server-leaf|access-gate:lan-gate-before-tinyauth,remote-router-entrypoint-gate,connector-network-remote-listener-only|identity-workspace:verification-custody,site-network-recorded,core-network-pocketid,hub-device-client-8084|identity-signer:host-unix-socket,peer-uid,listener-csr-own-names,recovery-forward|access-gate-headers:app-pass-stripped,app-oidc-stripped,cf-stripped-remote|remote-listener-alias:stackkit-remote-listener.internal|lan-name-tls:custody-mount-read-only|public-name-tls:custody-mount-read-only,acme-store-after-public-certificate,core-routes-no-step-ca-resolver-while-public-certificate,router-policy-directory-atomic|identity-placement:authority-profile-pocketid,joined-tinyauth-authority-issuer-lan-host,step-ca-ca-host-alias|gate-launch-router:per-host-well-known|access-gate-mcp:agent-class-lan-remote|own-application-custody:read-only-public-key-verified,isolated-router-networks|router-diagnostics:container-loopback-node-exec`

// basementCoreComponentsJSON is the closed component graph accepted by both
// target-specific renderers. It mirrors the CUE catalog and intentionally
// contains image identities and runtime topology, but no credential material.
const basementCoreComponentsJSON = `[
{"id":"router","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/traefik/traefik:v3","digest":"sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"},"dependsOn":["socket-proxy"],"networkRefs":["basement-core","basement-control"],"health":{"kind":"http","path":"/ping","port":8080},"resources":{"memoryLimit":"256m"}},
{"id":"router-remote","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/traefik/traefik:v3","digest":"sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"},"dependsOn":["socket-proxy","stackkit-server"],"networkRefs":["basement-core","basement-control","remote-connector"],"health":{"kind":"http","path":"/ping","port":8080},"resources":{"memoryLimit":"128m"}},
{"id":"socket-proxy","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tecnativa/docker-socket-proxy:v0.4.2","digest":"sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"},"dependsOn":[],"networkRefs":["basement-control"],"health":{"kind":"image"},"resources":{"memoryLimit":"128m"}},
{"id":"pocketid","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091","digest":"sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c"},"dependsOn":[],"networkRefs":["basement-core"],"volumes":[{"id":"pocketid-data","target":"/app/data","class":"persistent","backup":true},{"id":"pocketid-cache","target":"/app/cache","class":"cache","backup":false}],"health":{"kind":"command","command":["/app/pocket-id","healthcheck"]},"resources":{"memoryLimit":"512m"}},
{"id":"tinyauth","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tinyauthapp/tinyauth:v5.1.2","digest":"sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"},"dependsOn":["pocketid"],"networkRefs":["basement-core"],"volumes":[{"id":"tinyauth-data","target":"/data","class":"persistent","backup":true}],"health":{"kind":"command","command":["tinyauth","healthcheck"]},"resources":{"memoryLimit":"256m"}},
{"id":"step-ca","role":"application","lifecycle":"daemon","image":{"ref":"smallstep/step-ca:0.30.2","digest":"sha256:a2b17872915c193259b75a5474c398326f41bd199f0842093e52cf4182bc8270"},"dependsOn":[],"networkRefs":["basement-core"],"volumes":[{"id":"step-ca-db","target":"/home/step/db","class":"persistent","backup":true}],"health":{"kind":"http","path":"/health","port":9000},"resources":{"memoryLimit":"256m"}},
{"id":"lan-dns","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/klutchell/unbound:1.26.1","digest":"sha256:9a3939ca33d6d3b42b81a70391bb8e43f0a08d2bd7a3fdffb43d427493345c36"},"dependsOn":[],"networkRefs":["basement-core"],"health":{"kind":"command","command":["drill","@127.0.0.1","localhost","A"]},"resources":{"memoryLimit":"256m"}},
{"id":"coolify","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/coollabsio/coolify:4.1.2","digest":"sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f"},"dependsOn":["coolify-postgres","coolify-redis","coolify-realtime"],"networkRefs":["basement-core","basement-control"],"environment":{"AUTOUPDATE":"false","CDN_URL":"http://hub/.stackkit/offline/coolify/cdn","VERSIONS_URL":"http://hub/.stackkit/offline/coolify/versions.json","UPGRADE_SCRIPT_URL":"http://hub/.stackkit/offline/coolify/upgrade.sh","RELEASES_URL":"http://hub/.stackkit/offline/coolify/releases.json"},"volumes":[{"id":"coolify-data","target":"/var/www/html/storage","class":"persistent","backup":true},{"id":"coolify-ssh","target":"/var/www/html/storage/app/ssh","class":"persistent","backup":true},{"id":"coolify-applications","target":"/var/www/html/storage/app/applications","class":"persistent","backup":true},{"id":"coolify-databases","target":"/var/www/html/storage/app/databases","class":"persistent","backup":true},{"id":"coolify-services","target":"/var/www/html/storage/app/services","class":"persistent","backup":true},{"id":"coolify-backups","target":"/var/www/html/storage/app/backups","class":"persistent","backup":true}],"health":{"kind":"http","path":"/api/health","port":8080},"resources":{"memoryLimit":"1g"}},
{"id":"coolify-postgres","role":"database","lifecycle":"daemon","image":{"ref":"docker.io/library/postgres:15-alpine","digest":"sha256:3d0f7584ed7d04e27fa050d6683a74746608faf21f202be78460d679cc56461f"},"dependsOn":[],"networkRefs":["basement-control"],"volumes":[{"id":"coolify-postgres-data","target":"/var/lib/postgresql/data","class":"persistent","backup":true}],"health":{"kind":"command","command":["pg_isready","-U","coolify"]},"resources":{"memoryLimit":"512m"}},
{"id":"coolify-redis","role":"cache","lifecycle":"daemon","image":{"ref":"docker.io/library/redis:7-alpine","digest":"sha256:6ab0b6e7381779332f97b8ca76193e45b0756f38d4c0dcda72dbb3c32061ab99"},"dependsOn":[],"networkRefs":["basement-control"],"volumes":[{"id":"coolify-redis-data","target":"/data","class":"persistent","backup":true}],"health":{"kind":"command","command":["redis-cli","ping"]},"resources":{"memoryLimit":"256m"}},
{"id":"coolify-realtime","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/coollabsio/coolify-realtime:1.0.16","digest":"sha256:b5bb9d1c95d9b4ca59773b82d1e1a2bf4ccac5fbed33be19b9b3906574db3629"},"dependsOn":["coolify-redis"],"networkRefs":["basement-control"],"health":{"kind":"http","path":"/ready","port":6001}},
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
    depends_on: [socket-proxy]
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
      # The sign-in surface on the remote listener; the Access Gate keeps
      # the identity administration on this host LAN-bound.
      - traefik.http.routers.pocketid-remote.rule=Host(` + "`id.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.pocketid-remote.entrypoints=remote
      - traefik.http.routers.pocketid-remote.service=pocketid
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
      test: ["CMD", "step-ca", "version"]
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
  coolify-postgres:
    image: docker.io/library/postgres:15-alpine@sha256:3d0f7584ed7d04e27fa050d6683a74746608faf21f202be78460d679cc56461f
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -700
    mem_limit: 512m
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/basement-runtime/coolify.env"]
    volumes: [coolify-postgres-data:/var/lib/postgresql/data]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U $${DB_USERNAME} -d $${DB_DATABASE:-coolify}"]
      interval: 5s
      timeout: 2s
      retries: 12
      start_period: 10s
    networks: [basement-control]
  coolify-redis:
    image: docker.io/library/redis:7-alpine@sha256:6ab0b6e7381779332f97b8ca76193e45b0756f38d4c0dcda72dbb3c32061ab99
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -400
    mem_limit: 256m
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/basement-runtime/coolify.env"]
    command: ["sh", "-c", "exec redis-server --save 20 1 --loglevel warning --requirepass \"$${REDIS_PASSWORD}\""]
    volumes: [coolify-redis-data:/data]
    healthcheck:
      test: ["CMD-SHELL", "redis-cli -a $${REDIS_PASSWORD} ping | grep PONG"]
      interval: 5s
      timeout: 2s
      retries: 12
      start_period: 10s
    networks: [basement-control]
  coolify-realtime:
    image: ghcr.io/coollabsio/coolify-realtime:1.0.16@sha256:b5bb9d1c95d9b4ca59773b82d1e1a2bf4ccac5fbed33be19b9b3906574db3629
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -100
    depends_on: [coolify-redis]
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/basement-runtime/coolify.env"]
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1:6001/ready && wget -qO- http://127.0.0.1:6002/ready"]
      interval: 5s
      timeout: 2s
      retries: 12
      start_period: 10s
    networks: [basement-control]
  coolify:
    image: ghcr.io/coollabsio/coolify:4.1.2@sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -100
    mem_limit: 1g
    depends_on:
      coolify-postgres: {condition: service_healthy}
      coolify-redis: {condition: service_healthy}
      coolify-realtime: {condition: service_healthy}
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/basement-runtime/coolify.env"]
    extra_hosts:
      - "raw.githubusercontent.com=127.0.0.1"
      - "raw.githubusercontent.com=[::1]"
      - "undead.coolify.io=127.0.0.1"
      - "undead.coolify.io=[::1]"
      - "ifconfig.io=127.0.0.1"
      - "ifconfig.io=[::1]"
      - "cdn.coollabs.io=127.0.0.1"
      - "cdn.coollabs.io=[::1]"
      - "host.docker.internal=host-gateway"
    volumes:
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/coolify.env:/var/www/html/.env:ro
      - coolify-data:/var/www/html/storage
      - coolify-ssh:/var/www/html/storage/app/ssh
      - coolify-applications:/var/www/html/storage/app/applications
      - coolify-databases:/var/www/html/storage/app/databases
      - coolify-services:/var/www/html/storage/app/services
      - coolify-backups:/var/www/html/storage/app/backups
    ports: ["127.0.0.1:8000:8080"]
    healthcheck:
      test: ["CMD-SHELL", "curl --fail http://127.0.0.1:8080/api/health"]
      interval: 5s
      timeout: 2s
      retries: 12
      start_period: 10s
    labels:
      - traefik.enable=true
      - traefik.http.routers.coolify.rule=Host(` + "`coolify.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.coolify.entrypoints=websecure
      - traefik.http.routers.coolify.tls=true
      - traefik.http.routers.coolify.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.coolify.middlewares=stackkit-access-gate-lan@docker,stackkit-forward-auth@docker
      - traefik.http.services.coolify.loadbalancer.server.port=8080
    networks: [basement-core, basement-control]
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
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-applications/_data:/source/docker-volumes/stackkit-basement-core_coolify-applications/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-backups/_data:/source/docker-volumes/stackkit-basement-core_coolify-backups/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-data/_data:/source/docker-volumes/stackkit-basement-core_coolify-data/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-databases/_data:/source/docker-volumes/stackkit-basement-core_coolify-databases/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-postgres-data/_data:/source/docker-volumes/stackkit-basement-core_coolify-postgres-data/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-redis-data/_data:/source/docker-volumes/stackkit-basement-core_coolify-redis-data/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-services/_data:/source/docker-volumes/stackkit-basement-core_coolify-services/_data:ro
      - /var/lib/docker/volumes/stackkit-basement-core_coolify-ssh/_data:/source/docker-volumes/stackkit-basement-core_coolify-ssh/_data:ro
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
        printf '%s\n' '<!doctype html><title>StackKit Basement Hub</title><h1>StackKit Basement</h1><p>Adding a phone or laptop? Public-domain and kombify.me names use this HTTPS Hub directly without custom DNS or CA setup; enroll each device at <a href="/device/">/device/</a> to reach private apps. For explicit local-only home names, <a href="/device/setup">open second-device setup</a> for the LAN address and DNS/CA instructions.</p><ul><li><a href="https://id.{{STACKKIT_DOMAIN}}">PocketID</a></li><li><a href="https://auth.{{STACKKIT_DOMAIN}}">TinyAuth</a></li><li><a href="https://coolify.{{STACKKIT_DOMAIN}}">Coolify</a></li></ul>' > /usr/share/nginx/html/index.html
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
  coolify-data: {}
  coolify-ssh: {}
  coolify-applications: {}
  coolify-databases: {}
  coolify-services: {}
  coolify-backups: {}
  coolify-postgres-data: {}
  coolify-redis-data: {}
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

func basementClosedLocalCoreProfile() closedLocalCoreProfile {
	return closedLocalCoreProfile{
		displayName: "Basement core", moduleID: basementCoreModuleID, runtimeEngine: "docker",
		imageRef:       "ghcr.io/coollabsio/coolify:4.1.2",
		imageDigest:    "sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f",
		entryComponent: "coolify", componentsJSON: basementCoreComponentsJSON,
		serviceEndpoints: map[string]closedLocalCoreEndpoint{
			"basement-hub": {port: 80, healthRef: "basement-hub-http", privilege: "admin", ingressAuth: "forward-auth"},
			"id":           {port: 1411, healthRef: "pocketid-http", privilege: "sign-in", ingressAuth: "none"},
			"auth":         {port: 3000, healthRef: "tinyauth-http", privilege: "sign-in", ingressAuth: "none"},
			"coolify":      {port: 8080, healthRef: "coolify-http", privilege: "admin", ingressAuth: "forward-auth"},
		},
		renderCompose: func(domain string) []byte { return RenderBasementCoreComposeForDomain(domain) },
	}
}

func BasementCoreComposeRendererContract() RendererContract {
	return basementCoreContract("compose", basementCoreComposeTemplateRef, basementCoreComposeSchema)
}

func BasementCoreOpenTofuRendererContract() RendererContract {
	return basementCoreContract("opentofu", basementCoreOpenTofuTemplateRef, basementCoreOpenTofuSchema)
}

// ExpectedBasementCoreComposeArtifact returns the immutable built-in Compose
// definition used by both generation and the local runtime-owner admission
// boundary. Callers receive a defensive copy.
func ExpectedBasementCoreComposeArtifact() []byte {
	return RenderBasementCoreComposeForDomain(basementDefaultDomain)
}

// basementDefaultDomain mirrors basement-kit/stackfile.cue. Enrolled devices
// resolve this private domain through the scoped LAN-DNS profile.
const basementDefaultDomain = "lab.home"

// Two or more labels: the login session cookie is scoped to the domain, so a
// single label (a public suffix under the default rule) cannot carry a login.
var basementDomainPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+)$`)

func RenderBasementCoreComposeForDomain(domain string) []byte {
	if !basementDomainPattern.MatchString(domain) {
		return nil
	}
	return []byte(strings.ReplaceAll(basementCoreCompose, "{{STACKKIT_DOMAIN}}", domain))
}

func ValidateBasementCoreComposeArtifact(content []byte) bool {
	return validateBasementCoreComposeArtifact(content, RenderBasementCoreComposeForDomain, basementCoreModuleID)
}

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
	stripped, ok := stripTinyAuthRouteACLs(content)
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

var basementCoreServiceContractsOnce = sync.OnceValue(func() []BasementCoreServiceContract {
	var components []struct {
		ID    string `json:"id"`
		Image struct {
			Ref    string `json:"ref"`
			Digest string `json:"digest"`
		} `json:"image"`
		Health struct {
			Kind string `json:"kind"`
		} `json:"health"`
	}
	if err := json.Unmarshal([]byte(basementCoreComponentsJSON), &components); err != nil {
		panic("invalid built-in Basement core component contract: " + err.Error())
	}
	result := make([]BasementCoreServiceContract, len(components))
	for index, component := range components {
		result[index] = BasementCoreServiceContract{
			Ref: component.ID, ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest,
			HealthRequired: component.Health.Kind != "image",
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Ref < result[j].Ref })
	return result
})

// BasementCoreServiceContracts returns the closed service set in stable ID
// order. The CUE-owned renderer remains the source of this projection.
func BasementCoreServiceContracts() []BasementCoreServiceContract {
	return slices.Clone(basementCoreServiceContractsOnce())
}

func basementCoreContract(kind, templateRef, schema string) RendererContract {
	sum := sha256.Sum256([]byte(schema + tinyAuthRouteACLContractSalt + coreDataProfileContractSalt))
	return RendererContract{
		Kind: kind, RendererRef: basementCoreRendererRef, TemplateRef: templateRef,
		Version: basementCoreVersion, ContractHash: "sha256:" + hex.EncodeToString(sum[:]),
	}
}

func newBasementCoreComposeRenderer() basementCoreRenderer {
	return basementCoreRenderer{
		contract: BasementCoreComposeRendererContract(), unitID: basementCoreComposeUnitID,
		outputRef: basementCoreComposeOutputRef,
		render: func(unit RenderUnit) []byte {
			domain, _ := unit.NetworkDomainBase()
			return RenderBasementCoreComposeForDomain(domain)
		},
	}
}

func newBasementCoreOpenTofuRenderer() composePayloadOpenTofuRenderer {
	inner := basementCoreRenderer{
		contract: BasementCoreOpenTofuRendererContract(), unitID: basementCoreOpenTofuUnitID,
		outputRef: basementCoreOpenTofuOutputRef, render: func(unit RenderUnit) []byte {
			domain, _ := unit.NetworkDomainBase()
			return RenderBasementCoreComposeForDomain(domain)
		},
	}
	return basementCorePayloadOpenTofuRenderer(inner, func(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
		return inner.RenderUnit(ctx, unit)
	})
}

// basementCorePayloadOpenTofuRenderer wraps the exact Compose bytes the
// Basement Compose pipeline emits for the same unit. Basement core and Lite
// share one runtime directory and Compose project natively.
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

func (r basementCoreRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	siteBound, err := validateBasementCoreUnit(unit, r.contract, r.unitID, r.outputRef)
	if err != nil {
		return nil, err
	}
	compose := renderKopiaSourceVolumeBinds(unit, siteBound)
	compose, err = renderTinyAuthRouteACLs(unit, compose)
	if err != nil {
		return nil, err
	}
	compose, err = renderStackKitServerDataProfile(unit, compose)
	if err != nil {
		return nil, err
	}
	return []UnitOutput{{Ref: r.outputRef, Bytes: compose}}, nil
}

func validateBasementCoreUnit(unit RenderUnit, contract RendererContract, unitID, outputRef string) ([]byte, error) {
	return validateBasementCoreUnitOutputs(unit, contract, unitID, []string{outputRef})
}

func validateBasementCoreUnitOutputs(unit RenderUnit, contract RendererContract, unitID string, outputRefs []string) ([]byte, error) {
	return validateClosedLocalCoreUnitOutputs(unit, contract, unitID, outputRefs, basementClosedLocalCoreProfile())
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
	if err := validateClosedLocalCoreInputs(unit, path, profile.displayName, profile.moduleID, true); err != nil {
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
	siteBound := renderSiteListenerBindings(unit, profile.renderCompose(domain))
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

func validateBasementCoreComponents(data []byte, path string) error {
	return validateClosedLocalCoreComponents(data, basementCoreComponentsJSON, path, "Basement core")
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

var _ UnitRenderer = basementCoreRenderer{}
