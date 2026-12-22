package architecturev2renderer

import (
	"context"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	cloudCoreComposeUnitID = "compose"
	cloudCoreRendererRef   = "stackkit"
)

const cloudCoreComponentsJSON = `[
{"id":"router","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/traefik/traefik:v3","digest":"sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"},"dependsOn":["socket-proxy"],"networkRefs":["cloud-core","cloud-control"],"health":{"kind":"http","path":"/ping","port":8080},"resources":{"memoryLimit":"256m"}},
{"id":"socket-proxy","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tecnativa/docker-socket-proxy:v0.4.2","digest":"sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"},"dependsOn":[],"networkRefs":["cloud-control"],"health":{"kind":"image"},"resources":{"memoryLimit":"128m"}},
{"id":"pocketid","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/pocket-id/pocket-id:v3.0.0","digest":"sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002"},"dependsOn":[],"networkRefs":["cloud-core"],"volumes":[{"id":"pocketid-data","target":"/app/data","class":"persistent","backup":true},{"id":"pocketid-cache","target":"/app/cache","class":"cache","backup":false}],"health":{"kind":"command","command":["/app/pocket-id","healthcheck"]},"resources":{"memoryLimit":"512m"}},
{"id":"tinyauth","role":"application","lifecycle":"daemon","image":{"ref":"ghcr.io/tinyauthapp/tinyauth:v5.1.2","digest":"sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"},"dependsOn":["pocketid"],"networkRefs":["cloud-core"],"volumes":[{"id":"tinyauth-data","target":"/data","class":"persistent","backup":true}],"health":{"kind":"command","command":["tinyauth","healthcheck"]},"resources":{"memoryLimit":"256m"}},
{"id":"hub","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/library/nginx:alpine","digest":"sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"},"dependsOn":["tinyauth"],"networkRefs":["cloud-core"],"health":{"kind":"http","path":"/healthz","port":80},"resources":{"memoryLimit":"256m"}},
{"id":"stackkit-server","role":"application","lifecycle":"daemon","image":{"ref":"docker.io/library/alpine:3.24","digest":"sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6"},"dependsOn":[],"networkRefs":["cloud-core"],"health":{"kind":"http","path":"/health","port":8082},"resources":{"memoryLimit":"256m"}}
]`

const cloudCoreCompose = `name: stackkit-cloud-core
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
    environment: {CONTAINERS: "1", EVENTS: "1", INFO: "1", NETWORKS: "1", PING: "1", VERSION: "1"}
    volumes: [/var/run/docker.sock:/var/run/docker.sock:ro]
    networks: [cloud-control]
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
      - --ping=true
      - --providers.docker.endpoint=tcp://socket-proxy:2375
      - --providers.docker.exposedbydefault=false
      - --entrypoints.web.address=:80
      - --entrypoints.websecure.address=:443
      - --entrypoints.websecure.allowacmebypass=true
      - --entrypoints.web.forwardedheaders.insecure=false
      - --entrypoints.websecure.forwardedheaders.insecure=false
      - --certificatesresolvers.stackkits.acme.httpchallenge=true
      - --certificatesresolvers.stackkits.acme.httpchallenge.entrypoint=web
      - --certificatesresolvers.stackkits.acme.storage=/letsencrypt/acme.json
    volumes: [public-tls-acme:/letsencrypt]
    ports: ["0.0.0.0:80:80", "0.0.0.0:443:443", "127.0.0.1:8080:8080"]
    healthcheck: {test: ["CMD", "traefik", "healthcheck", "--ping"], interval: 5s, timeout: 3s, retries: 12, start_period: 5s}
    networks:
      cloud-core:
        aliases: ["id.{{STACKKIT_DOMAIN}}"]
      cloud-control: {}
  pocketid:
    image: ghcr.io/pocket-id/pocket-id:v3.0.0@sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -600
    mem_limit: 512m
    env_file: ["${STACKKIT_CUSTODY_DIR:?}/cloud-runtime/pocketid.env"]
    user: "65532:65532"
    volumes: [pocketid-data:/app/data, pocketid-cache:/app/cache]
    ports: ["127.0.0.1:1411:1411"]
    healthcheck: {test: ["CMD", "/app/pocket-id", "healthcheck"], interval: 10s, timeout: 5s, retries: 12, start_period: 10s}
    labels:
      - traefik.enable=true
      - traefik.http.routers.pocketid.rule=Host(` + "`id.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.pocketid.entrypoints=websecure
      - traefik.http.routers.pocketid.middlewares=stackkit-access-gate-remote@docker,stackkit-passkey-guard@docker
      - traefik.http.routers.pocketid.tls=true
      - traefik.http.routers.pocketid.tls.certresolver=stackkits
` + pocketIDPasskeyGuardMiddleware + `      - traefik.http.routers.pocketid-proof.rule=` + pocketIDProofRule + `
      - traefik.http.routers.pocketid-proof.entrypoints=websecure
      - traefik.http.routers.pocketid-proof.middlewares=stackkit-access-gate-remote@docker
      - traefik.http.routers.pocketid-proof.tls=true
      - traefik.http.routers.pocketid-proof.tls.certresolver=stackkits
      - traefik.http.routers.pocketid-proof.service=stackkit-gate
      - traefik.http.services.pocketid.loadbalancer.server.port=1411
    networks: [cloud-core]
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
    depends_on: [pocketid]
    env_file:
      - path: "${STACKKIT_CUSTODY_DIR:?}/cloud-runtime/tinyauth.env"
      - path: "${STACKKIT_CUSTODY_DIR:?}/tinyauth-pocketid/tinyauth.env"
        required: false
    environment:
      TINYAUTH_AUTH_ACLS_POLICY: deny
      # Use renews a session, so only this ends a removed person's open one.
      TINYAUTH_AUTH_SESSIONMAXLIFETIME: "3600"
      # Login admission is separate from exact-host application group ACLs.
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_WHITELIST: "/.*/"
      TINYAUTH_LABELPROVIDER: none
      # stackkit-tinyauth-route-acls
    volumes: [tinyauth-data:/data]
    ports: ["127.0.0.1:4000:3000"]
    healthcheck: {test: ["CMD", "tinyauth", "healthcheck"], interval: 10s, timeout: 5s, retries: 12, start_period: 10s}
    labels:
      - traefik.enable=true
      - traefik.http.routers.tinyauth.rule=Host(` + "`auth.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.tinyauth.entrypoints=websecure
      - traefik.http.routers.tinyauth.middlewares=stackkit-access-gate-remote@docker
      - traefik.http.routers.tinyauth.tls=true
      - traefik.http.routers.tinyauth.tls.certresolver=stackkits
      - traefik.http.services.tinyauth.loadbalancer.server.port=3000
    networks: [cloud-core]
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
        printf '%s\n' '<!doctype html><title>StackKit Cloud Hub</title><h1>StackKit Cloud</h1><ul><li><a href="https://id.{{STACKKIT_DOMAIN}}">PocketID</a></li><li><a href="https://auth.{{STACKKIT_DOMAIN}}">TinyAuth</a></li></ul>' > /usr/share/nginx/html/index.html
        printf '%s\n' '{"status":"ok","service":"cloud-hub"}' > /usr/share/nginx/html/healthz
        exec nginx -g 'daemon off;'
    ports: ["127.0.0.1:8081:80"]
    labels:
      - traefik.enable=true
      - traefik.http.routers.hub.rule=Host(` + "`base.{{STACKKIT_DOMAIN}}`" + `)
      - traefik.http.routers.hub.entrypoints=websecure
      - traefik.http.routers.hub.tls=true
      - traefik.http.routers.hub.tls.certresolver=stackkits
      - traefik.http.routers.hub.middlewares=stackkit-access-gate-remote@docker
      - traefik.http.services.hub.loadbalancer.server.port=80
    healthcheck: {test: ["CMD-SHELL", "wget -qO- http://127.0.0.1/healthz | grep '\"status\":\"ok\"'"], interval: 5s, timeout: 2s, retries: 12, start_period: 5s}
    networks: [cloud-core]
` + cloudStackKitServerComposeService + `networks:
  cloud-core: {name: stackkit-cloud-core}
  cloud-control: {name: stackkit-cloud-control, internal: true}
volumes:
  pocketid-data: {}
  pocketid-cache: {}
  tinyauth-data: {}
  public-tls-acme: {}
`

type cloudCoreRenderer struct {
	contract RendererContract
	profile  cloudCoreRenderProfile
}

var managedOriginCertificateZone = foundation.ManagedAddressParentDomain

// An install that ordered ACME certificates before it received the origin
// certificate keeps them in acme.json, and the router prefers them for their exact
// hosts, so the origin probe meets Let's Encrypt. The origin router reads its own
// empty store; the old file stays untouched as the way back.
const (
	acmeStorageArg                  = "acme.storage=/letsencrypt/acme.json\n"
	originCertificateACMEStorageArg = "acme.storage=/letsencrypt/acme-origin.json\n"
)

// managedOriginCertificateDomain reports a stack domain served from the managed
// zone: kombify.me with a prefix, or an install zone <zone>.kombify.me
// (addressplan.BindZone). Both receive the delivered origin certificate, and the
// public TLS probe expects it for every managed host.
func managedOriginCertificateDomain(domain string) bool {
	return domain == managedOriginCertificateZone || strings.HasSuffix(domain, "."+managedOriginCertificateZone)
}

var cloudComposePocketIDRoutePattern = regexp.MustCompile("routers[.]pocketid[.]rule=Host\\(`([a-z0-9.-]+)`\\)")
var cloudComposeTinyAuthRoutePattern = regexp.MustCompile("routers[.]tinyauth[.]rule=Host\\(`([a-z0-9.-]+)`\\)")

// CloudComposeIdentityAddress returns the domain and optional subdomain prefix
// a Cloud core Compose artifact routes PocketID to, verifying the sign-in host
// through resolvedplan.ResolveIdentityOrigin.
func CloudComposeIdentityAddress(content []byte) (domain, prefix string, ok bool) {
	match := cloudComposePocketIDRoutePattern.FindSubmatch(content)
	if len(match) != 2 {
		return "", "", false
	}
	host := string(match[1])
	if candidate := strings.TrimPrefix(host, "id."); candidate != host {
		if resolvedHost, _ := resolvedplan.ResolveIdentityOrigin(candidate, ""); resolvedHost == host {
			return candidate, "", true
		}
	}
	if separator := strings.Index(host, "-id."); separator >= 1 {
		return host[separator+4:], host[:separator], true
	}
	// Explicit signInOrigin host separate from domain: derive domain/prefix from
	// TinyAuth's route and verify the PocketID host through ResolveIdentityOrigin.
	if authMatch := cloudComposeTinyAuthRoutePattern.FindSubmatch(content); len(authMatch) == 2 {
		authHost := string(authMatch[1])
		if candidate := strings.TrimPrefix(authHost, "auth."); candidate != authHost {
			if resolvedHost, source := resolvedplan.ResolveIdentityOrigin(candidate, host); resolvedHost == host && source != "reserved-name" {
				return candidate, "", true
			}
		}
		if separator := strings.Index(authHost, "-auth."); separator >= 1 {
			candidate, p := authHost[separator+6:], authHost[:separator]
			if resolvedHost, source := resolvedplan.ResolveIdentityOrigin(candidate, host); resolvedHost == host && source != "reserved-name" {
				return candidate, p, true
			}
		}
	}
	return "", "", false
}

func (r cloudCoreRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	return renderCloudCoreUnit(ctx, unit, r.contract, r.profile)
}

var _ UnitRenderer = cloudCoreRenderer{}
