// Package foundation - governed Architecture v2 capability, implementation-adapter,
// and add-on contracts. The established CapabilityProvider/providerRef wire
// names describe StackKits adapters (PaaS, mesh, renderer, host-local modules),
// never server providers. Kit definitions declare what must exist; this catalog
// declares which immutable implementation contracts may realize it.
package foundation

import (
	"list"
	"strings"
)

// Immich v3 (multi-arch index digest, amd64 and arm64). The PostgreSQL image
// keeps the upstream VectorChord pin, which this catalog has always used, so v3
// dropping pgvecto.rs needs no extension migration. The first v3 start migrates
// the database forward without a supported downgrade: standalone Apply holds an
// existing v2 install (internal/runtimeexecutor/nativehost
// standalone_compose_immich_upgrade.go) until the governed backup, migration
// and restore drill passes. Kiosk >= 0.40 and Power Tools >= 0.22 require v3.
_architectureV2ImmichServerImage: {ref: "ghcr.io/immich-app/immich-server:v3.3.4", digest: "sha256:f6475c58b07a8d89ec845aa8782731d36656c3c17d943e0a101dc6ed99a2e53f"}

// Ente Photos native alternative (end-to-end encrypted photo library, fits Basic Cube S 4 GiB).
// Pinned to verified GHCR/Docker Hub manifest index digests: Ente server & web
// commits from examples/ente-photos/compose.cue, PostgreSQL 17.6-alpine,
// nginx:alpine gateway, and VersityGW v1.0.15 POSIX S3 object storage.
_architectureV2EnteGatewayImage: {ref: "docker.io/library/nginx:alpine", digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"}
_architectureV2EnteWebImage: {ref: "ghcr.io/ente/web:1a623f325ad9b6ba68e23c1298eb6cf4486f27c8", digest: "sha256:200a1d33e369459662177ec601f8b267e088f4966f7124562aa81cd0528cea52"}
_architectureV2EnteMuseumImage: {ref: "ghcr.io/ente/server:163f45c26f130090abed03649530f53d2d976565", digest: "sha256:3511ff25db3bf950abeb3983928eeadeed7f53b690ee94704c14be72fa719b1d"}
_architectureV2EntePostgresImage: {ref: "docker.io/library/postgres:17.6-alpine", digest: "sha256:ef257d85f76e48da1c64832459b59fcaba1a4dac97bf5d7450c77753542eee94"}
_architectureV2EnteS3Image: {ref: "docker.io/versity/versitygw:v1.0.15", digest: "sha256:19149f23f9ccf8fd37ed65ef9d2279b6e558e5e4cc78049531c3f1848b740d46"}

_architectureV2PrivateAIImage: {ref: "ghcr.io/open-webui/open-webui:v0.11.3", digest: "sha256:41daa0cf2561a5d4c8d1ff31ee2a98d93ab4d3ac2605cac69366ff6a3374a933"}

// AnythingLLM (MIT) is the chat alternative of Private AI (owner decision
// 2026-09-27). Release 1.16.2, multi-arch index digest (amd64, arm64).
_architectureV2AnythingLLMImage: {ref: "docker.io/mintplexlabs/anythingllm:1.16.2", digest: "sha256:480b0f105efd6a4c8a4cde82713fe81348d75c979a24a38e9ed8e236bed0fd17"}

// ComfyUI (GPL-3.0) publishes no official container image. Until StackKits
// builds its own non-root image, the digest-pinned base image of
// SaladTechnologies/comfyui-api (MIT build recipe) is used: the official
// pytorch/pytorch CUDA 13.0 runtime with the ComfyUI v0.35.0 release tag.
// It also clones ComfyUI-Manager, which the governed command never loads
// (--disable-all-custom-nodes, no --enable-manager).
_architectureV2ComfyUIImage: {ref: "ghcr.io/saladtechnologies/comfyui-api:comfy0.35.0-torch2.13.0-cuda13.0-runtime", digest: "sha256:5cc4f79f21e61b9da46e94286c29ef8185520117452027a6f5574cf6125c0ff8"}

// Hermes Agent (MIT) publishes its official multi-arch image on Docker Hub
// from the upstream Dockerfile (.github/workflows/docker.yml). The tag is the
// v2026.9.24 release (Hermes Agent v0.21.5); the digest is the image index.
_architectureV2HermesImage: {ref: "docker.io/nousresearch/hermes-agent:v2026.9.24", digest: "sha256:fca358f12efd65bfaaca05884166f15c0e2788375ca30d77061ac1ebc96452b7"}

// OpenHands (MIT) publishes the all-in-one Agent Canvas image: the web
// frontend, the agent server and the automation backend in one container that
// runs as the unprivileged `openhands` user (uid 10001). The agent's shell and
// editor run inside this container (agent-server `conversation_runtime:
// local`), so the container is the sandbox: StackKits runs it under gVisor
// and never hands it a Docker socket.
_architectureV2OpenHandsImage: {ref: "ghcr.io/openhands/agent-canvas:1.24.0", digest: "sha256:ad0829a7082a71ddfd2d16c1fae5a2172e4ca5a34eba7f03b69bd5b9b1bc54d7"}

// Paperclip (MIT) publishes one image with the server and the UI. The release
// tag is the calver release (GitHub release v2026.916.1, commit d554c47); the
// digest is the multi-arch image index. Paperclip starts the agent CLIs of its
// local adapters as child processes of this container, so the container runs
// under gVisor and never sees a Docker socket. PostgreSQL follows the major
// version of the upstream docker/docker-compose.yml (17) and is pinned
// independently.
_architectureV2PaperclipImage: {ref: "ghcr.io/paperclipai/paperclip:2026.916.1", digest: "sha256:a02ac35ac41df911af477422ea0e781cf41d2b2c600c66f0a5ac9d8c63f52c2c"}
_architectureV2PaperclipPostgresImage: {ref: "docker.io/library/postgres:17-alpine", digest: "sha256:b0f9560a2de083e2cc7382e75f808c7381a32852a7ec49117deedb300e552b24"}

// kombify SpeechKit (Apache-2.0) is the speech module of Private AI (owner
// decision 2026-09-27: on-device speech plus speechkit-server with local
// providers only). PLACEHOLDER: the pin flips only when BOTH hold, and this
// constant is the single place that changes:
//   1. ghcr.io/kombifyio/speechkit-server is anonymously pullable. It is
//      private by design (publish-oss.yml: the server target stays private
//      until the OSS-sync gate); a fresh homelab cannot log in, so the
//      digest must also be taken from the release's public-image receipt
//      (`anonymous_pull: true`).
//   2. a release contains `speechkit-server --discovery-only`, the announcer
//      component's only mode. No release up to speechkit-v0.78.16 has it; any
//      earlier pin makes that component crash-loop.
// The replacement is the release image by image-index digest (linux/amd64;
// it carries the speechkit-stt-sherpa Parakeet runtime and the sherpa-onnx
// libraries but no model).
_architectureV2SpeechKitServerImage: {ref: "ghcr.io/kombifyio/speechkit-server:v0.0.0-placeholder", digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000"}
// Kokoro-FastAPI v0.9.0 CPU build (Apache-2.0) with the Kokoro-82M weights
// (Apache-2.0) baked in; digest of the v0.9.0 tag. It runs espeak-ng
// (GPL-3.0) as a separate phonemizer program. Kokoro has no German voice.
_architectureV2SpeechKitTTSImage: {ref: "ghcr.io/remsky/kokoro-fastapi-cpu:v0.9.0", digest: "sha256:ee3111d6a2c903ed62f3b4fa19543c6901205ed39fce3c177e895b34a8386b9c"}
// Parakeet Ultra int8 in the sherpa-onnx layout (NVIDIA Parakeet TDT 0.6B v3
// post-trained by Moondream, CC-BY-4.0): the revision and SHA-256 values the
// SpeechKit download catalog pins for parakeet.ultra-int8. The STT component
// fetches each file once into its models cache and verifies it before the
// sidecar starts; a failed check leaves only a .part file.
_architectureV2SpeechKitSTTEntrypoint: "mkdir -p /var/lib/speechkit/models/parakeet-ultra-int8; test -s /var/lib/speechkit/models/parakeet-ultra-int8/encoder.int8.onnx || { curl -fsSL --retry 5 -o /var/lib/speechkit/models/parakeet-ultra-int8/encoder.int8.onnx.part https://huggingface.co/tpmaerk/parakeet-ultra-sherpa-onnx-int8/resolve/b86784a3a5356cbd126f710b61cd90c5fe5898f1/encoder.int8.onnx && echo 'f4d06712d32431b1718eceba2153c314ac4425e8fe708a3534f5e56c5ad53697  /var/lib/speechkit/models/parakeet-ultra-int8/encoder.int8.onnx.part' | sha256sum -c - && mv /var/lib/speechkit/models/parakeet-ultra-int8/encoder.int8.onnx.part /var/lib/speechkit/models/parakeet-ultra-int8/encoder.int8.onnx; }; test -s /var/lib/speechkit/models/parakeet-ultra-int8/decoder.int8.onnx || { curl -fsSL --retry 5 -o /var/lib/speechkit/models/parakeet-ultra-int8/decoder.int8.onnx.part https://huggingface.co/tpmaerk/parakeet-ultra-sherpa-onnx-int8/resolve/b86784a3a5356cbd126f710b61cd90c5fe5898f1/decoder.int8.onnx && echo '94373c6405c8149d1c9d1e9862514e0e3e88dab1c7de18fac9d5df9c6ba5efdd  /var/lib/speechkit/models/parakeet-ultra-int8/decoder.int8.onnx.part' | sha256sum -c - && mv /var/lib/speechkit/models/parakeet-ultra-int8/decoder.int8.onnx.part /var/lib/speechkit/models/parakeet-ultra-int8/decoder.int8.onnx; }; test -s /var/lib/speechkit/models/parakeet-ultra-int8/joiner.int8.onnx || { curl -fsSL --retry 5 -o /var/lib/speechkit/models/parakeet-ultra-int8/joiner.int8.onnx.part https://huggingface.co/tpmaerk/parakeet-ultra-sherpa-onnx-int8/resolve/b86784a3a5356cbd126f710b61cd90c5fe5898f1/joiner.int8.onnx && echo '8a71aaccfdba3d451775507a889afd2257d2e754463fd81095a8c8f290f924c2  /var/lib/speechkit/models/parakeet-ultra-int8/joiner.int8.onnx.part' | sha256sum -c - && mv /var/lib/speechkit/models/parakeet-ultra-int8/joiner.int8.onnx.part /var/lib/speechkit/models/parakeet-ultra-int8/joiner.int8.onnx; }; test -s /var/lib/speechkit/models/parakeet-ultra-int8/tokens.txt || { curl -fsSL --retry 5 -o /var/lib/speechkit/models/parakeet-ultra-int8/tokens.txt.part https://huggingface.co/tpmaerk/parakeet-ultra-sherpa-onnx-int8/resolve/b86784a3a5356cbd126f710b61cd90c5fe5898f1/tokens.txt && echo 'd58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d  /var/lib/speechkit/models/parakeet-ultra-int8/tokens.txt.part' | sha256sum -c - && mv /var/lib/speechkit/models/parakeet-ultra-int8/tokens.txt.part /var/lib/speechkit/models/parakeet-ultra-int8/tokens.txt; }; exec /app/speechkit-stt-sherpa --host 0.0.0.0 --port 8080 --model /var/lib/speechkit/models/parakeet-ultra-int8 --inference-path /v1/audio/transcriptions"

// Paperless-ngx is the single application-version authority for every derived
// module and runtime projection. PostgreSQL and Valkey follow the compatible
// versions in the upstream v3.1.3 Compose example and are pinned independently.
_architectureV2PaperlessImage: {ref: "ghcr.io/paperless-ngx/paperless-ngx:3.1.3", digest: "sha256:aa810a36942c63d4ee70d00eda7236cd3d6acfb7eb3f7987fb568ed14df8817a"}
_architectureV2PaperlessPostgresImage: {ref: "docker.io/library/postgres:18", digest: "sha256:4ef4dbc939d61acea57712655ddb4b4ab27419c913f94cca0cd57cb3ea3c2280"}
_architectureV2PaperlessValkeyImage: {ref: "docker.io/valkey/valkey:9-alpine", digest: "sha256:a0dbf4c1d5708782907c10e2c72deff317518518b5288a58416981d9db95d30b"}

// Pterodactyl (ADR-0043) is the single Game platform version authority. The
// Panel and Wings releases are the upstream pair; MariaDB and Valkey follow
// the upstream Panel Compose example and are pinned independently.
_architectureV2PterodactylPanelImage: {ref: "ghcr.io/pterodactyl/panel:v1.15.1", digest: "sha256:bbf51a5501ff1492946816490d5275250570d3358124bad12c6b75f0077facf2"}
_architectureV2PterodactylWingsImage: {ref: "ghcr.io/pterodactyl/wings:v1.13.3", digest: "sha256:c89b9b9a48a992d8cfd488837bfd76426c2af07579699b4fe41f9e910701405c"}
_architectureV2PterodactylDatabaseImage: {ref: "docker.io/library/mariadb:11.8", digest: "sha256:de4cf325ed1fc8a22460b4f285de7b9e06d89edbd593505e678ec480f86e501b"}
_architectureV2PterodactylCacheImage: {ref: "docker.io/valkey/valkey:8.1-alpine", digest: "sha256:32627109abf6f741121096b45c732f758876803efd7b2e1018ebc0350d117119"}

// Calagopus (ADR-0048) is the recommended Game platform: Panel and Wings are
// one upstream release; PostgreSQL and Valkey are pinned independently.
_architectureV2CalagopusPanelImage: {ref: "ghcr.io/calagopus/panel:1.2.4", digest: "sha256:95ee4a9ea6b3c1567179610ca8f5637f7e8d7f6bc4f97a4207afba6b9cd21d1a"}
_architectureV2CalagopusWingsImage: {ref: "ghcr.io/calagopus/wings:1.2.4", digest: "sha256:61417524f2701e0fa614c0816f219268c7ae1043d4d45b07bbbbacbe781c2e5a"}
_architectureV2CalagopusDatabaseImage: {ref: "docker.io/library/postgres:18-alpine", digest: "sha256:77f585114c32fbca283dc835b0596f4e52b51b4c6662d7810b2f4084f60a1873"}
_architectureV2CalagopusCacheImage: _architectureV2PaperlessValkeyImage

// Pelican (ADR-0048) is upstream beta; its Panel and Wings betas are a pair.
_architectureV2PelicanPanelImage: {ref: "ghcr.io/pelican/panel:v1.0.0-beta38", digest: "sha256:46f356f3fda423b1d43f0dc3c71efc056cd8b9bec365d1d7817306a17ee5694a"}
_architectureV2PelicanWingsImage: {ref: "ghcr.io/pelican/wings:v1.0.0-beta29", digest: "sha256:39837cfc49b0513313e57dc4b977a769cb784cf81af3f25a5ea46d869b4b0846"}

// Roundcube Webmail is the client-first Mail default: a webmail client for an
// existing external IMAP/SMTP mailbox; no mail server is installed. The pin
// is the official 1.6.x Apache multi-arch index (amd64 and arm64 included).
_architectureV2RoundcubeImage: {ref: "docker.io/roundcube/roundcubemail:1.6.19-apache", digest: "sha256:f1256d1ce06ca5c52660f67f8511f3971def5d3b80aab3e3809df970489b1c46"}

// Stalwart Mail Server is the own-mail-server default (ADR-0046). The pin is
// the official v0.16 multi-arch index (amd64 and arm64 included).
_architectureV2StalwartImage: {ref: "docker.io/stalwartlabs/stalwart:v0.16.23", digest: "sha256:be215678796691bc39bdda918ecc50d14a9032a099a1d1950e51950aec7e2592"}

// The governed Stalwart entrypoint (ADR-0046): it writes the data-store
// pointer, binds the custody password to the recovery administrator and, on
// the first start only, seeds the submission listener (587) and stdout
// logging before the server's real start. No secret enters a file or argument.
_architectureV2StalwartEntrypointScript: ##"set -eu; printf '%s' '{"@type":"RocksDb","path":"/var/lib/stalwart/"}' > /etc/stalwart/config.json; secret=$(cat "$STACKKIT_ADMIN_SECRET_FILE"); export STALWART_RECOVERY_ADMIN="admin:${secret:?}"; unset secret; if [ ! -f /var/lib/stalwart/.stackkit-seed-v1 ]; then /usr/local/bin/stalwart --config /etc/stalwart/config.json & pid=$!; i=0; until curl -fs -o /dev/null http://127.0.0.1:8080/healthz/ready; do i=$((i+1)); [ "$i" -lt 90 ] || exit 1; sleep 1; done; printf 'user = "%s"\n' "$STALWART_RECOVERY_ADMIN" | curl -fsS -K - -H 'Content-Type: application/json' -o /tmp/stackkit-seed.json -d '{"using":["urn:ietf:params:jmap:core","urn:stalwart:jmap"],"methodCalls":[["x:Tracer/get",{"properties":["id"]},"t0"],["x:Tracer/set",{"#destroy":{"resultOf":"t0","name":"x:Tracer/get","path":"/list/*/id"},"create":{"stdout":{"@type":"Stdout","level":"info","ansi":false}}},"t1"],["x:NetworkListener/set",{"create":{"submission":{"name":"submission","bind":{"[::]:587":true},"protocol":"smtp","tlsImplicit":false}}},"l1"]]}' http://127.0.0.1:8080/jmap/; grep -q '"submission":{"id"' /tmp/stackkit-seed.json; grep -q '"stdout":{"id"' /tmp/stackkit-seed.json; rm -f /tmp/stackkit-seed.json; kill "$pid"; wait "$pid" || true; touch /var/lib/stalwart/.stackkit-seed-v1; fi; exec /usr/local/bin/stalwart --config /etc/stalwart/config.json"##

_architectureV2CoreCapabilities: [
	"topology-core",
	"host-bootstrap",
	"external-host-admission",
	"host-conformance",
	"security-baseline",
	"human-identity-core",
	"device-trust-core",
	"access-policy",
	"runtime-paas",
	"service-catalog",
	"secrets-recovery",
	"storage-data-policy",
	"backup-core",
	"observability-evidence",
	"lifecycle-update",
]

// Topology is declarative plan authority, not host runtime work. Keeping it
// outside the residual Core module prevents a generated executor handoff from
// falsely claiming that it creates sites or owns their lifecycle.
_architectureV2CoreTopologyCapabilities: ["topology-core"]

// The service catalog is resolved plan data consumed by runtime owners. It is
// neither a daemon nor a generated executor contract of its own.
_architectureV2ServiceCatalogCapabilities: ["service-catalog"]

// These are shared policy contracts consumed by kit-specific enforcement and
// runtime owners. Selection binds plan intent; it does not enforce access or
// mutate storage on its own.
_architectureV2AccessPolicyCapabilities: ["access-policy"]
_architectureV2StorageDataPolicyCapabilities: ["storage-data-policy"]

// runtime-paas is the historical capability ID for the shared workload
// delivery interface. Native v2 binds the concrete application-adapter
// separately, including the non-PaaS standalone Compose implementation.
// Basement Compose, Cloud runtime, and Modern federation remain distinct
// realizations and must not be inferred from this cross-kit contract.
_architectureV2WorkloadRuntimeContractCapabilities: ["runtime-paas"]

_architectureV2PhotosInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			{
				componentRef: "immich-server", volumeRef: "library", target:                               "/data"
				class:        "persistent", backup:       true, dataClasses: ["personal"], dataBindingRef: "photos"
			},
			{
				componentRef: "immich-machine-learning", volumeRef: "model-cache", target: "/cache"
				class:        "cache", backup:                      false, dataClasses: []
			},
			{
				componentRef: "immich-postgres", volumeRef: "database", target:                              "/var/lib/postgresql/data"
				class:        "persistent", backup:         true, dataClasses: ["personal"], dataBindingRef: "photos"
			},
		]
	}
	dataBinding: {
		moduleRef:  "stackkits-workload-data-binding"
		bindingRef: "photos"
		classes: ["personal"]
		locality: "primary-site"
	}
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Nextcloud keeps its code, config.php and user files in the html volume and
// metadata in PostgreSQL; the workload is quiesced before both are captured.
_architectureV2FilesNextcloudInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: _architectureV2FilesInfrastructure.dataBinding
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "nextcloud", volumeRef: "html", target: "/var/www/html", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "files"},
		{componentRef: "nextcloud-postgres", volumeRef: "database", target: "/var/lib/postgresql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "files"},
		{componentRef: "nextcloud-valkey", volumeRef: "cache", target: "/data", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2FilesInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [{
			componentRef: "cloudreve", volumeRef: "data", target:                                  "/cloudreve/data"
			class:        "persistent", backup:   true, dataClasses: ["personal"], dataBindingRef: "files"
		}]
	}
	dataBinding: {
		moduleRef:  "stackkits-workload-data-binding"
		bindingRef: "files"
		classes: ["personal"]
		locality: "primary-site"
	}
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2VaultInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [{
			componentRef: "vaultwarden", volumeRef: "data", target:                                "/data"
			class:        "persistent", backup:     true, dataClasses: ["secret"], dataBindingRef: "vault"
		}]
	}
	dataBinding: {
		moduleRef:  "stackkits-workload-data-binding"
		bindingRef: "vault"
		classes: ["secret"]
		locality: "primary-site"
	}
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Passbolt keeps its server OpenPGP and JWT keys in two backed-up volumes and
// all encrypted secrets in MariaDB; the workload is quiesced before capture.
_architectureV2VaultPassboltInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: _architectureV2VaultInfrastructure.dataBinding
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "passbolt", volumeRef: "gpg", target: "/etc/passbolt/gpg", class: "persistent", backup: true, dataClasses: ["secret"], dataBindingRef: "vault"},
		{componentRef: "passbolt", volumeRef: "jwt", target: "/etc/passbolt/jwt", class: "persistent", backup: true, dataClasses: ["secret"], dataBindingRef: "vault"},
		{componentRef: "passbolt-mariadb", volumeRef: "database", target: "/var/lib/mysql", class: "persistent", backup: true, dataClasses: ["secret"], dataBindingRef: "vault"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2DevInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "dev", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "gitea", volumeRef: "data", target: "/var/lib/gitea", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev"},
		{componentRef: "gitea", volumeRef: "config", target: "/etc/gitea", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev"},
	]}
	// The existing compiler-owned applicationRuntimes quiesces the sole writer
	// before both allocations are captured: SQLite, repositories, LFS and keys.
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Forgejo keeps SQLite, repositories, LFS objects and app.ini (custom/conf)
// in one data volume; the sole writer is quiesced before capture.
_architectureV2DevForgejoInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: _architectureV2DevInfrastructure.dataBinding
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "forgejo", volumeRef: "data", target: "/var/lib/gitea", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2DocumentsInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "documents", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "paperless", volumeRef: "data", target: "/usr/src/paperless/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "documents"},
		{componentRef: "paperless", volumeRef: "media", target: "/usr/src/paperless/media", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "documents"},
		{componentRef: "paperless", volumeRef: "consume", target: "/usr/src/paperless/consume", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "documents"},
		{componentRef: "paperless", volumeRef: "export", target: "/usr/src/paperless/export", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "documents"},
		{componentRef: "paperless-postgres", volumeRef: "database", target: "/var/lib/postgresql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "documents"},
		{componentRef: "paperless-valkey", volumeRef: "cache", target: "/data", class: "cache", backup: false, dataClasses: []},
	]}
	// The existing application-runtime snapshot owner quiesces the complete
	// workload, including PostgreSQL, before copying these related allocations.
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Game data: Wings keeps worlds, install scratch space and passwd files in its
// data volume, mounted at its own host path so Wings can hand that path to the
// Docker daemon (ADR-0043). The Panel database holds servers, users and keys.
_architectureV2GameInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "game", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "wings", volumeRef: "data", target: "/stackkit/game-data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel-database", volumeRef: "database", target: "/var/lib/mysql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel", volumeRef: "var", target: "/app/var", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel-cache", volumeRef: "cache", target: "/data", class: "cache", backup: false, dataClasses: []},
		// Reproducible startup and log space; declared so restore activation
		// can account for every Compose volume of the workload.
		{componentRef: "panel", volumeRef: "nginx", target: "/etc/nginx/http.d", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel-bootstrap", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "wings", volumeRef: "logs", target: "/var/log/pterodactyl", class: "cache", backup: false, dataClasses: []},
	]}
	// The application-runtime snapshot owner quiesces the Compose graph; the
	// CLI first stops running Wings-owned game servers with their own stop
	// command and starts them again afterwards (ADR-0043 consequences).
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Calagopus game data (ADR-0048): Wings' worlds and node identities, the
// Panel's PostgreSQL database and its own data directory.
_architectureV2CalagopusGameInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "game", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "wings", volumeRef: "data", target: "/stackkit/game-data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel-database", volumeRef: "database", target: "/var/lib/postgresql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel", volumeRef: "data", target: "/var/lib/calagopus", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel-cache", volumeRef: "cache", target: "/data", class: "cache", backup: false, dataClasses: []},
		// Reproducible startup and log space.
		{componentRef: "panel", volumeRef: "logs", target: "/var/log/calagopus", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel-bootstrap", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel-keys", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "wings-bootstrap", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "wings", volumeRef: "logs", target: "/var/log/calagopus-wings", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Pelican game data (ADR-0048): Wings' worlds and the Panel's SQLite data.
_architectureV2PelicanGameInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "game", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "wings", volumeRef: "data", target: "/stackkit/game-data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel", volumeRef: "data", target: "/pelican-data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "game"},
		{componentRef: "panel", volumeRef: "caddy", target: "/etc/caddy", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "panel-bootstrap", volumeRef: "stackkit", target: "/stackkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "wings", volumeRef: "logs", target: "/var/log/pelican", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Mail client data: Roundcube keeps preferences, identities and the address
// book in SQLite; the mailbox volume holds the owner's server endpoints. The mail itself stays in the owner's external mailbox and is
// not a StackKits dataset. The config volume only carries the governed startup
// file and the temp volume upload scratch space; both are reproducible.
_architectureV2MailInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "mail", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "roundcube", volumeRef: "database", target: "/var/roundcube/db", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "mail"},
		// The owner's IMAP/SMTP endpoints written by the setup action (never a
		// password); restored with the database so a restore keeps the mailbox.
		{componentRef: "roundcube", volumeRef: "mailbox", target: "/var/roundcube/mailbox", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "mail"},
		{componentRef: "roundcube", volumeRef: "config", target: "/var/roundcube/config", class: "cache", backup: false, dataClasses: []},
		{componentRef: "roundcube", volumeRef: "temp", target: "/tmp/roundcube-temp", class: "cache", backup: false, dataClasses: []},
	]}
	// The application-runtime snapshot owner quiesces Roundcube, the sole
	// SQLite writer, before the database allocation is captured.
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Own mail server data (ADR-0046): Stalwart keeps every mailbox, the
// directory, DKIM keys and its settings in RocksDB under the data volume. The
// config volume only holds the pointer file the governed entrypoint rewrites
// at every start.
_architectureV2MailServerInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "mail-server", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "stalwart", volumeRef: "data", target: "/var/lib/stalwart", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "mail-server"},
		{componentRef: "stalwart", volumeRef: "config", target: "/etc/stalwart", class: "cache", backup: false, dataClasses: []},
	]}
	// The application-runtime snapshot owner quiesces Stalwart, the sole
	// RocksDB writer, before the data allocation is captured.
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2AIInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai", classes: ["personal"], locality: "primary-site"}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [{componentRef: "open-webui", volumeRef: "data", dataClasses: ["personal"]}]}
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			// Owner data: webui.db (SQLite + WAL), uploads and vector_db. cache/
			// holds the embedding, speech and tokenizer caches the image ships
			// (Hugging Face layout with symlinks); it is regenerable.
			{componentRef: "open-webui", volumeRef: "data", target: "/app/backend/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai", cacheSubpaths: ["cache"]},
			{componentRef: "ollama", volumeRef: "models", target: "/root/.ollama", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "ai"},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// AnythingLLM alternative of the same ai workload. The Ollama allocation is
// identical to Private AI's (same component, volume and target), so a
// switch between the two chat alternatives keeps the pulled model weights.
_architectureV2AnythingLLMInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai", classes: ["personal"], locality: "primary-site"}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [{componentRef: "anythingllm", volumeRef: "storage", dataClasses: ["personal"]}]}
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			// Owner data: anythingllm.db (SQLite), lancedb/, documents/,
			// vector-cache/ and the .env StackKits links into the volume so
			// UI-made settings survive a container replacement. models/ holds
			// downloadable native embedder weights (unused with Ollama).
			{componentRef: "anythingllm", volumeRef: "storage", target: "/app/server/storage", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai", cacheSubpaths: ["models"]},
			{componentRef: "ollama", volumeRef: "models", target: "/root/.ollama", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "ai"},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI image and video (ComfyUI): workflows, uploads and generated
// outputs are owner data and backup sources; model weights are
// re-downloadable, owner-approved downloads and are excluded from backup.
_architectureV2ComfyUIInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-image-video", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "comfyui", volumeRef: "user", target: "/opt/ComfyUI/user", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-image-video"},
		{componentRef: "comfyui", volumeRef: "input", target: "/opt/ComfyUI/input", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-image-video"},
		{componentRef: "comfyui", volumeRef: "output", target: "/opt/ComfyUI/output", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-image-video"},
		{componentRef: "comfyui", volumeRef: "models", target: "/opt/ComfyUI/models", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "ai-image-video"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI personal assistant (Hermes Agent): HERMES_HOME holds memory,
// skills, sessions (SQLite state.db), schedules and the owner's own settings
// and is the backup source. The StackKits policy volume is rendered again at
// every apply and is not backed up.
_architectureV2HermesInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-assistant", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "hermes", volumeRef: "data", target: "/opt/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-assistant"},
		{componentRef: "hermes", volumeRef: "policy", target: "/opt/stackkit", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI agent harness (OpenHands): the agent's settings, conversations
// and automations (`.openhands`) and its workspace (`/projects`) are owner
// data and backup sources. Package caches live in the container filesystem
// and are never persisted; container images are pulled again.
_architectureV2OpenHandsInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-harness", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "openhands", volumeRef: "settings", target: "/home/openhands/.openhands", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-harness"},
		{componentRef: "openhands", volumeRef: "workspace", target: "/projects", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-harness"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI agent control plane (Paperclip): the Paperclip home (instance
// config, secrets master key, uploaded files, agent workspaces and the CLI
// homes of its local adapters) and its PostgreSQL are owner data and backup
// sources in one bundle; the workload is quiesced before both are captured.
// npm and CLI caches live inside the home volume and are not separable.
_architectureV2PaperclipInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-control-plane", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "paperclip", volumeRef: "home", target: "/paperclip", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-control-plane"},
		{componentRef: "paperclip-postgres", volumeRef: "database", target: "/var/lib/postgresql/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-control-plane"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI speech (kombify SpeechKit): the server's SQLite store (transcripts,
// vocabulary and other owner customizations) is the backup source. The
// rendered server profile and the Parakeet model cache are reproducible and
// excluded; Kokoro voices are part of the TTS image.
_architectureV2SpeechKitInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-speech", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "speechkit", volumeRef: "data", target: "/var/lib/speechkit/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-speech"},
		{componentRef: "speechkit", volumeRef: "config", target: "/etc/speechkit", class: "cache", backup: false, dataClasses: []},
		{componentRef: "speechkit-stt", volumeRef: "models", target: "/var/lib/speechkit/models", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Private AI vector store (Qdrant): the collections the chat module's
// knowledge base writes are owner data and the backup source. Embeddings can
// be recomputed, but only from documents the chat module still holds, so the
// storage volume is backed up and restored with the node.
_architectureV2QdrantInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "ai-vectors", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "qdrant", volumeRef: "storage", target: "/qdrant/storage", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "ai-vectors"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2MediaInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			{
				componentRef: "jellyfin", volumeRef: "config", target:                                "/config"
				class:        "persistent", backup:  true, dataClasses: ["personal"], dataBindingRef: "media"
			},
			{
				componentRef: "jellyfin", volumeRef: "cache", target: "/cache"
				class:        "cache", backup:       false, dataClasses: []
			},
			{
				componentRef: "jellyfin", volumeRef: "library", target:                                "/media"
				class:        "persistent", backup:  false, dataClasses: ["personal"], dataBindingRef: "media"
			},
		]
	}
	dataBinding: {
		moduleRef:  "stackkits-workload-data-binding"
		bindingRef: "media"
		classes: ["personal"]
		locality: "primary-site"
	}
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Emby keeps its configuration, users and metadata in the backed-up config
// volume; the owner-custodied media library is mounted read-only.
_architectureV2MediaEmbyInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			{
				componentRef: "emby", volumeRef:    "config", target:                                "/config"
				class:        "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "media"
			},
			{
				componentRef: "emby", volumeRef:    "library", target:                                "/media"
				class:        "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "media"
			},
		]
	}
	dataBinding: _architectureV2MediaInfrastructure.dataBinding
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [for allocation in storageAllocation.allocations if allocation.backup {
			componentRef: allocation.componentRef
			volumeRef:    allocation.volumeRef
			dataClasses:  allocation.dataClasses
		}]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2NavidromeInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "media-music", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "navidrome", volumeRef: "data", target: "/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "media-music"},
		{componentRef: "navidrome", volumeRef: "library", target: "/music", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "media-music"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2AudiobookshelfInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "media-audiobooks", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "audiobookshelf", volumeRef: "config", target: "/config", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "media-audiobooks"},
		{componentRef: "audiobookshelf", volumeRef: "metadata", target: "/metadata", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "media-audiobooks"},
		{componentRef: "audiobookshelf", volumeRef: "library", target: "/audiobooks", class: "persistent", backup: false, dataClasses: ["personal"], dataBindingRef: "media-audiobooks"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2ESPHomeInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "smart-home-esphome", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "esphome", volumeRef: "config", target: "/config", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "smart-home-esphome"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2EuroofficeInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "files-office", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "euro-office", volumeRef: "data", target: "/var/www/euro-office/Data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "files-office"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2MosquittoInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "smart-home-mqtt", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "mosquitto", volumeRef: "data", target: "/mosquitto/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "smart-home-mqtt"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2Zigbee2mqttInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "smart-home-zigbee", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "zigbee2mqtt", volumeRef: "data", target: "/app/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "smart-home-zigbee"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2ImmichKioskInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "photos-kiosk", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "immich-kiosk", volumeRef: "config", target: "/config", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "photos-kiosk"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2ImmichPowerToolsInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "photos-tools", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "immich-power-tools", volumeRef: "data", target: "/app/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "photos-tools"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2SmartHomeInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [{
			componentRef: "home-assistant", volumeRef: "config", target:                                "/config"
			class:        "persistent", backup:        true, dataClasses: ["personal"], dataBindingRef: "smart-home"
		}, {
			componentRef: "matter-server", volumeRef: "data", target:                                  "/data"
			class:        "persistent", backup:       true, dataClasses: ["personal"], dataBindingRef: "smart-home"
		}]
	}
	dataBinding: {
		moduleRef:  "stackkits-workload-data-binding"
		bindingRef: "smart-home"
		classes: ["personal"]
		locality: "primary-site"
	}
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2HostAdmissionCapabilities: [
	"external-host-admission",
	"host-conformance",
]

_architectureV2IdentityCapabilities: [
	"human-identity-core",
	"device-trust-core",
]

// These shared Core capabilities are contracts consumed by kit-specific
// owners. None of them is permission for one generic host executor.
_architectureV2SecretsRecoveryCapabilities: ["secrets-recovery"]
_architectureV2BackupCoreCapabilities: ["backup-core"]
_architectureV2ObservabilityEvidenceCapabilities: ["observability-evidence"]
_architectureV2TelemetryCollectionCapabilities: ["telemetry-collection"]
_architectureV2LifecycleUpdateCapabilities: ["lifecycle-update"]
_architectureV2SecurityBaselineCapabilities: ["security-baseline"]
_architectureV2CoreHostBootstrapCapabilities: ["host-bootstrap"]

_architectureV2LocalCapabilities: [
	"site-local",
	"lan-discovery",
	"local-ingress",
	"lan-access-policy",
	"device-enrollment-home",
	"local-control-authority",
	"offline-autonomy",
	"local-backup-target",
	"local-backup-runtime",
	"lan-dns",
	"private-remote-access",
	"public-publish-egress",
	"encrypted-offsite-backup",
	"home-host-security",
]

_architectureV2HomeHostSecurityCapabilities: ["home-host-security"]

_architectureV2LocalAutonomyCapabilities: ["offline-autonomy"]

_architectureV2InternalPKICapabilities: ["internal-pki"]

_architectureV2HomeAccessCapabilities: ["local-ingress", "lan-access-policy"]

_architectureV2HomeLANDiscoveryCapabilities: ["lan-discovery"]

_architectureV2HomeIdentityAuthorityCapabilities: [
	"device-enrollment-home",
	"local-control-authority",
]

// A prepared Home backup target is an executable, node-bound concern. It is
// selected by Basement Kit because that kit requires local-backup-target; a
// Modern Homelab has a Home site but does not inherit this Basement default.
_architectureV2HomeBackupTargetCapabilities: ["local-backup-target"]
_architectureV2BasementCoreCapabilities: ["local-backup-runtime"]

_architectureV2LocalTopologyCapabilities: ["site-local"]

_architectureV2HomeLANDNSCapabilities: ["lan-dns"]
_architectureV2HomePrivateRemoteAccessCapabilities: ["private-remote-access"]
_architectureV2HomePublicPublishEgressCapabilities: ["public-publish-egress"]
_architectureV2HomeEncryptedOffsiteBackupCapabilities: ["encrypted-offsite-backup"]

// The first product Compose lowering lane is Basement-owned rather than a
// generic home-site behavior. Modern Homelab also has home sites, so placing
// this capability on stackkits-local would incorrectly select Basement
// rollout machinery into the hybrid kit.
_architectureV2BasementComposeCapabilities: ["basement-compose-runtime"]

_architectureV2CloudCapabilities: [
	"site-cloud",
	"cloud-core-runtime",
	"host-local-internet-firewall",
	"public-edge",
	"public-dns",
	"internet-host-hardening",
	"remote-owner-bootstrap",
	"offsite-object-backup",
	"cloud-control-authority",
	"private-admin-mesh",
	"failure-domain-placement",
]

_architectureV2CloudIdentityAuthorityCapabilities: [
	"remote-owner-bootstrap",
	"cloud-control-authority",
]

_architectureV2CloudTopologyCapabilities: ["site-cloud"]
_architectureV2CloudPlacementPolicyCapabilities: ["failure-domain-placement"]
_architectureV2CloudHostSecurityCapabilities: [
	"host-local-internet-firewall",
	"internet-host-hardening",
]
_architectureV2CloudPublicDNSCapabilities: ["public-dns"]
_architectureV2CloudPublicEdgeCapabilities: ["public-edge"]
_architectureV2CloudOffsiteBackupCapabilities: ["offsite-object-backup"]
_architectureV2CloudPrivateAdminMeshCapabilities: ["private-admin-mesh"]
_architectureV2CloudCoreCapabilities: ["cloud-core-runtime"]

_architectureV2PublicTLSCapabilities: ["public-tls"]

// Public edge, DNS, and TLS capabilities above are desired host/service
// behavior. DNS is declarative only; edge and TLS are separate generation
// handoffs. None authorize a server-provider or DNS-provider mutation; an
// external platform adapter owns any such realization.
// Application selection is owned exclusively by logical Workload contracts.
// It must never re-enter the architecture capability closure.
_architectureV2ApplicationCapabilityContracts: []

_architectureV2WorkloadContracts: [
	#WorkloadContractV2 & {
		metadata: {
			id:          "basement-core"
			version:     "1.0.0"
			description: "Required standalone Basement control plane with local routing, owner identity, internal PKI, container management, and operator hub."
		}
		kind: "service"
		functionalCapabilities: [
			"local-routing",
			"owner-identity",
			"forward-auth",
			"internal-ca",
			"container-platform",
			"operator-hub",
		]
		supportedSiteKinds: ["home"]
		dataClasses: []
		defaultAlternative: "standalone-compose"
		alternatives: [{
			id:          "standalone-compose"
			providerRef: "stackkits-basement-core"
			moduleRef:   "stackkits-basement-core-lite-runtime"
			route: {serviceRef: "basement-hub", healthRef: "basement-hub-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}, {
			id:          "standalone"
			providerRef: "stackkits-basement-core"
			moduleRef:   "stackkits-basement-core-runtime"
			route: {serviceRef: "basement-hub", healthRef: "basement-hub-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {
				mode:  "manual"
				owner: "operator"
				actionRefs: []
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}, {
			id:          "standalone-lite"
			providerRef: "stackkits-basement-core"
			moduleRef:   "stackkits-basement-core-lite-runtime"
			route: {serviceRef: "basement-hub", healthRef: "basement-hub-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {
				mode:  "manual"
				owner: "operator"
				actionRefs: []
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "cloud-core"
			version:     "1.0.0"
			description: "Required provider-neutral Cloud control plane installed on an externally supplied host; provider and server lifecycle remain outside StackKits."
		}
		kind: "service"
		functionalCapabilities: [
			"public-routing",
			"owner-identity",
			"forward-auth",
			"container-platform",
			"operator-hub",
		]
		supportedSiteKinds: ["cloud"]
		dataClasses: []
		defaultAlternative: "standalone-compose"
		alternatives: [{
			id:          "standalone-compose"
			providerRef: "stackkits-cloud-core"
			moduleRef:   "stackkits-cloud-core-standalone-runtime"
			route: {serviceRef: "base", healthRef: "cloud-hub-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {
				mode:  "manual"
				owner: "operator"
				actionRefs: []
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}, {
			id:          "standalone"
			providerRef: "stackkits-cloud-core"
			moduleRef:   "stackkits-cloud-core-runtime"
			route: {serviceRef: "base", healthRef: "cloud-hub-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {
				mode:  "manual"
				owner: "operator"
				actionRefs: []
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}, {
			id:          "joined"
			providerRef: "stackkits-cloud-core"
			moduleRef:   "stackkits-cloud-core-joined-runtime"
			route: {serviceRef: "gate", healthRef: "cloud-stackkit-server-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["stackkit"]
				allowedAdapterRefs: []
			}
			setup: {
				mode:  "manual"
				owner: "operator"
				actionRefs: []
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "photos"
			version:     "1.2.0"
			description: "Self-hosted photo management selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "photos"
		functionalCapabilities: ["photo-library", "mobile-photo-backup"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "immich"
		computeTiers: {
			low: {included: true, alternativeID: "immich-lite"}
			standard: {included: true, alternativeID: "immich"}
			high: {included: true, alternativeID: "immich"}
		}
		alternatives: [{
			id:          "immich"
			providerRef: "stackkits-immich"
			moduleRef:   "stackkits-immich-runtime"
			route: {serviceRef: "photos", healthRef: "immich-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["coolify", "dokploy", "komodo", "standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "dokploy", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "komodo", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {
				mode:  "on-demand"
				owner: "module"
				actionRefs: ["immich-owner-bootstrap"]
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password"]
					requiredRefs: ["database-password"]
				}
			}
			infrastructure: _architectureV2PhotosInfrastructure
		}, {
			id:          "immich-lite"
			providerRef: "stackkits-immich-lite"
			moduleRef:   "stackkits-immich-lite-runtime"
			route: {serviceRef: "photos", healthRef: "immich-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {
				mode:  "on-demand"
				owner: "module"
				actionRefs: ["immich-owner-bootstrap"]
			}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password"]
					requiredRefs: ["database-password"]
				}
			}
			infrastructure: _architectureV2PhotosLiteInfrastructure
		}, {
			id:          "ente-photos"
			providerRef: "stackkits-ente-photos"
			moduleRef:   "stackkits-ente-photos-runtime"
			route: {serviceRef: "photos", healthRef: "ente-photos-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// Ente accounts hold client-side E2EE keys; owner bootstrap runs via
			// standard Ente client signup after first start.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {
					allowedRefs: ["disable-registration"]
					requiredRefs: []
					descriptors: [
						{key: "disable-registration", type: "boolean", label: "Disable new account registration"},
					]
				}
				secretInputs: {
					allowedRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"]
					requiredRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"]
				}
			}
			infrastructure: _architectureV2PhotosEnteInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "files"
			version:     "1.2.0"
			description: "Self-hosted file management and sharing selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "files"
		functionalCapabilities: ["file-library", "file-sharing"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "cloudreve"
		computeTiers: {
			low: {included: true, alternativeID: "cloudreve"}
			standard: {included: true, alternativeID: "cloudreve"}
			high: {included: true, alternativeID: "cloudreve"}
		}
		alternatives: [{
			id:          "cloudreve"
			providerRef: "stackkits-cloudreve"
			moduleRef:   "stackkits-cloudreve-runtime"
			route: {serviceRef: "files", healthRef: "cloudreve-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["coolify", "dokploy", "komodo", "runtipi", "standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "dokploy", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "komodo", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					// Explicit only: Files binds to Runtipi when the Marketplace runs
					// Runtipi; no default or compute tier selects it. Backup quiesces
					// the exact app containers like the other adapters.
					{adapterRef: "runtipi", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["cloudreve-owner-bootstrap"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2FilesInfrastructure
		}, {
			id:          "opencloud"
			providerRef: "stackkits-opencloud"
			moduleRef:   "stackkits-opencloud-runtime"
			route: {serviceRef: "files", healthRef: "opencloud-http"}
			runtime: {allowedKinds: ["container"], allowedDeliveries: ["application-adapter"], allowedAdapterRefs: ["standalone-compose"], defaultAdapterRef: "standalone-compose", defaultFallbackAdapterRefs: [], compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}}]}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {settings: {allowedRefs: [], requiredRefs: []}, secretInputs: {allowedRefs: ["owner-password"], requiredRefs: ["owner-password"]}}
			infrastructure: _architectureV2OpencloudInfrastructure
		}, {
			id:          "nextcloud"
			providerRef: "stackkits-nextcloud"
			moduleRef:   "stackkits-nextcloud-runtime"
			route: {serviceRef: "files", healthRef: "nextcloud-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The upstream image initializes Nextcloud with administrator owner
			// from custody on first start; nextcloud-owner-login observes that
			// existing administrator read-only without changing passwords or users.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["nextcloud-owner-login"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password", "owner-password"]
					requiredRefs: ["database-password", "owner-password"]
				}
			}
			infrastructure: _architectureV2FilesNextcloudInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "vault"
			version:     "1.1.0"
			description: "Self-hosted password vault selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "vault"
		functionalCapabilities: ["password-vault", "secure-notes"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["secret"]
		defaultAlternative: "vaultwarden"
		computeTiers: {
			low: {included: true, alternativeID: "vaultwarden"}
			standard: {included: true, alternativeID: "vaultwarden"}
			high: {included: true, alternativeID: "vaultwarden"}
		}
		alternatives: [{
			id:          "vaultwarden"
			providerRef: "stackkits-vaultwarden"
			moduleRef:   "stackkits-vaultwarden-runtime"
			route: {serviceRef: "vault", healthRef: "vaultwarden-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["coolify", "dokploy", "komodo", "standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "dokploy", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "komodo", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["vault-owner-invite"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["admin-token"]
					requiredRefs: ["admin-token"]
				}
			}
			infrastructure: _architectureV2VaultInfrastructure
		}, {
			id:          "passbolt"
			providerRef: "stackkits-passbolt"
			moduleRef:   "stackkits-passbolt-runtime"
			route: {serviceRef: "vault", healthRef: "passbolt-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The first administrator completes registration with the Passbolt
			// browser extension, which creates the owner's OpenPGP key locally.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password", "database-root-password"]
					requiredRefs: ["database-password", "database-root-password"]
				}
			}
			infrastructure: _architectureV2VaultPassboltInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai"
			version:     "1.2.0"
			description: "Private AI chat and local model serving selected independently from kit architecture capabilities. Two alternatives share the same Ollama inference: Open WebUI (default) or AnythingLLM as the chat module."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["model-serving", "local-inference", "chat-interface"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "private-ai"
		computeTiers: {
			low: {included: false, reason: "CPU inference requires the explicit standard profile and model-specific capacity."}
			standard: {included: true, alternativeID: "private-ai"}
			high: {included: true, alternativeID: "private-ai"}
		}
		alternatives: [{
			id:          "private-ai"
			providerRef: "stackkits-private-ai"
			moduleRef:   "stackkits-private-ai-runtime"
			route: {serviceRef: "ai", healthRef: "private-ai-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner manages Ollama models (list, pull a reviewed model,
			// remove) with `stackkit setup ai`; nothing is pulled unasked.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["ollama-models"]}
			inputs: {
				// kombify-connector turns on the optional outbound connector to the
				// owner's kombify AI; `stackkit setup ai-connect` sets it only after
				// the connector token is in local custody.
				// model-pack-general, model-pack-coding, model-pack-vision and
				// model-size select the models pulled into Ollama during Apply.
				// external-provider holds the https base URL of an
				// OpenAI-compatible provider for Open WebUI; `stackkit setup
				// ai-provider` sets it only after binding the provider key to a
				// Wallet item delivered to this node.
				settings: {allowedRefs: ["kombify-connector", "model-pack-general", "model-pack-coding", "model-pack-vision", "model-size", "external-provider"], requiredRefs: [], descriptors: [
					{key: "kombify-connector", type: "boolean", label: "kombify connector"},
					{key: "model-pack-general", type: "boolean", label: "General model pack"},
					{key: "model-pack-coding", type: "boolean", label: "Coding model pack"},
					{key: "model-pack-vision", type: "boolean", label: "Vision model pack"},
					{key: "model-size", type: "string", label: "Model size", options: ["small", "medium", "large"]},
				]}
				secretInputs: {
					allowedRefs: ["owner-password", "session-key"]
					requiredRefs: ["owner-password", "session-key"]
				}
			}
			infrastructure: _architectureV2AIInfrastructure
		}, {
			// Chat alternative (capability ai.chat=anythingllm): the same
			// pinned Ollama plus AnythingLLM instead of Open WebUI.
			id:          "anythingllm"
			providerRef: "stackkits-anythingllm"
			moduleRef:   "stackkits-anythingllm-runtime"
			route: {serviceRef: "ai", healthRef: "anythingllm-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["owner-password", "session-key"]
					requiredRefs: ["owner-password", "session-key"]
				}
			}
			infrastructure: _architectureV2AnythingLLMInfrastructure
		}]
	},
	// Private AI image and video (docs/use-case-expansion/ai-agents.md),
	// selected through the image-video capability module. It needs a GPU:
	// the module has no CPU runtime.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-image-video"
			version:     "1.0.0"
			description: "ComfyUI image and video generation on the node's CPU or selected GPU with reviewed workflow templates, selected with the Private AI image-video module. ComfyUI has no sign-in of its own, so it is reached only on a private route behind the kit's login."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["image-generation", "video-generation"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "comfyui"
		alternatives: [{
			id:          "comfyui"
			providerRef: "stackkits-comfyui"
			moduleRef:   "stackkits-comfyui-runtime"
			route: {serviceRef: "ai-image-video", healthRef: "comfyui-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// Model weights are never bundled: the owner downloads a preset
			// after accepting its license.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["comfyui-model-download"]}
			inputs: {
				settings: {allowedRefs: ["comfyui-api-nodes"], requiredRefs: [], descriptors: [{key: "comfyui-api-nodes", type: "boolean", label: "ComfyUI API nodes"}]}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2ComfyUIInfrastructure
		}]
	},
	// Private AI personal assistant (docs/use-case-expansion/ai-agents.md),
	// selected through the assistant capability module. Experimental and
	// owner-only: the default tools inspect and draft; messaging, web search,
	// schedules and external writes are separate owner settings, off by default.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-assistant"
			version:     "1.0.0"
			description: "Hermes Agent personal assistant with persistent memory and skills on the node's local model, selected with the Private AI assistant module. It inspects and drafts by default; messaging, web search, schedules and external writes are toolsets the owner grants in Hermes. Its dashboard is reached only on a private route behind the kit's login and its own password."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["personal-assistant"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "hermes"
		alternatives: [{
			id:          "hermes"
			providerRef: "stackkits-hermes"
			moduleRef:   "stackkits-hermes-runtime"
			route: {serviceRef: "ai-assistant", healthRef: "hermes-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner pulls the model in Open WebUI or with Ollama; no model is
			// downloaded at install. Grants are Hermes toolsets the owner adds.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["dashboard-password", "dashboard-session-secret"], requiredRefs: ["dashboard-password", "dashboard-session-secret"]}
			}
			infrastructure: _architectureV2HermesInfrastructure
		}]
	},
	// Agentic Dev sandboxed harness (D-2026-12-16-02; moved from Private AI to
	// Dev), selected through the Dev agent-harness capability module. The agent
	// writes and runs code inside its own container under gVisor; a node without
	// runsc is refused before install.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-harness"
			version:     "1.0.0"
			description: "OpenHands task and coding agent whose shell, editor and automations run inside one gVisor-isolated container with its own workspace volume and the node's Ollama as model endpoint, selected with the Dev agent-harness module. Reached only on a private route behind the kit's login."
		}
		kind:       "application"
		useCaseRef: "dev"
		functionalCapabilities: ["agent-harness"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "openhands"
		alternatives: [{
			id:          "openhands"
			providerRef: "stackkits-openhands"
			moduleRef:   "stackkits-openhands-runtime"
			route: {serviceRef: "ai-harness", healthRef: "openhands-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner configures the agent in OpenHands itself; StackKits
			// seeds only the model endpoint at first start.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2OpenHandsInfrastructure
		}]
	},
	// Private AI agent control plane (docs/use-case-expansion/ai-agents.md),
	// selected through the agent-control-plane capability module. Paperclip
	// runs the agents of its local adapters as child processes, so its
	// container runs under the gVisor runtime like the agent harness; a node
	// without that runtime is refused before install.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-control-plane"
			version:     "1.0.0"
			description: "Paperclip agent control plane (org chart of agents, budgets, approvals, tasks) with its own PostgreSQL in one gVisor-isolated bundle, selected with the Private AI agent-control-plane module. Budgets default to zero and no provider key is configured; the installed Hermes is reachable on the private AI network. Reached only on a private route behind the kit's login and Paperclip's own login."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["agent-control-plane"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "paperclip"
		alternatives: [{
			id:          "paperclip"
			providerRef: "stackkits-paperclip"
			moduleRef:   "stackkits-paperclip-runtime"
			route: {serviceRef: "ai-control-plane", healthRef: "paperclip-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner signs up in Paperclip (first account is the instance
			// admin) and creates the company and agents there.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["database-password", "session-secret"], requiredRefs: ["database-password", "session-secret"]}
			}
			infrastructure: _architectureV2PaperclipInfrastructure
		}]
	},
	// Private AI speech (docs/use-case-expansion/ai-agents.md): kombify
	// SpeechKit server with local providers only, selected with the speech
	// capability module. Reached by the chat module over the private AI
	// network through its OpenAI-compatible audio routes; every /v1 route
	// requires the bearer token from custody or a paired device's own token.
	// Household devices cannot pass the kit's browser forward-auth, so they
	// use the server's governed LAN listener (port 8080), which the
	// host-network announcer advertises over mDNS (platform-eu2nt.8).
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-speech"
			version:     "1.0.0"
			description: "kombify SpeechKit server with local speech providers (Parakeet STT, Kokoro TTS, the node's Ollama for Assist), selected with the Private AI speech module. It serves the chat module on the node's private AI network and the household's devices on the LAN (port 18080, announced over mDNS as _speechkit._tcp), each behind its bearer or device token."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["speech-to-text", "text-to-speech"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "speechkit"
		alternatives: [{
			id:          "speechkit"
			providerRef: "stackkits-speechkit"
			moduleRef:   "stackkits-speechkit-runtime"
			route: {serviceRef: "ai-speech", healthRef: "speechkit-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The STT component fetches its CC-BY-4.0 Parakeet model files at
			// first start; no owner setup action exists.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["server-token"], requiredRefs: ["server-token"]}
			}
			infrastructure: _architectureV2SpeechKitInfrastructure
		}]
	},
	// Private AI add-ons (docs/use-case-expansion/ai-agents.md). Each is a
	// separate workload selected through a Private AI capability module. They
	// hold no owner data: nothing is backed up, and they are reached only by
	// Open WebUI over the node's private AI network.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-search"
			version:     "1.0.0"
			description: "Private SearXNG meta search that Open WebUI uses for web search, selected with the Private AI web-search module. It joins the node's private AI network and has no route of its own."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["web-search"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: []
		defaultAlternative: "searxng"
		alternatives: [{
			id:          "searxng"
			providerRef: "stackkits-searxng"
			moduleRef:   "stackkits-searxng-runtime"
			route: {serviceRef: "ai-search", healthRef: "searxng-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["searxng-secret"], requiredRefs: ["searxng-secret"]}
			}
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-documents"
			version:     "1.0.0"
			description: "Document text extraction for Open WebUI through Apache Tika, or Docling for scanned and complex layouts, selected with the Private AI document-parsing module. It joins the node's private AI network and has no route of its own."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["document-parsing"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: []
		defaultAlternative: "tika"
		alternatives: [{
			id:          "tika"
			providerRef: "stackkits-tika"
			moduleRef:   "stackkits-tika-runtime"
			route: {serviceRef: "ai-documents", healthRef: "tika-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}, {
			id:          "docling"
			providerRef: "stackkits-docling"
			moduleRef:   "stackkits-docling-runtime"
			route: {serviceRef: "ai-documents", healthRef: "docling-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}]
	},
	// The model router: one OpenAI-compatible endpoint for the owner's apps
	// and devices in front of the node's Ollama. Devices cannot sign in to the
	// kit's login, so the route carries no forward auth; LiteLLM itself
	// requires the master key on every model route.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-gateway"
			version:     "1.0.0"
			description: "LiteLLM model router that gives the owner's apps and devices one OpenAI-compatible endpoint for the node's Ollama models, selected with the Private AI model-router module. Every request needs the master key from owner custody; the route is local or remote-private, never public."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["model-routing"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: []
		defaultAlternative: "litellm"
		alternatives: [{
			id:          "litellm"
			providerRef: "stackkits-litellm"
			moduleRef:   "stackkits-litellm-runtime"
			route: {serviceRef: "ai-gateway", healthRef: "litellm-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["master-key"], requiredRefs: ["master-key"]}
			}
		}]
	},
	// The vector store: Qdrant on the private AI network for the chat module's
	// knowledge base. Unlike the other add-ons it keeps owner data (the
	// collections), so it declares storage, backup and restore. The API key from
	// custody guards every request; the endpoint is never public.
	#WorkloadContractV2 & {
		metadata: {
			id:          "ai-vectors"
			version:     "1.0.0"
			description: "Qdrant vector store that holds the chat module's knowledge-base vectors (embeddings from bge-m3 on the node's Ollama), selected with the Private AI vector-store module. It joins the node's private AI network, needs the API key from owner custody on every request and is local or remote-private, never public."
		}
		kind:       "application"
		useCaseRef: "ai"
		functionalCapabilities: ["vector-store"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "qdrant"
		alternatives: [{
			id:          "qdrant"
			providerRef: "stackkits-qdrant"
			moduleRef:   "stackkits-qdrant-runtime"
			route: {serviceRef: "ai-vectors", healthRef: "qdrant-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["api-key"], requiredRefs: ["api-key"]}
			}
			infrastructure: _architectureV2QdrantInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "dev"
			version:     "1.1.0"
			description: "Private Git hosting and private repository collaboration selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "dev"
		functionalCapabilities: ["source-control", "git-hosting", "developer-collaboration"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "gitea"
		computeTiers: {
			low: {included: false, reason: "Git hosting is available on the standard profile; repository growth needs a separate data budget."}
			standard: {included: true, alternativeID: "gitea"}
			high: {included: true, alternativeID: "gitea"}
		}
		alternatives: [{
			id:          "gitea"
			providerRef: "stackkits-gitea"
			moduleRef:   "stackkits-gitea-runtime"
			route: {serviceRef: "dev", healthRef: "gitea-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["gitea-owner-login"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["owner-password"]
					requiredRefs: ["owner-password"]
				}
			}
			infrastructure: _architectureV2DevInfrastructure
		}, {
			id:          "forgejo"
			providerRef: "stackkits-forgejo"
			moduleRef:   "stackkits-forgejo-runtime"
			route: {serviceRef: "dev", healthRef: "forgejo-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["forgejo-owner-login"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["owner-password"]
					requiredRefs: ["owner-password"]
				}
			}
			infrastructure: _architectureV2DevForgejoInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "documents"
			version:     "1.0.0"
			description: "Optional private Files archive with Paperless-ngx for OCR and search or Papra for lightweight storage."
		}
		kind:       "application"
		useCaseRef: "files"
		functionalCapabilities: ["document-ingestion", "ocr", "document-search", "document-management"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "paperless-ngx"
		computeTiers: {
			low: {included: false, reason: "The first Paperless-ngx path uses the standard profile and a separate data budget."}
			standard: {included: true, alternativeID: "paperless-ngx"}
			high: {included: true, alternativeID: "paperless-ngx"}
		}
		alternatives: [{
			id:          "paperless-ngx"
			providerRef: "stackkits-paperless-ngx"
			moduleRef:   "stackkits-paperless-runtime"
			route: {serviceRef: "documents", healthRef: "paperless-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// Paperless performs its idempotent owner bootstrap from the official
			// PAPERLESS_ADMIN_* environment at application start.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["paperless-owner-login"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password", "owner-password", "session-key"]
					requiredRefs: ["database-password", "owner-password", "session-key"]
				}
			}
			infrastructure: _architectureV2DocumentsInfrastructure
		}, SingleServiceApplications.papra.alternative]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "game"
			version:     "1.0.0"
			description: "Self-hosted game servers through a Panel and its Wings node daemon with curated Minecraft profiles: Calagopus by default, Pterodactyl as alternative (ADR-0043, ADR-0048, D-2026-12-16-02)."
		}
		kind:       "application"
		useCaseRef: "game"
		functionalCapabilities: ["game-server-hosting", "game-server-management"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		// ADR-0048: Calagopus is the recommendation for new installations; an
		// existing installation keeps the alternative its spec records.
		defaultAlternative: "calagopus"
		computeTiers: {
			low: {included: false, reason: "Game servers need the standard profile and their own memory budget."}
			standard: {included: true, alternativeID: "calagopus"}
			high: {included: true, alternativeID: "calagopus"}
		}
		alternatives: [{
			id:          "calagopus"
			providerRef: "stackkits-calagopus"
			moduleRef:   "stackkits-calagopus-runtime"
			route: {serviceRef: "game", healthRef: "calagopus-panel-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The bootstrap steps create the owner, custody keys and node;
			// game servers are created by the owner-approved setup action.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["calagopus-game-server-setup"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs:  _architectureV2CalagopusSecretSlots
					requiredRefs: _architectureV2CalagopusSecretSlots
				}
			}
			infrastructure: _architectureV2CalagopusGameInfrastructure
		}, {
			id:          "pterodactyl"
			providerRef: "stackkits-pterodactyl"
			moduleRef:   "stackkits-pterodactyl-runtime"
			route: {serviceRef: "game", healthRef: "pterodactyl-panel-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The bootstrap component creates the owner, node and API keys from
			// custody; game servers are created by the owner-approved setup action.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["pterodactyl-game-server-setup"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs:  _architectureV2PterodactylSecretSlots
					requiredRefs: _architectureV2PterodactylSecretSlots
				}
			}
			infrastructure: _architectureV2GameInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "mail"
			version:     "1.0.0"
			description: "Client-first private mail: Roundcube webmail for an existing external IMAP/SMTP mailbox. No mail server, DNS or MX record is created."
		}
		kind:       "application"
		useCaseRef: "mail"
		functionalCapabilities: ["webmail-client", "mailbox-access", "address-book"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "roundcube"
		computeTiers: {
			low: {included: true, alternativeID: "roundcube"}
			standard: {included: true, alternativeID: "roundcube"}
			high: {included: true, alternativeID: "roundcube"}
		}
		alternatives: [{
			id:          "roundcube"
			providerRef: "stackkits-roundcube"
			moduleRef:   "stackkits-roundcube-runtime"
			route: {serviceRef: "mail", healthRef: "roundcube-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner-approved action stores the owner's IMAP/SMTP endpoints
			// (never the password) and verifies a real mailbox login through
			// Roundcube's own login form. Before it runs, logins are refused.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["roundcube-mailbox-login"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["session-key"]
					requiredRefs: ["session-key"]
				}
			}
			infrastructure: _architectureV2MailInfrastructure
		}]
	},
	// ADR-0046 & D-2026-12-16-02: the own mail server is a separate optional
	// workload consolidated under the Mail use case; it never changes the
	// client-first default selection.
	#WorkloadContractV2 & {
		metadata: {
			id:          "mail-server"
			version:     "1.0.0"
			description: "Own mail server: Stalwart receives and sends mail for the owner's domain on a dedicated public Cloud node. DNS records are printed for the owner, never created."
		}
		kind:       "application"
		useCaseRef: "mail"
		functionalCapabilities: ["mail-server", "mailbox-hosting", "smtp-delivery", "imap-access"]
		// Cloud only (ADR-0046 amendment 2026-09-25): home publication is
		// home-outbound through an external fabric, so a home node cannot be
		// the direct-inbound MX host with its own fixed public IPv4.
		supportedSiteKinds: ["cloud"]
		// The mail server runs on a dedicated node that hosts no other
		// application workload.
		exclusiveNode: true
		dataClasses: ["personal"]
		defaultAlternative: "stalwart"
		computeTiers: {
			low: {included: true, alternativeID: "stalwart"}
			standard: {included: true, alternativeID: "stalwart"}
			high: {included: true, alternativeID: "stalwart"}
		}
		alternatives: [{
			id:          "stalwart"
			providerRef: "stackkits-stalwart"
			moduleRef:   "stackkits-stalwart-runtime"
			route: {serviceRef: "mail-server", healthRef: "stalwart-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The owner-approved action creates the mail domain and first
			// mailbox, prints the DNS records and verifies IMAP and submission.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["stalwart-mail-domain-setup"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["admin-password"]
					requiredRefs: ["admin-password"]
				}
			}
			infrastructure: _architectureV2MailServerInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "media"
			version:     "1.0.0"
			description: "Self-hosted media library selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "media"
		functionalCapabilities: ["media-server", "video-stream"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "jellyfin"
		computeTiers: {
			low: {included: false, reason: "Jellyfin library and transcode are not on the Basement low graph."}
			standard: {included: true, alternativeID: "jellyfin"}
			high: {included: true, alternativeID: "jellyfin"}
		}
		alternatives: [{
			id:          "jellyfin"
			providerRef: "stackkits-jellyfin"
			moduleRef:   "stackkits-jellyfin-runtime"
			route: {serviceRef: "media", healthRef: "jellyfin-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["coolify", "komodo", "standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
					{adapterRef: "komodo", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["jellyfin-owner-bootstrap"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2MediaInfrastructure
		}, {
			id:          "emby"
			providerRef: "stackkits-emby"
			moduleRef:   "stackkits-emby-runtime"
			route: {serviceRef: "media", healthRef: "emby-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// Emby's first-run wizard creates the administrator behind the
			// forward-auth gate; StackKits verifies it and the owner-custodied
			// libraries with the owner's explicit credentials, and never
			// stores an Emby credential or completes the wizard.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["emby-owner-bootstrap"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2MediaEmbyInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "media-music"
			version:     "1.0.0"
			description: "Music streaming through Navidrome from the owner-custodied media library, selected in addition to the media workload."
		}
		kind:       "application"
		useCaseRef: "media"
		functionalCapabilities: ["music-stream"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "navidrome"
		alternatives: [{
			id:          "navidrome"
			providerRef: "stackkits-navidrome"
			moduleRef:   "stackkits-navidrome-runtime"
			route: {serviceRef: "media-music", healthRef: "navidrome-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["navidrome-owner-bootstrap"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2NavidromeInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "media-audiobooks"
			version:     "1.0.0"
			description: "Audiobooks and podcasts through Audiobookshelf from the owner-custodied media library, selected in addition to the media workload."
		}
		kind:       "application"
		useCaseRef: "media"
		functionalCapabilities: ["audiobook-stream", "podcast-library"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "audiobookshelf"
		alternatives: [{
			id:          "audiobookshelf"
			providerRef: "stackkits-audiobookshelf"
			moduleRef:   "stackkits-audiobookshelf-runtime"
			route: {serviceRef: "media-audiobooks", healthRef: "audiobookshelf-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["audiobookshelf-owner-bootstrap"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2AudiobookshelfInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "smart-home-esphome"
			version:     "1.0.0"
			description: "ESPHome dashboard that builds and updates firmware for ESP devices reporting to Home Assistant, selected in addition to the smart-home workload."
		}
		kind:       "application"
		useCaseRef: "smart-home"
		functionalCapabilities: ["device-firmware"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "esphome"
		alternatives: [{
			id:          "esphome"
			providerRef: "stackkits-esphome"
			moduleRef:   "stackkits-esphome-runtime"
			route: {serviceRef: "smart-home-esphome", healthRef: "esphome-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose", "coolify"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2ESPHomeInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "files-office"
			version:     "1.0.0"
			description: "Euro-Office Document Server for browser editing of documents, spreadsheets and presentations, selected in addition to the files workload and connected to Nextcloud through the eurooffice-nextcloud app."
		}
		kind:       "application"
		useCaseRef: "files"
		functionalCapabilities: ["office-editing"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "euro-office"
		alternatives: [{
			id:          "euro-office"
			providerRef: "stackkits-euro-office"
			moduleRef:   "stackkits-euro-office-runtime"
			route: {serviceRef: "files-office", healthRef: "euro-office-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["nextcloud-euro-office-setup"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["jwt-secret"], requiredRefs: ["jwt-secret"]}
			}
			infrastructure: _architectureV2EuroofficeInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "smart-home-mqtt"
			version:     "1.0.0"
			description: "Eclipse Mosquitto MQTT broker for Home Assistant, Zigbee2MQTT and ESPHome devices, selected in addition to the smart-home workload."
		}
		kind:       "application"
		useCaseRef: "smart-home"
		functionalCapabilities: ["mqtt-broker"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "mosquitto"
		alternatives: [{
			id:          "mosquitto"
			providerRef: "stackkits-mosquitto"
			moduleRef:   "stackkits-mosquitto-runtime"
			route: {serviceRef: "smart-home-mqtt", healthRef: "mosquitto-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: ["lan-listener", "home-assistant-link"], requiredRefs: [], descriptors: [{key: "home-assistant-link", type: "boolean", label: "Home Assistant link"}]}
				secretInputs: {allowedRefs: ["mqtt-password"], requiredRefs: ["mqtt-password"]}
			}
			infrastructure: _architectureV2MosquittoInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "smart-home-zigbee"
			version:     "1.0.0"
			description: "Zigbee2MQTT bridge that exposes Zigbee devices to Home Assistant over MQTT, selected in addition to the smart-home workload with an owner-chosen Zigbee adapter."
		}
		kind:       "application"
		useCaseRef: "smart-home"
		functionalCapabilities: ["zigbee-bridge"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "zigbee2mqtt"
		alternatives: [{
			id:          "zigbee2mqtt"
			providerRef: "stackkits-zigbee2mqtt"
			moduleRef:   "stackkits-zigbee2mqtt-runtime"
			route: {serviceRef: "smart-home-zigbee", healthRef: "zigbee2mqtt-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: ["usb-device", "mqtt-server", "zigbee-adapter"], requiredRefs: ["usb-device", "mqtt-server"]}
				secretInputs: {allowedRefs: ["mqtt-password"], requiredRefs: ["mqtt-password"]}
			}
			infrastructure: _architectureV2Zigbee2mqttInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "photos-share"
			version:     "1.0.0"
			description: "Immich Public Proxy serving only the share links the owner creates in Immich to people without an account, selected in addition to the photos workload."
		}
		kind:       "application"
		useCaseRef: "photos"
		functionalCapabilities: ["public-sharing"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: []
		defaultAlternative: "immich-public-proxy"
		alternatives: [{
			id:          "immich-public-proxy"
			providerRef: "stackkits-immich-public-proxy"
			moduleRef:   "stackkits-immich-public-proxy-runtime"
			route: {serviceRef: "photos-share", healthRef: "immich-public-proxy-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
				]
			}
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "photos-kiosk"
			version:     "1.0.0"
			description: "Immich Kiosk slideshow for photo frames and TVs, selected in addition to the photos workload; it reads Immich with an Immich-issued API key."
		}
		kind:       "application"
		useCaseRef: "photos"
		functionalCapabilities: ["slideshow"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "immich-kiosk"
		alternatives: [{
			id:          "immich-kiosk"
			providerRef: "stackkits-immich-kiosk"
			moduleRef:   "stackkits-immich-kiosk-runtime"
			route: {serviceRef: "photos-kiosk", healthRef: "immich-kiosk-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The Immich owner issues the add-on API key into local custody.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["immich-add-on-api-key"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["immich-api-key"], requiredRefs: ["immich-api-key"]}
			}
			infrastructure: _architectureV2ImmichKioskInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "photos-tools"
			version:     "1.0.0"
			description: "Immich Power Tools for bulk library maintenance, selected in addition to the photos workload; it uses an Immich-issued API key and the Immich database."
		}
		kind:       "application"
		useCaseRef: "photos"
		functionalCapabilities: ["library-maintenance"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "immich-power-tools"
		alternatives: [{
			id:          "immich-power-tools"
			providerRef: "stackkits-immich-power-tools"
			moduleRef:   "stackkits-immich-power-tools-runtime"
			route: {serviceRef: "photos-tools", healthRef: "immich-power-tools-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			// The Immich owner issues the add-on API key into local custody.
			setup: {mode: "on-demand", owner: "module", actionRefs: ["immich-add-on-api-key"]}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {allowedRefs: ["database-password", "immich-api-key"], requiredRefs: ["database-password", "immich-api-key"]}
			}
			infrastructure: _architectureV2ImmichPowerToolsInfrastructure
		}]
	},
	#WorkloadContractV2 & {
		metadata: {
			id:          "smart-home"
			version:     "1.0.0"
			description: "Self-hosted Home Assistant container selected independently from kit architecture capabilities."
		}
		kind:       "application"
		useCaseRef: "smart-home"
		functionalCapabilities: ["smart-home-hub", "automation"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "home-assistant"
		computeTiers: {
			low: {included: true, alternativeID: "home-assistant"}
			standard: {included: true, alternativeID: "home-assistant"}
			high: {included: true, alternativeID: "home-assistant"}
		}
		alternatives: list.Concat([[{
			id:          "home-assistant"
			providerRef: "stackkits-home-assistant"
			moduleRef:   "stackkits-home-assistant-runtime"
			route: {serviceRef: "smart-home", healthRef: "home-assistant-http"}
			runtime: {
				allowedKinds: ["container"]
				allowedDeliveries: ["application-adapter"]
				allowedAdapterRefs: ["coolify", "komodo", "standalone-compose"]
				defaultAdapterRef: "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility: [
					{adapterRef: "coolify", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
					{adapterRef: "komodo", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}},
					{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
				]
			}
			setup: {mode: "on-demand", owner: "module", actionRefs: ["home-assistant-owner-bootstrap"]}
			inputs: {
				settings: {
					allowedRefs: ["kombify-notify", "lan-discovery", "matter-server", "homekit-bridge-ip"]
					requiredRefs: []
					descriptors: [
						{key: "lan-discovery", type: "boolean", label: "Home LAN discovery"},
						{key: "matter-server", type: "boolean", label: "Matter Server"},
						{key: "homekit-bridge-ip", type: "string", label: "Private IPv4 address for Apple Home"},
					]
				}
				secretInputs: {allowedRefs: [], requiredRefs: []}
			}
			infrastructure: _architectureV2SmartHomeInfrastructure
		}, SingleServiceApplications.openhab.alternative], _architectureV2HomeAssistantInstanceAlternatives])
	},
]

_architectureV2ApplicationLifecycleContracts: [
	#ApplicationLifecycleContractV1 & {metadata: {id: "media-music", version: "1.0.0", description: "Music streaming add-on of the media use case."}, workloadRef: "media-music", useCaseRef: "media", packageRef: "media", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "media-audiobooks", version: "1.0.0", description: "Audiobook and podcast add-on of the media use case."}, workloadRef: "media-audiobooks", useCaseRef: "media", packageRef: "media", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "smart-home-esphome", version: "1.0.0", description: "ESPHome add-on of the smart-home use case."}, workloadRef: "smart-home-esphome", useCaseRef: "smart-home", packageRef: "smart-home", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "files-office", version: "1.0.0", description: "Office editing add-on of the files use case."}, workloadRef: "files-office", useCaseRef: "files", packageRef: "files", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "smart-home-mqtt", version: "1.0.0", description: "MQTT broker add-on of the smart-home use case."}, workloadRef: "smart-home-mqtt", useCaseRef: "smart-home", packageRef: "smart-home", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-image-video", version: "1.0.0", description: "Image and video add-on of the Private AI use case."}, workloadRef: "ai-image-video", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-harness", version: "1.0.0", description: "Sandboxed coding agent harness add-on of the Dev use case (D-2026-12-16-02)."}, workloadRef: "ai-harness", useCaseRef: "dev", packageRef: "dev", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-control-plane", version: "1.0.0", description: "Agent control-plane add-on of the Private AI use case."}, workloadRef: "ai-control-plane", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-speech", version: "1.0.0", description: "Speech add-on of the Private AI use case."}, workloadRef: "ai-speech", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-assistant", version: "1.0.0", description: "Personal assistant add-on of the Private AI use case."}, workloadRef: "ai-assistant", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "smart-home-zigbee", version: "1.0.0", description: "Zigbee bridge add-on of the smart-home use case."}, workloadRef: "smart-home-zigbee", useCaseRef: "smart-home", packageRef: "smart-home", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-search", version: "1.0.0", description: "Web search add-on of the Private AI use case."}, workloadRef: "ai-search", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-documents", version: "1.0.0", description: "Document parsing add-on of the Private AI use case."}, workloadRef: "ai-documents", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-gateway", version: "1.0.0", description: "Model router add-on of the Private AI use case."}, workloadRef: "ai-gateway", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "ai-vectors", version: "1.0.0", description: "Vector store add-on of the Private AI use case."}, workloadRef: "ai-vectors", useCaseRef: "ai", packageRef: "ai", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "photos-share", version: "1.0.0", description: "Public share-link add-on of the photos use case."}, workloadRef: "photos-share", useCaseRef: "photos", packageRef: "photos", lifecycle: #StandardUseCaseLifecycle},
	#ApplicationLifecycleContractV1 & {metadata: {id: "photos-kiosk", version: "1.0.0", description: "Slideshow add-on of the photos use case."}, workloadRef: "photos-kiosk", useCaseRef: "photos", packageRef: "photos", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "photos-tools", version: "1.0.0", description: "Library maintenance add-on of the photos use case."}, workloadRef: "photos-tools", useCaseRef: "photos", packageRef: "photos", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {metadata: {id: "dev", version: "1.0.0", description: "Private Git lifecycle; CI runners are a separate selection."}, workloadRef: "dev", useCaseRef: "dev", packageRef: "dev", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {
		metadata: {id: "game", version: "1.0.0", description: "Owner-controlled game platform lifecycle (Calagopus or Pterodactyl); game servers are created by the owner-approved setup action (ADR-0043, ADR-0048, D-2026-12-16-02)."}
		workloadRef: "game", useCaseRef: "game", packageRef: "game"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {metadata: {id: "documents", version: "1.0.0", description: "Lifecycle of the selected Paperless-ngx or Papra document archive in Files."}, workloadRef: "documents", useCaseRef: "files", packageRef: "files", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}},
	#ApplicationLifecycleContractV1 & {
		metadata: {id: "mail", version: "1.0.0", description: "Owner-controlled Roundcube webmail lifecycle; the mailbox stays with the owner's external provider and is verified by the owner-approved setup action."}
		workloadRef: "mail", useCaseRef: "mail", packageRef: "mail"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {id: "mail-server", version: "1.0.0", description: "Owner-controlled Stalwart mail server lifecycle consolidated under the Mail use case (ADR-0046, D-2026-12-16-02)."}
		workloadRef: "mail-server", useCaseRef: "mail", packageRef: "mail"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {id: "ai", version: "1.0.0", description: "Owner-controlled Private AI lifecycle; model download is an explicit owner operation."}
		workloadRef: "ai", useCaseRef: "ai", packageRef: "ai"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {
			id:          "photos"
			version:     "1.0.0"
			description: "Reusable owner-controlled lifecycle for the Photos Application Kit."
		}
		workloadRef: "photos"
		useCaseRef:  "photos"
		packageRef:  "photos"
		lifecycle: #StandardUseCaseLifecycle & {
			referenceVertical: true
			stages: setup: {}
		}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {
			id:          "files"
			version:     "1.0.0"
			description: "Reusable owner-controlled lifecycle for the Files Application Kit."
		}
		workloadRef: "files"
		useCaseRef:  "files"
		packageRef:  "files"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {
			id:          "vault"
			version:     "1.0.0"
			description: "Reusable owner-controlled lifecycle for the Vault Application Kit."
		}
		workloadRef: "vault"
		useCaseRef:  "vault"
		packageRef:  "vault"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {
			id:          "media"
			version:     "1.0.0"
			description: "Reusable owner-controlled lifecycle for the Media Application Kit."
		}
		workloadRef: "media"
		useCaseRef:  "media"
		packageRef:  "media"
		lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
	},
	#ApplicationLifecycleContractV1 & {
		metadata: {
			id:          "smart-home"
			version:     "1.0.0"
			description: "Reusable owner-controlled lifecycle for the Smart Home Application Kit."
		}
		workloadRef: "smart-home"
		useCaseRef:  "smart-home"
		packageRef:  "smart-home"
		lifecycle: #StandardUseCaseLifecycle & {
			stages: {setup: {}, adopt: {}}
			adoption: {
				imageRef: [for module in _architectureV2Modules if module.metadata.id == "stackkits-home-assistant-runtime" {module.runtime.image.ref}][0]
				imageDigest: [for module in _architectureV2Modules if module.metadata.id == "stackkits-home-assistant-runtime" {module.runtime.image.digest}][0]
				version: "2026.9.4"
			}
		}
	},
]

_architectureV2TLSCapabilityContracts: [
	{
		metadata: {
			id:          "internal-pki"
			version:     "1.0.0"
			description: "Home-private certificate policy resolved through a dedicated internal CA adapter."
			layer:       "platform"
		}
		supportedSiteKinds: ["home"]
		evidence: ["internal-pki-contract"]
		tlsProfile: {
			id:   "stackkits-internal-pki-profile", capabilityRef: "internal-pki"
			mode: "internal", trustDomain:                         "private", minimumVersion: "TLS1.2"
			allowedIssuerKinds: ["internal-ca"]
		}
	},
	{
		metadata: {
			id:          "public-tls"
			version:     "1.0.0"
			description: "Public WebPKI certificate policy resolved through a dedicated ACME edge adapter."
			layer:       "platform"
		}
		supportedSiteKinds: ["cloud"]
		evidence: ["public-tls-contract"]
		tlsProfile: {
			id:   "stackkits-public-tls-profile", capabilityRef: "public-tls"
			mode: "terminate-at-edge", trustDomain:              "web-pki", minimumVersion: "TLS1.2"
			allowedIssuerKinds: ["acme"]
		}
	},
]

// Product-private catalog extensions override these defaults in a separate CUE
// source owned by the corresponding authority profile. A public projection can
// therefore omit the entire extension source without editing catalog text.
_architectureV2ProfileExtensionCapabilityContracts: [...#CapabilityContract] | *[]
_architectureV2ProfileExtensionProviders: [...#CapabilityProvider] | *[]
_architectureV2ProfileExtensionModules: [...#ModuleContractV2] | *[]
_architectureV2ProfileExtensionPrivilegedInterfaceApprovals: [...#PrivilegedInterfaceApprovalV2] | *[]

_architectureV2HACapabilities: ["availability-ha"]

// HA remains one add-on surface, while each kit and control-plane mode selects
// a distinct governed capability-adapter/module realization. The KitDefinition owns the
// policy envelope and references these immutable catalog IDs.
_architectureV2HARealizations: [
	{
		providerID: "stackkits-ha-basement-warm", moduleID: "stackkits-ha-basement-warm-runtime"
		supportedSiteKinds: ["home"], healthID: "ha-basement-warm-contract"
		authoritySelection:                     "any"
		evidenceRef:                            "ha-basement-warm-standby-failure-domain-proof"
	},
	{
		providerID: "stackkits-ha-basement-quorum", moduleID: "stackkits-ha-basement-quorum-runtime"
		supportedSiteKinds: ["home"], healthID: "ha-basement-quorum-contract"
		authoritySelection:                     "any"
		evidenceRef:                            "ha-basement-quorum-failure-domain-proof"
	},
	{
		providerID: "stackkits-ha-cloud-warm", moduleID: "stackkits-ha-cloud-warm-runtime"
		supportedSiteKinds: ["cloud"], healthID: "ha-cloud-warm-contract"
		authoritySelection:                      "any"
		evidenceRef:                             "ha-cloud-warm-standby-failure-domain-proof"
	},
	{
		providerID: "stackkits-ha-cloud-quorum", moduleID: "stackkits-ha-cloud-quorum-runtime"
		supportedSiteKinds: ["cloud"], healthID: "ha-cloud-quorum-contract"
		authoritySelection:                      "any"
		evidenceRef:                             "ha-cloud-quorum-failure-domain-majority-proof"
	},
	{
		providerID: "stackkits-ha-modern-warm", moduleID: "stackkits-ha-modern-warm-runtime"
		supportedSiteKinds: ["home", "cloud"], healthID: "ha-modern-warm-contract"
		authoritySelection:                              "control-authority-site"
		evidenceRef:                                     "ha-modern-warm-standby-partition-isolation-proof"
	},
	{
		providerID: "stackkits-ha-modern-quorum", moduleID: "stackkits-ha-modern-quorum-runtime"
		supportedSiteKinds: ["home", "cloud"], healthID: "ha-modern-quorum-contract"
		authoritySelection:                              "control-authority-site"
		evidenceRef:                                     "ha-modern-quorum-partition-majority-proof"
	},
]

// The canonical plan snapshot and, under the terramate target, the Terramate
// stack graph (stackkit.terramate-stack-graph/v1, derived from plan facts
// only) are the only artifacts that exist independently of selected modules.
// Compose/OpenTofu/Terramate outputs belong to concrete module contracts and
// must never be enumerated by Go compiler configuration.
_architectureV2PlanArtifacts: [#CatalogPlanArtifactV2 & {
	id:       "resolved-plan"
	kind:     "metadata"
	path:     ".stackkit/resolved-plan.json"
	format:   "json"
	mode:     "0600"
	required: true
	compatibleTargets: ["compose", "opentofu", "terramate"]
}, #CatalogPlanArtifactV2 & {
	id:       "terramate-stack-graph"
	kind:     "metadata"
	path:     ".stackkit/terramate-stack-graph.json"
	format:   "json"
	mode:     "0640"
	required: true
	compatibleTargets: ["terramate"]
}]

// These capabilities are intentionally catalogued without a provider. A kit
// that forbids one can therefore explain the governed contract, while any
// attempt to enable it still fails closed because no realization is approved.
_architectureV2DeniedCapabilities: [
	"cloud-enrollment-authority",
	"broad-lan-route-advertisement",
]

_architectureV2Capabilities: list.Concat([
	[for capabilityID in _architectureV2CoreCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Shared StackKits Architecture v2 contract for \(capabilityID)."
			layer:       "foundation"
		}
		supportedSiteKinds: ["home", "cloud"]
		evidence: ["resolved-plan-contract"]
	}],
	[for capabilityID in _architectureV2TelemetryCollectionCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Optional per-node OTLP collector-intent generation; runtime lifecycle, credentials, and telemetry backend ownership remain external."
			layer:       "platform"
		}
		requires: [{id: "observability-evidence"}]
		supportedSiteKinds: ["home", "cloud"]
		evidence: ["monitoring-agent-intent-contract"]
	}],
	[for capabilityID in _architectureV2LocalCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Home-site Architecture v2 contract for \(capabilityID)."
			layer:       "platform"
		}
		supportedSiteKinds: ["home"]
		evidence: ["SK-S1"]
	}],
	[for capabilityID in _architectureV2BasementComposeCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Basement-owned Compose rollout contract; it is not inferred from a home site or legacy context."
			layer:       "platform"
		}
		requires: [{id: "site-local"}]
		supportedSiteKinds: ["home"]
		evidence: ["basement-compose-contract-governance"]
	}],
	[for capabilityID in _architectureV2CloudCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Cloud-site Architecture v2 contract for \(capabilityID)."
			layer:       "platform"
		}
		supportedSiteKinds: ["cloud"]
		evidence: ["SK-S2", "SK-S3"]
	}],
	_architectureV2ApplicationCapabilityContracts,
	_architectureV2TLSCapabilityContracts,
	_architectureV2ProfileExtensionCapabilityContracts,
	[for capabilityID in _architectureV2HACapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "High-availability add-on contract for \(capabilityID)."
			layer:       "operations"
		}
		supportedSiteKinds: ["home", "cloud"]
		evidence: ["ha-failure-domain-proof"]
	}],
	[for capabilityID in _architectureV2DeniedCapabilities {
		metadata: {
			id:          capabilityID
			version:     "1.0.0"
			description: "Known unsafe or profile-incompatible contract for \(capabilityID)."
			layer:       "foundation"
		}
		supportedSiteKinds: ["home", "cloud"]
	}],
])

_architectureV2Providers: list.Concat([[
	{
		metadata: {id: "stackkits-core-topology", version: "1.0.0"}
		provides: _architectureV2CoreTopologyCapabilities
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "topology", topology: {siteKinds: ["home", "cloud"]}}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-service-catalog", version: "1.0.0"}
		provides: _architectureV2ServiceCatalogCapabilities
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-access-policy-contract", version: "1.0.0"}
		provides: _architectureV2AccessPolicyCapabilities
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-storage-data-policy", version: "1.1.0"}
		provides: _architectureV2StorageDataPolicyCapabilities
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: ["stackkits-storage-allocation", "stackkits-workload-data-binding"]
				optional: []
			}
		}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "storage-data-policy-contract", kind: "contract"}]
		evidence: ["storage-allocation-contract", "workload-data-binding-contract"]
	},
	{
		metadata: {id: "stackkits-workload-runtime-contract", version: "1.0.0"}
		provides: _architectureV2WorkloadRuntimeContractCapabilities
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-secrets-recovery-contract", version: "1.0.0"}
		provides: _architectureV2SecretsRecoveryCapabilities
		requires: [{id: "storage-data-policy"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-backup-core-contract", version: "1.1.0"}
		provides: _architectureV2BackupCoreCapabilities
		requires: [{id: "storage-data-policy"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: [
					"stackkits-backup-source",
					"stackkits-snapshot",
					"stackkits-restore",
					"stackkits-recovery",
				]
				optional: []
			}
		}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "backup-lifecycle-contract", kind: "contract"}]
		evidence: [
			"backup-source-contract",
			"snapshot-anchor",
			"restore-result",
			"recovery-evidence",
		]
	},
	{
		metadata: {id: "stackkits-observability-evidence-contract", version: "1.0.0"}
		provides: _architectureV2ObservabilityEvidenceCapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-monitoring-agent", version: "1.1.0"}
		provides: _architectureV2TelemetryCollectionCapabilities
		requires: [{id: "observability-evidence"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-monitoring-agent-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "monitoring-agent-intent-contract", kind: "contract"}]
		evidence: ["monitoring-agent-intent-contract"]
	},
	{
		metadata: {id: "stackkits-lifecycle-update-contract", version: "1.0.0"}
		provides: _architectureV2LifecycleUpdateCapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["home", "cloud"]
	},
	{
		metadata: {id: "stackkits-security-baseline", version: "1.0.0"}
		provides: _architectureV2SecurityBaselineCapabilities
		requires: [{id: "topology-core"}, {id: "external-host-admission"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["security-baseline"], optional: []}}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "security-baseline-contract", kind: "contract"}]
		evidence: ["security-baseline-executor-contract"]
	},
	{
		metadata: {id: "stackkits-core-host-bootstrap", version: "1.0.0"}
		provides: _architectureV2CoreHostBootstrapCapabilities
		requires: [{id: "topology-core"}, {id: "external-host-admission"}, {id: "storage-data-policy"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-core-host-bootstrap"], optional: []}}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "core-host-bootstrap-contract", kind: "contract"}]
		evidence: ["core-host-bootstrap-executor-contract"]
	},
	{
		metadata: {id: "stackkits-host-admission", version: "1.0.0"}
		provides: _architectureV2HostAdmissionCapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind:               "host"
			ownerRef:           "stackkits-host-admission"
			realizationSupport: _architectureV2HostAdmissionSupport
			inputBindings: {}
		}
		selection: defaultForSiteKinds: ["home", "cloud"]
		health: [{id: "stackkits-host-admission-contract", kind: "contract"}]
		evidence: ["host-conformance-receipt-contract"]
	},
	{
		metadata: {id: "stackkits-home-device-authority", version: "1.0.0"}
		provides: _architectureV2HomeIdentityAuthorityCapabilities
		requires: [{id: "topology-core"}, {id: "device-trust-core"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-device-authority-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-device-authority-policy-contract", kind: "contract"}]
		evidence: ["home-device-authority-policy-contract"]
	},
	{
		metadata: {id: "stackkits-basement-identity-trust-policy", version: "1.0.0"}
		provides: _architectureV2IdentityCapabilities
		requires: [{id: "topology-core"}, {id: "device-enrollment-home"}, {id: "local-control-authority"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-basement-identity-trust-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "basement-identity-trust-policy-contract", kind: "contract"}]
		evidence: ["basement-identity-trust-policy-contract"]
	},
	{
		metadata: {id: "stackkits-cloud-identity-trust-policy", version: "1.0.0"}
		provides: list.Concat([_architectureV2IdentityCapabilities, _architectureV2CloudIdentityAuthorityCapabilities])
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-cloud-identity-trust-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["cloud"]
		health: [{id: "cloud-identity-trust-policy-contract", kind: "contract"}]
		evidence: ["cloud-identity-trust-policy-contract"]
	},
	{
		metadata: {id: "stackkits-local", version: "1.0.0"}
		provides: _architectureV2LocalTopologyCapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "topology", topology: {siteKinds: ["home"]}}
		selection: defaultForSiteKinds: ["home"]
	},
	{
		metadata: {id: "stackkits-home-lan-dns-contract", version: "1.0.0"}
		provides: _architectureV2HomeLANDNSCapabilities
		requires: [{id: "site-local"}, {id: "service-catalog"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-lan-dns-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-lan-dns-policy-contract", kind: "contract"}]
		evidence: ["home-lan-dns-policy-contract"]
	},
	{
		metadata: {id: "stackkits-home-private-remote-access", version: "1.0.0"}
		provides: _architectureV2HomePrivateRemoteAccessCapabilities
		requires: [{id: "site-local"}, {id: "lan-access-policy"}, {id: "device-trust-core"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-private-remote-access-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-private-remote-access-contract", kind: "contract"}]
		evidence: ["home-private-remote-access-contract"]
	},
	{
		metadata: {id: "stackkits-home-public-publish-egress", version: "1.0.0"}
		provides: _architectureV2HomePublicPublishEgressCapabilities
		requires: [{id: "site-local"}, {id: "access-policy"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-public-publish-egress-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-public-publish-egress-contract", kind: "contract"}]
		evidence: ["home-public-publish-egress-contract"]
	},
	{
		metadata: {id: "stackkits-home-encrypted-offsite-backup", version: "1.0.0"}
		provides: _architectureV2HomeEncryptedOffsiteBackupCapabilities
		requires: [{id: "site-local"}, {id: "backup-core"}, {id: "storage-data-policy"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-encrypted-offsite-backup-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-encrypted-offsite-backup-contract", kind: "contract"}]
		evidence: ["home-encrypted-offsite-backup-contract"]
	},
	{
		metadata: {id: "stackkits-home-backup-target", version: "1.0.0"}
		provides: _architectureV2HomeBackupTargetCapabilities
		requires: [{id: "host-bootstrap"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-backup-target"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-backup-target-contract", kind: "contract"}]
		evidence: ["home-backup-target-executor-contract"]
	},
	{
		metadata: {id: "stackkits-internal-pki", version: "1.0.0"}
		provides: _architectureV2InternalPKICapabilities
		requires: [{id: "site-local"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-internal-pki-contract"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "internal-pki-renewal-contract", kind: "contract"}]
		evidence: ["internal-pki-contract"]
		certificateIssuers: [{
			id: "stackkits-internal-ca", capabilityRef: "internal-pki", kind: "internal-ca", challenge: "none"
			supportedSiteKinds: ["home"], validitySeconds: 86400
			owner: {providerRef: "stackkits-internal-pki", moduleRef: "stackkits-internal-pki-contract", materializationSupport: "native-local"}
			requiredInputSlotIDs: []
			materialSlots: [
				{id: "root-certificate", purpose: "certificate-chain", sensitivity: "public"},
				{id: "root-private-key", purpose: "private-key", sensitivity: "secret"},
				{id: "trust-root", purpose: "trust-root", sensitivity: "public"},
			]
			renewal: {required: true, healthGateRef: "internal-pki-renewal-contract", renewBeforeSeconds: 21000}
		}]
	},
	{
		metadata: {id: "stackkits-local-autonomy-policy", version: "1.0.0"}
		provides: _architectureV2LocalAutonomyCapabilities
		requires: [{id: "site-local"}, {id: "local-control-authority"}, {id: "device-enrollment-home"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-local-autonomy-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "stackkits-local-autonomy-contract", kind: "contract"}]
		evidence: ["local-autonomy-policy-contract"]
	},
	{
		metadata: {id: "stackkits-home-access-policy", version: "1.0.0"}
		provides: _architectureV2HomeAccessCapabilities
		requires: [{id: "site-local"}, {id: "device-enrollment-home"}, {id: "device-trust-core"}, {id: "access-policy"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-access-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "stackkits-home-access-policy-contract", kind: "contract"}]
		evidence: ["home-access-policy-contract"]
	},
	{
		metadata: {id: "stackkits-home-lan-discovery-policy", version: "1.0.0"}
		provides: _architectureV2HomeLANDiscoveryCapabilities
		requires: [{id: "site-local"}, {id: "local-ingress"}, {id: "lan-access-policy"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-lan-discovery-policy-manifest"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "stackkits-home-lan-discovery-policy-contract", kind: "contract"}]
		evidence: ["home-lan-discovery-policy-contract"]
	},
	{
		metadata: {id: "stackkits-cloud-topology", version: "1.0.0"}
		provides: _architectureV2CloudTopologyCapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "topology", topology: {siteKinds: ["cloud"]}}
		selection: defaultForSiteKinds: ["cloud"]
	},
	{
		metadata: {id: "stackkits-cloud-placement-policy", version: "1.0.0"}
		provides: _architectureV2CloudPlacementPolicyCapabilities
		requires: [{id: "site-cloud"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["cloud"]
	},
	{
		metadata: {id: "stackkits-cloud-host-security", version: "1.1.0"}
		provides: _architectureV2CloudHostSecurityCapabilities
		requires: [{id: "site-cloud"}, {id: "host-bootstrap"}, {id: "security-baseline"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-cloud-host-security-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["cloud"]
		health: [{id: "cloud-host-security-contract", kind: "contract"}]
		evidence: ["cloud-host-security-contract"]
	},
	{
		metadata: {id: "stackkits-home-host-security", version: "1.0.0"}
		provides: _architectureV2HomeHostSecurityCapabilities
		requires: [{id: "site-local"}, {id: "host-bootstrap"}, {id: "security-baseline"}]
		supportedSiteKinds: ["home"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-home-host-security-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["home"]
		health: [{id: "home-host-security-contract", kind: "contract"}]
		evidence: ["home-host-security-contract"]
	},
	{
		metadata: {id: "stackkits-cloud-public-dns-contract", version: "1.0.0"}
		provides: _architectureV2CloudPublicDNSCapabilities
		requires: [{id: "site-cloud"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "contract"}
		selection: defaultForSiteKinds: ["cloud"]
	},
	{
		metadata: {id: "stackkits-cloud-public-edge", version: "1.0.0"}
		provides: _architectureV2CloudPublicEdgeCapabilities
		requires: [{id: "site-cloud"}, {id: "host-local-internet-firewall"}, {id: "internet-host-hardening"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-cloud-public-edge-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["cloud"]
		health: [{id: "cloud-public-edge-contract", kind: "contract"}]
		evidence: ["cloud-public-edge-contract"]
	},
	{
		metadata: {id: "stackkits-cloud-offsite-backup", version: "1.0.0"}
		provides: _architectureV2CloudOffsiteBackupCapabilities
		requires: [{id: "site-cloud"}, {id: "storage-data-policy"}, {id: "backup-core"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-cloud-offsite-backup-runtime"], optional: []}}
		selection: defaultForSiteKinds: ["cloud"]
		health: [{id: "cloud-offsite-backup-contract", kind: "contract"}]
		evidence: ["cloud-offsite-backup-contract"]
	},
	{
		metadata: {id: "stackkits-cloud-private-admin-mesh", version: "1.0.0"}
		provides: _architectureV2CloudPrivateAdminMeshCapabilities
		requires: [{id: "site-cloud"}, {id: "host-local-internet-firewall"}, {id: "device-trust-core"}, {id: "human-identity-core"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-cloud-private-admin-mesh-runtime"], optional: []}}
		health: [{id: "cloud-private-admin-mesh-contract", kind: "contract"}]
		evidence: ["cloud-private-admin-mesh-contract"]
	},
	{
		metadata: {id: "stackkits-public-tls", version: "1.0.0"}
		provides: _architectureV2PublicTLSCapabilities
		requires: [{id: "site-cloud"}, {id: "public-edge"}]
		supportedSiteKinds: ["cloud"]
		realization: {kind: "modules", moduleRefs: {required: ["stackkits-public-tls-contract"], optional: []}}
		selection: defaultForSiteKinds: ["cloud"]
		health: [{id: "public-tls-renewal-contract", kind: "contract"}]
		evidence: ["public-tls-contract"]
		certificateIssuers: [{
			id: "stackkits-public-acme", capabilityRef: "public-tls", kind: "acme", challenge: "http-01"
			supportedSiteKinds: ["cloud"], validitySeconds: 7776000
			owner: {providerRef: "stackkits-public-tls", moduleRef: "stackkits-public-tls-contract", materializationSupport: "contract-only"}
			requiredInputSlotIDs: []
			materialSlots: [
				{id: "certificate", purpose: "certificate-chain", sensitivity: "public"},
				{id: "private-key", purpose: "private-key", sensitivity: "secret"},
				{id: "acme-account-key", purpose: "issuer-account-key", sensitivity: "secret"},
			]
			renewal: {required: true, healthGateRef: "public-tls-renewal-contract", renewBeforeSeconds: 2592000}
		}]
	},
	{
		metadata: {id: "stackkits-basement-compose", version: "1.0.0"}
		provides: _architectureV2BasementComposeCapabilities
		requires: [{id: "topology-core"}, {id: "site-local"}]
		supportedSiteKinds: ["home"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: ["stackkits-basement-compose-runtime"]
				optional: ["socket-proxy"]
			}
		}
		health: [{id: "stackkits-basement-compose-contract", kind: "contract"}]
		evidence: ["basement-compose-contract-governance"]
	},
	{
		metadata: {id: "stackkits-basement-core", version: "1.0.0"}
		provides: _architectureV2BasementCoreCapabilities
		workloadRefs: ["basement-core"]
		requires: [
			{id: "backup-core"},
			{id: "host-bootstrap"},
			{id: "local-backup-target"},
			{id: "local-ingress"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-basement-core-runtime", "stackkits-basement-core-lite-runtime"]
			}
		}
		health: [{id: "basement-core-provider-contract", kind: "contract"}]
		evidence: ["basement-core-runtime-evidence"]
	},
	{
		metadata: {id: "stackkits-cloud-core", version: "1.0.0"}
		provides: _architectureV2CloudCoreCapabilities
		workloadRefs: ["cloud-core"]
		requires: [
			{id: "host-bootstrap"},
			{id: "public-edge"},
			{id: "public-tls"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-cloud-core-runtime", "stackkits-cloud-core-standalone-runtime", "stackkits-cloud-core-joined-runtime"]
			}
		}
		health: [{id: "cloud-core-provider-contract", kind: "contract"}]
		evidence: ["cloud-core-runtime-evidence"]
	},
	{
		metadata: {id: "stackkits-immich", version: "1.1.0"}
		provides: []
		workloadRefs: ["photos"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-immich-runtime"]
			}
		}
		evidence: ["SK-S1", "SK-S2", "SK-S4"]
	},
	{
		metadata: {id: "stackkits-immich-lite", version: "1.0.0"}
		provides: []
		workloadRefs: ["photos"]
		requires: [
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-immich-lite-runtime"]
			}
		}
		evidence: ["SK-S1", "SK-S2", "SK-S4"]
	},
	{
		metadata: {id: "stackkits-ente-photos", version: "1.0.0"}
		provides: []
		workloadRefs: ["photos"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-ente-photos-runtime"]
			}
		}
		evidence: ["ente-photos-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-nextcloud", version: "1.0.0"}
		provides: []
		workloadRefs: ["files"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-nextcloud-runtime"]
			}
		}
		evidence: ["nextcloud-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-cloudreve", version: "1.1.0"}
		provides: []
		workloadRefs: ["files"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-cloudreve-runtime"]
			}
		}
		evidence: ["cloudreve-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-opencloud", version: "1.1.0"}
		provides: []
		workloadRefs: ["files"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-opencloud-runtime"]
			}
		}
		evidence: ["opencloud-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-passbolt", version: "1.0.0"}
		provides: []
		workloadRefs: ["vault"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-passbolt-runtime"]
			}
		}
		evidence: ["passbolt-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-vaultwarden", version: "1.0.0"}
		provides: []
		workloadRefs: ["vault"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-vaultwarden-runtime"]
			}
		}
		evidence: ["vaultwarden-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-private-ai", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-private-ai-runtime"]
			}
		}
		evidence: ["private-ai-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-anythingllm", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-anythingllm-runtime"]
			}
		}
		evidence: ["anythingllm-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-comfyui", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-image-video"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-comfyui-runtime"]
			}
		}
		evidence: ["comfyui-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-hermes", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-assistant"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-hermes-runtime"]
			}
		}
		evidence: ["hermes-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-openhands", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-harness"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-openhands-runtime"]
			}
		}
		evidence: ["openhands-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-paperclip", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-control-plane"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-paperclip-runtime"]
			}
		}
		evidence: ["paperclip-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-speechkit", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-speech"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-speechkit-runtime"]
			}
		}
		evidence: ["speechkit-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-searxng", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-search"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-searxng-runtime"]
			}
		}
		evidence: ["searxng-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-tika", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-documents"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-tika-runtime"]
			}
		}
		evidence: ["tika-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-docling", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-documents"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-docling-runtime"]
			}
		}
		evidence: ["docling-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-litellm", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-gateway"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-litellm-runtime"]
			}
		}
		evidence: ["litellm-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-qdrant", version: "1.0.0"}
		provides: []
		workloadRefs: ["ai-vectors"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-qdrant-runtime"]
			}
		}
		evidence: ["qdrant-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-gitea", version: "1.0.0"}
		provides: []
		workloadRefs: ["dev"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-gitea-runtime"]
			}
		}
		evidence: ["gitea-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-forgejo", version: "1.0.0"}
		provides: []
		workloadRefs: ["dev"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-forgejo-runtime"]
			}
		}
		evidence: ["forgejo-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-paperless-ngx", version: "1.0.0"}
		provides: []
		workloadRefs: ["documents"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-paperless-runtime"]}
		}
		evidence: ["paperless-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-calagopus", version: "1.0.0"}
		provides: []
		workloadRefs: ["game"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-calagopus-runtime"]}
		}
		evidence: ["calagopus-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-pelican", version: "1.0.0"}
		provides: []
		workloadRefs: ["game"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-pelican-runtime"]}
		}
		evidence: ["pelican-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-pterodactyl", version: "1.0.0"}
		provides: []
		workloadRefs: ["game"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-pterodactyl-runtime"]}
		}
		evidence: ["pterodactyl-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-roundcube", version: "1.0.0"}
		provides: []
		workloadRefs: ["mail"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-roundcube-runtime"]}
		}
		evidence: ["roundcube-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-stalwart", version: "1.0.0"}
		provides: []
		workloadRefs: ["mail-server"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-stalwart-runtime"]}
		}
		evidence: ["stalwart-generated-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-emby", version: "1.0.0"}
		provides: []
		workloadRefs: ["media"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-emby-runtime"]
			}
		}
		evidence: ["emby-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-navidrome", version: "1.0.0"}
		provides: []
		workloadRefs: ["media-music"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-navidrome-runtime"]
			}
		}
		evidence: ["navidrome-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-audiobookshelf", version: "1.0.0"}
		provides: []
		workloadRefs: ["media-audiobooks"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-audiobookshelf-runtime"]
			}
		}
		evidence: ["audiobookshelf-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-esphome", version: "1.0.0"}
		provides: []
		workloadRefs: ["smart-home-esphome"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-esphome-runtime"]
			}
		}
		evidence: ["esphome-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-euro-office", version: "1.0.0"}
		provides: []
		workloadRefs: ["files-office"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-euro-office-runtime"]
			}
		}
		evidence: ["euro-office-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-mosquitto", version: "1.0.0"}
		provides: []
		workloadRefs: ["smart-home-mqtt"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-mosquitto-runtime"]
			}
		}
		evidence: ["mosquitto-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-zigbee2mqtt", version: "1.0.0"}
		provides: []
		workloadRefs: ["smart-home-zigbee"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-zigbee2mqtt-runtime"]
			}
		}
		evidence: ["zigbee2mqtt-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-immich-public-proxy", version: "1.0.0"}
		provides: []
		workloadRefs: ["photos-share"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-immich-public-proxy-runtime"]
			}
		}
		evidence: ["immich-public-proxy-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-immich-kiosk", version: "1.0.0"}
		provides: []
		workloadRefs: ["photos-kiosk"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-immich-kiosk-runtime"]
			}
		}
		evidence: ["immich-kiosk-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-immich-power-tools", version: "1.0.0"}
		provides: []
		workloadRefs: ["photos-tools"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-immich-power-tools-runtime"]
			}
		}
		evidence: ["immich-power-tools-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-jellyfin", version: "1.0.0"}
		provides: []
		workloadRefs: ["media"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-jellyfin-runtime"]
			}
		}
		evidence: ["jellyfin-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-home-assistant", version: "1.0.0"}
		provides: []
		workloadRefs: ["smart-home"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: []
				optional: ["stackkits-home-assistant-runtime"]
			}
		}
		evidence: ["home-assistant-selected-paas-runtime-contract"]
	},
	{
		metadata: {id: "stackkits-coolify", version: "1.0.0"}
		provides: []
		runtimeAdapterRefs: ["coolify"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: ["stackkits-coolify-runtime"]
				optional: []
			}
		}
		health: [{id: "coolify-runtime-contract", kind: "contract"}]
		evidence: ["coolify-adapter-contract"]
	},
	{
		metadata: {id: "stackkits-komodo", version: "1.0.0"}
		provides: []
		runtimeAdapterRefs: ["komodo"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: ["stackkits-komodo-bootstrap-runtime", "stackkits-komodo-core-runtime", "stackkits-komodo-periphery-runtime"]
				optional: []
			}
		}
		health: [
			{id: "komodo-core-runtime-contract", kind: "contract"},
			{id: "komodo-periphery-runtime-contract", kind: "contract"},
		]
		evidence: ["komodo-core-adapter-contract", "komodo-periphery-agent-contract"]
	},
	{
		metadata: {id: "stackkits-standalone-compose", version: "1.0.0"}
		provides: []
		runtimeAdapterRefs: ["standalone-compose"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {
				required: ["stackkits-standalone-compose-runtime"]
				optional: []
			}
		}
		health: [{id: "standalone-compose-runtime-contract", kind: "contract"}]
		evidence: ["standalone-compose-adapter-contract"]
	},
],
	_architectureV2ProfileExtensionProviders,
	[for haRealization in _architectureV2HARealizations {
		metadata: {id: haRealization.providerID, version: "1.0.0"}
		provides: _architectureV2HACapabilities
		requires: [{id: "topology-core"}]
		supportedSiteKinds: haRealization.supportedSiteKinds
		realization: {kind: "modules", moduleRefs: {required: [haRealization.moduleID], optional: []}}
		health: [{id: haRealization.healthID, kind: "contract"}]
		evidence: [haRealization.evidenceRef, "ha-availability-runtime-contract"]
	}],
])

_architectureV2UmbrellaSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "umbrella"
	level:           "contract-only"
	compatibleRendererRefs: []
	inputs: {
		contractComplete: false
		requiredRefs: []
	}
	artifacts: requiredRefs: []
	evidence: requiredRefs: []
}

_architectureV2HAAvailabilityRuntimeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {contractComplete: true, requiredRefs: ["stackId", "kit", "sites", "controlPlane", "moduleTargets", "moduleCapabilities", "availability"]}
	artifacts: {}
	evidence: requiredRefs: ["ha-availability-runtime-contract"]
}

_architectureV2TLSContractSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "contract-only"
	compatibleRendererRefs: []
	inputs: {contractComplete: false, requiredRefs: []}
	planInputs: {contractComplete: false, requiredRefs: []}
	artifacts: {requiredRefs: [], outputBindings: [], contracts: []}
	evidence: requiredRefs: []
}

_architectureV2SharedInfrastructureContractSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "contract-only"
	compatibleRendererRefs: []
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {contractComplete: true, requiredRefs: []}
	artifacts: {requiredRefs: [], outputBindings: [], contracts: []}
	evidence: requiredRefs: []
}

_architectureV2InternalPKIGenerationSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {contractComplete: true, requiredRefs: ["internalPKI", "kit", "stackId"]}
	artifacts: {
		requiredRefs: ["internal-pki-executor-contract"]
		outputBindings: [{artifactRef: "internal-pki-executor-contract", unitRef: "executor-contract", outputRef: "home/tls/internal-pki-executor-contract.json"}]
		contracts: [{
			id: "internal-pki-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["opentofu", "compose"]
			unitRef: "executor-contract", outputRef: "home/tls/internal-pki-executor-contract.json"
		}]
	}
	evidence: requiredRefs: ["internal-pki-contract"]
}

_architectureV2PublicTLSGenerationSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {contractComplete: true, requiredRefs: ["kit", "moduleTargets", "publicTLS", "stackId"]}
	artifacts: {
		requiredRefs: ["public-tls-executor-contract"]
		outputBindings: [{artifactRef: "public-tls-executor-contract", unitRef: "executor-contract", outputRef: "cloud/tls/executor-contract.json"}]
		contracts: [{
			id: "public-tls-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["opentofu", "compose"]
			unitRef: "executor-contract", outputRef: "cloud/tls/executor-contract.json"
		}]
	}
	evidence: requiredRefs: ["public-tls-contract"]
}

_architectureV2CoreHostBootstrapSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["host-runtime", "storage-roots"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "sites", "moduleTargets", "moduleCapabilities"]
	}
	artifacts: {
		requiredRefs: ["core-host-bootstrap-policy", _architectureV2TerramateProjectRoot.contract.id]
		outputBindings: [{
			artifactRef: "core-host-bootstrap-policy", unitRef: "host-policy", outputRef: "foundation/host-bootstrap/policy.json"
		}, _architectureV2TerramateProjectRoot.binding]
		contracts: [{
			id: "core-host-bootstrap-policy", kind: "native-config", format: "json", mode: "0600", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "host-policy", outputRef: "foundation/host-bootstrap/policy.json"
		}, _architectureV2TerramateProjectRoot.contract]
	}
	evidence: requiredRefs: ["core-host-bootstrap-executor-contract"]
}

_architectureV2HomeBackupTargetSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["backup-root"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "sites", "moduleTargets", "moduleCapabilities"]
	}
	artifacts: {
		requiredRefs: ["home-backup-target-policy"]
		outputBindings: [{
			artifactRef: "home-backup-target-policy", unitRef: "backup-policy", outputRef: "home/backup/target-policy.json"
		}]
		contracts: [{
			id: "home-backup-target-policy", kind: "native-config", format: "json", mode: "0600", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "backup-policy", outputRef: "home/backup/target-policy.json"
		}]
	}
	evidence: requiredRefs: ["home-backup-target-executor-contract"]
}

_architectureV2HomeExtensionRuntimeArtifacts: {
	privateRemoteAccess: {
		id:                    "home-private-remote-access-executor-contract"
		outputRef:             "home/remote-access/executor-contract.json"
		requiresAccessBinding: true
	}
	publicPublishEgress: {
		id:                    "home-public-publish-egress-executor-contract"
		outputRef:             "home/publication/executor-contract.json"
		requiresAccessBinding: true
	}
	encryptedOffsiteBackup: {
		id:                    "home-encrypted-offsite-backup-executor-contract"
		outputRef:             "home/backup/offsite-executor-contract.json"
		requiresAccessBinding: false
		requiresBackupBinding: true
	}
	privateRemoteAccess: requiresBackupBinding: false
	publicPublishEgress: requiresBackupBinding: false
}

_architectureV2HomeExtensionRuntimeSupports: {
	for runtimeName, artifact in _architectureV2HomeExtensionRuntimeArtifacts {
		"\(runtimeName)": #ModuleRealizationSupportV2 & {
			contractVersion: "1.0.0"
			scope:           "concrete"
			if runtimeName == "privateRemoteAccess" {
				level: "apply-ready"
			}
			if runtimeName != "privateRemoteAccess" {
				level: "generation-ready"
			}
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: []}
			planInputs: {
				contractComplete: true
				requiredRefs: list.Concat([
					["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"],
					[for ref in ["homeAccessHandoff"] if artifact.requiresAccessBinding {ref}],
					[for ref in ["homeOffsiteBackup"] if artifact.requiresBackupBinding {ref}],
				])
			}
			artifacts: {
				requiredRefs: [artifact.id]
				outputBindings: [{artifactRef: artifact.id, unitRef: "executor-contract", outputRef: artifact.outputRef}]
				contracts: [{
					id: artifact.id, kind: "native-config", format: "json", mode: "0640", required: true
					compatibleTargets: ["compose", "opentofu"]
					unitRef: "executor-contract", outputRef: artifact.outputRef
				}]
			}
			evidence: requiredRefs: [for ref in ["home-private-remote-access-evidence"] if runtimeName == "privateRemoteAccess" {ref}]
		}
	}
}

_architectureV2BasementComposeExecutorContractSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
	}
	artifacts: {
		requiredRefs: ["basement-compose-runtime-executor-contract"]
		outputBindings: [{
			artifactRef: "basement-compose-runtime-executor-contract", unitRef: "executor-contract", outputRef: "basement/runtime/executor-contract.json"
		}]
		contracts: [{
			id: "basement-compose-runtime-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "basement/runtime/executor-contract.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2CloudHostSecuritySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["host-security-network"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
	}
	artifacts: {
		requiredRefs: ["cloud-host-security-executor-contract"]
		outputBindings: [{artifactRef: "cloud-host-security-executor-contract", unitRef: "executor-contract", outputRef: "cloud/host-security/executor-contract.json"}]
		contracts: [{
			id: "cloud-host-security-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "cloud/host-security/executor-contract.json"
		}]
	}
	evidence: requiredRefs: ["cloud-host-security-evidence"]
}

_architectureV2HomeHostSecuritySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["home-host-security-executor-contract"]
		outputBindings: [{artifactRef: "home-host-security-executor-contract", unitRef: "executor-contract", outputRef: "home/host-security/executor-contract.json"}]
		contracts: [{
			id: "home-host-security-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "home/host-security/executor-contract.json"
		}]
	}
	evidence: requiredRefs: ["home-host-security-evidence"]
}

_architectureV2CloudPublicEdgeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "publicEdge"]
	}
	artifacts: {
		requiredRefs: ["cloud-public-edge-executor-contract", _architectureV2CloudPublicEdgeTerramateStack.contract.id]
		outputBindings: [{artifactRef: "cloud-public-edge-executor-contract", unitRef: "executor-contract", outputRef: "cloud/public-edge/executor-contract.json"}, _architectureV2CloudPublicEdgeTerramateStack.binding]
		contracts: [{
			id: "cloud-public-edge-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "cloud/public-edge/executor-contract.json"
		}, _architectureV2CloudPublicEdgeTerramateStack.contract]
	}
	evidence: requiredRefs: ["cloud-public-edge-evidence"]
}

_architectureV2CloudOffsiteBackupSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "cloudOffsiteBackup"]
	}
	artifacts: {
		requiredRefs: ["cloud-offsite-backup-executor-contract"]
		outputBindings: [{artifactRef: "cloud-offsite-backup-executor-contract", unitRef: "executor-contract", outputRef: "cloud/backup/executor-contract.json"}]
		contracts: [{
			id: "cloud-offsite-backup-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "cloud/backup/executor-contract.json"
		}]
	}
	evidence: requiredRefs: ["cloud-offsite-backup-evidence"]
}

_architectureV2CloudPrivateAdminMeshSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "cloudAdminMesh"]
	}
	artifacts: {
		requiredRefs: ["cloud-private-admin-mesh-executor-contract"]
		outputBindings: [{artifactRef: "cloud-private-admin-mesh-executor-contract", unitRef: "executor-contract", outputRef: "cloud/admin-mesh/executor-contract.json"}]
		contracts: [{
			id: "cloud-private-admin-mesh-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "executor-contract", outputRef: "cloud/admin-mesh/executor-contract.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2MonitoringAgentSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	planInputs: {
		contractComplete: true
		requiredRefs: ["observability", "sites"]
	}
	artifacts: {
		requiredRefs: ["monitoring-agent-collector-intent"]
		outputBindings: [{
			artifactRef: "monitoring-agent-collector-intent"
			unitRef:     "collector-intent"
			outputRef:   "observability/monitoring-agent/collector-intent.json"
		}]
		contracts: [{
			id:       "monitoring-agent-collector-intent"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "collector-intent"
			outputRef: "observability/monitoring-agent/collector-intent.json"
		}]
	}
	evidence: requiredRefs: ["monitoring-agent-runtime-evidence"]
}

// Host admission and conformance are pre-generation runtime gates, not
// generated files. Their concrete implementation is the binding/receipt
// producer and admission path; modeling them as a host owner keeps them out of
// the residual Core module without fabricating a render unit or artifact.
_architectureV2HostAdmissionSupport: #NonRenderingProviderOwnerRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: []
	inputs: {
		contractComplete: true
		requiredRefs: []
	}
	artifacts: requiredRefs: []
	evidence: requiredRefs: ["host-conformance-receipt-contract"]
}

_architectureV2SecurityBaselineSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: []
	}
	artifacts: {
		requiredRefs: ["security-baseline-host-policy"]
		outputBindings: [{
			artifactRef: "security-baseline-host-policy"
			unitRef:     "host-policy"
			outputRef:   "foundation/security-baseline/apply.sh"
		}]
		contracts: [{
			id:       "security-baseline-host-policy"
			kind:     "script"
			format:   "shell"
			mode:     "0700"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "host-policy"
			outputRef: "foundation/security-baseline/apply.sh"
		}]
	}
	evidence: requiredRefs: ["security-baseline-executor-contract"]
}

_architectureV2LocalAutonomySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: ["local-autonomy-policy"]
	}
	planInputs: {
		contractComplete: true
		requiredRefs: []
	}
	artifacts: {
		requiredRefs: ["local-autonomy-policy"]
		outputBindings: [{
			artifactRef: "local-autonomy-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/autonomy/policy.json"
		}]
		contracts: [{
			id:       "local-autonomy-policy"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "policy-bundle"
			outputRef: "local/autonomy/policy.json"
		}]
	}
	evidence: requiredRefs: ["local-autonomy-enforcement"]
}

_architectureV2HomeAccessSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: ["home-access-policy"]
	}
	planInputs: {
		contractComplete: true
		requiredRefs: []
	}
	artifacts: {
		requiredRefs: ["home-access-policy"]
		outputBindings: [{
			artifactRef: "home-access-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/network/access-policy.json"
		}]
		contracts: [{
			id:       "home-access-policy"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "policy-bundle"
			outputRef: "local/network/access-policy.json"
		}]
	}
	evidence: requiredRefs: ["home-access-enforcement"]
}

_architectureV2HomeLANDiscoverySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: []
	}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "sites", "homeLANDiscovery"]
	}
	artifacts: {
		requiredRefs: ["home-lan-discovery-policy"]
		outputBindings: [{
			artifactRef: "home-lan-discovery-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/network/discovery-policy.json"
		}]
		contracts: [{
			id:       "home-lan-discovery-policy"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "policy-bundle"
			outputRef: "local/network/discovery-policy.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2HomeLANDNSSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: []
	}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit", "sites"]
	}
	artifacts: {
		requiredRefs: ["home-lan-dns-policy"]
		outputBindings: [{
			artifactRef: "home-lan-dns-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/network/lan-dns-policy.json"
		}]
		contracts: [{
			id:       "home-lan-dns-policy"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "policy-bundle"
			outputRef: "local/network/lan-dns-policy.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2HomeDeviceAuthoritySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["home-device-authority"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit"]
	}
	artifacts: {
		requiredRefs: ["home-device-authority-policy"]
		outputBindings: [{
			artifactRef: "home-device-authority-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/identity/device-authority-policy.json"
		}]
		contracts: [{
			id: "home-device-authority-policy", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "policy-bundle", outputRef: "local/identity/device-authority-policy.json"
		}]
	}
	evidence: requiredRefs: ["home-device-authority-enforcement"]
}

_architectureV2BasementIdentityTrustSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["basement-verification-policy"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit"]
	}
	artifacts: {
		requiredRefs: ["basement-identity-trust-policy"]
		outputBindings: [{
			artifactRef: "basement-identity-trust-policy"
			unitRef:     "policy-bundle"
			outputRef:   "local/identity/trust-policy.json"
		}]
		contracts: [{
			id: "basement-identity-trust-policy", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "policy-bundle", outputRef: "local/identity/trust-policy.json"
		}]
	}
	evidence: requiredRefs: ["basement-identity-trust-enforcement"]
}

_architectureV2CloudIdentityTrustSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["cloud-identity-authority"]}
	planInputs: {
		contractComplete: true
		requiredRefs: ["stackId", "kit"]
	}
	artifacts: {
		requiredRefs: ["cloud-identity-trust-policy"]
		outputBindings: [{
			artifactRef: "cloud-identity-trust-policy"
			unitRef:     "policy-bundle"
			outputRef:   "cloud/identity/trust-policy.json"
		}]
		contracts: [{
			id: "cloud-identity-trust-policy", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef: "policy-bundle", outputRef: "cloud/identity/trust-policy.json"
		}]
	}
	evidence: requiredRefs: ["cloud-identity-trust-enforcement"]
}

_architectureV2SocketProxySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: []
	}
	artifacts: {
		requiredRefs: ["socket-proxy-compose"]
		outputBindings: [{
			artifactRef: "socket-proxy-compose"
			unitRef:     "compose"
			outputRef:   "foundation/socket-proxy/compose.yaml"
		}]
		contracts: [{
			id:       "socket-proxy-compose"
			kind:     "compose"
			format:   "yaml"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose"]
			unitRef:   "compose"
			outputRef: "foundation/socket-proxy/compose.yaml"
		}]
	}
	evidence: requiredRefs: []
}

// Terramate companion stacks (ADR-0045 section 2 and section 5). A stack unit
// is artifact-only: it renders one stack.tm.hcl for its exact node-local
// instance and never reaches a runtime executor. Its OpenTofu root is
// materialized by the executor at apply time next to the Compose project.
_architectureV2TerramateStackHashes: {
	workload:   "sha256:8687273722f07c5bed8eb4c3e7c7615eff7beea8d60fd2406da30f2489992d88"
	edge:       "sha256:2bfd93c2a631984ee2c36a7218c185dcb876c045f60d2411e35d1b34325324af"
	federation: "sha256:302cbdd332b95e48a9afe674b45d16ceacb0473884b66eb8c3fbd9d030878020"
}

_architectureV2TerramateStack: {
	_role:        "workload" | "edge" | "federation"
	_outputRef:   string
	_artifactRef: string
	// The stack unit mirrors the exact placement of the unit it wraps, so
	// both resolve to the same node-local instances.
	_placement: {scope: "node-local", ...}
	unit: {
		id:           "terramate-stack", kind:                          "terramate", rendererRef: "stackkit", applyMode: "artifact-only"
		templateRef:  "builtin://terramate/stack/\(_role)/v1", version: "1.0.0"
		contractHash: _architectureV2TerramateStackHashes[_role]
		outputs: [_outputRef]
		placement: _placement
	}
	binding: {artifactRef: _artifactRef, unitRef: "terramate-stack", outputRef: _outputRef}
	contract: {
		id: _artifactRef, kind: "terramate", format: "hcl", mode: "0640", required: true
		compatibleTargets: ["terramate"], unitRef: "terramate-stack", outputRef: _outputRef
	}
}

_architectureV2WorkloadTerramateStack: _architectureV2TerramateStack & {
	_slug:        string
	_role:        "workload"
	_outputRef:   "platform/applications/\(_slug)/stack.tm.hcl"
	_artifactRef: "\(_slug)-terramate-stack"
}

_architectureV2ImmichTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "immich", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ImmichLiteTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "immich-lite", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2EntePhotosTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "ente-photos", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2CloudreveTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "cloudreve", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2NextcloudTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "nextcloud", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2VaultwardenTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "vaultwarden", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2PassboltTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "passbolt", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2PterodactylTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "pterodactyl", _placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}}
_architectureV2CalagopusTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "calagopus", _placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}}
_architectureV2PelicanTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "pelican", _placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}}
_architectureV2PrivateAITerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "private-ai", _placement: {scope: "node-local", cardinality: "one-per-node"}}
// One Private AI model pack (use case settings model-pack-general,
// model-pack-coding and model-pack-vision with model-size). The one-shot runs
// the pinned Ollama client against the node's Ollama on the internal network
// during Apply: it waits for the server, pulls the model tag the renderer
// appends to the command from its reviewed table unless Ollama already has
// it, and then requires the tag in Ollama's model list (/api/tags). Any failure exits
// non-zero, which fails the Apply; nothing falls back to another model. The
// download itself runs in the Ollama daemon, which owns the egress.
_architectureV2OllamaModelPullScript: "set -u; model=\"$1\"; i=0; until ollama list >/dev/null 2>&1; do i=$((i+1)); if [ \"$i\" -ge 120 ]; then echo \"Ollama did not answer at $OLLAMA_HOST, so $model was not pulled\" >&2; exit 1; fi; sleep 1; done; if ollama show \"$model\" >/dev/null 2>&1; then echo \"$model is already present\"; else ollama pull \"$model\" || { echo \"Pulling $model into Ollama failed\" >&2; exit 1; }; fi; ollama list | awk 'NR > 1 {print $1}' | grep -qxF \"$model\" || { echo \"$model is not in the Ollama model list (/api/tags) after the pull\" >&2; exit 1; }; echo \"$model is installed\""
_architectureV2OllamaModelPull: {
	role:      "application"
	lifecycle: "one-shot"
	image: {ref: "docker.io/ollama/ollama:0.34.0", digest: "sha256:684d8674b4315fa18f4f0e973a118ec2652ed96f67563277839985175858e0ba"}
	dependsOn: ["ollama"]
	networkRefs: ["private-ai-internal"]
	entrypoint: ["/bin/sh", "-c"]
	command: [_architectureV2OllamaModelPullScript, "ollama-model-pull"]
	environment: {OLLAMA_HOST: "http://ollama:11434"}
	health: {kind: "completion"}
	resources: {memoryLimit: "256m"}
}
_architectureV2AnythingLLMTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "anythingllm", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ComfyUITerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "comfyui", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2HermesTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "hermes", _placement: {scope: "node-local", cardinality: "one-per-node"}}
// The OpenHands container seeds its agent settings once from the governed
// seed variable (the node's Ollama endpoint), then hands over to the image
// entrypoint. An existing settings file is never touched; a failed write
// stops the container instead of starting without its model. The image runs
// as uid 10001, which cannot read the root-owned governed files, so the seed
// is an environment value rather than a mounted file.
_architectureV2OpenHandsEntrypointScript: "s=/home/openhands/.openhands/settings.json; if [ ! -e \"$s\" ]; then printf '%s\\n' \"$STACKKIT_OPENHANDS_SETTINGS_SEED\" > \"$s\"; chmod 600 \"$s\"; fi; unset STACKKIT_OPENHANDS_SETTINGS_SEED; exec tini -- /opt/agent-canvas/entrypoint.sh"
// Agent-server PersistedSettings v3, agent settings v6: the model and the
// node's Ollama endpoint only, no secret (same value as the renderer's seed).
_architectureV2OpenHandsSettingsSeed: "{\"schema_version\":3,\"agent_settings\":{\"schema_version\":6,\"agent_kind\":\"openhands\",\"llm\":{\"model\":\"ollama_chat/qwen3.5:9b\",\"base_url\":\"http://ollama:11434\"}}}"
_architectureV2OpenHandsTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "openhands", _placement: {scope: "node-local", cardinality: "one-per-node"}}
// Paperclip reads its database only from DATABASE_URL (unset means embedded
// PGlite). The wrapper composes that URL from the custody database password
// with Node's URL encoder, drops the raw variable and hands over to the image
// entrypoint (tini, then docker-entrypoint.sh, which chowns the home volume
// and drops to the unprivileged node user).
_architectureV2PaperclipEntrypointScript: "export DATABASE_URL=\"$(node -e 'const u = new URL(\"postgres://paperclip@paperclip-postgres:5432/paperclip\"); u.password = require(\"fs\").readFileSync(process.env.STACKKIT_PAPERCLIP_DB_PASSWORD_FILE, \"utf8\"); process.stdout.write(u.href);')\"; export BETTER_AUTH_SECRET=\"$(cat \"$STACKKIT_SESSION_SECRET_FILE\")\"; unset STACKKIT_PAPERCLIP_DB_PASSWORD_FILE STACKKIT_SESSION_SECRET_FILE; exec /usr/bin/tini -- docker-entrypoint.sh node --import ./server/node_modules/tsx/dist/loader.mjs server/dist/index.js"
_architectureV2PaperclipTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "paperclip", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2SpeechKitTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "speechkit", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2SearxngTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "searxng", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2TikaTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "tika", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2DoclingTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "docling", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2LitellmTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "litellm", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2QdrantTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "qdrant", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2GiteaTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "gitea", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ForgejoTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "forgejo", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2PaperlessTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "paperless-ngx", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2JellyfinTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "jellyfin", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ImmichPowerToolsTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "immich-power-tools", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ImmichKioskTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "immich-kiosk", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ImmichPublicProxyTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "immich-public-proxy", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2Zigbee2mqttTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "zigbee2mqtt", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2MosquittoTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "mosquitto", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2EuroofficeTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "euro-office", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ESPHomeTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "esphome", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2AudiobookshelfTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "audiobookshelf", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2NavidromeTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "navidrome", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2EmbyTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "emby", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2HomeAssistantTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "home-assistant", _placement: {scope: "node-local", cardinality: "one-per-node"}}

_architectureV2CloudPublicEdgeTerramateStack: _architectureV2TerramateStack & {
	_role: "edge", _outputRef: "cloud/public-edge/stack.tm.hcl", _artifactRef: "cloud-public-edge-terramate-stack"
	_placement: {scope: "node-local", cardinality: "one-per-node"}
}

// The Terramate project root of one host. The Core host bootstrap owner exists
// on every node, so each host gets exactly one self-contained project whose
// root is the executor-managed runtime tree.
_architectureV2TerramateProjectRoot: {
	unit: {
		id:           "terramate-root", kind:                         "terramate", rendererRef: "stackkit", applyMode: "artifact-only"
		templateRef:  "builtin://terramate/project-root/v1", version: "1.0.0"
		contractHash: "sha256:dc4d971747ce764e5cf4c50eaad155b1040e70093ff931243e879b75ffd5f428"
		outputs: ["foundation/terramate/terramate.tm.hcl"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
	}
	binding: {artifactRef: "core-host-bootstrap-terramate-root", unitRef: "terramate-root", outputRef: "foundation/terramate/terramate.tm.hcl"}
	contract: {
		id: "core-host-bootstrap-terramate-root", kind: "terramate", format: "hcl", mode: "0640", required: true
		compatibleTargets: ["terramate"], unitRef: "terramate-root", outputRef: "foundation/terramate/terramate.tm.hcl"
	}
}

// Immich owns one complete provider-neutral, target-bound selected-PaaS bundle.
// Apply is admitted only through the exact selected-PaaS runtime registration
// and an authenticated execution channel; provider/PaaS lifecycle and
// credentials remain in the external operations owner's custody.
_architectureV2ImmichSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: ["database-password"]
	}
	artifacts: {
		requiredRefs: ["immich-workload-bundle", _architectureV2ImmichTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "immich-workload-bundle"
			unitRef:     "immich-server"
			outputRef:   "workloads/immich/bundle.json"
		}, _architectureV2ImmichTerramateStack.binding]
		contracts: [{
			id:       "immich-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "immich-server"
			outputRef: "workloads/immich/bundle.json"
		}, _architectureV2ImmichTerramateStack.contract]
	}
	evidence: requiredRefs: ["immich-selected-paas-runtime-contract"]
}

_architectureV2ImmichLiteSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: ["database-password"]
	}
	artifacts: {
		requiredRefs: ["immich-lite-workload-bundle", _architectureV2ImmichLiteTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "immich-lite-workload-bundle"
			unitRef:     "immich-server"
			outputRef:   "workloads/immich-lite/bundle.json"
		}, _architectureV2ImmichLiteTerramateStack.binding]
		contracts: [{
			id:       "immich-lite-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "immich-server"
			outputRef: "workloads/immich-lite/bundle.json"
		}, _architectureV2ImmichLiteTerramateStack.contract]
	}
	evidence: requiredRefs: ["immich-selected-paas-runtime-contract"]
}

_architectureV2EntePhotosSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {
		contractComplete: true
		requiredRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"]
	}
	artifacts: {
		requiredRefs: ["ente-photos-workload-bundle", _architectureV2EntePhotosTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "ente-photos-workload-bundle"
			unitRef:     "ente-gateway"
			outputRef:   "workloads/ente-photos/bundle.json"
		}, _architectureV2EntePhotosTerramateStack.binding]
		contracts: [{
			id:       "ente-photos-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "ente-gateway"
			outputRef: "workloads/ente-photos/bundle.json"
		}, _architectureV2EntePhotosTerramateStack.contract]
	}
	evidence: requiredRefs: ["ente-photos-selected-paas-runtime-contract"]
}

// Cloudreve is the second Application Kit vertical on the reusable lifecycle.
// Its artifact carries a complete pinned single-container runtime while the
// selected PaaS retains endpoint, credential, and provider lifecycle custody.
_architectureV2CloudreveSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["cloudreve-workload-bundle", _architectureV2CloudreveTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "cloudreve-workload-bundle"
			unitRef:     "cloudreve"
			outputRef:   "workloads/cloudreve/bundle.json"
		}, _architectureV2CloudreveTerramateStack.binding]
		contracts: [{
			id:       "cloudreve-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "cloudreve"
			outputRef: "workloads/cloudreve/bundle.json"
		}, _architectureV2CloudreveTerramateStack.contract]
	}
	evidence: requiredRefs: ["cloudreve-selected-paas-runtime-contract"]
}

_architectureV2NextcloudSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "owner-password"]}
	artifacts: {
		requiredRefs: ["nextcloud-workload-bundle", _architectureV2NextcloudTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "nextcloud-workload-bundle"
			unitRef:     "nextcloud"
			outputRef:   "workloads/nextcloud/bundle.json"
		}, _architectureV2NextcloudTerramateStack.binding]
		contracts: [{
			id:       "nextcloud-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "nextcloud"
			outputRef: "workloads/nextcloud/bundle.json"
		}, _architectureV2NextcloudTerramateStack.contract]
	}
	evidence: requiredRefs: ["nextcloud-selected-paas-runtime-contract"]
}

// Vaultwarden is the third Application Kit vertical on the reusable
// lifecycle. Its bundle contains only an opaque admin-token reference; the
// selected PaaS retains credential material, endpoint, and provider custody.
_architectureV2VaultwardenSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["admin-token"]}
	artifacts: {
		requiredRefs: ["vaultwarden-workload-bundle", _architectureV2VaultwardenTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "vaultwarden-workload-bundle"
			unitRef:     "vaultwarden"
			outputRef:   "workloads/vaultwarden/bundle.json"
		}, _architectureV2VaultwardenTerramateStack.binding]
		contracts: [{
			id:       "vaultwarden-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "vaultwarden"
			outputRef: "workloads/vaultwarden/bundle.json"
		}, _architectureV2VaultwardenTerramateStack.contract]
	}
	evidence: requiredRefs: ["vaultwarden-selected-paas-runtime-contract"]
}

_architectureV2PassboltSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "database-root-password"]}
	artifacts: {
		requiredRefs: ["passbolt-workload-bundle", _architectureV2PassboltTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "passbolt-workload-bundle"
			unitRef:     "passbolt"
			outputRef:   "workloads/passbolt/bundle.json"
		}, _architectureV2PassboltTerramateStack.binding]
		contracts: [{
			id:       "passbolt-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "passbolt"
			outputRef: "workloads/passbolt/bundle.json"
		}, _architectureV2PassboltTerramateStack.contract]
	}
	evidence: requiredRefs: ["passbolt-selected-paas-runtime-contract"]
}

_architectureV2CalagopusSecretSlots: ["database-password", "encryption-key", "owner-password", "application-api-key", "client-api-key"]

_architectureV2CalagopusSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: _architectureV2CalagopusSecretSlots}
	artifacts: {
		requiredRefs: ["calagopus-workload-bundle", _architectureV2CalagopusTerramateStack.contract.id]
		outputBindings: [{artifactRef: "calagopus-workload-bundle", unitRef: "calagopus", outputRef: "workloads/calagopus/bundle.json"}, _architectureV2CalagopusTerramateStack.binding]
		contracts: [{
			id: "calagopus-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "calagopus", outputRef: "workloads/calagopus/bundle.json"
		}, _architectureV2CalagopusTerramateStack.contract]
	}
	// A renderable runtime contract only; game joins, world persistence and
	// restore stay pending until exercised against the pinned upstream pair.
	evidence: requiredRefs: ["calagopus-generated-runtime-contract"]
}

_architectureV2PelicanSecretSlots: ["app-key", "owner-password", "application-api-key", "client-api-key"]

_architectureV2PelicanSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: _architectureV2PelicanSecretSlots}
	artifacts: {
		requiredRefs: ["pelican-workload-bundle", _architectureV2PelicanTerramateStack.contract.id]
		outputBindings: [{artifactRef: "pelican-workload-bundle", unitRef: "pelican", outputRef: "workloads/pelican/bundle.json"}, _architectureV2PelicanTerramateStack.binding]
		contracts: [{
			id: "pelican-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "pelican", outputRef: "workloads/pelican/bundle.json"
		}, _architectureV2PelicanTerramateStack.contract]
	}
	// A renderable runtime contract only; game joins, world persistence and
	// restore stay pending until exercised against the pinned upstream pair.
	evidence: requiredRefs: ["pelican-generated-runtime-contract"]
}

_architectureV2PterodactylSecretSlots: ["database-password", "database-root-password", "app-key", "hashids-salt", "owner-password", "application-api-key", "client-api-key"]

_architectureV2PterodactylSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: _architectureV2PterodactylSecretSlots}
	artifacts: {
		requiredRefs: ["pterodactyl-workload-bundle", _architectureV2PterodactylTerramateStack.contract.id]
		outputBindings: [{artifactRef: "pterodactyl-workload-bundle", unitRef: "pterodactyl", outputRef: "workloads/pterodactyl/bundle.json"}, _architectureV2PterodactylTerramateStack.binding]
		contracts: [{
			id: "pterodactyl-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "pterodactyl", outputRef: "workloads/pterodactyl/bundle.json"
		}, _architectureV2PterodactylTerramateStack.contract]
	}
	// A renderable runtime contract only; game joins, world persistence and
	// restore stay pending until exercised against the pinned upstream pair.
	evidence: requiredRefs: ["pterodactyl-generated-runtime-contract"]
}

_architectureV2SearxngSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["searxng-secret"]}
	artifacts: {
		requiredRefs: ["searxng-workload-bundle", _architectureV2SearxngTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "searxng-workload-bundle"
			unitRef:     "searxng"
			outputRef:   "workloads/searxng/bundle.json"
		}, _architectureV2SearxngTerramateStack.binding]
		contracts: [{
			id:       "searxng-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "searxng"
			outputRef: "workloads/searxng/bundle.json"
		}, _architectureV2SearxngTerramateStack.contract]
	}
	evidence: requiredRefs: ["searxng-selected-paas-runtime-contract"]
}

_architectureV2TikaSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["tika-workload-bundle", _architectureV2TikaTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "tika-workload-bundle"
			unitRef:     "tika"
			outputRef:   "workloads/tika/bundle.json"
		}, _architectureV2TikaTerramateStack.binding]
		contracts: [{
			id:       "tika-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "tika"
			outputRef: "workloads/tika/bundle.json"
		}, _architectureV2TikaTerramateStack.contract]
	}
	evidence: requiredRefs: ["tika-selected-paas-runtime-contract"]
}

_architectureV2DoclingSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["docling-workload-bundle", _architectureV2DoclingTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "docling-workload-bundle"
			unitRef:     "docling"
			outputRef:   "workloads/docling/bundle.json"
		}, _architectureV2DoclingTerramateStack.binding]
		contracts: [{
			id:       "docling-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "docling"
			outputRef: "workloads/docling/bundle.json"
		}, _architectureV2DoclingTerramateStack.contract]
	}
	evidence: requiredRefs: ["docling-selected-paas-runtime-contract"]
}

_architectureV2LitellmSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["master-key"]}
	artifacts: {
		requiredRefs: ["litellm-workload-bundle", _architectureV2LitellmTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "litellm-workload-bundle"
			unitRef:     "litellm"
			outputRef:   "workloads/litellm/bundle.json"
		}, _architectureV2LitellmTerramateStack.binding]
		contracts: [{
			id:       "litellm-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "litellm"
			outputRef: "workloads/litellm/bundle.json"
		}, _architectureV2LitellmTerramateStack.contract]
	}
	evidence: requiredRefs: ["litellm-selected-paas-runtime-contract"]
}

_architectureV2QdrantSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["api-key"]}
	artifacts: {
		requiredRefs: ["qdrant-workload-bundle", _architectureV2QdrantTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "qdrant-workload-bundle"
			unitRef:     "qdrant"
			outputRef:   "workloads/qdrant/bundle.json"
		}, _architectureV2QdrantTerramateStack.binding]
		contracts: [{
			id:       "qdrant-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "qdrant"
			outputRef: "workloads/qdrant/bundle.json"
		}, _architectureV2QdrantTerramateStack.contract]
	}
	evidence: requiredRefs: ["qdrant-selected-paas-runtime-contract"]
}

// Jellyfin is the Media Library vertical. Config is a StackKits backup source;
// the library volume is owner-custodied and excluded from backup.
_architectureV2PrivateAISupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["owner-password", "session-key"]}
	artifacts: {
		requiredRefs: ["private-ai-workload-bundle", _architectureV2PrivateAITerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "private-ai-workload-bundle"
			unitRef:     "private-ai"
			outputRef:   "workloads/private-ai/bundle.json"
		}, _architectureV2PrivateAITerramateStack.binding]
		contracts: [{
			id:       "private-ai-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "private-ai"
			outputRef: "workloads/private-ai/bundle.json"
		}, _architectureV2PrivateAITerramateStack.contract]
	}
	evidence: requiredRefs: ["private-ai-selected-paas-runtime-contract"]
}

_architectureV2AnythingLLMSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["owner-password", "session-key"]}
	artifacts: {
		requiredRefs: ["anythingllm-workload-bundle", _architectureV2AnythingLLMTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "anythingllm-workload-bundle"
			unitRef:     "anythingllm"
			outputRef:   "workloads/anythingllm/bundle.json"
		}, _architectureV2AnythingLLMTerramateStack.binding]
		contracts: [{
			id:       "anythingllm-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "anythingllm"
			outputRef: "workloads/anythingllm/bundle.json"
		}, _architectureV2AnythingLLMTerramateStack.contract]
	}
	evidence: requiredRefs: ["anythingllm-selected-paas-runtime-contract"]
}

_architectureV2HermesSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["dashboard-password", "dashboard-session-secret"]}
	artifacts: {
		requiredRefs: ["hermes-workload-bundle", _architectureV2HermesTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "hermes-workload-bundle"
			unitRef:     "hermes"
			outputRef:   "workloads/hermes/bundle.json"
		}, _architectureV2HermesTerramateStack.binding]
		contracts: [{
			id:       "hermes-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "hermes"
			outputRef: "workloads/hermes/bundle.json"
		}, _architectureV2HermesTerramateStack.contract]
	}
	evidence: requiredRefs: ["hermes-selected-paas-runtime-contract"]
}

_architectureV2ComfyUISupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["comfyui-workload-bundle", _architectureV2ComfyUITerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "comfyui-workload-bundle"
			unitRef:     "comfyui"
			outputRef:   "workloads/comfyui/bundle.json"
		}, _architectureV2ComfyUITerramateStack.binding]
		contracts: [{
			id:       "comfyui-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "comfyui"
			outputRef: "workloads/comfyui/bundle.json"
		}, _architectureV2ComfyUITerramateStack.contract]
	}
	evidence: requiredRefs: ["comfyui-selected-paas-runtime-contract"]
}

_architectureV2OpenHandsSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["openhands-workload-bundle", _architectureV2OpenHandsTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "openhands-workload-bundle"
			unitRef:     "openhands"
			outputRef:   "workloads/openhands/bundle.json"
		}, _architectureV2OpenHandsTerramateStack.binding]
		contracts: [{
			id:       "openhands-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "openhands"
			outputRef: "workloads/openhands/bundle.json"
		}, _architectureV2OpenHandsTerramateStack.contract]
	}
	evidence: requiredRefs: ["openhands-selected-paas-runtime-contract"]
}

_architectureV2PaperclipSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "session-secret"]}
	artifacts: {
		requiredRefs: ["paperclip-workload-bundle", _architectureV2PaperclipTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "paperclip-workload-bundle"
			unitRef:     "paperclip"
			outputRef:   "workloads/paperclip/bundle.json"
		}, _architectureV2PaperclipTerramateStack.binding]
		contracts: [{
			id:       "paperclip-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "paperclip"
			outputRef: "workloads/paperclip/bundle.json"
		}, _architectureV2PaperclipTerramateStack.contract]
	}
	evidence: requiredRefs: ["paperclip-selected-paas-runtime-contract"]
}

_architectureV2SpeechKitSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["server-token"]}
	artifacts: {
		requiredRefs: ["speechkit-workload-bundle", _architectureV2SpeechKitTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "speechkit-workload-bundle"
			unitRef:     "speechkit"
			outputRef:   "workloads/speechkit/bundle.json"
		}, _architectureV2SpeechKitTerramateStack.binding]
		contracts: [{
			id:       "speechkit-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "speechkit"
			outputRef: "workloads/speechkit/bundle.json"
		}, _architectureV2SpeechKitTerramateStack.contract]
	}
	evidence: requiredRefs: ["speechkit-selected-paas-runtime-contract"]
}

_architectureV2GiteaSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["owner-password"]}
	artifacts: {
		requiredRefs: ["gitea-workload-bundle", _architectureV2GiteaTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "gitea-workload-bundle"
			unitRef:     "gitea"
			outputRef:   "workloads/gitea/bundle.json"
		}, _architectureV2GiteaTerramateStack.binding]
		contracts: [{
			id:       "gitea-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "gitea"
			outputRef: "workloads/gitea/bundle.json"
		}, _architectureV2GiteaTerramateStack.contract]
	}
	evidence: requiredRefs: ["gitea-selected-paas-runtime-contract"]
}

_architectureV2ForgejoSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["owner-password"]}
	artifacts: {
		requiredRefs: ["forgejo-workload-bundle", _architectureV2ForgejoTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "forgejo-workload-bundle"
			unitRef:     "forgejo"
			outputRef:   "workloads/forgejo/bundle.json"
		}, _architectureV2ForgejoTerramateStack.binding]
		contracts: [{
			id:       "forgejo-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "forgejo"
			outputRef: "workloads/forgejo/bundle.json"
		}, _architectureV2ForgejoTerramateStack.contract]
	}
	evidence: requiredRefs: ["forgejo-selected-paas-runtime-contract"]
}

_architectureV2PaperlessSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "owner-password", "session-key"]}
	artifacts: {
		requiredRefs: ["paperless-workload-bundle", _architectureV2PaperlessTerramateStack.contract.id]
		outputBindings: [{artifactRef: "paperless-workload-bundle", unitRef: "paperless", outputRef: "workloads/paperless-ngx/bundle.json"}, _architectureV2PaperlessTerramateStack.binding]
		contracts: [{
			id: "paperless-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "paperless", outputRef: "workloads/paperless-ngx/bundle.json"
		}, _architectureV2PaperlessTerramateStack.contract]
	}
	// This proves a renderable runtime contract only. Application and restore
	// use remain pending until exercised against the pinned upstream services.
	evidence: requiredRefs: ["paperless-generated-runtime-contract"]
}

_architectureV2RoundcubeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["session-key"]}
	artifacts: {
		requiredRefs: ["roundcube-workload-bundle"]
		outputBindings: [{artifactRef: "roundcube-workload-bundle", unitRef: "roundcube", outputRef: "workloads/roundcube/bundle.json"}]
		contracts: [{
			id: "roundcube-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "roundcube", outputRef: "workloads/roundcube/bundle.json"
		}]
	}
	// A renderable runtime contract only; a real mailbox login and restore
	// stay pending until exercised against the pinned upstream image.
	evidence: requiredRefs: ["roundcube-generated-runtime-contract"]
}

_architectureV2StalwartSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["admin-password"]}
	artifacts: {
		requiredRefs: ["stalwart-workload-bundle"]
		outputBindings: [{artifactRef: "stalwart-workload-bundle", unitRef: "stalwart", outputRef: "workloads/stalwart/bundle.json"}]
		contracts: [{
			id: "stalwart-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "stalwart", outputRef: "workloads/stalwart/bundle.json"
		}]
	}
	// A renderable runtime contract only; delivery from a real Cloud node and
	// a restore stay pending until exercised against the pinned image.
	evidence: requiredRefs: ["stalwart-generated-runtime-contract"]
}

// Jellyfin is the Media Library vertical. Config is a StackKits backup source;
// the library volume is owner-custodied and excluded from backup.
_architectureV2JellyfinSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["storage-roots"]}
	artifacts: {
		requiredRefs: ["jellyfin-workload-bundle", _architectureV2JellyfinTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "jellyfin-workload-bundle"
			unitRef:     "jellyfin"
			outputRef:   "workloads/jellyfin/bundle.json"
		}, _architectureV2JellyfinTerramateStack.binding]
		contracts: [{
			id:       "jellyfin-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "jellyfin"
			outputRef: "workloads/jellyfin/bundle.json"
		}, _architectureV2JellyfinTerramateStack.contract]
	}
	evidence: requiredRefs: ["jellyfin-selected-paas-runtime-contract"]
}

_architectureV2ImmichPowerToolsSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "immich-api-key"]}
	artifacts: {
		requiredRefs: ["immich-power-tools-workload-bundle", _architectureV2ImmichPowerToolsTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "immich-power-tools-workload-bundle"
			unitRef:     "immich-power-tools"
			outputRef:   "workloads/immich-power-tools/bundle.json"
		}, _architectureV2ImmichPowerToolsTerramateStack.binding]
		contracts: [{
			id:       "immich-power-tools-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "immich-power-tools"
			outputRef: "workloads/immich-power-tools/bundle.json"
		}, _architectureV2ImmichPowerToolsTerramateStack.contract]
	}
	evidence: requiredRefs: ["immich-power-tools-selected-paas-runtime-contract"]
}

_architectureV2ImmichKioskSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["immich-api-key"]}
	artifacts: {
		requiredRefs: ["immich-kiosk-workload-bundle", _architectureV2ImmichKioskTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "immich-kiosk-workload-bundle"
			unitRef:     "immich-kiosk"
			outputRef:   "workloads/immich-kiosk/bundle.json"
		}, _architectureV2ImmichKioskTerramateStack.binding]
		contracts: [{
			id:       "immich-kiosk-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "immich-kiosk"
			outputRef: "workloads/immich-kiosk/bundle.json"
		}, _architectureV2ImmichKioskTerramateStack.contract]
	}
	evidence: requiredRefs: ["immich-kiosk-selected-paas-runtime-contract"]
}

_architectureV2ImmichPublicProxySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["immich-public-proxy-workload-bundle", _architectureV2ImmichPublicProxyTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "immich-public-proxy-workload-bundle"
			unitRef:     "immich-public-proxy"
			outputRef:   "workloads/immich-public-proxy/bundle.json"
		}, _architectureV2ImmichPublicProxyTerramateStack.binding]
		contracts: [{
			id:       "immich-public-proxy-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "immich-public-proxy"
			outputRef: "workloads/immich-public-proxy/bundle.json"
		}, _architectureV2ImmichPublicProxyTerramateStack.contract]
	}
	evidence: requiredRefs: ["immich-public-proxy-selected-paas-runtime-contract"]
}

_architectureV2Zigbee2mqttSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["mqtt-password"]}
	artifacts: {
		requiredRefs: ["zigbee2mqtt-workload-bundle", _architectureV2Zigbee2mqttTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "zigbee2mqtt-workload-bundle"
			unitRef:     "zigbee2mqtt"
			outputRef:   "workloads/zigbee2mqtt/bundle.json"
		}, _architectureV2Zigbee2mqttTerramateStack.binding]
		contracts: [{
			id:       "zigbee2mqtt-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "zigbee2mqtt"
			outputRef: "workloads/zigbee2mqtt/bundle.json"
		}, _architectureV2Zigbee2mqttTerramateStack.contract]
	}
	evidence: requiredRefs: ["zigbee2mqtt-selected-paas-runtime-contract"]
}

_architectureV2MosquittoSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["mqtt-password", "compute-profile"]}
	artifacts: {
		requiredRefs: ["mosquitto-workload-bundle", _architectureV2MosquittoTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "mosquitto-workload-bundle"
			unitRef:     "mosquitto"
			outputRef:   "workloads/mosquitto/bundle.json"
		}, _architectureV2MosquittoTerramateStack.binding]
		contracts: [{
			id:       "mosquitto-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "mosquitto"
			outputRef: "workloads/mosquitto/bundle.json"
		}, _architectureV2MosquittoTerramateStack.contract]
	}
	evidence: requiredRefs: ["mosquitto-selected-paas-runtime-contract"]
}

_architectureV2EuroofficeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["jwt-secret"]}
	artifacts: {
		requiredRefs: ["euro-office-workload-bundle", _architectureV2EuroofficeTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "euro-office-workload-bundle"
			unitRef:     "euro-office"
			outputRef:   "workloads/euro-office/bundle.json"
		}, _architectureV2EuroofficeTerramateStack.binding]
		contracts: [{
			id:       "euro-office-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "euro-office"
			outputRef: "workloads/euro-office/bundle.json"
		}, _architectureV2EuroofficeTerramateStack.contract]
	}
	evidence: requiredRefs: ["euro-office-selected-paas-runtime-contract"]
}

_architectureV2ESPHomeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["esphome-workload-bundle", _architectureV2ESPHomeTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "esphome-workload-bundle"
			unitRef:     "esphome"
			outputRef:   "workloads/esphome/bundle.json"
		}, _architectureV2ESPHomeTerramateStack.binding]
		contracts: [{
			id:       "esphome-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "esphome"
			outputRef: "workloads/esphome/bundle.json"
		}, _architectureV2ESPHomeTerramateStack.contract]
	}
	evidence: requiredRefs: ["esphome-selected-paas-runtime-contract"]
}

_architectureV2AudiobookshelfSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["storage-roots"]}
	artifacts: {
		requiredRefs: ["audiobookshelf-workload-bundle", _architectureV2AudiobookshelfTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "audiobookshelf-workload-bundle"
			unitRef:     "audiobookshelf"
			outputRef:   "workloads/audiobookshelf/bundle.json"
		}, _architectureV2AudiobookshelfTerramateStack.binding]
		contracts: [{
			id:       "audiobookshelf-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "audiobookshelf"
			outputRef: "workloads/audiobookshelf/bundle.json"
		}, _architectureV2AudiobookshelfTerramateStack.contract]
	}
	evidence: requiredRefs: ["audiobookshelf-selected-paas-runtime-contract"]
}

_architectureV2NavidromeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["storage-roots"]}
	artifacts: {
		requiredRefs: ["navidrome-workload-bundle", _architectureV2NavidromeTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "navidrome-workload-bundle"
			unitRef:     "navidrome"
			outputRef:   "workloads/navidrome/bundle.json"
		}, _architectureV2NavidromeTerramateStack.binding]
		contracts: [{
			id:       "navidrome-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "navidrome"
			outputRef: "workloads/navidrome/bundle.json"
		}, _architectureV2NavidromeTerramateStack.contract]
	}
	evidence: requiredRefs: ["navidrome-selected-paas-runtime-contract"]
}

_architectureV2EmbySupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["storage-roots"]}
	artifacts: {
		requiredRefs: ["emby-workload-bundle", _architectureV2EmbyTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "emby-workload-bundle"
			unitRef:     "emby"
			outputRef:   "workloads/emby/bundle.json"
		}, _architectureV2EmbyTerramateStack.binding]
		contracts: [{
			id:       "emby-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "emby"
			outputRef: "workloads/emby/bundle.json"
		}, _architectureV2EmbyTerramateStack.contract]
	}
	evidence: requiredRefs: ["emby-selected-paas-runtime-contract"]
}

_architectureV2HomeAssistantSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["home-assistant-workload-bundle", _architectureV2HomeAssistantTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "home-assistant-workload-bundle"
			unitRef:     "home-assistant"
			outputRef:   "workloads/home-assistant/bundle.json"
		}, _architectureV2HomeAssistantTerramateStack.binding]
		contracts: [{
			id:       "home-assistant-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "home-assistant"
			outputRef: "workloads/home-assistant/bundle.json"
		}, _architectureV2HomeAssistantTerramateStack.contract]
	}
	evidence: requiredRefs: ["home-assistant-selected-paas-runtime-contract"]
}

// Coolify owns a deterministic provider-free adapter handoff. Generation does
// not claim that StackKits can install Coolify, hold its credentials, discover
// an endpoint, or mutate its provider lifecycle.
_architectureV2CoolifyAdapterSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["coolify-runtime-adapter"]
		outputBindings: [{
			artifactRef: "coolify-runtime-adapter"
			unitRef:     "coolify-adapter"
			outputRef:   "platform/coolify/runtime-adapter.json"
		}]
		contracts: [{
			id:       "coolify-runtime-adapter"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "coolify-adapter"
			outputRef: "platform/coolify/runtime-adapter.json"
		}]
	}
	evidence: requiredRefs: []
}

// Standalone Compose is a StackKits-owned execution adapter over an already
// admitted Docker host. It consumes the same closed workload and route
// authority as PaaS adapters and owns neither host nor server-provider
// lifecycle.
_architectureV2StandaloneComposeAdapterSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["standalone-compose-runtime-adapter"]
		outputBindings: [{
			artifactRef: "standalone-compose-runtime-adapter"
			unitRef:     "standalone-compose-adapter"
			outputRef:   "platform/standalone-compose/runtime-adapter.json"
		}]
		contracts: [{
			id:       "standalone-compose-runtime-adapter"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "standalone-compose-adapter"
			outputRef: "platform/standalone-compose/runtime-adapter.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2KomodoCoreAdapterSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["komodo-core-runtime-adapter"]
		outputBindings: [{
			artifactRef: "komodo-core-runtime-adapter"
			unitRef:     "komodo-core-adapter"
			outputRef:   "platform/komodo/core-runtime-adapter.json"
		}]
		contracts: [{
			id:       "komodo-core-runtime-adapter"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "komodo-core-adapter"
			outputRef: "platform/komodo/core-runtime-adapter.json"
		}]
	}
	evidence: requiredRefs: []
}

_architectureV2KomodoPeripheryAgentSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "generation-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["komodo-periphery-runtime-agent"]
		outputBindings: [{
			artifactRef: "komodo-periphery-runtime-agent"
			unitRef:     "komodo-periphery-agent"
			outputRef:   "platform/komodo/periphery-agent.json"
		}]
		contracts: [{
			id:       "komodo-periphery-runtime-agent"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "komodo-periphery-agent"
			outputRef: "platform/komodo/periphery-agent.json"
		}]
	}
	evidence: requiredRefs: []
}

_basementCoreLiteServiceEndpoints: [
	for endpoint in _basementCoreServiceEndpoints
	if endpoint.serviceRef != "coolify" {endpoint},
]
_basementCoreLiteRuntimeListeners: [
	for listener in _basementCoreRuntimeListeners
	if listener.componentRef != "coolify" {listener},
]
_basementCoreLiteServiceControls: [
	for control in _basementCoreServiceControls
	if control.serviceRef != "coolify" {control},
]
_architectureV2PhotosLiteInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			for allocation in _architectureV2PhotosInfrastructure.storageAllocation.allocations
			if allocation.componentRef != "immich-machine-learning" {allocation},
		]
	}
	dataBinding: _architectureV2PhotosInfrastructure.dataBinding
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Ente Photos keeps encrypted photo blobs in its same-host S3 volume, metadata
// in PostgreSQL, and Museum state in /data; all three are backed up together.
_architectureV2PhotosEnteInfrastructure: #WorkloadInfrastructureV1 & {
	storageAllocation: {
		moduleRef: "stackkits-storage-allocation"
		allocations: [
			{
				componentRef: "ente-gateway", volumeRef: "config", target: "/etc/nginx/conf.d"
				class:        "cache", backup: false, dataClasses: []
			},
			{
				componentRef: "ente-museum", volumeRef: "data", target: "/data"
				class:        "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "photos"
			},
			{
				componentRef: "ente-postgres", volumeRef: "database", target: "/var/lib/postgresql/data"
				class:        "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "photos"
			},
			{
				componentRef: "ente-s3", volumeRef: "objects", target: "/data/s3"
				class:        "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "photos"
			},
		]
	}
	dataBinding: _architectureV2PhotosInfrastructure.dataBinding
	backupSource: {
		moduleRef: "stackkits-backup-source"
		allocations: [
			for allocation in storageAllocation.allocations
			if allocation.backup {
				componentRef: allocation.componentRef
				volumeRef:    allocation.volumeRef
				dataClasses:  allocation.dataClasses
			},
		]
	}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_basementCoreServiceEndpoints: [
	{
		serviceRef:        "basement-hub", upstreamProtocol: "http", targetPort: 80
		requiredPrivilege: "admin"
		ingressAuth:       "forward-auth"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["local", "remote-private"]
		originSelector: "control-authority-site"
		healthRef:      "basement-hub-http"
	},
	{
		serviceRef:        "id", upstreamProtocol: "http", targetPort: 1411
		requiredPrivilege: "sign-in"
		ingressAuth:       "none"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["local", "remote-private"]
		originSelector: "control-authority-site"
		healthRef:      "pocketid-http"
	},
	{
		serviceRef:        "auth", upstreamProtocol: "http", targetPort: 3000
		requiredPrivilege: "sign-in"
		ingressAuth:       "none"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["local", "remote-private"]
		originSelector: "control-authority-site"
		healthRef:      "tinyauth-http"
	},
	{
		serviceRef:        "coolify", upstreamProtocol: "http", targetPort: 8080
		requiredPrivilege: "admin"
		ingressAuth:       "forward-auth"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["local", "remote-private"]
		originSelector: "control-authority-site"
		healthRef:      "coolify-http"
	},
]

_cloudCoreServiceEndpoints: [
	{
		serviceRef:        "base", upstreamProtocol: "http", targetPort: 80
		requiredPrivilege: "admin"
		ingressAuth:       "forward-auth"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["remote-private", "public"]
		originSelector: "control-authority-site"
		healthRef:      "cloud-hub-http"
	},
	{
		serviceRef:        "id", upstreamProtocol: "http", targetPort: 1411
		requiredPrivilege: "sign-in"
		ingressAuth:       "none"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["remote-private", "public"]
		originSelector: "control-authority-site"
		healthRef:      "cloud-pocketid-http"
	},
	{
		serviceRef:        "auth", upstreamProtocol: "http", targetPort: 3000
		requiredPrivilege: "sign-in"
		ingressAuth:       "none"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["remote-private", "public"]
		originSelector: "control-authority-site"
		healthRef:      "cloud-tinyauth-http"
	},
	{
		serviceRef:        "coolify", upstreamProtocol: "http", targetPort: 8080
		requiredPrivilege: "admin"
		ingressAuth:       "forward-auth"
		allowedIngressProtocols: ["http", "https"]
		allowedExposures: ["remote-private", "public"]
		originSelector: "control-authority-site"
		healthRef:      "cloud-coolify-http"
	},
]

// The router is the only host listener reachable from outside the node. Every
// direct component listener binds to loopback: node-local consumers (Owner
// custody, Coolify platform config, Verify probes) already address 127.0.0.1,
// and a LAN or Internet client must traverse the router and its route policy.
_cloudCoreRuntimeListeners: [
	{id: "web-http", componentRef: "router", transport: "tcp", bindAddress: "0.0.0.0", port: 80, targetPort: 80, sharing: "virtual-host", listenerGroupRef: "public-web", exposure: "public", sourceServiceRefs: []},
	{id: "web-https", componentRef: "router", transport: "tcp", bindAddress: "0.0.0.0", port: 443, targetPort: 443, sharing: "virtual-host", listenerGroupRef: "public-web", exposure: "public", sourceServiceRefs: []},
	{id: "router-admin", componentRef: "router", transport: "tcp", bindAddress: "127.0.0.1", port: 8080, targetPort: 8080, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
	{id: "pocketid-direct", componentRef: "pocketid", transport: "tcp", bindAddress: "127.0.0.1", port: 1411, targetPort: 1411, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
	{id: "tinyauth-direct", componentRef: "tinyauth", transport: "tcp", bindAddress: "127.0.0.1", port: 4000, targetPort: 3000, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
	{id: "coolify-direct", componentRef: "coolify", transport: "tcp", bindAddress: "127.0.0.1", port: 8000, targetPort: 8080, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
	// Owner-local MCP and Verify probes; remote agents reach /mcp only through
	// the router on the base host.
	{id: "stackkit-server-direct", componentRef: "stackkit-server", transport: "tcp", bindAddress: "127.0.0.1", port: 8082, targetPort: 8082, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
]

_cloudCoreVerificationRuntimeListeners: list.Concat([_cloudCoreRuntimeListeners, [
	{id: "hub-health", componentRef: "hub", transport: "tcp", bindAddress: "127.0.0.1", port: 8081, targetPort: 80, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
]])

// Home diagnostics are read by the node inside router loopback, never published.
_basementCoreRuntimeListeners: list.Concat([[
	for listener in _cloudCoreRuntimeListeners
	if listener.id != "router-admin" {listener},
], [
	{id: "step-ca-direct", componentRef: "step-ca", transport: "tcp", bindAddress: "127.0.0.1", port: 9000, targetPort: 9000, sharing: "exclusive", exposure: "remote-private", sourceServiceRefs: []},
	{id: "lan-dns-udp", componentRef: "lan-dns", bindAddressSource: "node-site", transport: "udp", bindAddress: "0.0.0.0", port: 53, targetPort: 53, sharing: "exclusive", exposure: "lan", sourceServiceRefs: []},
	{id: "lan-dns-tcp", componentRef: "lan-dns", bindAddressSource: "node-site", transport: "tcp", bindAddress: "0.0.0.0", port: 53, targetPort: 53, sharing: "exclusive", exposure: "lan", sourceServiceRefs: []},
	// Home device enrollment (State Console ceremony): TLS 1.3 with a step-ca
	// server leaf, served by stackkit-server on the node site address only. A
	// device must reach it from the LAN; the server admits the real transport
	// peer address and refuses the route on every other listener.
	{id: "stackkit-server-home-enroll", componentRef: "stackkit-server", bindAddressSource: "node-site", transport: "tcp", bindAddress: "0.0.0.0", port: 9443, targetPort: 9443, sharing: "exclusive", exposure: "lan", sourceServiceRefs: []},
]])

// Two core components may bind a host listener another device can reach, and
// for opposite reasons: the router publishes the site, and the resolver answers
// it. A resolver on loopback resolves nothing, so LAN binding is its function
// rather than an exception to tolerate. The one further LAN listener is the
// Home device enrollment listener of stackkit-server, held below to its exact
// shape. Everything else stays on loopback. The Basement list is a superset of
// the Cloud list, so one check covers both.
_coreLANReachableComponents: ["router", "lan-dns"]
_coreLANEnrollmentListenerRef: "stackkit-server-home-enroll"

_coreDirectListenersLoopbackOnly: [...("127.0.0.1")] & [
	for listener in _basementCoreRuntimeListeners
	if !list.Contains(_coreLANReachableComponents, listener.componentRef) && listener.id != _coreLANEnrollmentListenerRef {listener.bindAddress},
]

// The enrollment carve-out is stackkit-server's only non-loopback listener and
// must stay on the node site address with exposure "lan" on port 9443.
_coreStackKitServerLANListenerIsEnrollmentOnly: [...({id: _coreLANEnrollmentListenerRef, port: 9443, transport: "tcp", exposure: "lan", bindAddressSource: "node-site"})] & [
	for listener in _basementCoreRuntimeListeners
	if listener.componentRef == "stackkit-server" && listener.bindAddress != "127.0.0.1" {
		id: listener.id, port: listener.port, transport: listener.transport, exposure: listener.exposure, bindAddressSource: listener.bindAddressSource
	},
] & list.MinItems(1) & list.MaxItems(1)

// The carve-out is not a hole: the resolver may bind port 53 and nothing else,
// and it must say "lan" rather than borrow the router's "public". A widened
// port, transport, or exposure fails here instead of shipping.
_coreLANDNSListenersAreResolverOnly: [...({port: 53, exposure: "lan"})] & [
	for listener in _basementCoreRuntimeListeners
	if listener.componentRef == "lan-dns" {{port: listener.port, exposure: listener.exposure}},
]

_sharedCoreServiceControls: [
	{key: "auth", serviceRef: "auth", adapter: "compose", runtimeRef: "cloud-core", componentRefs: ["tinyauth"], allowedActions: ["start", "restart", "logs"], critical: true},
	{key: "coolify", serviceRef: "coolify", adapter: "compose", runtimeRef: "cloud-core", componentRefs: ["coolify", "coolify-postgres", "coolify-redis", "coolify-realtime"], allowedActions: ["start", "stop", "restart", "logs"], critical: false},
	{key: "id", serviceRef: "id", adapter: "compose", runtimeRef: "cloud-core", componentRefs: ["pocketid"], allowedActions: ["start", "restart", "logs"], critical: true},
]

_cloudCoreServiceControls: list.Concat([_sharedCoreServiceControls, [
	{key: "base", serviceRef: "base", adapter: "compose", runtimeRef: "cloud-core", componentRefs: ["router", "socket-proxy", "hub", "stackkit-server"], allowedActions: ["start", "restart", "logs"], critical: true},
]])

_basementCoreServiceControls: list.Concat([_sharedCoreServiceControls, [
	{key: "base", serviceRef: "basement-hub", adapter: "compose", runtimeRef: "cloud-core", componentRefs: ["router", "router-remote", "socket-proxy", "step-ca", "kopia-agent", "hub", "lan-dns", "stackkit-server"], allowedActions: ["start", "restart", "logs"], critical: true},
]])

_architectureV2LocalKopiaComponent: {
	_networkRef: string | *"basement-backup"
	id:          "kopia-agent", role: "application", lifecycle: "daemon"
	image: {
		ref:    "docker.io/kopia/kopia:0.18.2"
		digest: "sha256:b6cb1f09a5fa832a320ee06d7803e82cdd7f69ac6f61d76a0d55fbbf1495c043"
	}
	dependsOn: [], networkRefs: [_networkRef]
	volumes: [
		{id: "kopia-repository", target: "/app/repository", class: "persistent", backup: false},
		{id: "kopia-config", target: "/app/config", class: "persistent", backup: false},
		{id: "kopia-cache", target: "/app/cache", class: "cache", backup: false},
		{id: "kopia-restore-staging", target: "/restore-staging", class: "persistent", backup: false},
	]
	health: {kind: "command", command: ["kopia", "--version"]}
	// Kopia verifies every restored file (100 %) before staging; at 256m the
	// kernel OOM-killed `snapshot verify` on a 300 MB Immich Postgres volume
	// (Depot run ktwlw82dlp, v0.31.1). 1g is a cap, not a reservation.
	resources: {memoryLimit: "1g"}
}

_architectureV2LocalKopiaSourceRenderUnit: {
	_outputRef:   string | *"home/backup/kopia-source-policy.json"
	id:           "source-policy"
	kind:         "native-config"
	rendererRef:  "stackkit"
	applyMode:    "artifact-only"
	templateRef:  "builtin://home/backup/kopia-source/v1.json"
	version:      "1.0.0"
	contractHash: "sha256:7edfa9c808cedb14d3f58a7101f7a31f597fa09ea1488002587225a4ee43bee3"
	compatibleTargets: ["compose", "opentofu", "terramate"]
	publicInputRefs: ["backup-source"], secretInputRefs: []
	planInputRefs: ["stackId", "kit", "sites", "moduleTargets", "moduleCapabilities", "backupPolicy"]
	inputBindings: [{
		targetRef:   "backup-source"
		sourceRef:   "backup.localKopiaSource"
		valueType:   "local-kopia-backup-source-v1"
		cardinality: "single"
		required:    true
	}]
	outputs: [_outputRef]
	placement: {scope: "node-local", cardinality: "one-per-node"}
}

// Compiler-owned backup source on Core Compose units so kopia-agent mounts
// the same ManagedVolumeNames as the source policy. Not caller material.
_architectureV2KopiaComposeRenderInputs: {
	publicInputRefs: _architectureV2LocalKopiaSourceRenderUnit.publicInputRefs
	secretInputRefs: []
	planInputRefs: []
	inputBindings: _architectureV2LocalKopiaSourceRenderUnit.inputBindings
}

// Exact compiler-owned routes consumed as static TinyAuth ACLs. TinyAuth has
// no Docker access; every protected core and workload host is configured from
// the resolved catalog privilege, while unknown hosts follow the deny policy.
_architectureV2TinyAuthRouteACLInputs: {
	publicInputRefs: ["tinyauth-route-acls"]
	secretInputRefs: []
	planInputRefs: []
	inputBindings: [{
		targetRef:   "tinyauth-route-acls"
		sourceRef:   "network.routes"
		valueType:   "authority-bound-service-route-list-v4"
		cardinality: "list"
		required:    true
	}]
}

_architectureV2CoreComposeRenderInputs: {
	publicInputRefs: list.Concat([_architectureV2KopiaComposeRenderInputs.publicInputRefs, _architectureV2TinyAuthRouteACLInputs.publicInputRefs])
	secretInputRefs: []
	planInputRefs: []
	inputBindings: list.Concat([_architectureV2KopiaComposeRenderInputs.inputBindings, _architectureV2TinyAuthRouteACLInputs.inputBindings])
}

_architectureV2Modules: list.Concat([[
	{
		metadata: {
			id:          "stackkits-storage-allocation"
			version:     "1.0.0"
			description: "Reusable resolved-plan storage allocation authority shared by Application Kits."
		}
		role:        "foundation"
		providerRef: "stackkits-storage-data-policy"
		planOnly:    true
		provides:    _architectureV2StorageDataPolicyCapabilities
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		storageAllocationContract: {
			apiVersion:            "stackkit.storage-allocation/v1"
			kind:                  "StorageAllocationContract"
			authority:             "resolved-plan"
			rootSourceRef:         "storage.dataRoot"
			volumeDriverSourceRef: "storage.volumeDriver"
			allocationIdentity:    "workload/component/volume"
			supportedClasses: ["persistent", "cache"]
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "storage-allocation-contract", kind: "contract"}]
		evidence: ["storage-allocation-contract"]
	},
	{
		metadata: {
			id:          "stackkits-workload-data-binding"
			version:     "1.0.0"
			description: "Reusable workload-to-data-placement binding authority shared by Application Kits."
		}
		role:        "foundation"
		providerRef: "stackkits-storage-data-policy"
		planOnly:    true
		provides:    _architectureV2StorageDataPolicyCapabilities
		requires: ["stackkits-storage-allocation"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		dataBindingContract: {
			apiVersion:                    "stackkit.workload-data-binding/v1"
			kind:                          "WorkloadDataBindingContract"
			authority:                     "resolved-plan"
			sourceRef:                     "data.bindings"
			bindingIdentity:               "workload/service"
			classValidation:               "workload-subset"
			placementValidation:           "primary-or-declared-replica"
			storageAllocationModuleRef:    "stackkits-storage-allocation"
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "workload-data-binding-contract", kind: "contract"}]
		evidence: ["workload-data-binding-contract"]
	},
	{
		metadata: {
			id:          "stackkits-backup-source"
			version:     "1.0.0"
			description: "Reusable ResolvedPlan backup-source authority derived from workload storage allocations."
		}
		role:        "foundation"
		providerRef: "stackkits-backup-core-contract"
		planOnly:    true
		provides:    _architectureV2BackupCoreCapabilities
		requires: ["stackkits-storage-allocation", "stackkits-workload-data-binding"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		backupSourceContract: {
			apiVersion:                    "stackkit.backup-source/v1"
			kind:                          "BackupSourceContract"
			authority:                     "resolved-plan"
			sourceRef:                     "workloads[].alternative.infrastructure.backupSource"
			storageAllocationModuleRef:    "stackkits-storage-allocation"
			workloadDataBindingModuleRef:  "stackkits-workload-data-binding"
			eligibleStorageClass:          "persistent"
			backupIntentRequired:          true
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			targetLifecycleOwned:          false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "backup-source-contract", kind: "contract"}]
		evidence: ["backup-source-contract"]
	},
	{
		metadata: {
			id:          "stackkits-snapshot"
			version:     "1.0.0"
			description: "Reusable snapshot stage contract bound to one Application Kit backup source and lifecycle evidence."
		}
		role:        "operations"
		providerRef: "stackkits-backup-core-contract"
		planOnly:    true
		provides:    _architectureV2BackupCoreCapabilities
		requires: ["stackkits-backup-source"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		snapshotContract: {
			apiVersion: "stackkit.snapshot/v1"
			kind:       "SnapshotContract"
			authority:  "resolved-plan"
			stageRef:   "applicationLifecycles[].lifecycle.stages.backup"
			operation:  "stackkit.backup"
			phases: ["snapshot", "verify"]
			evidence: ["snapshot-anchor"]
			backupSourceModuleRef:         "stackkits-backup-source"
			ownerApprovalRequired:         true
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			targetLifecycleOwned:          false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "snapshot-contract", kind: "contract"}]
		evidence: ["snapshot-anchor"]
	},
	{
		metadata: {
			id:          "stackkits-restore"
			version:     "1.0.0"
			description: "Reusable staged restore contract with a mandatory safety snapshot and verification."
		}
		role:        "operations"
		providerRef: "stackkits-backup-core-contract"
		planOnly:    true
		provides:    _architectureV2BackupCoreCapabilities
		requires: ["stackkits-snapshot"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		restoreContract: {
			apiVersion: "stackkit.restore/v1"
			kind:       "RestoreContract"
			authority:  "resolved-plan"
			stageRef:   "applicationLifecycles[].lifecycle.stages.restore"
			operations: ["stackkit.restore", "stackkit.verify"]
			phases: ["stage", "safety-snapshot", "activate", "verify", "recover"]
			evidence: ["owner-observation", "restore-result", "snapshot-anchor"]
			snapshotModuleRef:             "stackkits-snapshot"
			stagedActivation:              true
			safetySnapshotRequired:        true
			ownerApprovalRequired:         true
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			targetLifecycleOwned:          false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "restore-contract", kind: "contract"}]
		evidence: ["restore-result"]
	},
	{
		metadata: {
			id:          "stackkits-recovery"
			version:     "1.0.0"
			description: "Reusable durable recovery contract over the shared Application Lifecycle state and evidence chain."
		}
		role:        "operations"
		providerRef: "stackkits-backup-core-contract"
		planOnly:    true
		provides:    _architectureV2BackupCoreCapabilities
		requires: ["stackkits-restore"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		recoveryContract: {
			apiVersion:                    "stackkit.recovery/v1"
			kind:                          "RecoveryContract"
			authority:                     "resolved-plan"
			stageRef:                      "applicationLifecycles[].lifecycle.stages.restore"
			phase:                         "recover"
			restoreModuleRef:              "stackkits-restore"
			stateSourceRef:                "application-lifecycle"
			evidenceSourceRef:             "application-lifecycle"
			resumeRequiresOwnerApproval:   true
			recoveryEvidenceRequired:      true
			providerLifecycleOwned:        false
			credentialCustodyOwned:        false
			targetLifecycleOwned:          false
			multiServerOrchestrationOwned: false
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		realizationSupport: _architectureV2SharedInfrastructureContractSupport
		health: [{id: "recovery-contract", kind: "contract"}]
		evidence: ["recovery-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-monitoring-agent-runtime"
			version:     "1.1.0"
			description: "Node-local OTLP collector intent consumed only by the separately authenticated monitoring-agent runtime owner."
		}
		role:        "platform"
		providerRef: "stackkits-monitoring-agent"
		provides:    _architectureV2TelemetryCollectionCapabilities
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
		}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status:   "bound"
			ownerRef: "stackkits-monitoring-agent-executor"
			policyArtifactRefs: ["monitoring-agent-collector-intent"]
			targetScope: "selected-nodes"
			operations: [
				"apply-monitoring-agent-intent",
				"reconcile-monitoring-agent-intent",
				"verify-monitoring-agent-runtime",
				"commit-monitoring-agent-evidence",
			]
			requiredHealthRef:   "monitoring-agent-runtime-health"
			requiredEvidenceRef: "monitoring-agent-runtime-evidence"
		}
		renderUnits: [{
			id:           "collector-intent"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://observability/monitoring-agent/collector-intent/v1.json"
			version:      "1.1.0"
			contractHash: "sha256:c5f0045e9115ca6e39475c6ee001ce6e498cf4a8b375d72b6a90ddc2056d998b"
			publicInputRefs: []
			secretInputRefs: []
			planInputRefs: ["observability", "sites"]
			outputs: ["observability/monitoring-agent/collector-intent.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
		}]
		realizationSupport: _architectureV2MonitoringAgentSupport
		health: [{id: "monitoring-agent-runtime-health", kind: "contract", scope: "each-node"}]
		evidence: ["monitoring-agent-runtime-evidence"]
	},
	{
		metadata: {
			id:          "security-baseline"
			version:     "1.0.0"
			description: "Deterministic target-neutral OS-hardening policy generated once for every managed StackKit node; access and network controls remain delegated."
		}
		role:        "platform"
		providerRef: "stackkits-security-baseline"
		provides: ["security-baseline"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
		}
		runtime: {kind: "host", delivery: "stackkit"}
		renderUnits: [{
			id:           "host-policy"
			kind:         "host"
			rendererRef:  "stackkit"
			templateRef:  "builtin://foundation/security-baseline/apply.sh"
			version:      "1.0.0"
			contractHash: "sha256:a8f629c2e7df8fb9f38b2f57c1b10d6bc76c67d8be615c116310c68e48a6d6e4"
			publicInputRefs: []
			secretInputRefs: []
			outputs: ["foundation/security-baseline/apply.sh"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
		}]
		realizationSupport: _architectureV2SecurityBaselineSupport
		health: [{id: "security-baseline-contract", kind: "contract", scope: "each-node"}]
		evidence: ["resolved-plan-contract", "security-baseline-executor-contract"]
	},
	{
		metadata: {
			id:          "stackkits-core-host-bootstrap"
			version:     "1.0.0"
			description: "Node-local, provider-free Core host preparation owner; it creates only declared StackKit storage roots and observes the required pre-existing runtime."
		}
		role:        "foundation"
		providerRef: "stackkits-core-host-bootstrap"
		provides: ["host-bootstrap"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
		}
		runtime: {kind: "host", delivery: "stackkit"}
		renderUnits: [{
			id:           "host-policy"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://foundation/host-bootstrap/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:871d10265613851dc4ad928b4b8e280a874eb10d99b10dfa289bac1f56cc0e35"
			publicInputRefs: ["host-runtime", "storage-roots"], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "sites", "moduleTargets", "moduleCapabilities"]
			inputBindings: [
				{
					targetRef:   "host-runtime"
					sourceRef:   "host.bootstrapRuntime"
					valueType:   "host-bootstrap-runtime-v1"
					cardinality: "single"
					required:    true
				},
				{
					targetRef:   "storage-roots"
					sourceRef:   "storage.hostRoots"
					valueType:   "host-storage-roots-v1"
					cardinality: "single"
					required:    true
				},
			]
			outputs: ["foundation/host-bootstrap/policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}, _architectureV2TerramateProjectRoot.unit]
		realizationSupport: _architectureV2CoreHostBootstrapSupport
		health: [{id: "core-host-bootstrap-contract", kind: "contract", scope: "each-node"}]
		evidence: ["core-host-bootstrap-executor-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-backup-target"
			version:     "1.0.0"
			description: "Node-local Home backup-target verifier; it observes the CUE-declared backup root on Home control-plane nodes after Core host bootstrap and owns no provider, network, discovery, or backup-job lifecycle."
		}
		role:        "foundation"
		providerRef: "stackkits-home-backup-target"
		provides:    _architectureV2HomeBackupTargetCapabilities
		requires: ["stackkits-core-host-bootstrap"]
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
		}
		runtime: {kind: "host", delivery: "stackkit"}
		renderUnits: [{
			id:           "backup-policy"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://home/backup-target/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:7add0b8b8e643141ca2adb61b03a3aa229daf2c6a08b65ba169870aceb2abe83"
			publicInputRefs: ["backup-root"], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "sites", "moduleTargets", "moduleCapabilities"]
			inputBindings: [{
				targetRef:   "backup-root"
				sourceRef:   "storage.backupRoot"
				valueType:   "local-backup-root-v1"
				cardinality: "single"
				required:    true
			}]
			outputs: ["home/backup/target-policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HomeBackupTargetSupport
		health: [{id: "home-backup-target-contract", kind: "contract", scope: "each-node"}]
		evidence: ["home-backup-target-executor-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-private-remote-access-runtime"
			version:     "1.0.0"
			description: "Provider-neutral Home private-access binding; transport, endpoints, credentials, provider lifecycle, discovery, and general LAN reachability remain external."
		}
		role: "platform", providerRef: "stackkits-home-private-remote-access", provides: _architectureV2HomePrivateRemoteAccessCapabilities
		requires: ["stackkits-core-host-bootstrap", "stackkits-home-access-policy-manifest"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-home-private-remote-access-executor"
			policyArtifactRefs: ["home-private-remote-access-executor-contract"]
			targetScope: "home-sites", operations: ["bind-private-remote-access", "remove-private-remote-access", "verify-private-remote-access"]
			requiredHealthRef: "home-private-remote-access-health", requiredEvidenceRef: "home-private-remote-access-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                         "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/remote-access/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:d534d74860c5453ec0fb4f377306371e9a388b9ecf7725c495bff4b092219978"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "homeAccessHandoff"]
			inputBindings: [], outputs: ["home/remote-access/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HomeExtensionRuntimeSupports.privateRemoteAccess
		health: [{id: "home-private-remote-access-health", kind: "contract", scope: "each-node"}]
		evidence: ["home-private-remote-access-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-home-public-publish-egress-runtime"
			version:     "1.0.0"
			description: "Outbound-only Home publication boundary; public DNS, TLS issuance, credentials, inbound tunnels, and provider lifecycle remain external."
		}
		role: "platform", providerRef: "stackkits-home-public-publish-egress", provides: _architectureV2HomePublicPublishEgressCapabilities
		requires: ["stackkits-core-host-bootstrap", "stackkits-home-access-policy-manifest"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		runtimeOwnerRequirement: {
			status:         "unbound", ownerRef: "stackkits-home-public-publish-egress-executor"
			capabilityRefs: _architectureV2HomePublicPublishEgressCapabilities
			targetScope:    "home-sites", operations: ["bind-public-publish-egress", "remove-public-publish-egress", "verify-public-publish-egress"]
			requiredHealthRef: "home-public-publish-egress-health", requiredEvidenceRef: "home-public-publish-egress-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                       "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/publication/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:16f928871e35f06c1f5960f90acfa8d88cebd23fb9aefe8630c0f0017d65a387"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "homeAccessHandoff"]
			inputBindings: [], outputs: ["home/publication/executor-contract.json"]
			placement: {scope: "module", cardinality: "single"}
		}]
		realizationSupport: _architectureV2HomeExtensionRuntimeSupports.publicPublishEgress
		health: [{id: "home-public-publish-egress-contract", kind: "contract"}]
		evidence: ["home-public-publish-egress-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-encrypted-offsite-backup-runtime"
			version:     "1.0.0"
			description: "Provider-neutral encrypted Home offsite-backup binding; repositories, endpoints, credentials, retention execution, restore execution, and provider lifecycle remain external."
		}
		role: "foundation", providerRef: "stackkits-home-encrypted-offsite-backup", provides: _architectureV2HomeEncryptedOffsiteBackupCapabilities
		requires: ["stackkits-core-host-bootstrap"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		runtimeOwnerRequirement: {
			status:         "unbound", ownerRef: "stackkits-home-encrypted-offsite-backup-executor"
			capabilityRefs: _architectureV2HomeEncryptedOffsiteBackupCapabilities
			targetScope:    "home-sites", operations: ["bind-encrypted-offsite-backup", "remove-encrypted-offsite-backup", "verify-encrypted-offsite-backup"]
			requiredHealthRef: "home-encrypted-offsite-backup-health", requiredEvidenceRef: "home-encrypted-offsite-backup-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                          "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/backup/offsite-executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:c6ba1e9050b63a30fc9436a5325f86801b2adf08e3857708aac91c6a93cab05b"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "homeOffsiteBackup"]
			inputBindings: [], outputs: ["home/backup/offsite-executor-contract.json"]
			placement: {scope: "module", cardinality: "single"}
		}]
		realizationSupport: _architectureV2HomeExtensionRuntimeSupports.encryptedOffsiteBackup
		health: [{id: "home-encrypted-offsite-backup-contract", kind: "contract"}]
		evidence: ["home-encrypted-offsite-backup-contract"]
	},
	{
		metadata: {
			id:          "stackkits-internal-pki-contract"
			version:     "1.0.0"
			description: "Provider-free authenticated Home PKI owner on one explicit authority node. Root/leaf custody remains owner-held while exact public trust targets and compiler-derived leaf identities are closed in the generated policy."
		}
		role:        "platform"
		providerRef: "stackkits-internal-pki"
		provides:    _architectureV2InternalPKICapabilities
		requires: ["stackkits-core-host-bootstrap"]
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller"]
		}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		renderUnits: [{
			id:           "executor-contract", kind:                                            "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/tls/internal-pki-executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:af28e0a1d23129fcfa1a2e91e8510c0ce5e57ff3d032a29dd03a3a345531a056"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "internalPKI"]
			outputs: ["home/tls/internal-pki-executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2InternalPKIGenerationSupport
		health: [{id: "internal-pki-renewal-contract", kind: "contract"}]
		evidence: ["internal-pki-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-device-authority-policy-manifest"
			version:     "1.0.0"
			description: "Node-local Home enrollment and credential-authority policy enforced by an explicit runtime owner; credential material, endpoints, and provider lifecycle are excluded."
		}
		role:        "platform"
		providerRef: "stackkits-home-device-authority"
		provides:    _architectureV2HomeIdentityAuthorityCapabilities
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller"]
		}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-home-device-authority-enforcer"
			policyArtifactRefs: ["home-device-authority-policy"]
			targetScope: "home-control-authority"
			operations: ["configure-device-enrollment", "configure-device-credential-issuer", "configure-device-credential-revocation"]
			requiredHealthRef:   "home-device-authority-enforcement"
			requiredEvidenceRef: "home-device-authority-enforcement"
		}
		renderUnits: [{
			id:           "policy-bundle", kind:                                     "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/device-authority-policy/v1.json", version: "1.0.0"
			contractHash: "sha256:6645794f097ca1b778fa3833075c1ffdc1dea7aff3cfbbc5e3ac7f0801466ffa"
			publicInputRefs: ["home-device-authority"], secretInputRefs: []
			inputBindings: [{
				targetRef: "home-device-authority", sourceRef:      "identityTrust.homeDeviceAuthority"
				valueType: "home-device-authority-v1", cardinality: "single", required: true
			}]
			planInputRefs: ["stackId", "kit"]
			outputs: ["local/identity/device-authority-policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HomeDeviceAuthoritySupport
		health: [{id: "home-device-authority-enforcement", kind: "contract", scope: "each-node"}]
		evidence: ["home-device-authority-enforcement"]
	},
	{
		metadata: {
			id:          "stackkits-basement-identity-trust-policy-manifest"
			version:     "1.0.0"
			description: "Node-local Basement identity verifier and trust policy enforced on the Home control authority; credential material and provider lifecycle are excluded."
		}
		role:        "platform"
		providerRef: "stackkits-basement-identity-trust-policy"
		provides:    _architectureV2IdentityCapabilities
		requires: ["stackkits-home-device-authority-policy-manifest"]
		supportedSiteKinds: ["home"]
		nodeSelection: {authority: "control-authority-site", controlPlaneMembers: "only", requiredRoles: ["controller"]}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-basement-identity-trust-enforcer"
			policyArtifactRefs: ["basement-identity-trust-policy"]
			targetScope: "home-control-authority"
			operations: ["verify-device-session", "verify-human-session", "verify-workload-identity"]
			requiredHealthRef:   "basement-identity-trust-enforcement"
			requiredEvidenceRef: "basement-identity-trust-enforcement"
		}
		renderUnits: [{
			id:           "policy-bundle", kind:                                       "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://basement/identity-trust-policy/v1.json", version: "1.0.0"
			contractHash: "sha256:57e0d7eaba4751adc07c689bb78ae99df3e331def33694af68fad6bc770f6c7f"
			publicInputRefs: ["basement-verification-policy"], secretInputRefs: []
			inputBindings: [{
				targetRef: "basement-verification-policy", sourceRef:        "identityTrust.basementVerification"
				valueType: "basement-identity-verification-v1", cardinality: "single", required: true
			}]
			planInputRefs: ["stackId", "kit"]
			outputs: ["local/identity/trust-policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2BasementIdentityTrustSupport
		health: [{id: "basement-identity-trust-enforcement", kind: "contract", scope: "each-node"}]
		evidence: ["basement-identity-trust-enforcement"]
	},
	{
		metadata: {
			id:          "stackkits-local-autonomy-policy-manifest"
			version:     "1.0.0"
			description: "Node-local Home control-authority offline-autonomy policy; air-gapped installation remains a separate claim."
		}
		role:        "platform"
		providerRef: "stackkits-local-autonomy-policy"
		provides:    _architectureV2LocalAutonomyCapabilities
		supportedSiteKinds: ["home"]
		nodeSelection: {authority: "control-authority-site", controlPlaneMembers: "only", requiredRoles: ["controller"]}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-local-autonomy-enforcer"
			policyArtifactRefs: ["local-autonomy-policy"]
			targetScope: "home-control-authority"
			operations: ["deny-forbidden-cross-site-session", "enforce-link-loss-policy", "preserve-local-control"]
			requiredHealthRef:   "local-autonomy-enforcement"
			requiredEvidenceRef: "local-autonomy-enforcement"
		}
		renderUnits: [{
			id:           "policy-bundle"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://home/local-autonomy/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:423ed27c579f6e7232c069535203c07dd2993183758525fcde6303795f20094c"
			publicInputRefs: ["local-autonomy-policy"]
			secretInputRefs: []
			planInputRefs: []
			inputBindings: [{
				targetRef: "local-autonomy-policy", sourceRef:      "localAutonomy.policy"
				valueType: "local-autonomy-policy-v1", cardinality: "single", required: true
			}]
			outputs: ["local/autonomy/policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2LocalAutonomySupport
		health: [{id: "local-autonomy-enforcement", kind: "contract", scope: "each-node"}]
		evidence: ["local-autonomy-enforcement"]
	},
	{
		metadata: {
			id:          "stackkits-home-access-policy-manifest"
			version:     "1.0.0"
			description: "Node-local Home local-ingress and LAN access enforcement policy; discovery remains a separate optional claim."
		}
		role:        "platform"
		providerRef: "stackkits-home-access-policy"
		provides:    _architectureV2HomeAccessCapabilities
		supportedSiteKinds: ["home"]
		nodeSelection: {authority: "any", controlPlaneMembers: "any"}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-home-access-enforcer"
			policyArtifactRefs: ["home-access-policy"]
			targetScope: "home-sites"
			operations: ["enforce-lan-access", "enforce-local-ingress", "enforce-privileged-step-up"]
			requiredHealthRef:   "home-access-enforcement"
			requiredEvidenceRef: "home-access-enforcement"
		}
		renderUnits: [{
			id:           "policy-bundle"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://home/access/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:e1b1ce9e91127bc3ddee758fba419f77d82d48e013df151836823b4d9fafeb88"
			publicInputRefs: ["home-access-policy"]
			secretInputRefs: []
			planInputRefs: []
			inputBindings: [{
				targetRef: "home-access-policy", sourceRef:           "access.homeEnforcement"
				valueType: "home-access-enforcement-v1", cardinality: "single", required: true
			}]
			outputs: ["local/network/access-policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HomeAccessSupport
		health: [{id: "home-access-enforcement", kind: "contract", scope: "each-node"}]
		evidence: ["home-access-enforcement"]
	},
	{
		metadata: {
			id:          "stackkits-home-lan-discovery-policy-manifest"
			version:     "1.0.0"
			description: "Generation-only explicit Home LAN discovery policy; empty intent emits no advertisements and runtime publication remains separately verified."
		}
		role:        "platform"
		providerRef: "stackkits-home-lan-discovery-policy"
		provides:    _architectureV2HomeLANDiscoveryCapabilities
		requires: ["stackkits-home-access-policy-manifest"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "contract-handoff", kind: "native", delivery: "stackkit"}
		renderUnits: [{
			id:           "policy-bundle"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://home/lan-discovery/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:48eb8152174d0a9de62e57b7eb3d93dad25ee36894611caf5005d05f452ec68d"
			publicInputRefs: []
			secretInputRefs: []
			planInputRefs: ["stackId", "kit", "sites", "homeLANDiscovery"]
			outputs: ["local/network/discovery-policy.json"]
			placement: {
				scope:       "module"
				cardinality: "single"
			}
		}]
		realizationSupport: _architectureV2HomeLANDiscoverySupport
		health: [{id: "home-lan-discovery-policy-contract", kind: "contract"}]
		evidence: ["home-lan-discovery-policy-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-lan-dns-manifest"
			version:     "1.0.0"
			description: "Home LAN DNS resolver policy; Unbound is the declared resolver with a pinned image, owned at runtime by the Basement core compose runtime."
		}
		role:        "platform"
		providerRef: "stackkits-home-lan-dns-contract"
		provides:    _architectureV2HomeLANDNSCapabilities
		supportedSiteKinds: ["home"]
		nodeSelection: {authority: "any", controlPlaneMembers: "any"}
		// The policy is handed to the executable Basement core, which owns the
		// Unbound component. It is not a second independently executed module.
		runtime: {execution: "contract-handoff", kind: "native", delivery: "stackkit"}
		renderUnits: [{
			id:           "policy-bundle"
			kind:         "native-config"
			rendererRef:  "stackkit"
			templateRef:  "builtin://home/lan-dns/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:1f708eca8c81489fe9a62b1dd558c94fff3a045f36b49e2e0a729c58e07d68f8"
			publicInputRefs: []
			secretInputRefs: []
			planInputRefs: ["stackId", "kit", "sites"]
			outputs: ["local/network/lan-dns-policy.json"]
			placement: {
				scope:       "module"
				cardinality: "single"
			}
		}]
		realizationSupport: _architectureV2HomeLANDNSSupport
		health: [{id: "home-lan-dns-policy-contract", kind: "contract"}]
		evidence: ["home-lan-dns-policy-contract"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-host-security-runtime"
			version:     "1.1.0"
			description: "Cloud-only node-local firewall and Internet-host hardening boundary; it owns no public edge, DNS, backup, mesh, or server-provider lifecycle."
		}
		role:        "platform"
		providerRef: "stackkits-cloud-host-security"
		provides:    _architectureV2CloudHostSecurityCapabilities
		requires: ["stackkits-core-host-bootstrap", "security-baseline"]
		supportedSiteKinds: ["cloud"]
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		enforcementRequirement: {
			status:      "bound", ownerRef: "stackkits-cloud-host-security-executor"
			targetScope: "cloud-sites"
			operations: ["apply-cloud-host-firewall", "reconcile-cloud-host-firewall", "apply-cloud-host-hardening", "verify-cloud-host-security", "commit-cloud-host-security-evidence"]
			policyArtifactRefs: ["cloud-host-security-executor-contract"]
			requiredHealthRef:   "cloud-host-security-health"
			requiredEvidenceRef: "cloud-host-security-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                          "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/host-security/executor-contract/v2.json", version: "1.1.0"
			contractHash: "sha256:577d15449a15753e08b2c39af519ebba03e4159b7f772a19ae47b9974195f2a8"
			publicInputRefs: ["host-security-network"], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			inputBindings: [{
				targetRef: "host-security-network", sourceRef:           "network.cloudHostSecurity"
				valueType: "cloud-host-security-policy-v2", cardinality: "single", required: true
			}]
			outputs: ["cloud/host-security/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:4d6339d1b9ae81c6b62edd28e3738f100f4d12959b54867a611497cca4e5056c"
				unitRefs: ["executor-contract"]
				artifactRefs: ["cloud-host-security-executor-contract"]
				publicInputRefs: ["host-security-network"], secretInputRefs: []
				planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:4764ee33223ee9b43f03c4880b23168f807503f3ed120016c7a5c4d7f9873ace"
				unitRefs: ["executor-contract"]
				artifactRefs: ["cloud-host-security-executor-contract"]
				publicInputRefs: ["host-security-network"], secretInputRefs: []
				planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			},
		]
		realizationSupport: _architectureV2CloudHostSecuritySupport
		health: [{id: "cloud-host-security-health", kind: "contract", scope: "each-node"}]
		evidence: ["cloud-host-security-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-home-host-security-runtime"
			version:     "1.0.0"
			description: "Home-only node-local inbound firewall, ssh and brute-force enforcement: default-drop inbound that admits the LAN, overlay interfaces and container bridges, key-only ssh, and fail2ban, all preserving the management path. It owns no public edge, DNS, backup, mesh, or server-provider lifecycle."
		}
		role:        "platform"
		providerRef: "stackkits-home-host-security"
		provides:    _architectureV2HomeHostSecurityCapabilities
		requires: ["stackkits-core-host-bootstrap", "security-baseline"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		enforcementRequirement: {
			status:      "bound", ownerRef: "stackkits-home-host-security-executor"
			targetScope: "home-sites"
			operations: ["enforce-home-host-firewall", "enforce-home-host-ssh", "enforce-home-host-brute-force-protection", "verify-home-host-security", "commit-home-host-security-evidence"]
			policyArtifactRefs: ["home-host-security-executor-contract"]
			requiredHealthRef:   "home-host-security-health"
			requiredEvidenceRef: "home-host-security-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                         "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://home/host-security/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:2952cea3d818e2e2cf55663c4f13cb164e19faad76608370408046ad564359df"
			publicInputRefs: [], secretInputRefs: []
			outputs: ["home/host-security/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HomeHostSecuritySupport
		health: [{id: "home-host-security-health", kind: "contract", scope: "each-node"}]
		evidence: ["home-host-security-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-public-edge-runtime"
			version:     "1.1.0"
			description: "Cloud-only public edge boundary; DNS provider mutation, TLS issuance, host hardening, backup, mesh, and server lifecycle remain separate."
		}
		role:        "platform"
		providerRef: "stackkits-cloud-public-edge"
		provides:    _architectureV2CloudPublicEdgeCapabilities
		requires: ["stackkits-cloud-host-security-runtime"]
		supportedSiteKinds: ["cloud"]
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		enforcementRequirement: {
			status:      "bound", ownerRef: "stackkits-cloud-public-edge-executor"
			targetScope: "cloud-sites"
			operations: ["apply-public-edge", "remove-obsolete-public-edge", "verify-public-edge", "commit-cloud-public-edge-evidence"]
			policyArtifactRefs: ["cloud-public-edge-executor-contract"]
			requiredHealthRef:   "cloud-public-edge-health"
			requiredEvidenceRef: "cloud-public-edge-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                        "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/public-edge/executor-contract/v2.json", version: "1.1.0"
			contractHash: "sha256:a452f3a9f9651f4bb96ff5abdb32328eab08be7e896397e2de72fae5029a8b0d"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "publicEdge"]
			outputs: ["cloud/public-edge/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}, _architectureV2CloudPublicEdgeTerramateStack.unit]
		realizationSupport: _architectureV2CloudPublicEdgeSupport
		health: [{id: "cloud-public-edge-health", kind: "contract", scope: "each-node"}]
		evidence: ["cloud-public-edge-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-offsite-backup-runtime"
			version:     "1.1.0"
			description: "Provider-neutral node-local Cloud offsite-backup binding and verification; object-storage provider lifecycle, buckets, endpoints, credentials, and target custody remain external."
		}
		role:        "foundation"
		providerRef: "stackkits-cloud-offsite-backup"
		provides:    _architectureV2CloudOffsiteBackupCapabilities
		supportedSiteKinds: ["cloud"]
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		enforcementRequirement: {
			status:      "bound", ownerRef: "stackkits-cloud-offsite-backup-executor"
			targetScope: "cloud-sites"
			operations: ["bind-offsite-backup-target", "remove-obsolete-offsite-backup-binding", "verify-offsite-backup-target", "commit-cloud-offsite-backup-evidence"]
			policyArtifactRefs: ["cloud-offsite-backup-executor-contract"]
			requiredHealthRef:   "cloud-offsite-backup-health"
			requiredEvidenceRef: "cloud-offsite-backup-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                   "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/backup/executor-contract/v2.json", version: "1.1.0"
			contractHash: "sha256:f6a804316a73cbb9f424f1fdd68de1e8555bde39298a46a6c65de2eccf9b17b9"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "cloudOffsiteBackup"]
			outputs: ["cloud/backup/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2CloudOffsiteBackupSupport
		health: [{id: "cloud-offsite-backup-health", kind: "contract", scope: "each-node"}]
		evidence: ["cloud-offsite-backup-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-private-admin-mesh-runtime"
			version:     "1.0.0"
			description: "Optional provider-neutral private admin-mesh policy handoff; transport, endpoints, credentials, identity issuance, provider lifecycle, federation, and LAN reachability remain separate."
		}
		role:        "platform"
		providerRef: "stackkits-cloud-private-admin-mesh"
		provides:    _architectureV2CloudPrivateAdminMeshCapabilities
		requires: ["stackkits-cloud-host-security-runtime", "stackkits-cloud-identity-trust-policy-manifest"]
		supportedSiteKinds: ["cloud"]
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		runtimeOwnerRequirement: {
			status:         "unbound", ownerRef: "stackkits-cloud-private-admin-mesh-executor"
			capabilityRefs: _architectureV2CloudPrivateAdminMeshCapabilities
			targetScope:    "cloud-sites"
			operations: ["bind-private-admin-mesh", "remove-private-admin-mesh-binding", "verify-private-admin-mesh"]
			requiredHealthRef:   "cloud-private-admin-mesh-health"
			requiredEvidenceRef: "cloud-private-admin-mesh-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                       "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/admin-mesh/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:009e99ba8c84136dccaad45e99a1166cbdda3be9bf08b615d769538d5b290f1a"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane", "cloudAdminMesh"]
			inputBindings: []
			outputs: ["cloud/admin-mesh/executor-contract.json"]
			placement: {scope: "module", cardinality: "single"}
		}]
		realizationSupport: _architectureV2CloudPrivateAdminMeshSupport
		health: [{id: "cloud-private-admin-mesh-contract", kind: "contract"}]
		evidence: ["cloud-private-admin-mesh-contract"]
	},
	{
		metadata: {
			id:          "stackkits-public-tls-contract"
			version:     "1.0.0"
			description: "Exact public TLS termination and renewal handoff; certificate material and ACME credentials remain owned by an authenticated external operations implementation."
		}
		role:        "platform"
		providerRef: "stackkits-public-tls"
		provides:    _architectureV2PublicTLSCapabilities
		requires: ["stackkits-cloud-public-edge-runtime"]
		supportedSiteKinds: ["cloud"]
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-public-tls-enforcer"
			policyArtifactRefs: ["public-tls-executor-contract"]
			targetScope: "cloud-sites"
			operations: ["materialize-public-tls", "renew-public-tls", "verify-public-tls"]
			requiredHealthRef:   "public-tls-renewal-contract"
			requiredEvidenceRef: "public-tls-contract"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/tls/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:7779966dc102170d25a75c0a508427d5cb7462b2b7108b311036b2b3b02f97c8"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["kit", "moduleTargets", "publicTLS", "stackId"]
			outputs: ["cloud/tls/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2PublicTLSGenerationSupport
		health: [{id: "public-tls-renewal-contract", kind: "contract", scope: "each-node"}]
		evidence: ["public-tls-contract"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-identity-trust-policy-manifest"
			version:     "1.0.0"
			description: "Node-local Cloud identity trust policy with external device authority and Cloud-local enforcement; no device issuance or enrollment is owned."
		}
		role:        "platform"
		providerRef: "stackkits-cloud-identity-trust-policy"
		provides: list.Concat([_architectureV2IdentityCapabilities, _architectureV2CloudIdentityAuthorityCapabilities])
		supportedSiteKinds: ["cloud"]
		nodeSelection: {authority: "control-authority-site", controlPlaneMembers: "only", requiredRoles: ["controller"]}
		runtime: {execution: "executable", kind: "native", delivery: "stackkit"}
		enforcementRequirement: {
			status: "bound", ownerRef: "stackkits-cloud-identity-trust-enforcer"
			policyArtifactRefs: ["cloud-identity-trust-policy"]
			targetScope: "cloud-sites"
			operations: ["configure-human-credential-issuer", "configure-workload-credential-issuer", "verify-device-session", "verify-human-session", "verify-workload-identity"]
			requiredHealthRef:   "cloud-identity-trust-enforcement"
			requiredEvidenceRef: "cloud-identity-trust-enforcement"
		}
		renderUnits: [{
			id:           "policy-bundle", kind:                                    "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://cloud/identity-trust-policy/v1.json", version: "1.0.0"
			contractHash: "sha256:0522a70d6833d2c6d9b1a85971fa90e549b7a105a3042843929b9ab14c442362"
			publicInputRefs: ["cloud-identity-authority"], secretInputRefs: []
			inputBindings: [{
				targetRef: "cloud-identity-authority", sourceRef:      "identityTrust.cloudAuthority"
				valueType: "cloud-identity-authority-v1", cardinality: "single", required: true
			}]
			planInputRefs: ["stackId", "kit"]
			outputs: ["cloud/identity/trust-policy.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2CloudIdentityTrustSupport
		health: [{id: "cloud-identity-trust-enforcement", kind: "contract", scope: "each-node"}]
		evidence: ["cloud-identity-trust-enforcement"]
	},
	{
		metadata: {
			id:          "stackkits-basement-compose-runtime"
			version:     "1.0.0"
			description: "Residual Basement-only Compose rollout owner; concrete foundation helpers lower independently beneath it."
		}
		role:        "platform"
		providerRef: "stackkits-basement-compose"
		provides:    _architectureV2BasementComposeCapabilities
		requires: ["stackkits-core-host-bootstrap"]
		supportedSiteKinds: ["home"]
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		runtimeOwnerRequirement: {
			status:         "unbound", ownerRef: "stackkits-basement-compose-executor"
			capabilityRefs: _architectureV2BasementComposeCapabilities
			targetScope:    "home-sites"
			operations: ["apply-compose-project", "remove-compose-project", "verify-compose-project"]
			requiredHealthRef:   "basement-compose-runtime-health"
			requiredEvidenceRef: "basement-compose-runtime-evidence"
		}
		renderUnits: [{
			id:           "executor-contract", kind:                                       "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://basement/runtime/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:3e9795cc29f1d063184a5be004b796341f1c408d40bd7c4e41b814f979c795ad"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			outputs: ["basement/runtime/executor-contract.json"]
			placement: {scope: "module", cardinality: "single"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:caa13cedcc306755ce50179a0e6ba5f6eecefa8c58f8e472770c04c8cde92212"
				unitRefs: ["executor-contract"]
				artifactRefs: ["basement-compose-runtime-executor-contract"]
				publicInputRefs: [], secretInputRefs: []
				planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:d4b39bdc9ca285e10c899bbf0619035cbe66c596365bace374d69def776d69d4"
				unitRefs: ["executor-contract"]
				artifactRefs: ["basement-compose-runtime-executor-contract"]
				publicInputRefs: [], secretInputRefs: []
				planInputRefs: ["stackId", "kit", "moduleTargets", "moduleCapabilities", "sites", "controlPlane"]
			},
		]
		realizationSupport: _architectureV2BasementComposeExecutorContractSupport
		health: [{id: "stackkits-basement-compose-contract", kind: "contract"}]
		evidence: ["basement-compose-contract-governance"]
	},
	{
		metadata: {
			id:          "socket-proxy"
			version:     "1.0.0"
			description: "Basement node-local Docker API isolation proxy backed by one explicitly approved daemon socket."
		}
		role:        "platform"
		providerRef: "stackkits-basement-compose"
		// This helper provides an implementation interface, not a product
		// capability. The Basement Compose runtime owner above carries the
		// capability selection and readiness responsibility.
		provides: []
		requires: ["stackkits-basement-compose-runtime"]
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "any"
			controlPlaneMembers: "any"
		}
		runtime: {
			kind:     "container"
			delivery: "stackkit"
			engine:   "docker"
			image: {
				ref:    "ghcr.io/tecnativa/docker-socket-proxy:v0.4.2"
				digest: "sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"
			}
		}
		renderUnits: [{
			id:           "compose"
			kind:         "compose"
			rendererRef:  "stackkit"
			templateRef:  "builtin://foundation/socket-proxy/compose.yaml"
			version:      "1.0.0"
			contractHash: "sha256:7f7beb9fdefe9f6c4f4acfdae8d0f71a754356f9dd29112992927f884438a47c"
			publicInputRefs: []
			secretInputRefs: []
			outputs: ["foundation/socket-proxy/compose.yaml"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-daemon"
				daemonRef:   "docker-default"
			}
			providesInterfaces: [{
				id:       "docker-api-readonly"
				kind:     "docker-http-readonly-v1"
				protocol: "docker-http"
				version:  "v1"
				endpoint: {
					ref:        "docker-api"
					visibility: "node-local"
					transport:  "tcp"
					networkRef: "docker-api-readonly"
					address:    "socket-proxy"
					port:       2375
				}
				scopes: ["CONTAINERS", "EVENTS", "NETWORKS", "PING", "VERSION"]
				coLocation:    "same-node-and-network"
				daemonRef:     "docker-default"
				policyProfile: "docker-readonly-baseline"
			}]
			requiresInterfaces: [{
				id:       "docker-provider-backing"
				kind:     "docker-socket-direct-v1"
				protocol: "docker-engine"
				version:  "v1"
				endpoint: {
					visibility: "node-local"
					transport:  "unix-socket"
					pathSource: "daemon-binding"
				}
				scopes: ["docker-api:full"]
				coLocation:    "same-node"
				daemonRef:     "docker-default"
				policyProfile: "docker-provider-backing"
			}]
		}]
		renderVariants: [{
			id:           "compose", target: "compose", rendererRef: "stackkit"
			contractHash: "sha256:bf2cf9138330226055c10bf0de998ff20b4c96d61de2a183aca3b4a1997c3cdd"
			unitRefs: ["compose"]
			artifactRefs: ["socket-proxy-compose"]
			publicInputRefs: [], secretInputRefs: [], planInputRefs: []
		}]
		realizationSupport: _architectureV2SocketProxySupport
		health: [{id: "socket-proxy-contract", kind: "contract"}]
		evidence: ["socket-proxy-provider-backing-governance"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-core-runtime"
			version:     "1.0.0"
			description: "Provider-neutral Cloud core runtime for routing, local identity, access control, Coolify, and the operator hub on an externally supplied host."
		}
		role:        "workload"
		providerRef: "stackkits-cloud-core"
		provides:    _architectureV2CloudCoreCapabilities
		requires: ["stackkits-public-tls-contract"]
		supportedSiteKinds: ["cloud"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller", "worker"]
		}
		runtimeRequirements: {
			minCpuCores:  2
			minRamGB:     4
			minStorageGB: 20
		}
		computeProfiles:       _architectureV2CloudCoreComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "stackkit"
			engine:   "docker"
			image: {
				ref:    "ghcr.io/coollabsio/coolify:4.1.2"
				digest: "sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f"
			}
			entryComponentRef: "coolify"
			components:        _architectureV2CloudCoreFullComponents
		}
		serviceControls: _cloudCoreServiceControls
		renderUnits: [{
			id:              "compose", kind:                                 "compose", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core/compose/v1.yaml", version: "1.0.0"
			contractHash:    "sha256:40477c1fea40ed3b119935629e8a939624b6cedd3479a8c76c0bd5b9a89ae291"
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
			inputBindings: _architectureV2TinyAuthRouteACLInputs.inputBindings
			outputs: ["platform/cloud-core/compose.yaml"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _cloudCoreServiceEndpoints
			runtimeListeners: _cloudCoreVerificationRuntimeListeners
		}, {
			id:              "opentofu", kind:                               "opentofu", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core/opentofu/v1.tf", version: "1.0.0"
			contractHash:    "sha256:c190b53cd0907df22b36c6c699c6d5d16321e8c9cbeed43605f03f5f7d22cb35"
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
			inputBindings: _architectureV2TinyAuthRouteACLInputs.inputBindings
			outputs: ["platform/cloud-core/main.tf"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _cloudCoreServiceEndpoints
			runtimeListeners: _cloudCoreVerificationRuntimeListeners
		}, {
			id:              "terramate", kind:                            "terramate", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core/terramate/v1", version: "1.0.0"
			contractHash:    "sha256:6fca830893c220f541bec828f6792b1eef132d91220c2ce53de23e945bfda313"
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
			inputBindings: _architectureV2TinyAuthRouteACLInputs.inputBindings
			outputs: ["platform/cloud-core/main.tf", "platform/cloud-core/stack.tm.hcl"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _cloudCoreServiceEndpoints
			runtimeListeners: _cloudCoreVerificationRuntimeListeners
		}]
		renderVariants: [{
			id:           "compose", target: "compose", rendererRef: "stackkit"
			contractHash: "sha256:2489edf0ac17ca7c7439affc1010881dcb8e596b89d07878e49ff51c0c88f92b"
			unitRefs: ["compose"], artifactRefs: ["cloud-core-compose"]
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
		}, {
			id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
			contractHash: "sha256:6b245aa7ba15ba268baa422b84b2c549e83fd960ebaa2b351e65fe399847e614"
			unitRefs: ["opentofu"], artifactRefs: ["cloud-core-opentofu"]
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
		}, {
			id:           "terramate", target: "terramate", rendererRef: "stackkit"
			contractHash: "sha256:5961224d210651af0a3079de0cd8f898fb3ce019620fb9de0c81fc9e1454b54e"
			unitRefs: ["terramate"], artifactRefs: ["cloud-core-terramate-opentofu", "cloud-core-terramate-stack"]
			publicInputRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs, secretInputRefs: [], planInputRefs: []
		}]
		realizationSupport: {
			contractVersion: "1.0.0", scope: "concrete", level: "apply-ready"
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: _architectureV2TinyAuthRouteACLInputs.publicInputRefs}
			planInputs: {contractComplete: true, requiredRefs: []}
			artifacts: {
				requiredRefs: ["cloud-core-compose", "cloud-core-opentofu", "cloud-core-terramate-opentofu", "cloud-core-terramate-stack"]
				outputBindings: [
					{artifactRef: "cloud-core-compose", unitRef: "compose", outputRef: "platform/cloud-core/compose.yaml"},
					{artifactRef: "cloud-core-opentofu", unitRef: "opentofu", outputRef: "platform/cloud-core/main.tf"},
					{artifactRef: "cloud-core-terramate-opentofu", unitRef: "terramate", outputRef: "platform/cloud-core/main.tf"},
					{artifactRef: "cloud-core-terramate-stack", unitRef: "terramate", outputRef: "platform/cloud-core/stack.tm.hcl"},
				]
				contracts: [{
					id: "cloud-core-compose", kind: "compose", format: "yaml", mode: "0640", required: true
					compatibleTargets: ["compose"], unitRef: "compose", outputRef: "platform/cloud-core/compose.yaml"
				}, {
					id: "cloud-core-opentofu", kind: "opentofu", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["opentofu"], unitRef: "opentofu", outputRef: "platform/cloud-core/main.tf"
				}, {
					id: "cloud-core-terramate-opentofu", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core/main.tf"
				}, {
					id: "cloud-core-terramate-stack", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core/stack.tm.hcl"
				}]
			}
			evidence: requiredRefs: ["cloud-core-runtime-evidence"]
		}
		health: _architectureV2CloudCoreHealthContracts
		evidence: ["cloud-core-runtime-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-core-standalone-runtime"
			version:     "1.0.0"
			description: "Account-free Cloud core runtime with routing, owner identity, access control and the operator hub on standalone Compose; platform-manager services are omitted."
		}
		role:        "workload"
		providerRef: "stackkits-cloud-core"
		provides:    _architectureV2CloudCoreCapabilities
		requires: ["stackkits-public-tls-contract"]
		supportedSiteKinds: ["cloud"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller", "worker"]
		}
		runtimeRequirements: {
			minCpuCores:  2
			minRamGB:     4
			minStorageGB: 20
		}
		computeProfiles:       _architectureV2CloudStandaloneCoreComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "stackkit"
			engine:   "docker"
			image: {
				ref:    "docker.io/library/nginx:alpine"
				digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
			}
			entryComponentRef: "hub"
			components:        _architectureV2CloudCoreStandaloneComponents
		}
		serviceControls: _architectureV2CloudStandaloneServiceControls
		renderUnits: [{
			id:              "compose", kind:                                            "compose", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-standalone/compose/v1.yaml", version: "1.0.0"
			contractHash:    "sha256:bf4fc6e98d27993f3399d18703e37483d794c8585cc3a57db24c3d2b1903ec1a"
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
			secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
			planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
			inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
			outputs: ["platform/cloud-core-standalone/compose.yaml"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudStandaloneServiceEndpoints
			runtimeListeners: _architectureV2CloudStandaloneRuntimeListeners
		}, {
			id:              "opentofu", kind:                                          "opentofu", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-standalone/opentofu/v1.tf", version: "1.0.0"
			contractHash:    "sha256:c0b05d08f5ba62075d3fe60ff54f926bfb35e67ad6f3c09804a7751a9ab2cfd7"
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
			secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
			planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
			inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
			outputs: ["platform/cloud-core-standalone/main.tf"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudStandaloneServiceEndpoints
			runtimeListeners: _architectureV2CloudStandaloneRuntimeListeners
		}, {
			id:              "terramate", kind:                                       "terramate", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-standalone/terramate/v1", version: "1.0.0"
			contractHash:    "sha256:7beba99f8221816fc76ae4bc9402674efaf0d6386993921c8d9e0befc86e735b"
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
			secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
			planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
			inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
			outputs: ["platform/cloud-core-standalone/main.tf", "platform/cloud-core-standalone/stack.tm.hcl"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudStandaloneServiceEndpoints
			runtimeListeners: _architectureV2CloudStandaloneRuntimeListeners
		}, _architectureV2LocalKopiaSourceRenderUnit & {_outputRef: "cloud/backup/kopia-source-policy.json"}]
		renderVariants: [{
			id:           "compose", target: "compose", rendererRef: "stackkit"
			contractHash: "sha256:677db04f139d7bd6190aef53092da7ff677b1d7b93df314cb77039c65057b67f"
			unitRefs: ["compose", "source-policy"], artifactRefs: ["cloud-core-standalone-compose", "cloud-kopia-backup-source-policy"]
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
		}, {
			id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
			contractHash: "sha256:9c001fea8fed2fa388a88561f2dc86da6bad3b04385c5f536febe6fc0e619704"
			unitRefs: ["opentofu", "source-policy"], artifactRefs: ["cloud-core-standalone-opentofu", "cloud-kopia-backup-source-policy"]
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
		}, {
			id:           "terramate", target: "terramate", rendererRef: "stackkit"
			contractHash: "sha256:44e664dbb41ac13feab3520917703667e604ded715b3d4817082628c3ffed921"
			unitRefs: ["terramate", "source-policy"], artifactRefs: ["cloud-core-standalone-terramate-opentofu", "cloud-core-standalone-terramate-stack", "cloud-kopia-backup-source-policy"]
			publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
		}]
		realizationSupport: {
			contractVersion: "1.0.0", scope: "concrete", level: "apply-ready"
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs}
			planInputs: {contractComplete: true, requiredRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs}
			artifacts: {
				requiredRefs: ["cloud-core-standalone-compose", "cloud-core-standalone-opentofu", "cloud-core-standalone-terramate-opentofu", "cloud-core-standalone-terramate-stack", "cloud-kopia-backup-source-policy"]
				outputBindings: [
					{artifactRef: "cloud-core-standalone-compose", unitRef: "compose", outputRef: "platform/cloud-core-standalone/compose.yaml"},
					{artifactRef: "cloud-core-standalone-opentofu", unitRef: "opentofu", outputRef: "platform/cloud-core-standalone/main.tf"},
					{artifactRef: "cloud-core-standalone-terramate-opentofu", unitRef: "terramate", outputRef: "platform/cloud-core-standalone/main.tf"},
					{artifactRef: "cloud-core-standalone-terramate-stack", unitRef: "terramate", outputRef: "platform/cloud-core-standalone/stack.tm.hcl"},
					{artifactRef: "cloud-kopia-backup-source-policy", unitRef: "source-policy", outputRef: "cloud/backup/kopia-source-policy.json"},
				]
				contracts: [{
					id: "cloud-core-standalone-compose", kind: "compose", format: "yaml", mode: "0640", required: true
					compatibleTargets: ["compose"], unitRef: "compose", outputRef: "platform/cloud-core-standalone/compose.yaml"
				}, {
					id: "cloud-core-standalone-opentofu", kind: "opentofu", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["opentofu"], unitRef: "opentofu", outputRef: "platform/cloud-core-standalone/main.tf"
				}, {
					id: "cloud-core-standalone-terramate-opentofu", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core-standalone/main.tf"
				}, {
					id: "cloud-core-standalone-terramate-stack", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core-standalone/stack.tm.hcl"
				}, {id: "cloud-kopia-backup-source-policy", kind: "native-config", format: "json", mode: "0600", required: true, compatibleTargets: ["compose", "opentofu", "terramate"], unitRef: "source-policy", outputRef: "cloud/backup/kopia-source-policy.json"}]
			}
			evidence: requiredRefs: ["cloud-core-runtime-evidence"]
		}
		health: _architectureV2CloudStandaloneHealthContracts
		evidence: ["cloud-core-runtime-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-cloud-core-joined-runtime"
			version:     "1.0.0"
			description: "Cloud member core of a Modern Homelab on standalone Compose: routing and the remote Access Gate only; identity, the hub, PaaS management and backup stay on Home."
		}
		role:        "workload"
		providerRef: "stackkits-cloud-core"
		// The joined core realizes no Cloud Kit capability: a Modern Homelab
		// selects no cloud-core-runtime, and the compiler refuses a selected
		// module whose capabilities the kit does not select.
		provides: []
		requires: ["stackkits-public-tls-contract"]
		supportedSiteKinds: ["cloud"]
		// Never the control authority site: a Cloud Kit, whose only site is the
		// authority, has no eligible node.
		nodeSelection: {
			authority:           "non-control-authority-sites"
			controlPlaneMembers: "exclude"
			requiredRoles: ["edge", "worker"]
		}
		runtimeRequirements: {
			minCpuCores:  1
			minRamGB:     1
			minStorageGB: 10
		}
		computeProfiles:       _architectureV2CloudJoinedCoreComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container"
			delivery:          "stackkit"
			engine:            "docker"
			image:             _architectureV2StackKitServerComponent.image
			entryComponentRef: "stackkit-server"
			components:        _architectureV2CloudCoreJoinedComponents
		}
		serviceControls: _architectureV2CloudJoinedServiceControls
		renderUnits: [{
			id:              "compose", kind: "compose", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-joined/compose/v1.yaml", version: "1.0.0"
			contractHash:    "sha256:0c449e3d3adcd67ae3a6d0e5e514ad43c8ca87d01b4301f2d6c07b0279a360bd"
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs
			secretInputRefs: []
			planInputRefs:   _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
			inputBindings:   _architectureV2CloudJoinedCoreRenderInputs.inputBindings
			outputs: ["platform/cloud-core-joined/compose.yaml"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudJoinedServiceEndpoints
			runtimeListeners: _architectureV2CloudJoinedRuntimeListeners
		}, {
			id:              "opentofu", kind: "opentofu", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-joined/opentofu/v1.tf", version: "1.0.0"
			contractHash:    "sha256:08d9f389eca0af7abdcbea75d305fa8019571f758f7a93468501fe9b009dca3a"
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs
			secretInputRefs: []
			planInputRefs:   _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
			inputBindings:   _architectureV2CloudJoinedCoreRenderInputs.inputBindings
			outputs: ["platform/cloud-core-joined/main.tf"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudJoinedServiceEndpoints
			runtimeListeners: _architectureV2CloudJoinedRuntimeListeners
		}, {
			id:              "terramate", kind: "terramate", rendererRef: "stackkit"
			templateRef:     "builtin://cloud/core-joined/terramate/v1", version: "1.0.0"
			contractHash:    "sha256:8c5ff1c7a72b209dbfd0c8ad644f59e8224ca19a93990a4e54a945a61cf945b4"
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs
			secretInputRefs: []
			planInputRefs:   _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
			inputBindings:   _architectureV2CloudJoinedCoreRenderInputs.inputBindings
			outputs: ["platform/cloud-core-joined/main.tf", "platform/cloud-core-joined/stack.tm.hcl"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: _architectureV2CloudJoinedServiceEndpoints
			runtimeListeners: _architectureV2CloudJoinedRuntimeListeners
		}]
		renderVariants: [{
			id:           "compose", target: "compose", rendererRef: "stackkit"
			contractHash: "sha256:0c449e3d3adcd67ae3a6d0e5e514ad43c8ca87d01b4301f2d6c07b0279a360bd"
			unitRefs: ["compose"], artifactRefs: ["cloud-core-joined-compose"]
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
		}, {
			id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
			contractHash: "sha256:08d9f389eca0af7abdcbea75d305fa8019571f758f7a93468501fe9b009dca3a"
			unitRefs: ["opentofu"], artifactRefs: ["cloud-core-joined-opentofu"]
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
		}, {
			id:           "terramate", target: "terramate", rendererRef: "stackkit"
			contractHash: "sha256:8c5ff1c7a72b209dbfd0c8ad644f59e8224ca19a93990a4e54a945a61cf945b4"
			unitRefs: ["terramate"], artifactRefs: ["cloud-core-joined-terramate-opentofu", "cloud-core-joined-terramate-stack"]
			publicInputRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs, secretInputRefs: [], planInputRefs: _architectureV2CloudJoinedCoreRenderInputs.planInputRefs
		}]
		realizationSupport: {
			contractVersion: "1.0.0", scope: "concrete", level: "apply-ready"
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: _architectureV2CloudJoinedCoreRenderInputs.publicInputRefs}
			planInputs: {contractComplete: true, requiredRefs: _architectureV2CloudJoinedCoreRenderInputs.planInputRefs}
			artifacts: {
				requiredRefs: ["cloud-core-joined-compose", "cloud-core-joined-opentofu", "cloud-core-joined-terramate-opentofu", "cloud-core-joined-terramate-stack"]
				outputBindings: [
					{artifactRef: "cloud-core-joined-compose", unitRef: "compose", outputRef: "platform/cloud-core-joined/compose.yaml"},
					{artifactRef: "cloud-core-joined-opentofu", unitRef: "opentofu", outputRef: "platform/cloud-core-joined/main.tf"},
					{artifactRef: "cloud-core-joined-terramate-opentofu", unitRef: "terramate", outputRef: "platform/cloud-core-joined/main.tf"},
					{artifactRef: "cloud-core-joined-terramate-stack", unitRef: "terramate", outputRef: "platform/cloud-core-joined/stack.tm.hcl"},
				]
				contracts: [{
					id: "cloud-core-joined-compose", kind: "compose", format: "yaml", mode: "0640", required: true
					compatibleTargets: ["compose"], unitRef: "compose", outputRef: "platform/cloud-core-joined/compose.yaml"
				}, {
					id: "cloud-core-joined-opentofu", kind: "opentofu", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["opentofu"], unitRef: "opentofu", outputRef: "platform/cloud-core-joined/main.tf"
				}, {
					id: "cloud-core-joined-terramate-opentofu", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core-joined/main.tf"
				}, {
					id: "cloud-core-joined-terramate-stack", kind: "terramate", format: "hcl", mode: "0640", required: true
					compatibleTargets: ["terramate"], unitRef: "terramate", outputRef: "platform/cloud-core-joined/stack.tm.hcl"
				}]
			}
			evidence: requiredRefs: ["cloud-core-runtime-evidence"]
		}
		health: _architectureV2CloudJoinedHealthContracts
		evidence: ["cloud-core-runtime-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-basement-core-runtime"
			version:     "1.0.0"
			description: "Required standalone Basement core runtime with exact Compose and OpenTofu realizations for routing, identity, internal PKI, Coolify, and the operator hub."
		}
		role:        "workload"
		providerRef: "stackkits-basement-core"
		provides:    _architectureV2BasementCoreCapabilities
		requires: ["stackkits-home-backup-target"]
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller", "worker"]
		}
		runtimeRequirements: {
			minCpuCores:  2
			minRamGB:     4
			minStorageGB: 20
		}
		computeProfiles:       _architectureV2BasementCoreComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "stackkit"
			engine:   "docker"
			image: {
				ref:    "ghcr.io/coollabsio/coolify:4.1.2"
				digest: "sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f"
			}
			entryComponentRef: "coolify"
			components: [
				{
					id: "router", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/traefik/traefik:v3"
						digest: "sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"
					}
					dependsOn: ["socket-proxy"], networkRefs: ["basement-core", "basement-control"]
					health: {kind: "http", path: "/ping", port: 8080}
					resources: {memoryLimit: "256m"}
				},
				{
					// The remote listener (homelab identity target §7): its only
					// entrypoint binds the Access Gate; relay and tunnel connectors
					// reach it only on the remote-connector network.
					id: "router-remote", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/traefik/traefik:v3"
						digest: "sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"
					}
					dependsOn: ["socket-proxy", "stackkit-server"], networkRefs: ["basement-core", "basement-control", "remote-connector"]
					health: {kind: "http", path: "/ping", port: 8080}
					resources: {memoryLimit: "128m"}
				},
				{
					id: "socket-proxy", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/tecnativa/docker-socket-proxy:v0.4.2"
						digest: "sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"
					}
					dependsOn: [], networkRefs: ["basement-control"]
					health: {kind: "image"}
					resources: {memoryLimit: "128m"}
				},
				{
					id: "pocketid", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091"
						digest: "sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					volumes: [
						{id: "pocketid-data", target: "/app/data", class: "persistent", backup: true},
						{id: "pocketid-cache", target: "/app/cache", class: "cache", backup: false},
					]
					health: {kind: "command", command: ["/app/pocket-id", "healthcheck"]}
					resources: {memoryLimit: "512m"}
				},
				{
					id: "tinyauth", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/tinyauthapp/tinyauth:v5.1.2"
						digest: "sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"
					}
					dependsOn: ["pocketid"], networkRefs: ["basement-core"]
					volumes: [{id: "tinyauth-data", target: "/data", class: "persistent", backup: true}]
					health: {kind: "command", command: ["tinyauth", "healthcheck"]}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "step-ca", role: "application", lifecycle: "daemon"
					image: {
						ref:    "smallstep/step-ca:0.30.2"
						digest: "sha256:a2b17872915c193259b75a5474c398326f41bd199f0842093e52cf4182bc8270"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					volumes: [{id: "step-ca-db", target: "/home/step/db", class: "persistent", backup: true}]
					health: {kind: "http", path: "/health", port: 9000}
					resources: {memoryLimit: "256m"}
				},
				{
					// The resolver that makes the site's own names answer on the
					// LAN. Pin and architecture match the lan-dns policy manifest
					// exactly, so the declared contract and the running container
					// cannot drift apart. The pin is the klutchell/unbound 1.26.1
					// multi-arch index (linux/amd64, linux/arm64, linux/arm/v7,
					// linux/arm/v6), so the default resolver also runs on a
					// Raspberry Pi. The image is distroless and stateless: the
					// root hints and trust anchor ship in /var/unbound, and the
					// site zone is included from /etc/unbound/custom.conf.d.
					id: "lan-dns", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/klutchell/unbound:1.26.1"
						digest: "sha256:9a3939ca33d6d3b42b81a70391bb8e43f0a08d2bd7a3fdffb43d427493345c36"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					// The image declares no HEALTHCHECK, and a check against an
					// Internet name would make core health depend on reaching
					// the Internet. A site that is healthy while offline must
					// not report otherwise, so this asks the resolver for a name
					// it answers from its built-in local zone. Site names are
					// proven by verify, not by liveness.
					health: {kind: "command", command: ["drill", "@127.0.0.1", "localhost", "A"]}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "coolify", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/coollabsio/coolify:4.1.2"
						digest: "sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f"
					}
					dependsOn: ["coolify-postgres", "coolify-redis", "coolify-realtime"], networkRefs: ["basement-core", "basement-control"]
					environment: {
						AUTOUPDATE:         "false"
						CDN_URL:            "http://hub/.stackkit/offline/coolify/cdn"
						VERSIONS_URL:       "http://hub/.stackkit/offline/coolify/versions.json"
						UPGRADE_SCRIPT_URL: "http://hub/.stackkit/offline/coolify/upgrade.sh"
						RELEASES_URL:       "http://hub/.stackkit/offline/coolify/releases.json"
					}
					volumes: [
						{id: "coolify-data", target: "/var/www/html/storage", class: "persistent", backup: true},
						{id: "coolify-ssh", target: "/var/www/html/storage/app/ssh", class: "persistent", backup: true},
						{id: "coolify-applications", target: "/var/www/html/storage/app/applications", class: "persistent", backup: true},
						{id: "coolify-databases", target: "/var/www/html/storage/app/databases", class: "persistent", backup: true},
						{id: "coolify-services", target: "/var/www/html/storage/app/services", class: "persistent", backup: true},
						{id: "coolify-backups", target: "/var/www/html/storage/app/backups", class: "persistent", backup: true},
					]
					health: {kind: "http", path: "/api/health", port: 8080}
					resources: {memoryLimit: "1g"}
				},
				{
					id: "coolify-postgres", role: "database", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/postgres:15-alpine"
						digest: "sha256:3d0f7584ed7d04e27fa050d6683a74746608faf21f202be78460d679cc56461f"
					}
					dependsOn: [], networkRefs: ["basement-control"]
					volumes: [{id: "coolify-postgres-data", target: "/var/lib/postgresql/data", class: "persistent", backup: true}]
					health: {kind: "command", command: ["pg_isready", "-U", "coolify"]}
					resources: {memoryLimit: "512m"}
				},
				{
					id: "coolify-redis", role: "cache", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/redis:7-alpine"
						digest: "sha256:6ab0b6e7381779332f97b8ca76193e45b0756f38d4c0dcda72dbb3c32061ab99"
					}
					dependsOn: [], networkRefs: ["basement-control"]
					volumes: [{id: "coolify-redis-data", target: "/data", class: "persistent", backup: true}]
					health: {kind: "command", command: ["redis-cli", "ping"]}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "coolify-realtime", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/coollabsio/coolify-realtime:1.0.16"
						digest: "sha256:b5bb9d1c95d9b4ca59773b82d1e1a2bf4ccac5fbed33be19b9b3906574db3629"
					}
					dependsOn: ["coolify-redis"], networkRefs: ["basement-control"]
					health: {kind: "http", path: "/ready", port: 6001}
				},
				_architectureV2LocalKopiaComponent,
				{
					id: "hub", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/nginx:alpine"
						digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
					}
					dependsOn: ["tinyauth"], networkRefs: ["basement-core"]
					health: {kind: "http", path: "/healthz", port: 80}
					resources: {memoryLimit: "256m"}
				},
				_architectureV2StackKitServerComponent & {_networkRef: "basement-core"},
			]
		}
		serviceControls: _basementCoreServiceControls
		renderUnits: [
			{
				id:              "compose", kind:                                    "compose", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core/compose/v1.yaml", version: "1.0.0"
				contractHash:    "sha256:1408ae08bb5b9f642000bf66b9ad1ce173997862f67cb0518dc8719790d955a5"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: ["platform/basement-core/compose.yaml"]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreServiceEndpoints
				runtimeListeners: _basementCoreRuntimeListeners
			},
			{
				id:              "opentofu", kind:                                  "opentofu", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core/opentofu/v1.tf", version: "1.0.0"
				contractHash:    "sha256:442d0875ac9626a4b50aafd059462005b1b4d26e437d446fdbc55609b8372cdf"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: ["platform/basement-core/main.tf"]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreServiceEndpoints
				runtimeListeners: _basementCoreRuntimeListeners
			},
			{
				id:              "terramate", kind:                               "terramate", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core/terramate/v1", version: "1.0.0"
				contractHash:    "sha256:a4f47f9597d47b63343f4903e54f351b7b3ac39ecfcad0b5f53b36e88c105a06"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: [
					"platform/basement-core/main.tf",
					"platform/basement-core/stack.tm.hcl",
				]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreServiceEndpoints
				runtimeListeners: _basementCoreRuntimeListeners
			},
			_architectureV2LocalKopiaSourceRenderUnit,
		]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:e3a6bc1d4d6535820c078be09a73e6b6570ecfade6308b308b3107b43bab572d"
				unitRefs: ["compose", "source-policy"], artifactRefs: ["basement-core-compose", "local-kopia-backup-source-policy"]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:467b1890a9f818d1a0d0f18b31f180493bb0b7cb4be53b0db07f72c64fcc9324"
				unitRefs: ["opentofu", "source-policy"], artifactRefs: ["basement-core-opentofu", "local-kopia-backup-source-policy"]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: "sha256:6fe3aacb585e3ddb57a577ddcd1513ed56c6858779d0fe249538861df4f2307d"
				unitRefs: ["terramate", "source-policy"]
				artifactRefs: [
					"basement-core-terramate-opentofu",
					"basement-core-terramate-stack",
					"local-kopia-backup-source-policy",
				]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
		]
		realizationSupport: {
			contractVersion: "1.0.0"
			scope:           "concrete"
			level:           "apply-ready"
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs}
			planInputs: {
				contractComplete: true
				requiredRefs:     _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			}
			artifacts: {
				requiredRefs: [
					"basement-core-compose",
					"basement-core-opentofu",
					"basement-core-terramate-opentofu",
					"basement-core-terramate-stack",
					"local-kopia-backup-source-policy",
				]
				outputBindings: [
					{
						artifactRef: "basement-core-compose", unitRef: "compose"
						outputRef:   "platform/basement-core/compose.yaml"
					},
					{
						artifactRef: "basement-core-opentofu", unitRef: "opentofu"
						outputRef:   "platform/basement-core/main.tf"
					},
					{
						artifactRef: "basement-core-terramate-opentofu", unitRef: "terramate"
						outputRef:   "platform/basement-core/main.tf"
					},
					{
						artifactRef: "basement-core-terramate-stack", unitRef: "terramate"
						outputRef:   "platform/basement-core/stack.tm.hcl"
					},
					{
						artifactRef: "local-kopia-backup-source-policy", unitRef: "source-policy"
						outputRef:   "home/backup/kopia-source-policy.json"
					},
				]
				contracts: [
					{
						id: "basement-core-compose", kind: "compose", format: "yaml", mode: "0640", required: true
						compatibleTargets: ["compose"], unitRef: "compose"
						outputRef:                               "platform/basement-core/compose.yaml"
					},
					{
						id: "basement-core-opentofu", kind: "opentofu", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["opentofu"], unitRef: "opentofu"
						outputRef:                                "platform/basement-core/main.tf"
					},
					{
						id: "basement-core-terramate-opentofu", kind: "terramate", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["terramate"], unitRef: "terramate"
						outputRef:                                 "platform/basement-core/main.tf"
					},
					{
						id: "basement-core-terramate-stack", kind: "terramate", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["terramate"], unitRef: "terramate"
						outputRef:                                 "platform/basement-core/stack.tm.hcl"
					},
					{
						id: "local-kopia-backup-source-policy", kind: "native-config", format: "json", mode: "0600", required: true
						compatibleTargets: ["compose", "opentofu", "terramate"], unitRef: "source-policy"
						outputRef:                                                        "home/backup/kopia-source-policy.json"
					},
				]
			}
			evidence: requiredRefs: ["basement-core-runtime-evidence"]
		}
		health: [
			{id: "basement-router-http", kind: "http", path: "/ping", port: 8080, expectedStatuses: [200]},
			{id: "pocketid-http", kind: "http", path: "/", port: 1411, expectedStatuses: [200, 302]},
			{id: "tinyauth-http", kind: "http", path: "/", port: 4000, expectedStatuses: [200, 302]},
			{id: "step-ca-tcp", kind: "tcp", port: 9000},
			{id: "coolify-http", kind: "http", path: "/", port: 8000, expectedStatuses: [200, 302]},
			{id: "local-kopia-runtime-container", kind: "container", scope: "each-node"},
			{id: "basement-hub-http", kind: "http", path: "/healthz", port: 80, expectedStatuses: [200, 301]},
			{id: "stackkit-server-http", kind: "http", path: "/health", port: 8082, expectedStatuses: [200]},
			{id: "stackkit-mcp-route", kind: "http", path: "/api/http/routers/stackkit-mcp@docker", port: 8080, expectedStatuses: [200]},
		]
		evidence: ["basement-core-runtime-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-basement-core-lite-runtime"
			version:     "1.0.0"
			description: "Basement core runtime without Coolify PaaS: routing, identity, internal PKI, and the operator hub."
		}
		role:        "workload"
		providerRef: "stackkits-basement-core"
		provides:    _architectureV2BasementCoreCapabilities
		requires: ["stackkits-home-backup-target"]
		supportedSiteKinds: ["home"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["controller", "worker"]
		}
		runtimeRequirements: {
			minCpuCores:  2
			minRamGB:     2
			minStorageGB: 10
		}
		computeProfiles:       _architectureV2BasementCoreLiteComputeProfiles
		defaultComputeProfile: "low"
		runtime: {
			kind:     "container"
			delivery: "stackkit"
			engine:   "docker"
			image: {
				ref:    "docker.io/library/nginx:alpine"
				digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
			}
			entryComponentRef: "hub"
			components: [
				{
					id: "router", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/traefik/traefik:v3"
						digest: "sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"
					}
					dependsOn: ["socket-proxy"], networkRefs: ["basement-core", "basement-control"]
					health: {kind: "http", path: "/ping", port: 8080}
					resources: {memoryLimit: "256m"}
				},
				{
					// The remote listener (homelab identity target §7): its only
					// entrypoint binds the Access Gate; relay and tunnel connectors
					// reach it only on the remote-connector network.
					id: "router-remote", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/traefik/traefik:v3"
						digest: "sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"
					}
					dependsOn: ["socket-proxy", "stackkit-server"], networkRefs: ["basement-core", "basement-control", "remote-connector"]
					health: {kind: "http", path: "/ping", port: 8080}
					resources: {memoryLimit: "128m"}
				},
				{
					id: "socket-proxy", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/tecnativa/docker-socket-proxy:v0.4.2"
						digest: "sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"
					}
					dependsOn: [], networkRefs: ["basement-control"]
					health: {kind: "image"}
					resources: {memoryLimit: "128m"}
				},
				{
					id: "pocketid", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091"
						digest: "sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					volumes: [
						{id: "pocketid-data", target: "/app/data", class: "persistent", backup: true},
						{id: "pocketid-cache", target: "/app/cache", class: "cache", backup: false},
					]
					health: {kind: "command", command: ["/app/pocket-id", "healthcheck"]}
					resources: {memoryLimit: "512m"}
				},
				{
					id: "tinyauth", role: "application", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/tinyauthapp/tinyauth:v5.1.2"
						digest: "sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"
					}
					dependsOn: ["pocketid"], networkRefs: ["basement-core"]
					volumes: [{id: "tinyauth-data", target: "/data", class: "persistent", backup: true}]
					health: {kind: "command", command: ["tinyauth", "healthcheck"]}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "step-ca", role: "application", lifecycle: "daemon"
					image: {
						ref:    "smallstep/step-ca:0.30.2"
						digest: "sha256:a2b17872915c193259b75a5474c398326f41bd199f0842093e52cf4182bc8270"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					volumes: [{id: "step-ca-db", target: "/home/step/db", class: "persistent", backup: true}]
					health: {kind: "http", path: "/health", port: 9000}
					resources: {memoryLimit: "256m"}
				},
				{
					// The resolver that makes the site's own names answer on the
					// LAN. Pin and architecture match the lan-dns policy manifest
					// exactly, so the declared contract and the running container
					// cannot drift apart. The pin is the klutchell/unbound 1.26.1
					// multi-arch index (linux/amd64, linux/arm64, linux/arm/v7,
					// linux/arm/v6), so the default resolver also runs on a
					// Raspberry Pi. The image is distroless and stateless: the
					// root hints and trust anchor ship in /var/unbound, and the
					// site zone is included from /etc/unbound/custom.conf.d.
					id: "lan-dns", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/klutchell/unbound:1.26.1"
						digest: "sha256:9a3939ca33d6d3b42b81a70391bb8e43f0a08d2bd7a3fdffb43d427493345c36"
					}
					dependsOn: [], networkRefs: ["basement-core"]
					// The image declares no HEALTHCHECK, and a check against an
					// Internet name would make core health depend on reaching
					// the Internet. A site that is healthy while offline must
					// not report otherwise, so this asks the resolver for a name
					// it answers from its built-in local zone. Site names are
					// proven by verify, not by liveness.
					health: {kind: "command", command: ["drill", "@127.0.0.1", "localhost", "A"]}
					resources: {memoryLimit: "256m"}
				},
				_architectureV2LocalKopiaComponent,
				{
					id: "hub", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/nginx:alpine"
						digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
					}
					dependsOn: ["tinyauth"], networkRefs: ["basement-core"]
					health: {kind: "http", path: "/healthz", port: 80}
					resources: {memoryLimit: "256m"}
				},
				_architectureV2StackKitServerComponent & {_networkRef: "basement-core"},
			]
		}
		serviceControls: _basementCoreLiteServiceControls
		renderUnits: [
			{
				id:              "compose", kind:                                         "compose", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core-lite/compose/v1.yaml", version: "1.0.0"
				contractHash:    "sha256:7c06ef8e3e9795850ab66a573b040a8f4645b9ec8223c29e05d75f0bcb9c14e2"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: ["platform/basement-core-lite/compose.yaml"]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreLiteServiceEndpoints
				runtimeListeners: _basementCoreLiteRuntimeListeners
			},
			{
				id:              "opentofu", kind:                                       "opentofu", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core-lite/opentofu/v1.tf", version: "1.0.0"
				contractHash:    "sha256:fec7a53fc00e33ff1f4a84fe794568ba968efee9375d2e7d2b29a6d335831059"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: ["platform/basement-core-lite/main.tf"]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreLiteServiceEndpoints
				runtimeListeners: _basementCoreLiteRuntimeListeners
			},
			{
				id:              "terramate", kind:                                    "terramate", rendererRef: "stackkit"
				templateRef:     "builtin://basement/core-lite/terramate/v1", version: "1.0.0"
				contractHash:    "sha256:d3f70c2e11bb9af0e32bda8222d64c2fb8031940762a29031f9b84cda47f58c0"
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs
				secretInputRefs: _architectureV2CoreComposeRenderInputs.secretInputRefs
				planInputRefs:   _architectureV2CoreComposeRenderInputs.planInputRefs
				inputBindings:   _architectureV2CoreComposeRenderInputs.inputBindings
				outputs: [
					"platform/basement-core-lite/main.tf",
					"platform/basement-core-lite/stack.tm.hcl",
				]
				placement: {scope: "node-local", cardinality: "one-per-node"}
				serviceEndpoints: _basementCoreLiteServiceEndpoints
				runtimeListeners: _basementCoreLiteRuntimeListeners
			},
			_architectureV2LocalKopiaSourceRenderUnit & {_outputRef: "home/backup/kopia-source-policy-lite.json"},
		]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:8771b573e5c7c27010c4cc42325516160fac107bb222a78be69282c9ace5de55"
				unitRefs: ["compose", "source-policy"], artifactRefs: ["basement-core-lite-compose", "local-kopia-backup-source-policy-lite"]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:c2046573b59e6d5aec214e58d44ecff6b0e98c0aad81bd32f7508702e90863ab"
				unitRefs: ["opentofu", "source-policy"], artifactRefs: ["basement-core-lite-opentofu", "local-kopia-backup-source-policy-lite"]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: "sha256:c235e620b92af4c2f37f77fbb4210016ffe37c7a955e6fcb4b0ed88ba55a48d5"
				unitRefs: ["terramate", "source-policy"]
				artifactRefs: [
					"basement-core-lite-terramate-opentofu",
					"basement-core-lite-terramate-stack",
					"local-kopia-backup-source-policy-lite",
				]
				publicInputRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs, secretInputRefs: []
				planInputRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs
			},
		]
		realizationSupport: {
			contractVersion: "1.0.0"
			scope:           "concrete"
			level:           "apply-ready"
			compatibleRendererRefs: ["stackkit"]
			inputs: {contractComplete: true, requiredRefs: _architectureV2CoreComposeRenderInputs.publicInputRefs}
			planInputs: {contractComplete: true, requiredRefs: _architectureV2LocalKopiaSourceRenderUnit.planInputRefs}
			artifacts: {
				requiredRefs: [
					"basement-core-lite-compose",
					"basement-core-lite-opentofu",
					"basement-core-lite-terramate-opentofu",
					"basement-core-lite-terramate-stack",
					"local-kopia-backup-source-policy-lite",
				]
				outputBindings: [
					{
						artifactRef: "basement-core-lite-compose", unitRef: "compose"
						outputRef:   "platform/basement-core-lite/compose.yaml"
					},
					{
						artifactRef: "basement-core-lite-opentofu", unitRef: "opentofu"
						outputRef:   "platform/basement-core-lite/main.tf"
					},
					{
						artifactRef: "basement-core-lite-terramate-opentofu", unitRef: "terramate"
						outputRef:   "platform/basement-core-lite/main.tf"
					},
					{
						artifactRef: "basement-core-lite-terramate-stack", unitRef: "terramate"
						outputRef:   "platform/basement-core-lite/stack.tm.hcl"
					},
					{
						artifactRef: "local-kopia-backup-source-policy-lite", unitRef: "source-policy"
						outputRef:   "home/backup/kopia-source-policy-lite.json"
					},
				]
				contracts: [
					{
						id: "basement-core-lite-compose", kind: "compose", format: "yaml", mode: "0640", required: true
						compatibleTargets: ["compose"], unitRef: "compose"
						outputRef:                               "platform/basement-core-lite/compose.yaml"
					},
					{
						id: "basement-core-lite-opentofu", kind: "opentofu", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["opentofu"], unitRef: "opentofu"
						outputRef:                                "platform/basement-core-lite/main.tf"
					},
					{
						id: "basement-core-lite-terramate-opentofu", kind: "terramate", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["terramate"], unitRef: "terramate"
						outputRef:                                 "platform/basement-core-lite/main.tf"
					},
					{
						id: "basement-core-lite-terramate-stack", kind: "terramate", format: "hcl", mode: "0640", required: true
						compatibleTargets: ["terramate"], unitRef: "terramate"
						outputRef:                                 "platform/basement-core-lite/stack.tm.hcl"
					},
					{
						id: "local-kopia-backup-source-policy-lite", kind: "native-config", format: "json", mode: "0600", required: true
						compatibleTargets: ["compose", "opentofu", "terramate"], unitRef: "source-policy"
						outputRef:                                                        "home/backup/kopia-source-policy-lite.json"
					},
				]
			}
			evidence: requiredRefs: ["basement-core-runtime-evidence"]
		}
		health: [
			{id: "basement-router-http", kind: "http", path: "/ping", port: 8080, expectedStatuses: [200]},
			{id: "pocketid-http", kind: "http", path: "/", port: 1411, expectedStatuses: [200, 302]},
			{id: "tinyauth-http", kind: "http", path: "/", port: 4000, expectedStatuses: [200, 302]},
			{id: "step-ca-tcp", kind: "tcp", port: 9000},
			{id: "local-kopia-runtime-container", kind: "container", scope: "each-node"},
			{id: "basement-hub-http", kind: "http", path: "/healthz", port: 80, expectedStatuses: [200, 301]},
			{id: "stackkit-server-http", kind: "http", path: "/health", port: 8082, expectedStatuses: [200]},
			{id: "stackkit-mcp-route", kind: "http", path: "/api/http/routers/stackkit-mcp@docker", port: 8080, expectedStatuses: [200]},
		]
		evidence: ["basement-core-runtime-evidence"]
	},
	{
		metadata: {
			id:          "stackkits-immich-runtime"
			version:     "1.0.1"
			description: "Immich photo service contract bound to the control-authority site and its personal-data primary."
		}
		role:        "workload"
		providerRef: "stackkits-immich"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ImmichComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "immich-server"
			components: [
				{
					id:    "immich-server", role: "application", lifecycle: "daemon"
					image: _architectureV2ImmichServerImage
					dependsOn: ["immich-machine-learning", "immich-postgres-init", "immich-valkey"]
					networkRefs: ["immich-internal"]
					environment: {
						DB_HOSTNAME:    "immich-postgres", DB_PORT:  "5432", DB_USERNAME:                 "immich", DB_DATABASE_NAME: "immich"
						REDIS_HOSTNAME: "immich-valkey", REDIS_PORT: "6379", IMMICH_MACHINE_LEARNING_URL: "http://immich-machine-learning:3003"
					}
					homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["NODE_EXTRA_CA_CERTS"]}
					pocketIDClient: {
						callbackURLs: ["{{origin}}/auth/login", "{{origin}}/user-settings", "app.immich:///oauth-callback", "https://kombify.io/app/immich-oauth"]
						environment: IMMICH_CONFIG_FILE: "/etc/stackkit/immich.json"
						configuration: {
							target: "/etc/stackkit/immich.json"
							body:   "{\"oauth\":{\"autoLaunch\":true,\"autoRegister\":true,\"buttonText\":\"Continue with Pocket ID\",\"clientId\":\"{{clientId}}\",\"clientSecret\":\"{{clientSecret}}\",\"enabled\":true,\"issuerUrl\":\"{{issuer}}\",\"mobileOverrideEnabled\":true,\"mobileRedirectUri\":\"https://kombify.io/app/immich-oauth\",\"profileSigningAlgorithm\":\"none\",\"roleClaim\":\"immich_role\",\"scope\":\"openid email profile\",\"signingAlgorithm\":\"RS256\",\"tokenEndpointAuthMethod\":\"client_secret_post\"}}"
						}
					}
					secretEnvironment: DB_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PhotosInfrastructure.storageAllocation.allocations if allocation.componentRef == "immich-server" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/api/server/ping", port: 2283}
					resources: {memoryLimit: "3g", memoryReservation: "512m"}
				},
				{
					id:            "immich-machine-learning", role: "machine-learning", lifecycle: "daemon"
					healthFailure: "degraded"
					image: {
						ref:    "ghcr.io/immich-app/immich-machine-learning:v3.3.4"
						digest: "sha256:1ab8674e7cec41009abb3812de62a16cc1917e73d486233a5471b048d26fc14d"
					}
					dependsOn: [], networkRefs: ["immich-internal"], egress: true
					volumes: [for allocation in _architectureV2PhotosInfrastructure.storageAllocation.allocations if allocation.componentRef == "immich-machine-learning" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					// The image's own healthcheck inherits Docker's defaults, which
					// give this model server no start period and mark it unhealthy
					// before it finishes loading. Running the same script as a
					// declared command health gets the generous renderer timings.
					health: {kind: "command", command: ["python3", "healthcheck.py"]}
					resources: {memoryLimit: "3g", memoryReservation: "512m"}
				},
				{
					id: "immich-postgres", role: "database", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0"
						digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"
					}
					dependsOn: [], networkRefs: ["immich-internal"]
					environment: {POSTGRES_USER: "immich", POSTGRES_DB: "immich", POSTGRES_INITDB_ARGS: "--data-checksums"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PhotosInfrastructure.storageAllocation.allocations if allocation.componentRef == "immich-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "immich", "-d", "postgres"]}
					resources: {memoryLimit: "2g", memoryReservation: "256m"}
				},
				{
					id: "immich-postgres-init", role: "database-init", lifecycle: "one-shot"
					image: {
						ref:    "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0"
						digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"
					}
					dependsOn: ["immich-postgres"], networkRefs: ["immich-internal"]
					command: ["sh", "-c", "until pg_isready -h immich-postgres -U immich -d postgres; do sleep 1; done; psql -h immich-postgres -U immich -d postgres -tAc \"SELECT 1 FROM pg_database WHERE datname = 'immich'\" | grep -q 1 || createdb -h immich-postgres -U immich immich"]
					environment: {PGUSER: "immich"}
					secretEnvironment: PGPASSWORD: "database-password"
					health: {kind: "completion"}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "immich-valkey", role: "cache", lifecycle: "daemon"
					image: {
						ref:    "docker.io/valkey/valkey:9"
						digest: "sha256:3b55fbaa0cd93cf0d9d961f405e4dfcc70efe325e2d84da207a0a8e6d8fde4f9"
					}
					dependsOn: [], networkRefs: ["immich-internal"]
					command: ["valkey-server"]
					health: {kind: "command", command: ["redis-cli", "ping"]}
					resources: {memoryLimit: "512m", memoryReservation: "64m"}
				},
			]
		}
		renderUnits: [{
			id:          "immich-server"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/immich/bundle/v2.json"
			version:      "3.3.0"
			contractHash: "sha256:18d3cc6d4e6b8575a0a11e84e6d07c1551ad504b41a9186e1e762ef9a94ebf99"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["database-password"]
			outputs: ["workloads/immich/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "photos"
				upstreamProtocol: "http"
				targetPort:       2283
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "immich-http"
				data: {
					bindingRef:      _architectureV2PhotosInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2PhotosInfrastructure.dataBinding.classes
					locality:        _architectureV2PhotosInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ImmichTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:383c8a53811d3c7abb2049a188af77152367ea56b7c47716dc9a7144b7cda99e"
				unitRefs: ["immich-server"], artifactRefs: ["immich-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:c8cafbfb8ada7743566432b94ad908dfaef53b62db343f80e38fad5c34ab9d33"
				unitRefs: ["immich-server"], artifactRefs: ["immich-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["immich-server", "terramate-stack"], artifactRefs: ["immich-workload-bundle", _architectureV2ImmichTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ImmichSupport
		health: [{
			id:             "immich-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/server/ping"
			port:           2283
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["SK-S1", "SK-S2", "SK-S4", "immich-selected-paas-runtime-contract"]
		rilActionPrimitives: [{
			id:      "inspect-immich-runtime-health", version: "1.0.0", title:     "Inspect governed Immich runtime health", category: "verify"
			support: "contract-only", mutation:                false, destructive: false, risk:                                        "read-only"
			owner: {authority: "stackkits", operationClass: "immich-health-readback"}
			extensionAuthority: {
				kind: "module", moduleRef: "stackkits-immich-runtime", providerRef: "stackkits-immich"
			}
			approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "owner-step-up", receiptRequired: true}
			grant: {required: true, audience: "stackkits", scopes: ["stackkit-immich-health-read"], connectorBindingRequired: true}
			target: {scope: "module-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
			inputs: []
			verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["readback"]}
			recovery: {kind: "none", requiredOnFailure: false}
		}]
	},
	{
		metadata: {
			id:          "stackkits-immich-lite-runtime"
			version:     "1.0.0"
			description: "Immich photo service without machine-learning, bound to the control-authority site and its personal-data primary."
		}
		role:        "workload"
		providerRef: "stackkits-immich-lite"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ImmichLiteComputeProfiles
		defaultComputeProfile: "low"
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             _architectureV2ImmichServerImage
			entryComponentRef: "immich-server"
			components: [
				{
					id:    "immich-server", role: "application", lifecycle: "daemon"
					image: _architectureV2ImmichServerImage
					dependsOn: ["immich-postgres-init", "immich-valkey"]
					networkRefs: ["immich-internal"]
					environment: {
						DB_HOSTNAME:                     "immich-postgres", DB_PORT:  "5432", DB_USERNAME: "immich", DB_DATABASE_NAME: "immich"
						REDIS_HOSTNAME:                  "immich-valkey", REDIS_PORT: "6379"
						IMMICH_MACHINE_LEARNING_ENABLED: "false"
					}
					homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["NODE_EXTRA_CA_CERTS"]}
					pocketIDClient: {
						callbackURLs: ["{{origin}}/auth/login", "{{origin}}/user-settings", "app.immich:///oauth-callback", "https://kombify.io/app/immich-oauth"]
						environment: IMMICH_CONFIG_FILE: "/etc/stackkit/immich.json"
						configuration: {
							target: "/etc/stackkit/immich.json"
							body:   "{\"oauth\":{\"autoLaunch\":true,\"autoRegister\":true,\"buttonText\":\"Continue with Pocket ID\",\"clientId\":\"{{clientId}}\",\"clientSecret\":\"{{clientSecret}}\",\"enabled\":true,\"issuerUrl\":\"{{issuer}}\",\"mobileOverrideEnabled\":true,\"mobileRedirectUri\":\"https://kombify.io/app/immich-oauth\",\"profileSigningAlgorithm\":\"none\",\"roleClaim\":\"immich_role\",\"scope\":\"openid email profile\",\"signingAlgorithm\":\"RS256\",\"tokenEndpointAuthMethod\":\"client_secret_post\"}}"
						}
					}
					secretEnvironment: DB_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PhotosLiteInfrastructure.storageAllocation.allocations if allocation.componentRef == "immich-server" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/api/server/ping", port: 2283}
					resources: {memoryLimit: "3g", memoryReservation: "512m"}
				},
				{
					id: "immich-postgres", role: "database", lifecycle: "daemon"
					image: {
						ref:    "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0"
						digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"
					}
					dependsOn: [], networkRefs: ["immich-internal"]
					environment: {POSTGRES_USER: "immich", POSTGRES_DB: "immich", POSTGRES_INITDB_ARGS: "--data-checksums"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PhotosLiteInfrastructure.storageAllocation.allocations if allocation.componentRef == "immich-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "immich", "-d", "postgres"]}
					resources: {memoryLimit: "2g", memoryReservation: "256m"}
				},
				{
					id: "immich-postgres-init", role: "database-init", lifecycle: "one-shot"
					image: {
						ref:    "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0"
						digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"
					}
					dependsOn: ["immich-postgres"], networkRefs: ["immich-internal"]
					command: ["sh", "-c", "until pg_isready -h immich-postgres -U immich -d postgres; do sleep 1; done; psql -h immich-postgres -U immich -d postgres -tAc \"SELECT 1 FROM pg_database WHERE datname = 'immich'\" | grep -q 1 || createdb -h immich-postgres -U immich immich"]
					environment: {PGUSER: "immich"}
					secretEnvironment: PGPASSWORD: "database-password"
					health: {kind: "completion"}
					resources: {memoryLimit: "256m"}
				},
				{
					id: "immich-valkey", role: "cache", lifecycle: "daemon"
					image: {
						ref:    "docker.io/valkey/valkey:9"
						digest: "sha256:3b55fbaa0cd93cf0d9d961f405e4dfcc70efe325e2d84da207a0a8e6d8fde4f9"
					}
					dependsOn: [], networkRefs: ["immich-internal"]
					command: ["valkey-server"]
					health: {kind: "command", command: ["redis-cli", "ping"]}
					resources: {memoryLimit: "512m", memoryReservation: "64m"}
				},
			]
		}
		renderUnits: [{
			id:          "immich-server"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/immich-lite/bundle/v2.json"
			version:      "3.3.0"
			contractHash: "sha256:ccbc6de993362c7f5ac1dc96d1572982fa9ddbb0a3ab2cf3a68064ac93b16ade"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["database-password"]
			outputs: ["workloads/immich-lite/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "photos"
				upstreamProtocol: "http"
				targetPort:       2283
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "immich-http"
				data: {
					bindingRef:      _architectureV2PhotosLiteInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2PhotosLiteInfrastructure.dataBinding.classes
					locality:        _architectureV2PhotosLiteInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ImmichLiteTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:ccbc6de993362c7f5ac1dc96d1572982fa9ddbb0a3ab2cf3a68064ac93b16ade"
				unitRefs: ["immich-server"], artifactRefs: ["immich-lite-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:ccbc6de993362c7f5ac1dc96d1572982fa9ddbb0a3ab2cf3a68064ac93b16ade"
				unitRefs: ["immich-server"], artifactRefs: ["immich-lite-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["immich-server", "terramate-stack"], artifactRefs: ["immich-lite-workload-bundle", _architectureV2ImmichLiteTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ImmichLiteSupport
		health: [{
			id:             "immich-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/server/ping"
			port:           2283
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["SK-S1", "SK-S2", "SK-S4", "immich-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-ente-photos-runtime"
			version:     "1.0.0"
			description: "End-to-end encrypted Ente Photos with Museum API, Web (Photos & Accounts), PostgreSQL, same-host S3 object storage, and multi-endpoint TLS gateway."
		}
		role:        "workload"
		providerRef: "stackkits-ente-photos"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2EntePhotosComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             _architectureV2EnteGatewayImage
			entryComponentRef: "ente-gateway"
			components: [
				{
					id:    "ente-gateway", role: "application", lifecycle: "daemon"
					image: _architectureV2EnteGatewayImage
					dependsOn: ["ente-web", "ente-museum", "ente-s3"]
					networkRefs: ["ente-internal"]
					volumes: [for allocation in _architectureV2PhotosEnteInfrastructure.storageAllocation.allocations if allocation.componentRef == "ente-gateway" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/stackkit-healthz", port: 8080}
					resources: {memoryLimit: "128m", memoryReservation: "16m"}
				},
				{
					id:    "ente-web", role: "application", lifecycle: "daemon"
					image: _architectureV2EnteWebImage
					dependsOn: ["ente-museum"]
					networkRefs: ["ente-internal"]
					health: {kind: "http", path: "/", port: 3000}
					resources: {memoryLimit: "384m", memoryReservation: "64m"}
				},
				{
					id:     "ente-museum", role: "application", lifecycle: "daemon"
					image:  _architectureV2EnteMuseumImage
					egress: true
					dependsOn: ["ente-postgres", "ente-s3"]
					networkRefs: ["ente-internal"]
					entrypoint: ["/bin/sh", "-ec"]
					command: [
						"export ENTE_DB_PASSWORD=\"$(cat \"$STACKKIT_DB_PASSWORD_FILE\")\"; export ENTE_KEY_ENCRYPTION=\"$(cat \"$STACKKIT_ENCRYPTION_KEY_FILE\")\"; export ENTE_KEY_HASH=\"$(cat \"$STACKKIT_HASH_KEY_FILE\")\"; export ENTE_JWT_SECRET=\"$(cat \"$STACKKIT_JWT_SECRET_FILE\")\"; export ENTE_S3_B2_EU_CEN_KEY=\"$(cat \"$STACKKIT_S3_ACCESS_KEY_FILE\")\"; export ENTE_S3_B2_EU_CEN_SECRET=\"$(cat \"$STACKKIT_S3_SECRET_KEY_FILE\")\"; exec ./museum",
					]
					environment: {
						ENTE_DB_HOST:                       "ente-postgres"
						ENTE_DB_PORT:                       "5432"
						ENTE_DB_NAME:                       "ente_db"
						ENTE_DB_USER:                       "pguser"
						ENTE_DB_SSLMODE:                    "disable"
						ENTE_INTERNAL_DISABLE_REGISTRATION: "false"
						ENTE_S3_ARE_LOCAL_BUCKETS:          "false"
						ENTE_S3_USE_PATH_STYLE_URLS:        "true"
						ENTE_S3_B2_EU_CEN_REGION:           "eu-central-1"
						ENTE_S3_B2_EU_CEN_BUCKET:           "ente-photos"
					}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "encryption-key", target: "/run/secrets/encryption-key", pathEnvironment: "STACKKIT_ENCRYPTION_KEY_FILE", uid: 0, gid: 0},
						{slot: "hash-key", target: "/run/secrets/hash-key", pathEnvironment: "STACKKIT_HASH_KEY_FILE", uid: 0, gid: 0},
						{slot: "jwt-secret", target: "/run/secrets/jwt-secret", pathEnvironment: "STACKKIT_JWT_SECRET_FILE", uid: 0, gid: 0},
						{slot: "s3-access-key", target: "/run/secrets/s3-access-key", pathEnvironment: "STACKKIT_S3_ACCESS_KEY_FILE", uid: 0, gid: 0},
						{slot: "s3-secret-key", target: "/run/secrets/s3-secret-key", pathEnvironment: "STACKKIT_S3_SECRET_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [for allocation in _architectureV2PhotosEnteInfrastructure.storageAllocation.allocations if allocation.componentRef == "ente-museum" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/ping", port: 8080}
					resources: {memoryLimit: "768m", memoryReservation: "128m"}
				},
				{
					id:    "ente-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2EntePostgresImage
					dependsOn: []
					networkRefs: ["ente-internal"]
					environment: {POSTGRES_USER: "pguser", POSTGRES_DB: "ente_db"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PhotosEnteInfrastructure.storageAllocation.allocations if allocation.componentRef == "ente-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "pguser", "-d", "ente_db"]}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
				{
					id:    "ente-s3", role: "application", lifecycle: "daemon"
					image: _architectureV2EnteS3Image
					dependsOn: []
					networkRefs: ["ente-internal"]
					entrypoint: ["/bin/sh", "-ec"]
					command: [
						"mkdir -p /data/s3/ente-photos; export ROOT_ACCESS_KEY=\"$(cat \"$STACKKIT_S3_ACCESS_KEY_FILE\")\"; export ROOT_SECRET_KEY=\"$(cat \"$STACKKIT_S3_SECRET_KEY_FILE\")\"; exec /app/versitygw --port :7070 --region eu-central-1 posix /data/s3",
					]
					secretFiles: [
						{slot: "s3-access-key", target: "/run/secrets/s3-access-key", pathEnvironment: "STACKKIT_S3_ACCESS_KEY_FILE", uid: 0, gid: 0},
						{slot: "s3-secret-key", target: "/run/secrets/s3-secret-key", pathEnvironment: "STACKKIT_S3_SECRET_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [for allocation in _architectureV2PhotosEnteInfrastructure.storageAllocation.allocations if allocation.componentRef == "ente-s3" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["sh", "-c", "nc -z 127.0.0.1 7070"]}
					resources: {memoryLimit: "256m", memoryReservation: "64m"}
				},
			]
		}
		renderUnits: [{
			id:          "ente-gateway"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/ente-photos/bundle/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:b3179ff5a453e5514018775927d8fffa75f9396900ff78a47caa365476fc7795"
			publicInputRefs: ["delivery-route", "disable-registration"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"]
			outputs: ["workloads/ente-photos/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "photos"
				upstreamProtocol:  "http"
				targetPort:        8080
				requiredPrivilege: "user"
				ingressAuth:       "native"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "ente-photos-http"
				data: {
					bindingRef:      _architectureV2PhotosEnteInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2PhotosEnteInfrastructure.dataBinding.classes
					locality:        _architectureV2PhotosEnteInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2EntePhotosTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:b3179ff5a453e5514018775927d8fffa75f9396900ff78a47caa365476fc7795"
				unitRefs: ["ente-gateway"], artifactRefs: ["ente-photos-workload-bundle"]
				publicInputRefs: ["delivery-route", "disable-registration"], secretInputRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b3179ff5a453e5514018775927d8fffa75f9396900ff78a47caa365476fc7795"
				unitRefs: ["ente-gateway"], artifactRefs: ["ente-photos-workload-bundle"]
				publicInputRefs: ["delivery-route", "disable-registration"], secretInputRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["ente-gateway", "terramate-stack"], artifactRefs: ["ente-photos-workload-bundle", _architectureV2EntePhotosTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "disable-registration"], secretInputRefs: ["database-password", "encryption-key", "hash-key", "jwt-secret", "s3-access-key", "s3-secret-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2EntePhotosSupport
		health: [{
			id:             "ente-photos-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/stackkit-healthz"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["ente-photos-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-nextcloud-runtime"
			version:     "1.0.0"
			description: "Nextcloud Server with upstream PostgreSQL and Valkey on one owner-selected node."
		}
		role:        "workload"
		providerRef: "stackkits-nextcloud"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2NextcloudComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             components[0].image
			entryComponentRef: "nextcloud"
			components: [
				{
					id: "nextcloud", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/nextcloud:35.0.3-apache"
						digest: "sha256:8b59ac6b521409e84ae084429f1cc9e4b381aa39d836ac38f7a03e9fb913fd9f"
					}
					// The upstream busybox crontab runs cron.php as www-data every five minutes.
					entrypoint: ["/bin/sh", "-ec", "if test -s /etc/stackkit/ca-bundle.pem; then echo curl.cainfo=/etc/stackkit/ca-bundle.pem > /usr/local/etc/php/conf.d/zz-stackkit.ini || exit 1; fi; busybox crond -L /dev/stdout && exec /entrypoint.sh apache2-foreground"]
					dependsOn: ["nextcloud-postgres", "nextcloud-valkey"]
					networkRefs: ["nextcloud-internal"]
					environment: {
						POSTGRES_HOST:        "nextcloud-postgres"
						POSTGRES_DB:          "nextcloud"
						POSTGRES_USER:        "nextcloud"
						REDIS_HOST:           "nextcloud-valkey"
						NEXTCLOUD_ADMIN_USER: "owner"
						OVERWRITEPROTOCOL:    "https"
						TRUSTED_PROXIES:      "10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"
					}
					secretEnvironment: {
						POSTGRES_PASSWORD:        "database-password"
						NEXTCLOUD_ADMIN_PASSWORD: "owner-password"
					}
					homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE", "CURL_CA_BUNDLE"]}
					pocketIDClient: {
						callbackURLs: ["{{origin}}/apps/oidc_login/oidc", "{{origin}}/index.php/apps/oidc_login/oidc"]
						environment: {
							OVERWRITECLIURL: "{{origin}}"
						}
					}
					companionEnvironment: [{
						workloadRef:    "files-office"
						alternativeRef: "euro-office"
						environment: {}
					}]
					volumes: [for allocation in _architectureV2FilesNextcloudInfrastructure.storageAllocation.allocations if allocation.componentRef == "nextcloud" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/status.php", port: 80}
					resources: {memoryLimit: "3g", memoryReservation: "512m"}
				},
				{
					id:    "nextcloud-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2PaperlessPostgresImage
					dependsOn: [], networkRefs: ["nextcloud-internal"]
					environment: {POSTGRES_DB: "nextcloud", POSTGRES_USER: "nextcloud"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2FilesNextcloudInfrastructure.storageAllocation.allocations if allocation.componentRef == "nextcloud-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-h", "127.0.0.1", "-U", "nextcloud", "-d", "nextcloud"]}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
				{
					id:    "nextcloud-valkey", role: "cache", lifecycle: "daemon"
					image: _architectureV2PaperlessValkeyImage
					dependsOn: [], networkRefs: ["nextcloud-internal"]
					command: ["valkey-server"]
					volumes: [for allocation in _architectureV2FilesNextcloudInfrastructure.storageAllocation.allocations if allocation.componentRef == "nextcloud-valkey" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["valkey-cli", "ping"]}
					resources: {memoryLimit: "256m", memoryReservation: "64m"}
				},
			]
		}
		renderUnits: [{
			id: "nextcloud", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/nextcloud/bundle/v2.json", version: "2.0.0"
			contractHash: "sha256:1a7d204cb33fd3b338bcd4956485352b840fb97372b1d8f1a205df57deb7028d"
			publicInputRefs: ["delivery-route", "companions"]
			inputBindings: [
				{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null},
				{targetRef: "companions", sourceRef: "workloads.companions", valueType: "workload-companion-list-v1", cardinality: "list", required: false, defaultValue: []},
			]
			secretInputRefs: ["database-password", "owner-password"]
			outputs: ["workloads/nextcloud/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: [{
				serviceRef:        "files", upstreamProtocol: "http", targetPort: 80
				requiredPrivilege: "user", ingressAuth:       "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "nextcloud-http"
				data: {bindingRef: _architectureV2FilesNextcloudInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2FilesNextcloudInfrastructure.dataBinding.classes, locality: _architectureV2FilesNextcloudInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2NextcloudTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["nextcloud"], artifactRefs: ["nextcloud-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["database-password", "owner-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["nextcloud"], artifactRefs: ["nextcloud-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["database-password", "owner-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["nextcloud", "terramate-stack"], artifactRefs: ["nextcloud-workload-bundle", _architectureV2NextcloudTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["database-password", "owner-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2NextcloudSupport
		health: [{
			id:             "nextcloud-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/status.php"
			port:           80
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["nextcloud-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-cloudreve-runtime"
			version:     "1.0.0"
			description: "Cloudreve file service contract bound to one selected site and its personal-data primary."
		}
		role:        "workload"
		providerRef: "stackkits-cloudreve"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2CloudreveComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "cloudreve"
			components: [{
				id: "cloudreve", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/cloudreve/cloudreve:4.18.0"
					digest: "sha256:f7a464100bf6325e9ba58cb2b0ee60f9a24c58fc2eb90647720bc4b8f3cddd9a"
				}
				dependsOn: []
				networkRefs: ["cloudreve-internal"]
				volumes: [for allocation in _architectureV2FilesInfrastructure.storageAllocation.allocations if allocation.componentRef == "cloudreve" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/", port: 5212}
				resources: {memoryLimit: "1g", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "cloudreve"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/cloudreve/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:c7565fd38e01c503125d879f2b5e981955071a3d6d51a00ff8355abf47e1f364"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/cloudreve/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "files"
				upstreamProtocol: "http"
				targetPort:       5212
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "cloudreve-http"
				data: {
					bindingRef:      _architectureV2FilesInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2FilesInfrastructure.dataBinding.classes
					locality:        _architectureV2FilesInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2CloudreveTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:351ef1abec597588906c6abedfeb95c85fe8fed5be63937c16a0c178c1210130"
				unitRefs: ["cloudreve"], artifactRefs: ["cloudreve-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:58609d10adde5f149301184cd8f24c375da1f8eadd6f2ce8e83c58c3dca34520"
				unitRefs: ["cloudreve"], artifactRefs: ["cloudreve-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["cloudreve", "terramate-stack"], artifactRefs: ["cloudreve-workload-bundle", _architectureV2CloudreveTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2CloudreveSupport
		health: [{
			id:             "cloudreve-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/"
			port:           5212
			timeoutSeconds: 10
			expectedStatuses: [200, 302]
		}]
		evidence: ["cloudreve-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-opencloud-runtime"
			version:     "1.0.0"
			description: "Opencloud file service contract bound to one selected site and its personal-data primary."
		}
		role:        "workload"
		providerRef: "stackkits-opencloud"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2OpencloudComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "opencloud"
			components: [{
				id: "opencloud", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/opencloudeu/opencloud-rolling:8.1.0"
					digest: "sha256:8fc64ca861739cc62095cd558814f2eba6a90acf5998d884e439b33a47875da8"
				}
				dependsOn: []
				environment: {OC_CONFIG_DIR: "/etc/opencloud", OC_BASE_DATA_PATH: "/var/lib/opencloud", OC_INSECURE: "false", PROXY_TLS: "false", IDM_CREATE_DEMO_USERS: "false", PROXY_ENABLE_BASIC_AUTH: "false"}
				secretEnvironment: {IDM_ADMIN_PASSWORD: "owner-password"}
				networkRefs: ["opencloud-internal"]
				volumes: [for allocation in _architectureV2OpencloudInfrastructure.storageAllocation.allocations if allocation.componentRef == "opencloud" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/", port: 9200}
				resources: {memoryLimit: "2g", memoryReservation: "1g", cpus: 1}
			}]
		}
		renderUnits: [{
			id:          "opencloud"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/opencloud/bundle/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:227eb55d828a386f85a5b331f9df49b6c3c170ba776caa92c97f1e4b67d750a0"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["owner-password"]
			outputs: ["workloads/opencloud/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "files"
				upstreamProtocol:  "http"
				targetPort:        9200
				ingressAuth:       "forward-auth"
				requiredPrivilege: "user"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "opencloud-http"
				data: {
					bindingRef:      _architectureV2OpencloudInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2OpencloudInfrastructure.dataBinding.classes
					locality:        _architectureV2OpencloudInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2OpencloudTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:351ef1abec597588906c6abedfeb95c85fe8fed5be63937c16a0c178c1210130"
				unitRefs: ["opencloud"], artifactRefs: ["opencloud-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:58609d10adde5f149301184cd8f24c375da1f8eadd6f2ce8e83c58c3dca34520"
				unitRefs: ["opencloud"], artifactRefs: ["opencloud-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["opencloud", "terramate-stack"], artifactRefs: ["opencloud-workload-bundle", _architectureV2OpencloudTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2OpencloudSupport
		health: [{
			id:             "opencloud-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/"
			port:           9200
			timeoutSeconds: 10
			expectedStatuses: [200, 302]
		}]
		evidence: ["opencloud-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-passbolt-runtime"
			version:     "1.0.0"
			description: "Passbolt Community Edition with MariaDB on one owner-selected node. Server keys and encrypted secrets stay on that node."
		}
		role:        "workload"
		providerRef: "stackkits-passbolt"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2PassboltComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             components[0].image
			entryComponentRef: "passbolt"
			components: [
				{
					id: "passbolt", role: "application", lifecycle: "daemon"
					image: {
						ref:    "docker.io/passbolt/passbolt:5.16.0-1-ce-non-root"
						digest: "sha256:1f6aba5b18199809de9aaec17ba1525b88ac75be9390c5fc343b88a9b18f525d"
					}
					dependsOn: ["passbolt-mariadb"]
					// Upstream waits for MariaDB before its install and migrations run.
					command: ["/usr/bin/wait-for.sh", "-t", "0", "passbolt-mariadb:3306", "--", "/docker-entrypoint.sh"]
					networkRefs: ["passbolt-internal"]
					environment: {
						DATASOURCES_DEFAULT_HOST:                   "passbolt-mariadb"
						DATASOURCES_DEFAULT_USERNAME:               "passbolt"
						DATASOURCES_DEFAULT_DATABASE:               "passbolt"
						PASSBOLT_SSL_FORCE:                         "false"
						PASSBOLT_PLUGINS_SELF_REGISTRATION_ENABLED: "false"
					}
					secretEnvironment: DATASOURCES_DEFAULT_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2VaultPassboltInfrastructure.storageAllocation.allocations if allocation.componentRef == "passbolt" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/healthcheck/status.json", port: 8080}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
				{
					id: "passbolt-mariadb", role: "database", lifecycle: "daemon"
					image: {
						ref:    "docker.io/library/mariadb:11.8.9"
						digest: "sha256:79d59758afc91b89b120b0a8904d637f5a3b3e1c4900f29b740d6d46c72fef68"
					}
					dependsOn: [], networkRefs: ["passbolt-internal"]
					environment: {MARIADB_DATABASE: "passbolt", MARIADB_USER: "passbolt"}
					secretEnvironment: {MARIADB_PASSWORD: "database-password", MARIADB_ROOT_PASSWORD: "database-root-password"}
					volumes: [for allocation in _architectureV2VaultPassboltInfrastructure.storageAllocation.allocations if allocation.componentRef == "passbolt-mariadb" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["healthcheck.sh", "--connect", "--innodb_initialized"]}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
			]
		}
		renderUnits: [{
			id: "passbolt", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/passbolt/bundle/v2.json", version: "2.0.0"
			contractHash: "sha256:74402979766ba491481d6916fde07f10df59c9e055b49ed731d6956597b99b4c"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["database-password", "database-root-password"]
			outputs: ["workloads/passbolt/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: [{
				serviceRef:        "vault", upstreamProtocol: "http", targetPort: 8080
				requiredPrivilege: "user", ingressAuth:       "forward-auth", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "passbolt-http"
				data: {bindingRef: _architectureV2VaultPassboltInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2VaultPassboltInfrastructure.dataBinding.classes, locality: _architectureV2VaultPassboltInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2PassboltTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["passbolt"], artifactRefs: ["passbolt-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "database-root-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["passbolt"], artifactRefs: ["passbolt-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "database-root-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["passbolt", "terramate-stack"], artifactRefs: ["passbolt-workload-bundle", _architectureV2PassboltTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "database-root-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2PassboltSupport
		health: [{
			id:             "passbolt-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthcheck/status.json"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["passbolt-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-vaultwarden-runtime"
			version:     "1.0.0"
			description: "Vaultwarden password-vault contract bound to one selected site and its secret-data primary."
		}
		role:        "workload"
		providerRef: "stackkits-vaultwarden"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2VaultwardenComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "vaultwarden"
			components: [{
				id: "vaultwarden", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/dani-garcia/vaultwarden:1.37.2"
					digest: "sha256:094b5689ed81549bd293418395c7cf495ae9d960fc2d4928cef2083ef913d912"
				}
				// Further tested upstream release (multi-arch index digest, amd64
				// and arm64) one installation can move to with a retained-data
				// rollback: `stackkit use-cases upgrade vault --to 1.37.5`.
				releases: [{image: {
					ref:    "ghcr.io/dani-garcia/vaultwarden:1.37.5"
					digest: "sha256:4fe17f415f90087377d37c755e0ea3cf189dcc6794e49cdd2a9adbb4937d9e1f"
				}}]
				dependsOn: []
				networkRefs: ["vaultwarden-internal"]
				environment: SIGNUPS_ALLOWED: "false"
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE"]}
				pocketIDClient: {
					callbackURLs: ["{{origin}}/identity/connect/oidc-signin"]
					environment: {
						DOMAIN:                  "{{origin}}"
						SSO_ENABLED:             "true", SSO_ONLY:                             "false", SSO_PKCE:                 "true"
						SSO_CLIENT_ID:           "{{clientId}}", SSO_CLIENT_SECRET:            "{{clientSecret}}", SSO_AUTHORITY: "{{issuer}}"
						SSO_SCOPES:              "email profile", SSO_AUTH_ONLY_NOT_SESSION:   "true"
						SSO_SIGNUPS_MATCH_EMAIL: "true", SSO_ALLOW_UNKNOWN_EMAIL_VERIFICATION: "false"
					}
				}
				secretEnvironment: ADMIN_TOKEN: "admin-token"
				volumes: [for allocation in _architectureV2VaultInfrastructure.storageAllocation.allocations if allocation.componentRef == "vaultwarden" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/alive", port: 80}
				resources: {memoryLimit: "512m", memoryReservation: "64m"}
			}]
		}
		renderUnits: [{
			id:          "vaultwarden"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/vaultwarden/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:44226a82f065830cdc96c5d73667432429b8ba8f65ff0d71e692e32cc8b40cee"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["admin-token"]
			outputs: ["workloads/vaultwarden/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "vault"
				upstreamProtocol:  "http"
				targetPort:        80
				requiredPrivilege: "vault"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "vaultwarden-http"
				data: {
					bindingRef:      _architectureV2VaultInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2VaultInfrastructure.dataBinding.classes
					locality:        _architectureV2VaultInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2VaultwardenTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["vaultwarden"], artifactRefs: ["vaultwarden-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["admin-token"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["vaultwarden"], artifactRefs: ["vaultwarden-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["admin-token"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["vaultwarden", "terramate-stack"], artifactRefs: ["vaultwarden-workload-bundle", _architectureV2VaultwardenTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["admin-token"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2VaultwardenSupport
		health: [{
			id:             "vaultwarden-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/alive"
			port:           80
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["vaultwarden-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-private-ai-runtime"
			version:     "1.0.0"
			description: "Private AI chat and CPU inference on one selected node with persistent models and owner data."
		}
		role:        "workload"
		providerRef: "stackkits-private-ai"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2PrivateAIComputeProfiles
		defaultComputeProfile: "standard"
		acceleratorProfiles:   _architectureV2PrivateAIAcceleratorProfiles
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             _architectureV2PrivateAIImage
			entryComponentRef: "open-webui"
			components: [{
				id:    "open-webui", role: "application", lifecycle: "daemon"
				image: _architectureV2PrivateAIImage
				dependsOn: ["ollama"]
				networkRefs: ["private-ai-internal"]
				environment: {OFFLINE_MODE: "true", HF_HUB_OFFLINE: "1", OLLAMA_BASE_URL: "http://ollama:11434", ENABLE_SIGNUP: "false", ENABLE_PERSISTENT_CONFIG: "false", ENABLE_OPENAI_API: "false", RAG_EMBEDDING_MODEL_AUTO_UPDATE: "false", WHISPER_MODEL_AUTO_UPDATE: "false"}
				ownerEnvironment: {WEBUI_ADMIN_EMAIL: "email"}
				secretEnvironment: {WEBUI_ADMIN_PASSWORD: "owner-password", WEBUI_SECRET_KEY: "session-key"}
				// Wiring to the Private AI add-ons: each entry renders only while
				// its add-on is selected on this node (workloads.companions).
				// Variable names follow Open WebUI v0.11.3 backend/open_webui/config.py.
				companionEnvironment: [
					{workloadRef: "ai-documents", alternativeRef: "docling", environment: {CONTENT_EXTRACTION_ENGINE: "docling", DOCLING_SERVER_URL: "http://docling:5001"}},
					{workloadRef: "ai-documents", alternativeRef: "tika", environment: {CONTENT_EXTRACTION_ENGINE: "tika", TIKA_SERVER_URL: "http://tika:9998", TIKA_SERVER_VERSION: "4"}},
					{workloadRef: "ai-search", alternativeRef: "searxng", environment: {ENABLE_WEB_SEARCH: "true", WEB_SEARCH_ENGINE: "searxng", SEARXNG_QUERY_URL: "http://searxng:8080/search"}},
					// The assistant talks to Ollama itself; Open WebUI gets no variable.
					{workloadRef: "ai-assistant", alternativeRef: "hermes", environment: {}},
					// Image generation through ComfyUI with the FLUX.1 schnell preset
					// (stackkit setup ai-image-video); the workflow is ComfyUI API format.
					{workloadRef: "ai-image-video", alternativeRef: "comfyui", environment: {
						ENABLE_IMAGE_GENERATION: "true"
						IMAGE_GENERATION_ENGINE: "comfyui"
						COMFYUI_BASE_URL:        "http://comfyui:8188"
						IMAGE_GENERATION_MODEL:  "flux1-schnell-fp8.safetensors"
						IMAGE_SIZE:              "1024x1024"
						IMAGE_STEPS:             "4"
						COMFYUI_WORKFLOW:        #"{"3":{"class_type":"KSampler","inputs":{"cfg":1,"denoise":1,"latent_image":["5",0],"model":["4",0],"negative":["7",0],"positive":["6",0],"sampler_name":"euler","scheduler":"simple","seed":0,"steps":4}},"4":{"class_type":"CheckpointLoaderSimple","inputs":{"ckpt_name":"flux1-schnell-fp8.safetensors"}},"5":{"class_type":"EmptySD3LatentImage","inputs":{"batch_size":1,"height":1024,"width":1024}},"6":{"class_type":"CLIPTextEncode","inputs":{"clip":["4",1],"text":""}},"7":{"class_type":"CLIPTextEncode","inputs":{"clip":["4",1],"text":""}},"8":{"class_type":"VAEDecode","inputs":{"samples":["3",0],"vae":["4",2]}},"9":{"class_type":"SaveImage","inputs":{"filename_prefix":"open-webui/image","images":["8",0]}}}"#
						COMFYUI_WORKFLOW_NODES:  #"[{"type":"model","key":"ckpt_name","node_ids":["4"]},{"type":"prompt","key":"text","node_ids":["6"]},{"type":"width","key":"width","node_ids":["5"]},{"type":"height","key":"height","node_ids":["5"]},{"type":"n","key":"batch_size","node_ids":["5"]},{"type":"steps","key":"steps","node_ids":["3"]},{"type":"seed","key":"seed","node_ids":["3"]}]"#
					}},
					// The agent harness joins the private AI network to reach
					// Ollama; Open WebUI needs nothing from it.
					{workloadRef: "ai-harness", alternativeRef: "openhands", environment: {}},
					// The control plane reaches Hermes and Ollama on this network
					// itself; the chat module needs nothing from it.
					{workloadRef: "ai-control-plane", alternativeRef: "paperclip", environment: {}},
					// The model router reaches Ollama on this network for the
					// owner's apps and devices; the chat module needs nothing from it.
					{workloadRef: "ai-gateway", alternativeRef: "litellm", environment: {}},
					// Knowledge vectors in Qdrant, embedded with bge-m3 on the node's
					// Ollama (Open WebUI v0.11.3 config.py VECTOR_DB, QDRANT_URI,
					// RAG_EMBEDDING_ENGINE, RAG_EMBEDDING_MODEL). The API key is the
					// ai-vectors workload's api-key custody secret, bound below
					// through companionSecretEnvironment.
					{workloadRef: "ai-vectors", alternativeRef: "qdrant", environment: {
						VECTOR_DB:            "qdrant"
						QDRANT_URI:           "http://qdrant:6333"
						RAG_EMBEDDING_ENGINE: "ollama"
						RAG_EMBEDDING_MODEL:  "bge-m3"
					}},
					// Speech through SpeechKit's OpenAI-compatible audio routes (Open
					// WebUI v0.11.3 sends model and language for STT; model, input and
					// voice for TTS). The bearer token (AUDIO_*_OPENAI_API_KEY) is the
					// ai-speech workload's server-token custody secret, bound below
					// through companionSecretEnvironment.
					{workloadRef: "ai-speech", alternativeRef: "speechkit", environment: {
						AUDIO_STT_ENGINE:              "openai"
						AUDIO_STT_OPENAI_API_BASE_URL: "http://speechkit:18080/v1"
						AUDIO_STT_MODEL:               "whisper-1"
						AUDIO_TTS_ENGINE:              "openai"
						AUDIO_TTS_OPENAI_API_BASE_URL: "http://speechkit:18080/v1"
						AUDIO_TTS_MODEL:               "tts-1"
						AUDIO_TTS_VOICE:               "af_bella"
					}},
				]
				// The SpeechKit bearer token (Open WebUI v0.11.3 config.py
				// AUDIO_STT_OPENAI_API_KEY, AUDIO_TTS_OPENAI_API_KEY) is the
				// ai-speech workload's server-token slot: rendered as an opaque
				// reference only while ai-speech is selected on this node, the
				// value only in the executor's private secret environment.
				companionSecretEnvironment: [
					{workloadRef: "ai-speech", alternativeRef: "speechkit", secretEnvironment: {AUDIO_STT_OPENAI_API_KEY: "server-token", AUDIO_TTS_OPENAI_API_KEY: "server-token"}},
					{workloadRef: "ai-vectors", alternativeRef: "qdrant", secretEnvironment: {QDRANT_API_KEY: "api-key"}},
				]
				volumes: [{id: "data", target: "/app/backend/data", class: "persistent", backup: true}]
				health: {kind: "http", path: "/health", port: 8080}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}, {
				id: "ollama", role: "application", lifecycle: "daemon", egress: true
				image: {ref: "docker.io/ollama/ollama:0.34.0", digest: "sha256:684d8674b4315fa18f4f0e973a118ec2652ed96f67563277839985175858e0ba"}
				dependsOn: []
				networkRefs: ["private-ai-internal"]
				// Ollama's OpenAI-compatible API takes no per-request context size;
				// 8192 tokens also serves the kombify AI endpoint (decision record
				// 2026-09-27 Ãƒâ€šÃ‚Â§3.10).
				environment: {OLLAMA_KEEP_ALIVE: "5m", OLLAMA_CONTEXT_LENGTH: "8192"}
				volumes: [{id: "models", target: "/root/.ollama", class: "persistent", backup: false}]
				health: {kind: "command", command: ["ollama", "list"]}
				// The cap fits the plan's general-assistant model qwen3.5:9b
				// (6.6 GB weights plus context), which Hermes and OpenHands use
				// by default; at 6g the kernel killed it while loading (measured
				// 2026-09-28 on a 16 GB CPU host). It is a limit, not a reservation.
				resources: {memoryLimit: "10g", memoryReservation: "1g"}
			}, {
				// Optional outbound connector that serves this Ollama as a model
				// endpoint of the owner's kombify AI (decision record 2026-09-27 Ãƒâ€šÃ‚Â§4):
				// a remotely managed Cloudflare Tunnel whose kombify-managed ingress
				// forwards only the model-list and chat paths to http://ollama:11434.
				// It renders only while the kombify-connector setting is on, which
				// `stackkit setup ai-connect` sets after it custodied the connector
				// token. It publishes no port, adds no route and keeps its metrics
				// on loopback; Ollama stays unpublished. A connector that cannot
				// reach kombify degrades the workload instead of blocking local chat.
				id:               "kombify-ai-connector", role: "application", lifecycle: "daemon", egress: true
				healthFailure:    "degraded"
				enabledBySetting: "kombify-connector"
				image: {ref: "docker.io/cloudflare/cloudflared:2026.9.3", digest: "sha256:072c067d25ccbe61d46e18f0d0723255f2bb5304f7317caa95b27031520ff92c"}
				dependsOn: ["ollama"]
				networkRefs: ["private-ai-internal"]
				command: ["tunnel", "--no-autoupdate", "--metrics", "127.0.0.1:20241", "run", "--token-file", "/run/secrets/kombify-ai-connector-token"]
				secretFiles: [{slot: "kombify-ai-connector-token", target: "/run/secrets/kombify-ai-connector-token", pathEnvironment: "TUNNEL_TOKEN_FILE", uid: 65532, gid: 65532}]
				health: {kind: "command", command: ["cloudflared", "tunnel", "--metrics", "127.0.0.1:20241", "ready"]}
				resources: {memoryLimit: "256m"}
			},
				// Model packs: each renders only while its use case toggle is on,
				// with the model tag for the selected model-size from the
				// renderer's reviewed table. A selected pack is pulled during
				// Apply and verified in Ollama's model list.
				_architectureV2OllamaModelPull & {id: "ollama-model-general", enabledBySetting: "model-pack-general"},
				_architectureV2OllamaModelPull & {id: "ollama-model-coding", enabledBySetting: "model-pack-coding"},
				_architectureV2OllamaModelPull & {id: "ollama-model-vision", enabledBySetting: "model-pack-vision"},
			]
		}
		renderUnits: [{
			id:          "private-ai"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/private-ai/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:4080f37c76ff7495451e2461088164ec99cc5bd88bf460b722a2208e950e7777"
			publicInputRefs: ["delivery-route", "companions", "kombify-connector", "model-pack-general", "model-pack-coding", "model-pack-vision", "model-size", "external-provider"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {
				targetRef: "companions", sourceRef:                   "workloads.companions"
				valueType: "workload-companion-list-v1", cardinality: "list", required: false, defaultValue: []
			}]
			secretInputRefs: ["owner-password", "session-key"]
			outputs: ["workloads/private-ai/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "ai"
				upstreamProtocol:  "http"
				targetPort:        8080
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "private-ai-http"
				data: {
					bindingRef:      _architectureV2AIInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2AIInfrastructure.dataBinding.classes
					locality:        _architectureV2AIInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2PrivateAITerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["private-ai"], artifactRefs: ["private-ai-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions", "kombify-connector", "model-pack-general", "model-pack-coding", "model-pack-vision", "model-size", "external-provider"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["private-ai"], artifactRefs: ["private-ai-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions", "kombify-connector", "model-pack-general", "model-pack-coding", "model-pack-vision", "model-size", "external-provider"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["private-ai", "terramate-stack"], artifactRefs: ["private-ai-workload-bundle", _architectureV2PrivateAITerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "companions", "kombify-connector", "model-pack-general", "model-pack-coding", "model-pack-vision", "model-size", "external-provider"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2PrivateAISupport
		health: [{
			id:             "private-ai-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/health"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["private-ai-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-anythingllm-runtime"
			version:     "1.0.0"
			description: "Private AI chat with AnythingLLM (workspaces, built-in RAG, agents) and CPU inference through the same pinned Ollama as Private AI, on one selected node with persistent models and owner data."
		}
		role:        "workload"
		providerRef: "stackkits-anythingllm"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2AnythingLLMComputeProfiles
		defaultComputeProfile: "standard"
		acceleratorProfiles:   _architectureV2AnythingLLMAcceleratorProfiles
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             _architectureV2AnythingLLMImage
			entryComponentRef: "anythingllm"
			components: [{
				id:    "anythingllm", role: "application", lifecycle: "daemon"
				image: _architectureV2AnythingLLMImage
				dependsOn: ["ollama"]
				networkRefs: ["private-ai-internal"]
				// AnythingLLM 1.16.2 persists UI-made settings by rewriting
				// server/.env (dumpENV), which lives outside the storage volume.
				// The governed entrypoint links that file into the storage
				// volume before the upstream entrypoint runs, so the owner's
				// model choice and the self-assigned SIG_KEY/SIG_SALT survive
				// a container replacement. Container environment still wins
				// over the file (dotenv never overrides), so the variables
				// below stay pinned: local Ollama only, LanceDB, no telemetry.
				entrypoint: ["/bin/bash", "-ec", "touch /app/server/storage/.env && ln -sfn /app/server/storage/.env /app/server/.env && exec /usr/local/bin/docker-entrypoint.sh"]
				environment: {SERVER_PORT: "3001", STORAGE_DIR: "/app/server/storage", LLM_PROVIDER: "ollama", OLLAMA_BASE_PATH: "http://ollama:11434", EMBEDDING_ENGINE: "ollama", EMBEDDING_BASE_PATH: "http://ollama:11434", DISABLE_TELEMETRY: "true"}
				// Single-user password mode: the owner password from custody is
				// the instance password (AUTH_TOKEN); JWT_SECRET signs sessions.
				// Multi-user mode is enabled by the owner after first sign-in.
				secretEnvironment: {AUTH_TOKEN: "owner-password", JWT_SECRET: "session-key"}
				// Wiring to the Private AI add-ons (workloads.companions). Variable
				// names follow AnythingLLM 1.16.2 server/utils/agents/aibitat/plugins/web-browsing.js.
				// ComfyUI coexists on its own route: AnythingLLM has no image
				// generation, so its entry wires nothing. Document parsing
				// (Tika, Docling) has no wiring: AnythingLLM uses its own
				// collector, and authoring refuses that combination.
				companionEnvironment: [
					{workloadRef: "ai-search", alternativeRef: "searxng", environment: {AGENT_SEARXNG_API_URL: "http://searxng:8080/search"}},
					{workloadRef: "ai-image-video", alternativeRef: "comfyui", environment: {}},
					// The assistant talks to Ollama itself; AnythingLLM gets no variable.
					{workloadRef: "ai-assistant", alternativeRef: "hermes", environment: {}},
					// The agent harness reaches Ollama on this network; AnythingLLM
					// needs nothing from it.
					{workloadRef: "ai-harness", alternativeRef: "openhands", environment: {}},
					// The control plane reaches Hermes and Ollama on this network
					// itself; the chat module needs nothing from it.
					{workloadRef: "ai-control-plane", alternativeRef: "paperclip", environment: {}},
					// The model router reaches Ollama on this network for the
					// owner's apps and devices; the chat module needs nothing from it.
					{workloadRef: "ai-gateway", alternativeRef: "litellm", environment: {}},
					// Workspace vectors in Qdrant, embedded with bge-m3 on Ollama
					// (AnythingLLM 1.16.2 server/.env.example VECTOR_DB,
					// QDRANT_ENDPOINT, EMBEDDING_MODEL_PREF). The API key is the
					// ai-vectors workload's api-key custody secret, bound below.
					{workloadRef: "ai-vectors", alternativeRef: "qdrant", environment: {
						VECTOR_DB:            "qdrant"
						QDRANT_ENDPOINT:      "http://qdrant:6333"
						EMBEDDING_MODEL_PREF: "bge-m3"
					}},
					// Speech through SpeechKit's OpenAI-compatible audio routes
					// (AnythingLLM 1.16.2 server/utils/SpeechToText/openAiGeneric,
					// TextToSpeech/openAiGeneric and the collector's
					// GenericOpenAiWhisper for uploaded audio). The bearer token
					// (*_KEY) is the ai-speech workload's server-token custody
					// secret, bound below through companionSecretEnvironment.
					{workloadRef: "ai-speech", alternativeRef: "speechkit", environment: {
						STT_PROVIDER:                       "generic-openai"
						STT_OPEN_AI_COMPATIBLE_ENDPOINT:    "http://speechkit:18080/v1"
						STT_OPEN_AI_COMPATIBLE_MODEL:       "whisper-1"
						WHISPER_PROVIDER:                   "generic-openai"
						WHISPER_GENERIC_OPEN_AI_BASE_URL:   "http://speechkit:18080/v1"
						WHISPER_GENERIC_OPEN_AI_MODEL:      "whisper-1"
						TTS_PROVIDER:                       "generic-openai"
						TTS_OPEN_AI_COMPATIBLE_ENDPOINT:    "http://speechkit:18080/v1"
						TTS_OPEN_AI_COMPATIBLE_MODEL:       "tts-1"
						TTS_OPEN_AI_COMPATIBLE_VOICE_MODEL: "af_bella"
					}},
				]
				// The SpeechKit bearer token for AnythingLLM 1.16.2's generic-openai
				// providers (server/.env.example: STT_OPEN_AI_COMPATIBLE_KEY,
				// TTS_OPEN_AI_COMPATIBLE_KEY, WHISPER_GENERIC_OPEN_AI_API_KEY) is the
				// ai-speech workload's server-token slot, rendered only while
				// ai-speech is selected on this node.
				companionSecretEnvironment: [
					{workloadRef: "ai-speech", alternativeRef: "speechkit", secretEnvironment: {STT_OPEN_AI_COMPATIBLE_KEY: "server-token", TTS_OPEN_AI_COMPATIBLE_KEY: "server-token", WHISPER_GENERIC_OPEN_AI_API_KEY: "server-token"}},
					{workloadRef: "ai-vectors", alternativeRef: "qdrant", secretEnvironment: {QDRANT_API_KEY: "api-key"}},
				]
				volumes: [{id: "storage", target: "/app/server/storage", class: "persistent", backup: true}]
				health: {kind: "http", path: "/api/ping", port: 3001}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
				// The entrypoint shell as PID 1 has no signal handlers (docker stop
				// waited for SIGKILL); under init it stops at once (measured 2026-09-28).
				init: true
			}, {
				id: "ollama", role: "application", lifecycle: "daemon", egress: true
				image: {ref: "docker.io/ollama/ollama:0.34.0", digest: "sha256:684d8674b4315fa18f4f0e973a118ec2652ed96f67563277839985175858e0ba"}
				dependsOn: []
				networkRefs: ["private-ai-internal"]
				environment: {OLLAMA_KEEP_ALIVE: "5m"}
				volumes: [{id: "models", target: "/root/.ollama", class: "persistent", backup: false}]
				health: {kind: "command", command: ["ollama", "list"]}
				// Same cap as the Open WebUI alternative: fits qwen3.5:9b.
				resources: {memoryLimit: "10g", memoryReservation: "1g"}
			}]
		}
		renderUnits: [{
			id:          "anythingllm"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/anythingllm/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:c9ff70fb7d958bd0a3f7db9b62d2a9d621fbd785def372e549ba39aa84bd2526"
			publicInputRefs: ["delivery-route", "companions"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {
				targetRef: "companions", sourceRef:                   "workloads.companions"
				valueType: "workload-companion-list-v1", cardinality: "list", required: false, defaultValue: []
			}]
			secretInputRefs: ["owner-password", "session-key"]
			outputs: ["workloads/anythingllm/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "ai"
				upstreamProtocol:  "http"
				targetPort:        3001
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "anythingllm-http"
				data: {
					bindingRef:      _architectureV2AnythingLLMInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2AnythingLLMInfrastructure.dataBinding.classes
					locality:        _architectureV2AnythingLLMInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2AnythingLLMTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["anythingllm"], artifactRefs: ["anythingllm-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["anythingllm"], artifactRefs: ["anythingllm-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["anythingllm", "terramate-stack"], artifactRefs: ["anythingllm-workload-bundle", _architectureV2AnythingLLMTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password", "session-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2AnythingLLMSupport
		health: [{
			id:             "anythingllm-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/ping"
			port:           3001
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["anythingllm-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-comfyui-runtime"
			version:     "1.0.0"
			description: "ComfyUI image and video generation on the node's CPU or on a selected NVIDIA GPU with reviewed workflow templates. It never loads ComfyUI-Manager or custom nodes, and loads the paid API nodes (external providers through the owner's own Comfy.org account) only when the owner turns the comfyui-api-nodes setting on, holds no model until the owner downloads a preset, and is reached only on a private route behind the kit's login and by Open WebUI."
		}
		role:        "workload"
		providerRef: "stackkits-comfyui"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ComfyUIComputeProfiles
		defaultComputeProfile: "standard"
		acceleratorProfiles:   _architectureV2ComfyUIAcceleratorProfiles
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "comfyui"
			components: [{
				id:    "comfyui", role: "application", lifecycle: "daemon"
				image: _architectureV2ComfyUIImage
				dependsOn: []
				networkRefs: ["comfyui-internal"]
				// Open WebUI reaches ComfyUI on the private AI network.
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				// Only owner-approved model downloads (stackkit setup) use egress.
				egress: true
				// python main.py as PID 1 ignores SIGTERM (docker stop waited for
				// SIGKILL) and stops cleanly on SIGINT in ~2 s (measured 2026-09-28).
				stopSignal: "SIGINT"
				// Custom nodes run arbitrary Python and ComfyUI-Manager can install
				// them remotely: neither is ever loaded. API nodes (paid external
				// services) are off unless the owner sets comfyui-api-nodes: the
				// renderer then drops only --disable-api-nodes.
				command: ["python", "main.py", "--listen", "0.0.0.0", "--port", "8188", "--disable-all-custom-nodes", "--disable-api-nodes"]
				volumes: [for allocation in _architectureV2ComfyUIInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/system_stats", port: 8188}
				resources: {memoryLimit: "28g", memoryReservation: "2g"}
			}]
		}
		renderUnits: [{
			id:          "comfyui"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/comfyui/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:45f4eee684db86149cb064a3ec0cb6f1f6a159ac0d40ffecff0006602c3b64ec"
			publicInputRefs: ["delivery-route", "comfyui-api-nodes"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/comfyui/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// ComfyUI has no sign-in of its own: only a private route behind
			// the kit's login, never public.
			serviceEndpoints: [{
				serviceRef:        "ai-image-video"
				upstreamProtocol:  "http"
				targetPort:        8188
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "comfyui-http"
				data: {
					bindingRef:      _architectureV2ComfyUIInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2ComfyUIInfrastructure.dataBinding.classes
					locality:        _architectureV2ComfyUIInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ComfyUITerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["comfyui"], artifactRefs: ["comfyui-workload-bundle"]
				publicInputRefs: ["delivery-route", "comfyui-api-nodes"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["comfyui"], artifactRefs: ["comfyui-workload-bundle"]
				publicInputRefs: ["delivery-route", "comfyui-api-nodes"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["comfyui", "terramate-stack"], artifactRefs: ["comfyui-workload-bundle", _architectureV2ComfyUITerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "comfyui-api-nodes"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ComfyUISupport
		health: [{
			id:             "comfyui-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/system_stats"
			port:           8188
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["comfyui-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-hermes-runtime"
			version:     "1.0.0"
			description: "Hermes Agent personal assistant on the node's local Ollama model with persistent memory and skills. StackKits pins its policy as Hermes managed scope (local inference, local terminal backend, dangerous commands ask, no anonymous web endpoints) and seeds the owner's settings once with every grant off: messaging, web search through the node's SearXNG, schedules and external writes are toolsets the owner adds. No host Docker socket, owner home or StackKits credential reaches it; its dashboard is reached only on a private route behind the kit's login and its own password."
		}
		role:        "workload"
		providerRef: "stackkits-hermes"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2HermesComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "hermes"
			components: [{
				id:    "hermes", role: "application", lifecycle: "daemon"
				image: _architectureV2HermesImage
				dependsOn: []
				networkRefs: ["hermes-internal"]
				// Ollama and SearXNG are reached on the private AI network. Egress
				// serves the grants (messaging platforms, web pages); the seeded
				// toolsets do not use it.
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				egress: true
				// The governed start script installs the StackKits policy as Hermes
				// managed scope (/etc/hermes, root-owned), seeds the owner's settings
				// once, pauses schedules after a restore, then hands over to the
				// upstream s6 entrypoint, which runs Hermes as UID 10000.
				entrypoint: ["/bin/sh", "/opt/stackkit/start.sh"]
				command: ["gateway", "run"]
				environment: {
					HERMES_DASHBOARD:                     "1"
					HERMES_DASHBOARD_HOST:                "0.0.0.0"
					HERMES_DASHBOARD_PORT:                "9119"
					HERMES_DASHBOARD_BASIC_AUTH_USERNAME: "owner"
					// Resolves only while the web-search module runs on this node.
					SEARXNG_URL: "http://searxng:8080"
				}
				// The governed start script reads the dashboard credentials from
				// their custody files into the Hermes process environment; the
				// values never enter the container configuration.
				secretFiles: [
					{slot: "dashboard-password", target: "/run/secrets/dashboard-password", pathEnvironment: "STACKKIT_DASHBOARD_PASSWORD_FILE", uid: 0, gid: 0},
					{slot: "dashboard-session-secret", target: "/run/secrets/dashboard-session-secret", pathEnvironment: "STACKKIT_DASHBOARD_SESSION_SECRET_FILE", uid: 0, gid: 0},
				]
				restoreActivationEnvironment: STACKKIT_HERMES_RESTORE_ACTIVATION: "restore-activation"
				volumes: [for allocation in _architectureV2HermesInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/api/status", port: 9119}
				resources: {memoryLimit: "3g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id:          "hermes"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/hermes/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:2642ab792a7504a2a723185d2b15d3ef552ec598e1a7c9ca322db8fd39f9c99e"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["dashboard-password", "dashboard-session-secret"]
			outputs: ["workloads/hermes/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// The dashboard stores the owner's keys and runs the agent: only a
			// private route behind the kit's login, never public.
			serviceEndpoints: [{
				serviceRef:        "ai-assistant"
				upstreamProtocol:  "http"
				targetPort:        9119
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "hermes-http"
				data: {
					bindingRef:      _architectureV2HermesInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2HermesInfrastructure.dataBinding.classes
					locality:        _architectureV2HermesInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2HermesTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["hermes"], artifactRefs: ["hermes-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["dashboard-password", "dashboard-session-secret"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["hermes"], artifactRefs: ["hermes-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["dashboard-password", "dashboard-session-secret"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["hermes", "terramate-stack"], artifactRefs: ["hermes-workload-bundle", _architectureV2HermesTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["dashboard-password", "dashboard-session-secret"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2HermesSupport
		health: [{
			id:             "hermes-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/status"
			port:           9119
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["hermes-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-openhands-runtime"
			version:     "1.0.0"
			description: "OpenHands Agent Canvas: a task and coding agent whose shell, editor and automations run inside this one container. The node runs it under the gVisor runtime (runsc) with its own settings and workspace volumes, no host Docker socket, no owner home and the node's Ollama as its model endpoint; it is reached only on a private route behind the kit's login."
		}
		role:        "workload"
		providerRef: "stackkits-openhands"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2OpenHandsComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "openhands"
			components: [{
				id:    "openhands", role: "application", lifecycle: "daemon"
				image: _architectureV2OpenHandsImage
				dependsOn: []
				networkRefs: ["openhands-internal"]
				// The agent reaches Ollama by name on the private AI network.
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				// The agent clones repositories and installs packages.
				egress: true
				// The agent's shell runs in this container: gVisor is the sandbox.
				sandboxRuntime: "runsc"
				// The first start seeds the agent's LLM settings with the node's
				// Ollama endpoint (governed seed variable); later changes
				// through the OpenHands settings stay in the settings volume.
				entrypoint: ["/bin/sh", "-ec", _architectureV2OpenHandsEntrypointScript]
				// No product analytics: DO_NOT_TRACK stops the agent server's
				// PostHog exporter, VITE_DO_NOT_TRACK the frontend's and the
				// automation backend's.
				environment: {DO_NOT_TRACK: "1", VITE_DO_NOT_TRACK: "1", STACKKIT_OPENHANDS_SETTINGS_SEED: _architectureV2OpenHandsSettingsSeed}
				volumes: [for allocation in _architectureV2OpenHandsInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/alive", port: 8000}
				resources: {memoryLimit: "6g", memoryReservation: "1g", cpus: 2}
			}]
		}
		renderUnits: [{
			id:          "openhands"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/openhands/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:715869a280dc8abcc6faaea1f0c0ca65730a1c9f3b8e9195693e7bc766a3f471"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/openhands/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// The web UI signs its own browser session in with the container's
			// session key, so only a private route behind the kit's login,
			// never public.
			serviceEndpoints: [{
				serviceRef:        "ai-harness"
				upstreamProtocol:  "http"
				targetPort:        8000
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "openhands-http"
				data: {
					bindingRef:      _architectureV2OpenHandsInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2OpenHandsInfrastructure.dataBinding.classes
					locality:        _architectureV2OpenHandsInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2OpenHandsTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["openhands"], artifactRefs: ["openhands-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["openhands"], artifactRefs: ["openhands-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["openhands", "terramate-stack"], artifactRefs: ["openhands-workload-bundle", _architectureV2OpenHandsTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2OpenHandsSupport
		health: [{
			id:             "openhands-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/alive"
			port:           8000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["openhands-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-paperclip-runtime"
			version:     "1.0.0"
			description: "Paperclip agent control plane: org chart of agents, budgets, approvals and tasks, with its own PostgreSQL in one bundle. Paperclip starts the agents of its local adapters as child processes, so the node runs the container under the gVisor runtime (runsc) with no host Docker socket, no owner home, no egress and no StackKits credential; budgets default to zero and no provider key is configured. The installed Hermes assistant is reachable on the private AI network. Reached only on a private route behind the kit's login and Paperclip's own login (authenticated, private)."
		}
		role:        "workload"
		providerRef: "stackkits-paperclip"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2PaperclipComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "paperclip"
			components: [
				{
					id:    "paperclip", role: "application", lifecycle: "daemon"
					image: _architectureV2PaperclipImage
					dependsOn: ["paperclip-postgres"]
					networkRefs: ["paperclip-internal"]
					// Hermes (hermes_gateway adapter) and Ollama are reached by name
					// on the private AI network.
					peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
					// Local only: no cloud provider, no npm plugin install, no
					// feedback upload. The cloud-provider adapters stay unusable
					// until a later explicit opt-in.
					egress: false
					// Agent CLIs and the process adapter run in this container:
					// gVisor is the sandbox.
					sandboxRuntime: "runsc"
					entrypoint: ["/bin/sh", "-ec", _architectureV2PaperclipEntrypointScript]
					environment: {
						HOST:                          "0.0.0.0"
						PORT:                          "3100"
						SERVE_UI:                      "true"
						PAPERCLIP_HOME:                "/paperclip"
						PAPERCLIP_INSTANCE_ID:         "default"
						PAPERCLIP_DEPLOYMENT_MODE:     "authenticated"
						PAPERCLIP_DEPLOYMENT_EXPOSURE: "private"
						// Feedback votes stay on the node; the sharing control is
						// hidden and floored.
						PAPERCLIP_SETTING_DEFAULTS: "{\"feedbackDataSharingPreference\":\"not_allowed\"}"
						PAPERCLIP_HIDDEN_SETTINGS:  "instance.general.feedbackDataSharingPreference"
					}
					// The governed entrypoint reads both values from their custody files.
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_PAPERCLIP_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "session-secret", target: "/run/secrets/session-secret", pathEnvironment: "STACKKIT_SESSION_SECRET_FILE", uid: 0, gid: 0},
					]
					// Paperclip's private-mode hostname guard admits only allowed
					// hosts; the route host is bound at apply time.
					routeHostEnvironment: PAPERCLIP_ALLOWED_HOSTNAMES: "route-host"
					volumes: [for allocation in _architectureV2PaperclipInfrastructure.storageAllocation.allocations if allocation.componentRef == "paperclip" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/api/health", port: 3100}
					resources: {memoryLimit: "4g", memoryReservation: "512m", cpus: 2}
				},
				{
					id:    "paperclip-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2PaperclipPostgresImage
					dependsOn: [], networkRefs: ["paperclip-internal"]
					environment: {POSTGRES_DB: "paperclip", POSTGRES_USER: "paperclip"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2PaperclipInfrastructure.storageAllocation.allocations if allocation.componentRef == "paperclip-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "paperclip", "-d", "paperclip"]}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
			]
		}
		renderUnits: [{
			id:          "paperclip"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/paperclip/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:5ec8fe19733ac6ff112443d5ed129f18160529298d974ee25a5c2e9aab4f5d6c"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["database-password", "session-secret"]
			outputs: ["workloads/paperclip/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Paperclip's own login (Better Auth; the first sign-up is the
			// instance admin) behind the kit's login on a private route only,
			// never public.
			serviceEndpoints: [{
				serviceRef:        "ai-control-plane"
				upstreamProtocol:  "http"
				targetPort:        3100
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "paperclip-http"
				data: {
					bindingRef:      _architectureV2PaperclipInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2PaperclipInfrastructure.dataBinding.classes
					locality:        _architectureV2PaperclipInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2PaperclipTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["paperclip"], artifactRefs: ["paperclip-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "session-secret"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["paperclip"], artifactRefs: ["paperclip-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "session-secret"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["paperclip", "terramate-stack"], artifactRefs: ["paperclip-workload-bundle", _architectureV2PaperclipTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "session-secret"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2PaperclipSupport
		health: [{
			id:             "paperclip-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/health"
			port:           3100
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["paperclip-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-speechkit-runtime"
			version:     "1.0.0"
			description: "kombify SpeechKit server (Dictation, Assist, Voice Agent and the OpenAI-compatible /v1/audio routes) with local providers only: a Parakeet speech-to-text sidecar from the same image, a Kokoro-FastAPI sidecar for text-to-speech and the node's Ollama for Assist. StackKits renders the local-only server profile (every cloud provider off, bearer auth, LAN device pairing) and the bearer token comes from custody. The server joins the private AI network and listens on the LAN at port 18080; a host-network announcer advertises it over mDNS as _speechkit._tcp. The sidecars stay on the workload network."
		}
		role:        "workload"
		providerRef: "stackkits-speechkit"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2SpeechKitComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "speechkit"
			components: [{
				id:    "speechkit", role: "application", lifecycle: "daemon"
				image: _architectureV2SpeechKitServerImage
				dependsOn: ["speechkit-stt", "speechkit-tts"]
				networkRefs: ["speechkit-internal"]
				// Ollama (Assist) and the chat module are reached on the private AI
				// network. No egress: every provider is local.
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				// The household's devices (Box, phones, desktop) reach the server
				// on the LAN at http://<host>:18080 with their own device token or
				// the server token (platform-eu2nt.8). Selecting the speech module
				// is the owner's choice of a LAN voice server, so this governed
				// listener is on with the module.
				lanListeners: [{port: 18080, protocol: "tcp"}]
				// The Box sends no Origin header on its ticketed Voice Agent
				// WebSocket; every other client still has to send one.
				environment: {SPEECHKIT_ALLOW_EMPTY_ORIGIN: "1"}
				// The governed server profile is rendered into the config volume
				// at /etc/speechkit/config.toml, the path the image's CMD names.
				// The server has no token-file mode (SpeechKit origin/main), so the
				// bearer token is delivered through its documented variable.
				secretEnvironment: {SPEECHKIT_SERVER_TOKEN: "server-token"}
				volumes: [for allocation in _architectureV2SpeechKitInfrastructure.storageAllocation.allocations if allocation.componentRef == "speechkit" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/healthz", port: 18080}
				resources: {memoryLimit: "1g", memoryReservation: "256m"}
			}, {
				// Local speech-to-text: the server image's speechkit-stt-sherpa
				// runs NVIDIA Parakeet TDT 0.6B v3 (Parakeet Ultra, int8, 25
				// European languages, CC-BY-4.0) behind the OpenAI-compatible
				// transcription route.
				id:    "speechkit-stt", role: "machine-learning", lifecycle: "daemon"
				image: _architectureV2SpeechKitServerImage
				dependsOn: []
				networkRefs: ["speechkit-internal"]
				// Egress serves one download: the four Parakeet Ultra int8 files
				// (about 670 MB) from their pinned Hugging Face revision, each
				// verified by SHA-256 and kept in the models cache volume.
				egress: true
				entrypoint: ["/bin/sh", "-ec", _architectureV2SpeechKitSTTEntrypoint]
				volumes: [for allocation in _architectureV2SpeechKitInfrastructure.storageAllocation.allocations if allocation.componentRef == "speechkit-stt" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/health", port: 8080}
				resources: {memoryLimit: "3g", memoryReservation: "1g"}
			}, {
				id:    "speechkit-tts", role: "machine-learning", lifecycle: "daemon"
				image: _architectureV2SpeechKitTTSImage
				dependsOn: []
				networkRefs: ["speechkit-internal"]
				health: {kind: "http", path: "/health", port: 8880}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}, {
				// LAN discovery: mDNS multicast never leaves a bridge network, so
				// the same image announces _speechkit._tcp from the host network
				// and does nothing else (no listener, store, token or provider).
				id:    "speechkit-discovery", role: "application", lifecycle: "daemon"
				image: _architectureV2SpeechKitServerImage
				dependsOn: ["speechkit"]
				networkRefs: []
				hostNetwork: true
				entrypoint: ["/app/speechkit-server"]
				command: ["--discovery-only", "--discovery-port", "18080", "--discovery-modes", "dictation,assist,voiceagent"]
				health: {kind: "command", command: ["/app/speechkit-server", "--discovery-only", "--probe"]}
				resources: {memoryLimit: "64m", memoryReservation: "16m"}
			}]
		}
		renderUnits: [{
			id:          "speechkit"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/speechkit/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:cf393df0ae21079be84778732281991a256e229245823a37729c75029b5d1495"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["server-token"]
			outputs: ["workloads/speechkit/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Reached by the chat module only; an owner route may be local or
			// remote-private, never public.
			serviceEndpoints: [{
				serviceRef:        "ai-speech"
				upstreamProtocol:  "http"
				targetPort:        18080
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "speechkit-http"
				data: {
					bindingRef:      _architectureV2SpeechKitInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2SpeechKitInfrastructure.dataBinding.classes
					locality:        _architectureV2SpeechKitInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2SpeechKitTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["speechkit"], artifactRefs: ["speechkit-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["server-token"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["speechkit"], artifactRefs: ["speechkit-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["server-token"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["speechkit", "terramate-stack"], artifactRefs: ["speechkit-workload-bundle", _architectureV2SpeechKitTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["server-token"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2SpeechKitSupport
		health: [{
			id:             "speechkit-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthz"
			port:           18080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["speechkit-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-searxng-runtime"
			version:     "1.0.0"
			description: "Private SearXNG meta search for Open WebUI web search on the node's private AI network. JSON results are enabled for Open WebUI; the limiter stays off because only Open WebUI reaches it and it has no route."
		}
		role:        "workload"
		providerRef: "stackkits-searxng"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2SearxngComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "searxng"
			components: [{
				id: "searxng", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/searxng/searxng:2026.9.25-12f8b6515"
					digest: "sha256:5286edb35782454ab8a102c5eff6b54bff745853191b46aeead95f225aa6dfb6"
				}
				dependsOn: []
				networkRefs: ["searxng-internal"]
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				egress: true
				// The upstream container entrypoint (searxng/searxng container/)
				// creates settings.yml only when absent; StackKits writes the
				// minimal override at every start so JSON results stay enabled.
				// The secret key comes from custody through SEARXNG_SECRET; a
				// native OpenTofu root instead delivers it as a settings file,
				// which is appended here (ADR-0045 Stage 2 config-file reader).
				entrypoint: ["/bin/sh", "-ec", "printf 'use_default_settings: true\\nsearch:\\n  formats:\\n    - html\\n    - json\\n' > /etc/searxng/settings.yml && if [ -f /run/stackkit/secrets/searxng-settings.yml ]; then cat /run/stackkit/secrets/searxng-settings.yml >> /etc/searxng/settings.yml && chmod 0600 /etc/searxng/settings.yml; fi && exec /usr/local/searxng/entrypoint.sh"]
				environment: {SEARXNG_LIMITER: "false", SEARXNG_PUBLIC_INSTANCE: "false"}
				secretEnvironment: {SEARXNG_SECRET: "searxng-secret"}
				health: {kind: "http", path: "/healthz", port: 8080}
				resources: {memoryLimit: "512m", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "searxng"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/searxng/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:01fa446a7349ea63d30c58a765c9a94e913a55d0e04a13d52ee8f5fb6e01b89d"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["searxng-secret"]
			outputs: ["workloads/searxng/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Reached by Open WebUI only; an owner route may be local or
			// remote-private, never public.
			serviceEndpoints: [{
				serviceRef:       "ai-search"
				upstreamProtocol: "http"
				targetPort:       8080
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "searxng-http"
			}]
		}, _architectureV2SearxngTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["searxng"], artifactRefs: ["searxng-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["searxng-secret"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["searxng"], artifactRefs: ["searxng-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["searxng-secret"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["searxng", "terramate-stack"], artifactRefs: ["searxng-workload-bundle", _architectureV2SearxngTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["searxng-secret"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2SearxngSupport
		health: [{
			id:             "searxng-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthz"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["searxng-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-tika-runtime"
			version:     "1.0.0"
			description: "Apache Tika server (minimal image, no OCR) that extracts text from PDFs and office files for Open WebUI on the node's private AI network."
		}
		role:        "workload"
		providerRef: "stackkits-tika"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2TikaComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "tika"
			components: [{
				id: "tika", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/apache/tika:4.0.0-1"
					digest: "sha256:a8b442501f601fb15015de974f9afe13dd242b0f14e49a2b144fadcb214a555b"
				}
				dependsOn: []
				networkRefs: ["tika-internal"]
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				health: {kind: "http", path: "/tika", port: 9998}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id:          "tika"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/tika/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:f38ee59d1693016608198af8534946b241887ec1c8cef19ca6faed7ecf291260"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/tika/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Reached by Open WebUI only; an owner route may be local or
			// remote-private, never public.
			serviceEndpoints: [{
				serviceRef:       "ai-documents"
				upstreamProtocol: "http"
				targetPort:       9998
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "tika-http"
			}]
		}, _architectureV2TikaTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["tika"], artifactRefs: ["tika-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["tika"], artifactRefs: ["tika-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["tika", "terramate-stack"], artifactRefs: ["tika-workload-bundle", _architectureV2TikaTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2TikaSupport
		health: [{
			id:             "tika-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/tika"
			port:           9998
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["tika-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-docling-runtime"
			version:     "1.0.0"
			description: "Docling Serve (CPU image with its layout, table and OCR models built in) that converts scanned and complex-layout documents for Open WebUI on the node's private AI network."
		}
		role:        "workload"
		providerRef: "stackkits-docling"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2DoclingComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "docling"
			components: [{
				id: "docling", role: "application", lifecycle: "daemon"
				image: {
					ref:    "quay.io/docling-project/docling-serve-cpu:v1.35.0"
					digest: "sha256:79e5fcd19ab227ed36323fa5fa31820d14d53efc4f073417ba37be7931c7af0a"
				}
				dependsOn: []
				networkRefs: ["docling-internal"]
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				// Models are part of the image; nothing is downloaded at runtime.
				environment: {HF_HUB_OFFLINE: "1", DOCLING_SERVE_ENABLE_UI: "false", DOCLING_SERVE_MAX_SYNC_WAIT: "600"}
				health: {kind: "http", path: "/health", port: 5001}
				resources: {memoryLimit: "6g", memoryReservation: "1g"}
			}]
		}
		renderUnits: [{
			id:          "docling"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/docling/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:e1a5d72a2922ab1273d33bef31195721a2bd2c5e1311f376496ee4dd6d1c9d7f"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/docling/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Reached by Open WebUI only; an owner route may be local or
			// remote-private, never public.
			serviceEndpoints: [{
				serviceRef:       "ai-documents"
				upstreamProtocol: "http"
				targetPort:       5001
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "docling-http"
			}]
		}, _architectureV2DoclingTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["docling"], artifactRefs: ["docling-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["docling"], artifactRefs: ["docling-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["docling", "terramate-stack"], artifactRefs: ["docling-workload-bundle", _architectureV2DoclingTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2DoclingSupport
		health: [{
			id:             "docling-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/health"
			port:           5001
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["docling-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-litellm-runtime"
			version:     "1.0.0"
			description: "LiteLLM proxy (no database) that serves the node's Ollama models through one OpenAI-compatible endpoint for the owner's apps and devices. Every model route needs the master key from owner custody; the admin UI is off."
		}
		role:        "workload"
		providerRef: "stackkits-litellm"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2LitellmComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "litellm"
			components: [{
				id: "litellm", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/berriai/litellm:v1.112.2"
					digest: "sha256:3c608333c550304e7fbfa2bcfc0cb9d6a901bba99d9b797d0ea1e3dcb268ed6f"
				}
				dependsOn: []
				networkRefs: ["litellm-internal"]
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				// StackKits writes the closed proxy configuration at every
				// start: one wildcard route ollama/<model> to the node's
				// Ollama chat API, model listing from Ollama, and the master
				// key read from the environment (never written to the file).
				// No database: per-device virtual keys need LiteLLM's
				// PostgreSQL mode and are not offered.
				entrypoint: ["/bin/sh", "-ec", "mkdir -p /etc/litellm && printf 'model_list:\\n  - model_name: \"ollama/*\"\\n    litellm_params:\\n      model: \"ollama_chat/*\"\\n      api_base: \"http://ollama:11434\"\\nlitellm_settings:\\n  drop_params: true\\n  check_provider_endpoint: true\\ngeneral_settings:\\n  master_key: os.environ/LITELLM_MASTER_KEY\\n' > /etc/litellm/config.yaml && exec /app/docker/prod_entrypoint.sh --config /etc/litellm/config.yaml --port 4000"]
				// The admin UI is off, the model cost map is the bundled one
				// (no fetch from GitHub) and logging stays at INFO, which omits prompts.
				environment: {DISABLE_ADMIN_UI: "True", LITELLM_LOCAL_MODEL_COST_MAP: "True", LITELLM_LOG: "INFO"}
				secretEnvironment: {LITELLM_MASTER_KEY: "master-key"}
				health: {kind: "http", path: "/health/liveliness", port: 4000}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id:          "litellm"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/litellm/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:6ca3fac0ed82c8abb85e28c74acaf2acfe2fd9a346b2b4d7c4540af5bd1b000e"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["master-key"]
			outputs: ["workloads/litellm/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Apps and devices authenticate with the master key, which a
			// browser forward-auth login cannot carry, so the route uses the
			// application's own authentication. It may be local or
			// remote-private, never public.
			serviceEndpoints: [{
				serviceRef:       "ai-gateway"
				upstreamProtocol: "http"
				targetPort:       4000
				ingressAuth:      "native"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "litellm-http"
			}]
		}, _architectureV2LitellmTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["litellm"], artifactRefs: ["litellm-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["master-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["litellm"], artifactRefs: ["litellm-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["master-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["litellm", "terramate-stack"], artifactRefs: ["litellm-workload-bundle", _architectureV2LitellmTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["master-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2LitellmSupport
		health: [{
			id:             "litellm-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/health/liveliness"
			port:           4000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["litellm-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-qdrant-runtime"
			version:     "1.0.0"
			description: "Qdrant vector store for the chat module's knowledge base on the node's private AI network. The REST API needs the API key from owner custody; telemetry is off, there is no egress and no published port."
		}
		role:        "workload"
		providerRef: "stackkits-qdrant"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2QdrantComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "qdrant"
			components: [{
				id: "qdrant", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/qdrant/qdrant:v1.20.0"
					digest: "sha256:9bfc89f9914fc14876a88c05270685921a55b8877b254a98bcc1cc2f0a424cd2"
				}
				dependsOn: []
				networkRefs: ["qdrant-internal"]
				peerNetworks: [{workloadRef: "ai", networkRef: "private-ai-internal"}]
				environment: {QDRANT__TELEMETRY_DISABLED: "true"}
				secretEnvironment: {QDRANT__SERVICE__API_KEY: "api-key"}
				volumes: [for allocation in _architectureV2QdrantInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/healthz", port: 6333}
				resources: {memoryLimit: "2g", memoryReservation: "256m"}
			}]
		}
		renderUnits: [{
			id:          "qdrant"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/qdrant/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:a49014638e4528a7673e0c2268c8653b417ef0af29ecdadba92c9dcd758c5898"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["api-key"]
			outputs: ["workloads/qdrant/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			// Reached by the chat module only; an owner route may be local or
			// remote-private, never public. Qdrant's own API key guards it.
			serviceEndpoints: [{
				serviceRef:        "ai-vectors"
				upstreamProtocol:  "http"
				targetPort:        6333
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site"
				healthRef:      "qdrant-http"
				data: {
					bindingRef:      _architectureV2QdrantInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2QdrantInfrastructure.dataBinding.classes
					locality:        _architectureV2QdrantInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2QdrantTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["qdrant"], artifactRefs: ["qdrant-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["api-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["qdrant"], artifactRefs: ["qdrant-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["api-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["qdrant", "terramate-stack"], artifactRefs: ["qdrant-workload-bundle", _architectureV2QdrantTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["api-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2QdrantSupport
		health: [{
			id:             "qdrant-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthz"
			port:           6333
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["qdrant-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-gitea-runtime"
			version:     "1.0.0"
			description: "Private repositories, SQLite metadata, LFS objects and configuration on one owner-selected node."
		}
		role:        "workload"
		providerRef: "stackkits-gitea"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2GiteaComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             components[0].image
			entryComponentRef: "gitea"
			components: [
				{
					"id":        "gitea"
					"role":      "application"
					"lifecycle": "daemon"
					"image": {
						"ref":    "docker.gitea.com/gitea:1.27.3-rootless"
						"digest": "sha256:1c17ecaead42eb3b5391553d8708103a4beb0e86edf5b9ebc1eb269c318845f2"
					}
					"dependsOn": []
					"networkRefs": [
						"gitea-internal",
					]
					"command": [
						"/bin/sh",
						"-ec",
						"gitea -c \"$GITEA_APP_INI\" migrate && users=$(gitea -c \"$GITEA_APP_INI\" admin user list) && owner=$(printf '%s\\n' \"$users\" | awk '$1 ~ /^[0-9]+$/ && $2 == \"owner\" {print $3 \" \" $4 \" \" $5}') && if [ -n \"$owner\" ]; then [ \"$owner\" = \"$STACKKITS_OWNER_EMAIL true true\" ] || { echo 'Existing Gitea owner does not match local custody' >&2; exit 1; }; else count=$(printf '%s\\n' \"$users\" | awk '$1 ~ /^[0-9]+$/ {n++} END {print n+0}'); [ \"$count\" = 0 ] || { echo 'Existing Gitea users require explicit owner reconciliation' >&2; exit 1; }; password=$(cat \"$STACKKITS_OWNER_PASSWORD_FILE\"); gitea -c \"$GITEA_APP_INI\" admin user create --username owner --email \"$STACKKITS_OWNER_EMAIL\" --password \"$password\" --admin --must-change-password=false; fi && exec gitea -c \"$GITEA_APP_INI\" web",
					]
					"environment": {
						"GITEA__database__DB_TYPE":             "sqlite3"
						"GITEA__database__PATH":                "/var/lib/gitea/data/gitea.db"
						"GITEA__security__INSTALL_LOCK":        "true"
						"GITEA__service__DISABLE_REGISTRATION": "true"
						"GITEA__service__REQUIRE_SIGNIN_VIEW":  "true"
						"GITEA__repository__FORCE_PRIVATE":     "true"
						"GITEA__repository__DEFAULT_PRIVATE":   "private"
						"GITEA__server__DISABLE_SSH":           "true"
						"GITEA__actions__ENABLED":              "false"
						"GITEA__security__REVERSE_PROXY_LIMIT": "0"
					}
					"ownerEnvironment": {
						"STACKKITS_OWNER_EMAIL": "email"
					}
					// The governed command reads the owner password from its custody
					// file; the value never enters the container environment.
					"secretFiles": [{
						"slot":            "owner-password"
						"target":          "/run/secrets/owner-password"
						"pathEnvironment": "STACKKITS_OWNER_PASSWORD_FILE"
						"uid":             1000
						"gid":             1000
					}]
					"volumes": [
						{
							"id":     "data"
							"target": "/var/lib/gitea"
							"class":  "persistent"
							"backup": true
						},
						{
							"id":     "config"
							"target": "/etc/gitea"
							"class":  "persistent"
							"backup": true
						},
					]
					"health": {
						"kind": "http"
						"path": "/api/healthz"
						"port": 3000
					}
					"resources": {
						"memoryLimit":       "2g"
						"memoryReservation": "256m"
					}
				},
			]
		}
		renderUnits: [{
			id:          "gitea"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/gitea/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:91430de555e07a2df848d5ab81fb85d1af41008f599662c23d68cc837291ddd9"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["owner-password"]
			outputs: ["workloads/gitea/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "dev"
				upstreamProtocol:  "http"
				targetPort:        3000
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "gitea-http"
				data: {
					bindingRef:      _architectureV2DevInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2DevInfrastructure.dataBinding.classes
					locality:        _architectureV2DevInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2GiteaTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["gitea"], artifactRefs: ["gitea-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["gitea"], artifactRefs: ["gitea-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["gitea", "terramate-stack"], artifactRefs: ["gitea-workload-bundle", _architectureV2GiteaTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2GiteaSupport
		health: [{
			id:             "gitea-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/healthz"
			port:           3000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["gitea-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-forgejo-runtime"
			version:     "1.0.0"
			description: "Forgejo private repositories, SQLite metadata, LFS objects and configuration on one owner-selected node."
		}
		role:        "workload"
		providerRef: "stackkits-forgejo"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "any"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ForgejoComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container"
			delivery:          "application-adapter"
			engine:            "docker"
			image:             components[0].image
			entryComponentRef: "forgejo"
			components: [
				{
					"id":        "forgejo"
					"role":      "application"
					"lifecycle": "daemon"
					"image": {
						"ref":    "codeberg.org/forgejo/forgejo:16.0.5-rootless"
						"digest": "sha256:5effb7305584aca479b29fde6f9631a6dbe86ae798ae02eeea33a3666f0c0bf8"
					}
					"dependsOn": []
					"networkRefs": [
						"forgejo-internal",
					]
					"command": [
						"/bin/sh",
						"-ec",
						"forgejo migrate && users=$(forgejo admin user list) && owner=$(printf '%s\\n' \"$users\" | awk '$1 ~ /^[0-9]+$/ && $2 == \"owner\" {print $3 \" \" $4 \" \" $5}') && if [ -n \"$owner\" ]; then [ \"$owner\" = \"$STACKKITS_OWNER_EMAIL true true\" ] || { echo 'Existing Forgejo owner does not match local custody' >&2; exit 1; }; else count=$(printf '%s\\n' \"$users\" | awk '$1 ~ /^[0-9]+$/ {n++} END {print n+0}'); [ \"$count\" = 0 ] || { echo 'Existing Forgejo users require explicit owner reconciliation' >&2; exit 1; }; password=$(cat \"$STACKKITS_OWNER_PASSWORD_FILE\"); forgejo admin user create --username owner --email \"$STACKKITS_OWNER_EMAIL\" --password \"$password\" --admin --must-change-password=false; fi && exec forgejo web",
					]
					"environment": {
						"FORGEJO__database__DB_TYPE":             "sqlite3"
						"FORGEJO__database__PATH":                "/var/lib/gitea/data/forgejo.db"
						"FORGEJO__security__INSTALL_LOCK":        "true"
						"FORGEJO__service__DISABLE_REGISTRATION": "true"
						"FORGEJO__service__REQUIRE_SIGNIN_VIEW":  "true"
						"FORGEJO__repository__FORCE_PRIVATE":     "true"
						"FORGEJO__repository__DEFAULT_PRIVATE":   "private"
						"FORGEJO__server__DISABLE_SSH":           "true"
						"FORGEJO__actions__ENABLED":              "false"
						"FORGEJO__security__REVERSE_PROXY_LIMIT": "0"
					}
					"ownerEnvironment": {
						"STACKKITS_OWNER_EMAIL": "email"
					}
					// Activate Forgejo Actions automatically when the governed
					// Forgejo Actions Runner companion joins forgejo-internal.
					"companionEnvironment": [{
						"workloadRef":    "dev-ci"
						"alternativeRef": "forgejo-runner"
						"environment": {
							"FORGEJO__actions__ENABLED": "true"
						}
					}]
					// The governed command reads the owner password from its custody
					// file; the value never enters the container environment.
					"secretFiles": [{
						"slot":            "owner-password"
						"target":          "/run/secrets/owner-password"
						"pathEnvironment": "STACKKITS_OWNER_PASSWORD_FILE"
						"uid":             1000
						"gid":             1000
					}]
					"volumes": [
						{
							"id":     "data"
							"target": "/var/lib/gitea"
							"class":  "persistent"
							"backup": true
						},
					]
					"health": {
						"kind": "http"
						"path": "/api/healthz"
						"port": 3000
					}
					"resources": {
						"memoryLimit":       "2g"
						"memoryReservation": "256m"
					}
				},
			]
		}
		renderUnits: [{
			id:          "forgejo"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/forgejo/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:2a7b84ee77be14e05ee67fd995012317d8a53b87d006a2d008e4360284627da4"
			publicInputRefs: ["delivery-route", "companions"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {
				targetRef: "companions", sourceRef:                   "workloads.companions"
				valueType: "workload-companion-list-v1", cardinality: "list", required: false, defaultValue: []
			}]
			secretInputRefs: ["owner-password"]
			outputs: ["workloads/forgejo/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:        "dev"
				upstreamProtocol:  "http"
				targetPort:        3000
				requiredPrivilege: "user"
				ingressAuth:       "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "single-site"
				healthRef:      "forgejo-http"
				data: {
					bindingRef:      _architectureV2DevForgejoInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2DevForgejoInfrastructure.dataBinding.classes
					locality:        _architectureV2DevForgejoInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ForgejoTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["forgejo"], artifactRefs: ["forgejo-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["forgejo"], artifactRefs: ["forgejo-workload-bundle"]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["forgejo", "terramate-stack"], artifactRefs: ["forgejo-workload-bundle", _architectureV2ForgejoTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "companions"], secretInputRefs: ["owner-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ForgejoSupport
		health: [{
			id:             "forgejo-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/healthz"
			port:           3000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["forgejo-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-paperless-runtime"
			version:     "1.0.0"
			description: "Paperless-ngx document service with upstream PostgreSQL and Valkey dependencies on one owner-selected node."
		}
		role:        "workload"
		providerRef: "stackkits-paperless-ngx"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2PaperlessComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2PaperlessImage
			entryComponentRef: "paperless"
			components: [
				{
					id:    "paperless", role: "application", lifecycle: "daemon"
					image: _architectureV2PaperlessImage
					dependsOn: ["paperless-postgres", "paperless-valkey"]
					networkRefs: ["paperless-internal"]
					environment: {
						PAPERLESS_REDIS:      "redis://paperless-valkey:6379"
						PAPERLESS_DBHOST:     "paperless-postgres"
						PAPERLESS_DBENGINE:   "postgresql"
						PAPERLESS_DBNAME:     "paperless"
						PAPERLESS_DBUSER:     "paperless"
						PAPERLESS_ADMIN_USER: "owner"
					}
					// Sign-in through Pocket ID (owner direction 2026-09-26): the owner
					// group maps to the Paperless superuser; the local owner account
					// stays as the break-glass login. The break-glass account carries
					// no owner email (Paperless defaults it to root@localhost): allauth
					// refuses to sign up a Pocket ID account whose email a local account
					// already holds, and sends the owner to a signup form instead.
					homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["REQUESTS_CA_BUNDLE", "SSL_CERT_FILE"]}
					pocketIDClient: {
						callbackPath: "/accounts/oidc/pocketid/login/callback/"
						environment: {
							PAPERLESS_APPS:                                "allauth.socialaccount.providers.openid_connect"
							PAPERLESS_SOCIALACCOUNT_PROVIDERS:             "{\"openid_connect\":{\"SCOPE\":[\"openid\",\"profile\",\"email\",\"groups\"],\"OAUTH_PKCE_ENABLED\":true,\"APPS\":[{\"provider_id\":\"pocketid\",\"name\":\"Pocket ID\",\"client_id\":\"{{clientId}}\",\"secret\":\"{{clientSecret}}\",\"settings\":{\"server_url\":\"{{issuer}}\"}}]}}"
							PAPERLESS_SOCIALACCOUNT_ALLOW_SIGNUPS:         "true"
							PAPERLESS_SOCIAL_AUTO_SIGNUP:                  "true"
							PAPERLESS_SOCIAL_ACCOUNT_SYNC_GROUPS:          "true"
							PAPERLESS_SOCIAL_ACCOUNT_SYNC_SUPERUSER_GROUP: "owners"
						}
					}
					secretEnvironment: {
						PAPERLESS_DBPASS:         "database-password"
						PAPERLESS_ADMIN_PASSWORD: "owner-password"
						PAPERLESS_SECRET_KEY:     "session-key"
					}
					volumes: [for allocation in _architectureV2DocumentsInfrastructure.storageAllocation.allocations if allocation.componentRef == "paperless" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/", port: 8000}
					resources: {memoryLimit: "2g", memoryReservation: "768m"}
				},
				{
					id:    "paperless-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2PaperlessPostgresImage
					dependsOn: [], networkRefs: ["paperless-internal"]
					environment: {POSTGRES_DB: "paperless", POSTGRES_USER: "paperless"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2DocumentsInfrastructure.storageAllocation.allocations if allocation.componentRef == "paperless-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "paperless", "-d", "paperless"]}
					resources: {memoryLimit: "1g", memoryReservation: "384m"}
				},
				{
					id:    "paperless-valkey", role: "cache", lifecycle: "daemon"
					image: _architectureV2PaperlessValkeyImage
					dependsOn: [], networkRefs: ["paperless-internal"]
					command: ["valkey-server"]
					volumes: [for allocation in _architectureV2DocumentsInfrastructure.storageAllocation.allocations if allocation.componentRef == "paperless-valkey" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["valkey-cli", "ping"]}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
			]
		}
		renderUnits: [{
			id: "paperless", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/paperless-ngx/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:338390cbc43830148aedaf85ce6a01c8c113bc2fa8de39c2bb6dbbeec146dd33"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["database-password", "owner-password", "session-key"]
			outputs: ["workloads/paperless-ngx/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: [{
				serviceRef:        "documents", upstreamProtocol: "http", targetPort: 8000
				requiredPrivilege: "user", ingressAuth:           "forward-auth", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "paperless-http"
				data: {bindingRef: _architectureV2DocumentsInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2DocumentsInfrastructure.dataBinding.classes, locality: _architectureV2DocumentsInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2PaperlessTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56", unitRefs: ["paperless"], artifactRefs: ["paperless-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "owner-password", "session-key"], planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430", unitRefs: ["paperless"], artifactRefs: ["paperless-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "owner-password", "session-key"], planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["paperless", "terramate-stack"], artifactRefs: ["paperless-workload-bundle", _architectureV2PaperlessTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "owner-password", "session-key"], planInputRefs: []},
		]
		realizationSupport: _architectureV2PaperlessSupport
		health: [{id: "paperless-http", phase: "continuous", kind: "http", path: "/", port: 8000, timeoutSeconds: 10, expectedStatuses: [200, 302]}]
		evidence: ["paperless-generated-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-roundcube-runtime"
			version:     "1.0.0"
			description: "Roundcube Webmail with a local SQLite database on one owner-selected node, as a client for an existing external IMAP/SMTP mailbox."
		}
		role:        "workload"
		providerRef: "stackkits-roundcube"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2RoundcubeComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2RoundcubeImage
			entryComponentRef: "roundcube"
			components: [{
				id:    "roundcube", role: "application", lifecycle: "daemon"
				image: _architectureV2RoundcubeImage
				dependsOn: [], networkRefs: ["mail-internal"]
				// Roundcube connects out to the owner's external IMAP and SMTP
				// servers; it publishes nothing beyond the routed web origin.
				egress: true
				// The governed init script installs the startup file readable by
				// the web server user, then hands over to the upstream entrypoint.
				entrypoint: ["/bin/sh", "/var/roundcube/config/stackkit/init.sh"]
				command: ["apache2-foreground"]
				environment: {
					ROUNDCUBEMAIL_DB_TYPE:      "sqlite"
					ROUNDCUBEMAIL_DB_DIR:       "/var/roundcube/db"
					ROUNDCUBEMAIL_SKIN:         "elastic"
					ROUNDCUBEMAIL_PLUGINS:      "archive,zipdownload"
					ROUNDCUBEMAIL_TEMP_DIR:     "/tmp/roundcube-temp"
					ROUNDCUBEMAIL_REQUEST_PATH: "/"
				}
				// The governed startup file derives Roundcube's 24-character key
				// from this variable; the key never enters a file.
				secretEnvironment: ROUNDCUBEMAIL_DES_KEY: "session-key"
				volumes: [for allocation in _architectureV2MailInfrastructure.storageAllocation.allocations if allocation.componentRef == "roundcube" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/", port: 80}
				resources: {memoryLimit: "256m", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id: "roundcube", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/roundcube/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:e52e29d64a9efc3e642876514650437c0da694fad56d2934fd12569d55039177"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["session-key"]
			outputs: ["workloads/roundcube/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: [{
				serviceRef:        "mail", upstreamProtocol: "http", targetPort: 80
				requiredPrivilege: "user", ingressAuth:      "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "roundcube-http"
				data: {bindingRef: _architectureV2MailInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2MailInfrastructure.dataBinding.classes, locality: _architectureV2MailInfrastructure.dataBinding.locality}
			}]
		}]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56", unitRefs: ["roundcube"], artifactRefs: ["roundcube-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["session-key"], planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430", unitRefs: ["roundcube"], artifactRefs: ["roundcube-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["session-key"], planInputRefs: []},
		]
		realizationSupport: _architectureV2RoundcubeSupport
		health: [{id: "roundcube-http", phase: "continuous", kind: "http", path: "/", port: 80, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["roundcube-generated-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-stalwart-runtime"
			version:     "1.0.0"
			description: "Stalwart Mail Server with its embedded RocksDB store on one public Cloud node: SMTP, submission, IMAP and ManageSieve published on the node, the web administration behind the router (ADR-0046)."
		}
		role:        "workload"
		providerRef: "stackkits-stalwart"
		provides: []
		supportedSiteKinds: ["cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2StalwartComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2StalwartImage
			entryComponentRef: "stalwart"
			components: [{
				id:    "stalwart", role: "application", lifecycle: "daemon"
				image: _architectureV2StalwartImage
				dependsOn: [], networkRefs: ["mail-server-internal"]
				// Outbound SMTP delivery, ACME and Stalwart's own rule and web
				// interface downloads.
				egress: true
				entrypoint: ["/bin/sh", "-c", _architectureV2StalwartEntrypointScript]
				// The custody password reaches only the entrypoint, as a file it
				// reads and hands to Stalwart's process environment as
				// STALWART_RECOVERY_ADMIN=admin:<password>; it never enters the
				// container configuration.
				secretFiles: [{slot: "admin-password", target: "/run/secrets/admin-password", pathEnvironment: "STACKKIT_ADMIN_SECRET_FILE", uid: 2000, gid: 2000}]
				// ADR-0046 mail-node fields: the route host is the mail host
				// name, the mail ports are published on the node, and the router
				// passes TLS-ALPN-01 challenges for that host to Stalwart.
				routeHostEnvironment: STALWART_HOSTNAME: "route-host"
				publishedPorts: [{port: 25, protocol: "tcp"}, {port: 465, protocol: "tcp"}, {port: 587, protocol: "tcp"}, {port: 993, protocol: "tcp"}, {port: 4190, protocol: "tcp"}]
				acmeTlsAlpnPort: 443
				volumes: [for allocation in _architectureV2MailServerInfrastructure.storageAllocation.allocations if allocation.componentRef == "stalwart" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/healthz/ready", port: 8080}
				resources: {memoryLimit: "1g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id: "stalwart", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/stalwart/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:6dcabfec2518b0b1df5db0bdbf280ffa8185348b68cc6d714ca3a2dfd7f7d868"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["admin-password"]
			outputs: ["workloads/stalwart/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			serviceEndpoints: [{
				serviceRef:        "mail-server", upstreamProtocol: "http", targetPort: 8080
				requiredPrivilege: "user", ingressAuth:             "native", allowedIngressProtocols: ["https"]
				// Mail needs a public host name; private exposures are refused.
				allowedExposures: ["public"]
				originSelector: "control-authority-site", healthRef: "stalwart-http"
				data: {bindingRef: _architectureV2MailServerInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2MailServerInfrastructure.dataBinding.classes, locality: _architectureV2MailServerInfrastructure.dataBinding.locality}
			}]
		}]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56", unitRefs: ["stalwart"], artifactRefs: ["stalwart-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["admin-password"], planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430", unitRefs: ["stalwart"], artifactRefs: ["stalwart-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["admin-password"], planInputRefs: []},
		]
		realizationSupport: _architectureV2StalwartSupport
		health: [{id: "stalwart-http", phase: "continuous", kind: "http", path: "/healthz/ready", port: 8080, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["stalwart-generated-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-pterodactyl-runtime"
			version:     "1.0.0"
			description: "Pterodactyl Panel with MariaDB and Valkey plus the Wings node daemon, which owns game-server containers through a governed Docker approval (ADR-0043)."
		}
		role:        "workload"
		providerRef: "stackkits-pterodactyl"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2PterodactylComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2PterodactylPanelImage
			entryComponentRef: "panel"
			components: [
				{
					id:    "panel", role: "application", lifecycle: "daemon"
					image: _architectureV2PterodactylPanelImage
					dependsOn: ["panel-cache", "panel-database"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/ash", "/stackkit/panel-entrypoint.sh"]
					command: ["supervisord", "-n", "-c", "/etc/supervisord.conf"]
					environment: {
						APP_ENV:                       "production"
						APP_ENVIRONMENT_ONLY:          "false"
						APP_TIMEZONE:                  "UTC"
						CACHE_DRIVER:                  "redis"
						SESSION_DRIVER:                "redis"
						QUEUE_DRIVER:                  "redis"
						REDIS_HOST:                    "panel-cache"
						DB_HOST:                       "panel-database"
						DB_PORT:                       "3306"
						DB_DATABASE:                   "panel"
						DB_USERNAME:                   "pterodactyl"
						MAIL_DRIVER:                   "log"
						TRUSTED_PROXIES:               "*"
						PTERODACTYL_TELEMETRY_ENABLED: "false"
						RECAPTCHA_ENABLED:             "false"
					}
					ownerEnvironment: {APP_SERVICE_AUTHOR: "email"}
					// The governed entrypoint reads the credentials from their
					// custody files into the Panel process environment.
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "app-key", target: "/run/secrets/app-key", pathEnvironment: "STACKKIT_APP_KEY_FILE", uid: 0, gid: 0},
						{slot: "hashids-salt", target: "/run/secrets/hashids-salt", pathEnvironment: "STACKKIT_HASHIDS_SALT_FILE", uid: 0, gid: 0},
					]
					// The Panel reaches its node under its own route host on
					// loopback, so console and API calls never cross the router.
					routeHostLoopback: true
					volumes: [
						for allocation in _architectureV2GameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "http", path: "/auth/login", port: 80}
					resources: {memoryLimit: "1g", memoryReservation: "384m"}
				},
				{
					id:    "panel-database", role: "database", lifecycle: "daemon"
					image: _architectureV2PterodactylDatabaseImage
					dependsOn: [], networkRefs: ["game-internal"]
					environment: {MARIADB_DATABASE: "panel", MARIADB_USER: "pterodactyl"}
					secretEnvironment: {MARIADB_PASSWORD: "database-password", MARIADB_ROOT_PASSWORD: "database-root-password"}
					volumes: [for allocation in _architectureV2GameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-database" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["healthcheck.sh", "--connect", "--innodb_initialized"]}
					resources: {memoryLimit: "768m", memoryReservation: "256m"}
				},
				{
					id:    "panel-cache", role: "cache", lifecycle: "daemon"
					image: _architectureV2PterodactylCacheImage
					dependsOn: [], networkRefs: ["game-internal"]
					command: ["valkey-server"]
					volumes: [for allocation in _architectureV2GameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-cache" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["valkey-cli", "ping"]}
					resources: {memoryLimit: "256m", memoryReservation: "64m"}
				},
				{
					id:    "panel-bootstrap", role: "database-init", lifecycle: "one-shot"
					image: _architectureV2PterodactylPanelImage
					dependsOn: ["panel"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/ash"]
					command: ["/stackkit/bootstrap.sh"]
					environment: {
						APP_ENV:                       "production"
						APP_ENVIRONMENT_ONLY:          "false"
						APP_TIMEZONE:                  "UTC"
						CACHE_DRIVER:                  "redis"
						SESSION_DRIVER:                "redis"
						QUEUE_DRIVER:                  "redis"
						REDIS_HOST:                    "panel-cache"
						DB_HOST:                       "panel-database"
						DB_PORT:                       "3306"
						DB_DATABASE:                   "panel"
						DB_USERNAME:                   "pterodactyl"
						MAIL_DRIVER:                   "log"
						TRUSTED_PROXIES:               "*"
						PTERODACTYL_TELEMETRY_ENABLED: "false"
						RECAPTCHA_ENABLED:             "false"
					}
					ownerEnvironment: {STACKKIT_OWNER_EMAIL: "email"}
					// The governed bootstrap reads every credential from its custody
					// file into the bootstrap process environment.
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "app-key", target: "/run/secrets/app-key", pathEnvironment: "STACKKIT_APP_KEY_FILE", uid: 0, gid: 0},
						{slot: "hashids-salt", target: "/run/secrets/hashids-salt", pathEnvironment: "STACKKIT_HASHIDS_SALT_FILE", uid: 0, gid: 0},
						{slot: "owner-password", target: "/run/secrets/owner-password", pathEnvironment: "STACKKIT_OWNER_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "application-api-key", target: "/run/secrets/application-api-key", pathEnvironment: "STACKKIT_APPLICATION_API_KEY_FILE", uid: 0, gid: 0},
						{slot: "client-api-key", target: "/run/secrets/client-api-key", pathEnvironment: "STACKKIT_CLIENT_API_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [
						{id: "stackkit", target: "/stackkit", class: "cache", backup: false},
						{id: "data", target: "/stackkit/game-data", class: "persistent", backup: true, sharedFrom: {componentRef: "wings", volumeRef: "data"}},
					]
					health: {kind: "completion"}
				},
				{
					id:    "wings", role: "application", lifecycle: "daemon"
					image: _architectureV2PterodactylWingsImage
					dependsOn: ["panel-bootstrap"]
					networkRefs: ["game-internal"]
					command: ["--config", "/stackkit/game-data/config.yml"]
					environment: {TZ: "UTC", WINGS_UID: "988", WINGS_GID: "988", WINGS_USERNAME: "pterodactyl"}
					// ADR-0043: the one component that owns game containers.
					dockerLifecycleOwner: {daemonRef: "docker-default", policyProfile: "docker-game-node-lifecycle"}
					volumes: [
						for allocation in _architectureV2GameInfrastructure.storageAllocation.allocations if allocation.componentRef == "wings" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
							if allocation.volumeRef == "data" {selfPath: true}
						},
					]
					health: {kind: "image"}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
			]
		}
		renderUnits: [{
			id: "pterodactyl", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/pterodactyl/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:a4eeeece20a25a8a41e3bacc209b4dbbe1d3ff6e6bfd56c9326ac057a4463769"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: _architectureV2PterodactylSecretSlots
			outputs: ["workloads/pterodactyl/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}
			requiresInterfaces: [{
				id:       "docker-game-node-lifecycle"
				kind:     "docker-socket-direct-v1"
				protocol: "docker-engine"
				version:  "v1"
				endpoint: {visibility: "node-local", transport: "unix-socket", pathSource: "daemon-binding"}
				scopes: ["docker-api:full"]
				coLocation:    "same-node"
				daemonRef:     "docker-default"
				policyProfile: "docker-game-node-lifecycle"
			}]
			serviceEndpoints: [{
				serviceRef:        "game", upstreamProtocol: "http", targetPort: 80
				requiredPrivilege: "user", ingressAuth:      "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "pterodactyl-panel-http"
				data: {bindingRef: _architectureV2GameInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2GameInfrastructure.dataBinding.classes, locality: _architectureV2GameInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2PterodactylTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:72697f2471dbafff7f7cd938c36e4f89393862fc28d19ac1d61c603afd3e010f", unitRefs: ["pterodactyl"], artifactRefs: ["pterodactyl-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PterodactylSecretSlots, planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:a92e513ff795fb638fa85451c5b55b26ac9ecbfeb62a27cd12090f135095305a", unitRefs: ["pterodactyl"], artifactRefs: ["pterodactyl-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PterodactylSecretSlots, planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["pterodactyl", "terramate-stack"], artifactRefs: ["pterodactyl-workload-bundle", _architectureV2PterodactylTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PterodactylSecretSlots, planInputRefs: []},
		]
		realizationSupport: _architectureV2PterodactylSupport
		health: [{id: "pterodactyl-panel-http", phase: "continuous", kind: "http", path: "/auth/login", port: 80, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["pterodactyl-generated-runtime-contract", "pterodactyl-wings-lifecycle-owner-governance"]
	},
	{
		metadata: {
			id:          "stackkits-calagopus-runtime"
			version:     "1.0.0"
			description: "Calagopus Panel with PostgreSQL and Valkey plus the Calagopus Wings node daemon, which owns game-server containers through a governed Docker approval (ADR-0043, ADR-0048)."
		}
		role:        "workload"
		providerRef: "stackkits-calagopus"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2CalagopusComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2CalagopusPanelImage
			entryComponentRef: "panel"
			components: [
				{
					id:    "panel", role: "application", lifecycle: "daemon"
					image: _architectureV2CalagopusPanelImage
					dependsOn: ["panel-cache", "panel-database"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/sh", "/stackkit/panel-entrypoint.sh"]
					// The Panel forwards the console to Wings itself (ADR-0048).
					environment: {
						TZ:                       "UTC"
						PORT:                     "8000"
						REDIS_URL:                "redis://panel-cache"
						DATABASE_MIGRATE:         "true"
						APP_PRIMARY:              "true"
						APP_LOG_DIRECTORY:        "/var/log/calagopus"
						APP_ENABLE_WINGS_PROXY:   "true"
						APP_USE_DECRYPTION_CACHE: "false"
						APP_USE_INTERNAL_CACHE:   "true"
					}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "encryption-key", target: "/run/secrets/encryption-key", pathEnvironment: "STACKKIT_ENCRYPTION_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "http", path: "/", port: 8000}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
				{
					id:    "panel-database", role: "database", lifecycle: "daemon"
					image: _architectureV2CalagopusDatabaseImage
					dependsOn: [], networkRefs: ["game-internal"]
					environment: {POSTGRES_DB: "panel", POSTGRES_USER: "panel"}
					secretEnvironment: {POSTGRES_PASSWORD: "database-password"}
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-database" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "command", command: ["pg_isready", "-U", "panel", "-d", "panel"]}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
				{
					id:    "panel-cache", role: "cache", lifecycle: "daemon"
					image: _architectureV2CalagopusCacheImage
					dependsOn: [], networkRefs: ["game-internal"]
					command: ["valkey-server"]
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-cache" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "command", command: ["valkey-cli", "ping"]}
					resources: {memoryLimit: "256m", memoryReservation: "64m"}
				},
				{
					// Creates the owner and finishes the first-run wizard.
					id:    "panel-bootstrap", role: "database-init", lifecycle: "one-shot"
					image: _architectureV2CalagopusPanelImage
					dependsOn: ["panel"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/sh"]
					command: ["/stackkit/bootstrap-owner.sh"]
					environment: {
						TZ:                       "UTC"
						PORT:                     "8000"
						REDIS_URL:                "redis://panel-cache"
						DATABASE_MIGRATE:         "true"
						APP_PRIMARY:              "true"
						APP_LOG_DIRECTORY:        "/var/log/calagopus"
						APP_ENABLE_WINGS_PROXY:   "true"
						APP_USE_DECRYPTION_CACHE: "false"
						APP_USE_INTERNAL_CACHE:   "true"
					}
					ownerEnvironment: {STACKKIT_OWNER_EMAIL: "email"}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "encryption-key", target: "/run/secrets/encryption-key", pathEnvironment: "STACKKIT_ENCRYPTION_KEY_FILE", uid: 0, gid: 0},
						{slot: "owner-password", target: "/run/secrets/owner-password", pathEnvironment: "STACKKIT_OWNER_PASSWORD_FILE", uid: 0, gid: 0},
					]
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-bootstrap" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "completion"}
				},
				{
					// Writes the custody keys as Calagopus key digests.
					id:    "panel-keys", role: "database-init", lifecycle: "one-shot"
					image: _architectureV2CalagopusDatabaseImage
					dependsOn: ["panel-bootstrap"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/sh"]
					command: ["/stackkit/keys.sh"]
					environment: {PGHOST: "panel-database", PGUSER: "panel", PGDATABASE: "panel"}
					ownerEnvironment: {STACKKIT_OWNER_EMAIL: "email"}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "application-api-key", target: "/run/secrets/application-api-key", pathEnvironment: "STACKKIT_APPLICATION_API_KEY_FILE", uid: 0, gid: 0},
						{slot: "client-api-key", target: "/run/secrets/client-api-key", pathEnvironment: "STACKKIT_CLIENT_API_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel-keys" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "completion"}
				},
				{
					// Converges location, node, allocations and Eggs, then
					// enrolls Wings once.
					id:    "wings-bootstrap", role: "database-init", lifecycle: "one-shot"
					image: _architectureV2CalagopusWingsImage
					dependsOn: ["panel-keys"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/sh"]
					command: ["/stackkit/node.sh"]
					secretFiles: [
						{slot: "application-api-key", target: "/run/secrets/application-api-key", pathEnvironment: "STACKKIT_APPLICATION_API_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [
						{id: "stackkit", target: "/stackkit", class: "cache", backup: false},
						{id: "data", target: "/stackkit/game-data", class: "persistent", backup: true, sharedFrom: {componentRef: "wings", volumeRef: "data"}},
					]
					health: {kind: "completion"}
				},
				{
					id:    "wings", role: "application", lifecycle: "daemon"
					image: _architectureV2CalagopusWingsImage
					dependsOn: ["wings-bootstrap"]
					networkRefs: ["game-internal"]
					// Wings hands its data path to the Docker daemon, so its root
					// is the host path the executor exports (ADR-0043).
					entrypoint: ["/bin/sh", "-c", "export CALAGOPUS_SYSTEM_ROOT_DIRECTORY=\"$STACKKIT_GAME_DATA_HOST_PATH\" CALAGOPUS_SYSTEM_PASSWD_DIRECTORY=\"$STACKKIT_GAME_DATA_HOST_PATH/passwd\"; exec /usr/bin/calagopus-wings \"$@\"", "calagopus-wings"]
					command: ["--config", "/stackkit/game-data/config.yml"]
					// No host-network firewall helper, no Panel-pushed
					// configuration or binary, a bridge name within 15
					// characters (ADR-0048).
					environment: {
						TZ:                                             "UTC"
						WINGS_UID:                                      "988"
						WINGS_GID:                                      "988"
						WINGS_USERNAME:                                 "calagopus"
						CALAGOPUS_DOCKER_FIREWALL_BACKEND:              "disabled"
						CALAGOPUS_SYSTEM_PASSWD_ENABLED:                "true"
						CALAGOPUS_IGNORE_PANEL_CONFIG_UPDATES:          "true"
						CALAGOPUS_IGNORE_PANEL_WINGS_UPGRADES:          "true"
						CALAGOPUS_DOCKER_NETWORK_NAME:                  "sk_game_nw"
						CALAGOPUS_DOCKER_NETWORK_MODE:                  "sk_game_nw"
						CALAGOPUS_DOCKER_NETWORK_INTERFACE:             "10.213.0.1"
						CALAGOPUS_DOCKER_NETWORK_INTERFACES_V4_SUBNET:  "10.213.0.0/24"
						CALAGOPUS_DOCKER_NETWORK_INTERFACES_V4_GATEWAY: "10.213.0.1"
					}
					dockerLifecycleOwner: {daemonRef: "docker-default", policyProfile: "docker-game-node-lifecycle"}
					volumes: [
						for allocation in _architectureV2CalagopusGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "wings" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
							if allocation.volumeRef == "data" {selfPath: true}
						},
					]
					health: {kind: "image"}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
			]
		}
		renderUnits: [{
			id: "calagopus", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/calagopus/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:2415872ef92a143a45d629218ddac23252b4798b1f1574d1dee9c1900f86be15"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: _architectureV2CalagopusSecretSlots
			outputs: ["workloads/calagopus/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}
			requiresInterfaces: [{
				id:       "docker-game-node-lifecycle"
				kind:     "docker-socket-direct-v1"
				protocol: "docker-engine"
				version:  "v1"
				endpoint: {visibility: "node-local", transport: "unix-socket", pathSource: "daemon-binding"}
				scopes: ["docker-api:full"]
				coLocation:    "same-node"
				daemonRef:     "docker-default"
				policyProfile: "docker-game-node-lifecycle"
			}]
			serviceEndpoints: [{
				serviceRef:        "game", upstreamProtocol: "http", targetPort: 8000
				requiredPrivilege: "user", ingressAuth:      "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "calagopus-panel-http"
				data: {bindingRef: _architectureV2CalagopusGameInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2CalagopusGameInfrastructure.dataBinding.classes, locality: _architectureV2CalagopusGameInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2CalagopusTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:e1b77536b3a5e5f2b16bb211d8ff144f447c474642632445c72f514465d7a3ef", unitRefs: ["calagopus"], artifactRefs: ["calagopus-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2CalagopusSecretSlots, planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:e1a7c8de60103ddd1815f8ff4ed6ddbf97e2a14b76d207b36f7f4b87a28c0ae2", unitRefs: ["calagopus"], artifactRefs: ["calagopus-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2CalagopusSecretSlots, planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["calagopus", "terramate-stack"], artifactRefs: ["calagopus-workload-bundle", _architectureV2CalagopusTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2CalagopusSecretSlots, planInputRefs: []},
		]
		realizationSupport: _architectureV2CalagopusSupport
		health: [{id: "calagopus-panel-http", phase: "continuous", kind: "http", path: "/", port: 8000, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["calagopus-generated-runtime-contract", "calagopus-wings-lifecycle-owner-governance"]
	},
	{
		metadata: {
			id:          "stackkits-pelican-runtime"
			version:     "1.0.0"
			description: "Pelican Panel (upstream beta) with SQLite plus the Pelican Wings node daemon, which owns game-server containers through a governed Docker approval (ADR-0043, ADR-0048)."
		}
		role:        "workload"
		providerRef: "stackkits-pelican"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2PelicanComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2PelicanPanelImage
			entryComponentRef: "panel"
			components: [
				{
					id:    "panel", role: "application", lifecycle: "daemon"
					image: _architectureV2PelicanPanelImage
					dependsOn: []
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/ash", "/stackkit/panel-entrypoint.sh"]
					command: ["supervisord", "-n", "-c", "/etc/supervisord.conf"]
					environment: {
						APP_ENV:          "production"
						APP_DEBUG:        "false"
						APP_INSTALLED:    "true"
						APP_TIMEZONE:     "UTC"
						DB_CONNECTION:    "sqlite"
						CACHE_STORE:      "file"
						SESSION_DRIVER:   "file"
						QUEUE_CONNECTION: "database"
						MAIL_MAILER:      "log"
						BEHIND_PROXY:     "true"
						TRUSTED_PROXIES:  "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
						PHP_INI_SCAN_DIR: ":/tmp/stackkit/php"
					}
					secretFiles: [
						{slot: "app-key", target: "/run/secrets/app-key", pathEnvironment: "STACKKIT_APP_KEY_FILE", uid: 82, gid: 82},
					]
					// The Panel reaches its node under its own route host on
					// loopback, so console and API calls never cross the router.
					routeHostLoopback: true
					volumes: [
						for allocation in _architectureV2PelicanGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "panel" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
						},
					]
					health: {kind: "http", path: "/up", port: 80}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
				{
					// Runs as root: it writes Wings' configuration (ADR-0048).
					id:    "panel-bootstrap", role: "database-init", lifecycle: "one-shot"
					image: _architectureV2PelicanPanelImage
					dependsOn: ["panel"]
					networkRefs: ["game-internal"]
					entrypoint: ["/bin/ash"]
					command: ["/stackkit/bootstrap.sh"]
					environment: {
						APP_ENV:          "production"
						APP_DEBUG:        "false"
						APP_INSTALLED:    "true"
						APP_TIMEZONE:     "UTC"
						DB_CONNECTION:    "sqlite"
						CACHE_STORE:      "file"
						SESSION_DRIVER:   "file"
						QUEUE_CONNECTION: "database"
						MAIL_MAILER:      "log"
						BEHIND_PROXY:     "true"
						TRUSTED_PROXIES:  "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
						PHP_INI_SCAN_DIR: ":/tmp/stackkit/php"
					}
					ownerEnvironment: {STACKKIT_OWNER_EMAIL: "email"}
					secretFiles: [
						{slot: "app-key", target: "/run/secrets/app-key", pathEnvironment: "STACKKIT_APP_KEY_FILE", uid: 0, gid: 0},
						{slot: "owner-password", target: "/run/secrets/owner-password", pathEnvironment: "STACKKIT_OWNER_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "application-api-key", target: "/run/secrets/application-api-key", pathEnvironment: "STACKKIT_APPLICATION_API_KEY_FILE", uid: 0, gid: 0},
						{slot: "client-api-key", target: "/run/secrets/client-api-key", pathEnvironment: "STACKKIT_CLIENT_API_KEY_FILE", uid: 0, gid: 0},
					]
					volumes: [
						{id: "stackkit", target: "/stackkit", class: "cache", backup: false},
						{id: "panel-data", target: "/pelican-data", class: "persistent", backup: true, sharedFrom: {componentRef: "panel", volumeRef: "data"}},
						{id: "data", target: "/stackkit/game-data", class: "persistent", backup: true, sharedFrom: {componentRef: "wings", volumeRef: "data"}},
					]
					health: {kind: "completion"}
				},
				{
					id:    "wings", role: "application", lifecycle: "daemon"
					image: _architectureV2PelicanWingsImage
					dependsOn: ["panel-bootstrap"]
					networkRefs: ["game-internal"]
					command: ["/usr/bin/wings", "--config", "/stackkit/game-data/config.yml"]
					environment: {TZ: "UTC", WINGS_UID: "988", WINGS_GID: "988", WINGS_USERNAME: "pelican"}
					dockerLifecycleOwner: {daemonRef: "docker-default", policyProfile: "docker-game-node-lifecycle"}
					volumes: [
						for allocation in _architectureV2PelicanGameInfrastructure.storageAllocation.allocations if allocation.componentRef == "wings" {
							id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
							if allocation.volumeRef == "data" {selfPath: true}
						},
					]
					health: {kind: "image"}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
			]
		}
		renderUnits: [{
			id: "pelican", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/pelican/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:9dddd91cb3cae2a0bbc7db698d98102c5baad8f10d6c348929bffb20dfc35e82"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: _architectureV2PelicanSecretSlots
			outputs: ["workloads/pelican/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-daemon", daemonRef: "docker-default"}
			requiresInterfaces: [{
				id:       "docker-game-node-lifecycle"
				kind:     "docker-socket-direct-v1"
				protocol: "docker-engine"
				version:  "v1"
				endpoint: {visibility: "node-local", transport: "unix-socket", pathSource: "daemon-binding"}
				scopes: ["docker-api:full"]
				coLocation:    "same-node"
				daemonRef:     "docker-default"
				policyProfile: "docker-game-node-lifecycle"
			}]
			serviceEndpoints: [{
				serviceRef:        "game", upstreamProtocol: "http", targetPort: 80
				requiredPrivilege: "user", ingressAuth:      "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site", healthRef: "pelican-panel-http"
				data: {bindingRef: _architectureV2PelicanGameInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2PelicanGameInfrastructure.dataBinding.classes, locality: _architectureV2PelicanGameInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2PelicanTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:3b9ccaf901c0a8d69c1c94dce64ceaaae9913f5ada837c9b02bae947a7cf2bba", unitRefs: ["pelican"], artifactRefs: ["pelican-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PelicanSecretSlots, planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:318fedc313af90a4416024bfba13cfeba80a43a982e138a1806282d56c00f1ae", unitRefs: ["pelican"], artifactRefs: ["pelican-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PelicanSecretSlots, planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["pelican", "terramate-stack"], artifactRefs: ["pelican-workload-bundle", _architectureV2PelicanTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: _architectureV2PelicanSecretSlots, planInputRefs: []},
		]
		realizationSupport: _architectureV2PelicanSupport
		health: [{id: "pelican-panel-http", phase: "continuous", kind: "http", path: "/up", port: 80, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["pelican-generated-runtime-contract", "pelican-wings-lifecycle-owner-governance"]
	},
	{
		metadata: {
			id:          "stackkits-emby-runtime"
			version:     "1.0.0"
			description: "Emby media server bound to one selected site; the media library volume is owner-custodied and not a StackKits backup source."
		}
		role:        "workload"
		providerRef: "stackkits-emby"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2EmbyComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "emby"
			components: [{
				id: "emby", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/emby/embyserver:4.10.0.40"
					digest: "sha256:3aafff933d3f28d23ed0bc201022abe71c0aa80deb17177566c726b9bbc686c6"
				}
				dependsOn: []
				networkRefs: ["emby-internal"]
				volumes: [for allocation in _architectureV2MediaEmbyInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/emby/System/Ping", port: 8096}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id:          "emby"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/emby/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:f73295025c0f1c638eedea36c02247f3663e506e0de3a73d120e7f8fe93e417c"
			publicInputRefs: ["delivery-route", "storage-roots"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {targetRef: "storage-roots", sourceRef: "storage.hostRoots", valueType: "host-storage-roots-v1", cardinality: "single", required: true}]
			secretInputRefs: []
			outputs: ["workloads/emby/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "media"
				upstreamProtocol: "http"
				targetPort:       8096
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "emby-http"
				data: {
					bindingRef:      _architectureV2MediaEmbyInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2MediaEmbyInfrastructure.dataBinding.classes
					locality:        _architectureV2MediaEmbyInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2EmbyTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:f4cc3429148975e7741e8a55171d5a9d0138d67ec7b4ef42732ede51d7b53af8"
				unitRefs: ["emby"], artifactRefs: ["emby-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:47ffd0559451c9da935a2e115b3a7a139aef279e271c8389c8fc276674e6c9b9"
				unitRefs: ["emby"], artifactRefs: ["emby-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["emby", "terramate-stack"], artifactRefs: ["emby-workload-bundle", _architectureV2EmbyTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2EmbySupport
		health: [{
			id:             "emby-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/emby/System/Ping"
			port:           8096
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["emby-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-navidrome-runtime"
			version:     "1.0.0"
			description: "Music streaming through Navidrome from the owner-custodied media library, selected in addition to the media workload."
		}
		role:        "workload"
		providerRef: "stackkits-navidrome"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2NavidromeComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "navidrome"
			components: [{
				id: "navidrome", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/deluan/navidrome:0.64.2"
					digest: "sha256:38dc2727bfcfd5ede290f8ada114fc90368146f265ae4701ddddbcbe2a44ee52"
				}
				dependsOn: []
				networkRefs: ["navidrome-internal"]
				environment: {ND_DATAFOLDER: "/data", ND_MUSICFOLDER: "/music"}
				volumes: [for allocation in _architectureV2NavidromeInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/ping", port: 4533}
				resources: {memoryLimit: "512m", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "navidrome"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/navidrome/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:1822b405ae7068bf29ba9d5c62bd7b75cc6eef4065610b11f95d911eafba7150"
			publicInputRefs: ["delivery-route", "storage-roots"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {targetRef: "storage-roots", sourceRef: "storage.hostRoots", valueType: "host-storage-roots-v1", cardinality: "single", required: true}]
			secretInputRefs: []
			outputs: ["workloads/navidrome/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "media-music"
				upstreamProtocol: "http"
				targetPort:       4533
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "navidrome-http"
				data: {
					bindingRef:      _architectureV2NavidromeInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2NavidromeInfrastructure.dataBinding.classes
					locality:        _architectureV2NavidromeInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2NavidromeTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:f4cc3429148975e7741e8a55171d5a9d0138d67ec7b4ef42732ede51d7b53af8"
				unitRefs: ["navidrome"], artifactRefs: ["navidrome-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:47ffd0559451c9da935a2e115b3a7a139aef279e271c8389c8fc276674e6c9b9"
				unitRefs: ["navidrome"], artifactRefs: ["navidrome-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["navidrome", "terramate-stack"], artifactRefs: ["navidrome-workload-bundle", _architectureV2NavidromeTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2NavidromeSupport
		health: [{
			id:             "navidrome-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/ping"
			port:           4533
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["navidrome-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-audiobookshelf-runtime"
			version:     "1.0.0"
			description: "Audiobooks and podcasts through Audiobookshelf from the owner-custodied media library, selected in addition to the media workload."
		}
		role:        "workload"
		providerRef: "stackkits-audiobookshelf"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2AudiobookshelfComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "audiobookshelf"
			components: [{
				id: "audiobookshelf", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/advplyr/audiobookshelf:2.36.1"
					digest: "sha256:3528a93b6442ffe54bd46771bbbab7c97084e1101071586d9dc2254f30bb4358"
				}
				dependsOn: []
				networkRefs: ["audiobookshelf-internal"]
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["NODE_EXTRA_CA_CERTS"]}
				// Owner setup configures authentication through the upstream API;
				// the client template fixes the frontend's dedicated-host URL base.
				pocketIDClient: {
					callbackURLs: ["{{origin}}/auth/openid/callback", "{{origin}}/auth/openid/mobile-redirect"]
					environment: {ROUTER_BASE_PATH: ""}
				}
				volumes: [for allocation in _architectureV2AudiobookshelfInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/healthcheck", port: 80}
				resources: {memoryLimit: "1g", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "audiobookshelf"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/audiobookshelf/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:c9dede4af9fcd261018e2df176e7f3e586e8a6e6acc7076144a46d23fa63e2a4"
			publicInputRefs: ["delivery-route", "storage-roots"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {targetRef: "storage-roots", sourceRef: "storage.hostRoots", valueType: "host-storage-roots-v1", cardinality: "single", required: true}]
			secretInputRefs: []
			outputs: ["workloads/audiobookshelf/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "media-audiobooks"
				upstreamProtocol: "http"
				targetPort:       80
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "audiobookshelf-http"
				data: {
					bindingRef:      _architectureV2AudiobookshelfInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2AudiobookshelfInfrastructure.dataBinding.classes
					locality:        _architectureV2AudiobookshelfInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2AudiobookshelfTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:f4cc3429148975e7741e8a55171d5a9d0138d67ec7b4ef42732ede51d7b53af8"
				unitRefs: ["audiobookshelf"], artifactRefs: ["audiobookshelf-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:47ffd0559451c9da935a2e115b3a7a139aef279e271c8389c8fc276674e6c9b9"
				unitRefs: ["audiobookshelf"], artifactRefs: ["audiobookshelf-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["audiobookshelf", "terramate-stack"], artifactRefs: ["audiobookshelf-workload-bundle", _architectureV2AudiobookshelfTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2AudiobookshelfSupport
		health: [{
			id:             "audiobookshelf-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthcheck"
			port:           80
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["audiobookshelf-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-esphome-runtime"
			version:     "1.0.0"
			description: "ESPHome dashboard that builds and updates firmware for ESP devices reporting to Home Assistant, selected in addition to the smart-home workload."
		}
		role:        "workload"
		providerRef: "stackkits-esphome"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ESPHomeComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "esphome"
			components: [{
				id: "esphome", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/esphome/esphome:2026.9.0"
					digest: "sha256:f6509fcf917a732fd80058567b237d5b9286b9dc6c8dde1b655fbb69ebd600ad"
				}
				dependsOn: []
				networkRefs: ["esphome-internal"]
				volumes: [for allocation in _architectureV2ESPHomeInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/", port: 6052}
				resources: {memoryLimit: "2g", memoryReservation: "256m"}
			}]
		}
		renderUnits: [{
			id:          "esphome"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/esphome/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:084ad6fb66a661f15acb9dc92a90007984897de0b55666692f68f2c58f58d81b"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/esphome/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "smart-home-esphome"
				upstreamProtocol: "http"
				targetPort:       6052
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "esphome-http"
				data: {
					bindingRef:      _architectureV2ESPHomeInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2ESPHomeInfrastructure.dataBinding.classes
					locality:        _architectureV2ESPHomeInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ESPHomeTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["esphome"], artifactRefs: ["esphome-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["esphome"], artifactRefs: ["esphome-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["esphome", "terramate-stack"], artifactRefs: ["esphome-workload-bundle", _architectureV2ESPHomeTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ESPHomeSupport
		health: [{
			id:             "esphome-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/"
			port:           6052
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["esphome-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-euro-office-runtime"
			version:     "1.0.0"
			description: "Euro-Office Document Server for browser editing of documents, spreadsheets and presentations, selected in addition to the files workload and connected to Nextcloud through the eurooffice-nextcloud app."
		}
		role:        "workload"
		providerRef: "stackkits-euro-office"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2EuroofficeComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "euro-office"
			components: [{
				id: "euro-office", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/euro-office/documentserver:v9.3.4-hotfix.1"
					digest: "sha256:889e681923d2dcc8bdfb92fe128d10e185fcff880d302b6a0c0c7bf339499290"
				}
				dependsOn: []
				networkRefs: ["euro-office-internal"]
				peerNetworks: [{workloadRef: "files", networkRef: "nextcloud-internal"}]
				environment: {
					ALLOW_PRIVATE_IP_ADDRESS: "true"
					JWT_ENABLED:              "true"
					JWT_HEADER:               "Authorization"
				}
				secretEnvironment: {JWT_SECRET: "jwt-secret"}
				volumes: [for allocation in _architectureV2EuroofficeInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/healthcheck", port: 80}
				resources: {memoryLimit: "4g", memoryReservation: "2g"}
			}]
		}
		renderUnits: [{
			id:          "euro-office"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/euro-office/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:bd9ae2ef7a2afddd43ee5a76bf12f6242c457fe77ab07a1df01fa1dae4f33566"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["jwt-secret"]
			outputs: ["workloads/euro-office/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "files-office"
				upstreamProtocol: "http"
				targetPort:       80
				ingressAuth:      "native"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "euro-office-http"
				data: {
					bindingRef:      _architectureV2EuroofficeInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2EuroofficeInfrastructure.dataBinding.classes
					locality:        _architectureV2EuroofficeInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2EuroofficeTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["euro-office"], artifactRefs: ["euro-office-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["jwt-secret"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["euro-office"], artifactRefs: ["euro-office-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["jwt-secret"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["euro-office", "terramate-stack"], artifactRefs: ["euro-office-workload-bundle", _architectureV2EuroofficeTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["jwt-secret"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2EuroofficeSupport
		health: [{
			id:             "euro-office-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/healthcheck"
			port:           80
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["euro-office-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-mosquitto-runtime"
			version:     "1.0.0"
			description: "Eclipse Mosquitto MQTT broker for Home Assistant, Zigbee2MQTT and ESPHome devices, selected in addition to the smart-home workload."
		}
		role:        "workload"
		providerRef: "stackkits-mosquitto"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2MosquittoComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "mosquitto"
			components: [{
				id: "mosquitto", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/library/eclipse-mosquitto:2.1.2-alpine"
					digest: "sha256:38c0da4f2ef84284d47b3b3eeea1cb3bdeabe81ee10caf0cd5c5ff61ee3ea408"
				}
				dependsOn: []
				networkRefs: ["mosquitto-internal"]
				peerNetworks: [{workloadRef: "smart-home", networkRef: "home-assistant-internal"}]
				command: ["/bin/sh", "-ec", "printf 'per_listener_settings true\\npersistence true\\npersistence_location /mosquitto/data/\\nlistener 1883\\nallow_anonymous false\\npassword_file /mosquitto/data/passwd\\nlistener 8080\\nprotocol http_api\\nallow_anonymous true\\n' > /mosquitto/data/mosquitto.conf && password=$(cat \"$MQTT_PASSWORD_FILE\") && rm -f /mosquitto/data/passwd && mosquitto_passwd -b -c /mosquitto/data/passwd stackkit \"$password\" && chown mosquitto:mosquitto /mosquitto/data/mosquitto.conf /mosquitto/data/passwd && exec mosquitto -c /mosquitto/data/mosquitto.conf"]
				// The governed command reads the password from its custody file.
				// It runs on every container start: mosquitto_passwd -c refuses
				// an existing file, so the previous password file goes first and
				// the custody value is authoritative after each restart.
				secretFiles: [{slot: "mqtt-password", target: "/run/secrets/mqtt-password", pathEnvironment: "MQTT_PASSWORD_FILE", uid: 0, gid: 0}]
				lanListeners: [{port: 1883, protocol: "tcp", settingRef: "lan-listener"}]
				volumes: [for allocation in _architectureV2MosquittoInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/api/v1/systree", port: 8080}
				resources: {memoryLimit: "128m", memoryReservation: "32m"}
			}]
		}
		renderUnits: [{
			id:          "mosquitto"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/mosquitto/bundle/v3.json"
			version:      "3.0.0"
			contractHash: "sha256:45feb541abaa53eedaaa0be86359fe99dfc138f2734cb933f5aace6b61832189"
			publicInputRefs: ["delivery-route", "lan-listener", "home-assistant-link", "compute-profile"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {
				targetRef: "compute-profile", sourceRef:             "modules.computeProfileBinding"
				valueType: "module-compute-profile-v1", cardinality: "single", required: true
			}]
			secretInputRefs: ["mqtt-password"]
			outputs: ["workloads/mosquitto/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "smart-home-mqtt"
				upstreamProtocol: "http"
				targetPort:       8080
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "mosquitto-http"
				data: {
					bindingRef:      _architectureV2MosquittoInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2MosquittoInfrastructure.dataBinding.classes
					locality:        _architectureV2MosquittoInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2MosquittoTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["mosquitto"], artifactRefs: ["mosquitto-workload-bundle"]
				publicInputRefs: ["delivery-route", "lan-listener", "home-assistant-link", "compute-profile"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["mosquitto"], artifactRefs: ["mosquitto-workload-bundle"]
				publicInputRefs: ["delivery-route", "lan-listener", "home-assistant-link", "compute-profile"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["mosquitto", "terramate-stack"], artifactRefs: ["mosquitto-workload-bundle", _architectureV2MosquittoTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "lan-listener", "home-assistant-link", "compute-profile"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2MosquittoSupport
		health: [{
			id:             "mosquitto-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/v1/systree"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["mosquitto-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-zigbee2mqtt-runtime"
			version:     "1.0.0"
			description: "Zigbee2MQTT bridge that exposes Zigbee devices to Home Assistant over MQTT, selected in addition to the smart-home workload with an owner-chosen Zigbee adapter."
		}
		role:        "workload"
		providerRef: "stackkits-zigbee2mqtt"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2Zigbee2mqttComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "zigbee2mqtt"
			components: [{
				id: "zigbee2mqtt", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/koenkk/zigbee2mqtt:2.14.1"
					digest: "sha256:fef0de769dcd04c27b3a6d277b61046eb96284bdd4198dcb1687c3a01b3020f3"
				}
				dependsOn: []
				networkRefs: ["zigbee2mqtt-internal"]
				environment: {ZIGBEE2MQTT_DATA: "/app/data", ZIGBEE2MQTT_CONFIG_SERIAL_PORT: "/dev/zigbee", ZIGBEE2MQTT_CONFIG_FRONTEND_ENABLED: "true", ZIGBEE2MQTT_CONFIG_FRONTEND_PORT: "8080", ZIGBEE2MQTT_CONFIG_HOMEASSISTANT_ENABLED: "true", ZIGBEE2MQTT_CONFIG_MQTT_USER: "stackkit", Z2M_ONBOARD_NO_SERVER: "1"}
				secretEnvironment: {ZIGBEE2MQTT_CONFIG_MQTT_PASSWORD: "mqtt-password"}
				devicePassthrough: {settingRef: "usb-device", target: "/dev/zigbee"}
				volumes: [for allocation in _architectureV2Zigbee2mqttInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/", port: 8080}
				resources: {memoryLimit: "512m", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "zigbee2mqtt"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/zigbee2mqtt/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:411b2ac6de886cb069361aed21f5524e42a7c15ab7f91fa8c96c0542beaf4410"
			publicInputRefs: ["delivery-route", "usb-device", "mqtt-server", "zigbee-adapter"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["mqtt-password"]
			outputs: ["workloads/zigbee2mqtt/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "smart-home-zigbee"
				upstreamProtocol: "http"
				targetPort:       8080
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "zigbee2mqtt-http"
				data: {
					bindingRef:      _architectureV2Zigbee2mqttInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2Zigbee2mqttInfrastructure.dataBinding.classes
					locality:        _architectureV2Zigbee2mqttInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2Zigbee2mqttTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["zigbee2mqtt"], artifactRefs: ["zigbee2mqtt-workload-bundle"]
				publicInputRefs: ["delivery-route", "usb-device", "mqtt-server", "zigbee-adapter"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["zigbee2mqtt"], artifactRefs: ["zigbee2mqtt-workload-bundle"]
				publicInputRefs: ["delivery-route", "usb-device", "mqtt-server", "zigbee-adapter"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["zigbee2mqtt", "terramate-stack"], artifactRefs: ["zigbee2mqtt-workload-bundle", _architectureV2Zigbee2mqttTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "usb-device", "mqtt-server", "zigbee-adapter"], secretInputRefs: ["mqtt-password"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2Zigbee2mqttSupport
		health: [{
			id:             "zigbee2mqtt-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/"
			port:           8080
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["zigbee2mqtt-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-immich-public-proxy-runtime"
			version:     "1.0.0"
			description: "Immich Public Proxy serving only the share links the owner creates in Immich to people without an account, selected in addition to the photos workload."
		}
		role:        "workload"
		providerRef: "stackkits-immich-public-proxy"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ImmichPublicProxyComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "immich-public-proxy"
			components: [{
				id: "immich-public-proxy", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/alangrainger/immich-public-proxy:3.4.0"
					digest: "sha256:b442829bb99e25f39e2979bb45bb12a6db991d98a1cd90938799b84ab262692a"
				}
				dependsOn: []
				networkRefs: ["immich-public-proxy-internal"]
				peerNetworks: [{workloadRef: "photos", networkRef: "immich-internal"}]
				environment: {IMMICH_URL: "http://immich-server:2283"}
				health: {kind: "http", path: "/share/healthcheck", port: 3000}
				resources: {memoryLimit: "256m", memoryReservation: "64m"}
			}]
		}
		renderUnits: [{
			id:          "immich-public-proxy"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/immich-public-proxy/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:ae9a376446bcdd01baaa8f77617b485f769edd78b715b72cd582dfe7047a95ea"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/immich-public-proxy/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "photos-share"
				upstreamProtocol: "http"
				targetPort:       3000
				ingressAuth:      "native"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "immich-public-proxy-http"
			}]
		}, _architectureV2ImmichPublicProxyTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["immich-public-proxy"], artifactRefs: ["immich-public-proxy-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["immich-public-proxy"], artifactRefs: ["immich-public-proxy-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["immich-public-proxy", "terramate-stack"], artifactRefs: ["immich-public-proxy-workload-bundle", _architectureV2ImmichPublicProxyTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ImmichPublicProxySupport
		health: [{
			id:             "immich-public-proxy-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/share/healthcheck"
			port:           3000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["immich-public-proxy-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-immich-kiosk-runtime"
			version:     "1.0.0"
			description: "Immich Kiosk slideshow for photo frames and TVs, selected in addition to the photos workload; it reads Immich with an Immich-issued API key."
		}
		role:        "workload"
		providerRef: "stackkits-immich-kiosk"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ImmichKioskComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "immich-kiosk"
			components: [{
				id: "immich-kiosk", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/damongolding/immich-kiosk:0.45.0"
					digest: "sha256:49d04d67d3cb313124bcb041a0113878c7e91f3f01eca663a3f5ba2646ec0b51"
				}
				dependsOn: []
				networkRefs: ["immich-kiosk-internal"]
				secretEnvironment: {KIOSK_IMMICH_API_KEY: "immich-api-key"}
				peerNetworks: [{workloadRef: "photos", networkRef: "immich-internal"}]
				environment: {KIOSK_IMMICH_URL: "http://immich-server:2283"}
				volumes: [for allocation in _architectureV2ImmichKioskInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/health", port: 3000}
				resources: {memoryLimit: "256m", memoryReservation: "64m"}
			}]
		}
		renderUnits: [{
			id:          "immich-kiosk"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/immich-kiosk/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:d3b9971d8c251f4fb1795df88613a57baac2cc5f10de52f973327c7b15f96b8e"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["immich-api-key"]
			outputs: ["workloads/immich-kiosk/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "photos-kiosk"
				upstreamProtocol: "http"
				targetPort:       3000
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "immich-kiosk-http"
				data: {
					bindingRef:      _architectureV2ImmichKioskInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2ImmichKioskInfrastructure.dataBinding.classes
					locality:        _architectureV2ImmichKioskInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ImmichKioskTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["immich-kiosk"], artifactRefs: ["immich-kiosk-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["immich-api-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["immich-kiosk"], artifactRefs: ["immich-kiosk-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["immich-api-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["immich-kiosk", "terramate-stack"], artifactRefs: ["immich-kiosk-workload-bundle", _architectureV2ImmichKioskTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["immich-api-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ImmichKioskSupport
		health: [{
			id:             "immich-kiosk-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/health"
			port:           3000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["immich-kiosk-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-immich-power-tools-runtime"
			version:     "1.0.0"
			description: "Immich Power Tools for bulk library maintenance, selected in addition to the photos workload; it uses an Immich-issued API key and the Immich database."
		}
		role:        "workload"
		providerRef: "stackkits-immich-power-tools"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2ImmichPowerToolsComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "immich-power-tools"
			components: [{
				id: "immich-power-tools", role: "application", lifecycle: "daemon"
				image: {
					ref:    "ghcr.io/immich-power-tools/immich-power-tools:0.24.0"
					digest: "sha256:0bb87c70270ee7a95848a5b8ecbd90cd850e7bdacc0f64b70e33e4524f123fa4"
				}
				dependsOn: []
				networkRefs: ["immich-power-tools-internal"]
				secretEnvironment: {IMMICH_API_KEY: "immich-api-key", DB_PASSWORD: "database-password"}
				peerNetworks: [{workloadRef: "photos", networkRef: "immich-internal"}]
				environment: {IMMICH_URL: "http://immich-server:2283", DB_HOST: "immich-postgres", DB_PORT: "5432", DB_USERNAME: "immich", DB_DATABASE_NAME: "immich"}
				volumes: [for allocation in _architectureV2ImmichPowerToolsInfrastructure.storageAllocation.allocations {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/api/health", port: 3000}
				resources: {memoryLimit: "512m", memoryReservation: "128m"}
			}]
		}
		renderUnits: [{
			id:          "immich-power-tools"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/immich-power-tools/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:f9315100fbbd9fbbaa2636f3fd9d7bc8167923a80effacb3b51f3e25d5832bcf"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: ["database-password", "immich-api-key"]
			outputs: ["workloads/immich-power-tools/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "photos-tools"
				upstreamProtocol: "http"
				targetPort:       3000
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "immich-power-tools-http"
				data: {
					bindingRef:      _architectureV2ImmichPowerToolsInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2ImmichPowerToolsInfrastructure.dataBinding.classes
					locality:        _architectureV2ImmichPowerToolsInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2ImmichPowerToolsTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:efac52c8e5f859db1840d54bf3b18d1f1f9b58fe14a52c01d7a63476b6481a56"
				unitRefs: ["immich-power-tools"], artifactRefs: ["immich-power-tools-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "immich-api-key"], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b5726cb7e278a8a0d3b083e83c41f107a8c08b200b7989c02ebc52da8bebb430"
				unitRefs: ["immich-power-tools"], artifactRefs: ["immich-power-tools-workload-bundle"]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "immich-api-key"], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["immich-power-tools", "terramate-stack"], artifactRefs: ["immich-power-tools-workload-bundle", _architectureV2ImmichPowerToolsTerramateStack.contract.id]
				publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "immich-api-key"], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2ImmichPowerToolsSupport
		health: [{
			id:             "immich-power-tools-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/api/health"
			port:           3000
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["immich-power-tools-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-jellyfin-runtime"
			version:     "1.0.0"
			description: "Jellyfin media-library contract bound to one selected site; the media library volume is owner-custodied and not a StackKits backup source."
		}
		role:        "workload"
		providerRef: "stackkits-jellyfin"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2JellyfinComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "jellyfin"
			components: [{
				id: "jellyfin", role: "application", lifecycle: "daemon"
				image: {
					ref:    "docker.io/jellyfin/jellyfin:12.1"
					digest: "sha256:78d3ea1207d1322471fcac39a614f004f2ccf7e878f95ab2977d752f07e4dd7e"
				}
				dependsOn: []
				networkRefs: ["jellyfin-internal"]
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE"]}
				pocketIDClient: {
					callbackURLs: ["{{origin}}/sso/OID/redirect/pocketid", "{{origin}}/sso/OID/r/pocketid"]
					environment: {JELLYFIN_PublishedServerUrl: "{{origin}}"}
				}
				jellyfinSSOPlugin: {
					version:   "5.1.1"
					sha256:    "sha256:db126b4763bda3a3754fa2103232fc03ef1bf929cfeda35f2e9af39c875233b1"
					sourceURL: "https://github.com/K0lin/jellyfin-plugin-sso/releases/download/v5.1.1/sso-authentication_5.1.1.zip"
				}
				volumes: [for allocation in _architectureV2MediaInfrastructure.storageAllocation.allocations if allocation.componentRef == "jellyfin" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					if allocation.volumeRef == "library" {readOnly: true}
				}]
				health: {kind: "http", path: "/health", port: 8096}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}]
		}
		renderUnits: [{
			id:          "jellyfin"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/jellyfin/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:9ae6436e4d6f64059b0686caa405d9379f776c0fe744c3793e24417a5334ccbb"
			publicInputRefs: ["delivery-route", "storage-roots"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}, {targetRef: "storage-roots", sourceRef: "storage.hostRoots", valueType: "host-storage-roots-v1", cardinality: "single", required: true}]
			secretInputRefs: []
			outputs: ["workloads/jellyfin/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "media"
				upstreamProtocol: "http"
				targetPort:       8096
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "jellyfin-http"
				data: {
					bindingRef:      _architectureV2MediaInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2MediaInfrastructure.dataBinding.classes
					locality:        _architectureV2MediaInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2JellyfinTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:f4cc3429148975e7741e8a55171d5a9d0138d67ec7b4ef42732ede51d7b53af8"
				unitRefs: ["jellyfin"], artifactRefs: ["jellyfin-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:47ffd0559451c9da935a2e115b3a7a139aef279e271c8389c8fc276674e6c9b9"
				unitRefs: ["jellyfin"], artifactRefs: ["jellyfin-workload-bundle"]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["jellyfin", "terramate-stack"], artifactRefs: ["jellyfin-workload-bundle", _architectureV2JellyfinTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "storage-roots"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2JellyfinSupport
		health: [{
			id:             "jellyfin-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/health"
			port:           8096
			timeoutSeconds: 10
			expectedStatuses: [200]
		}]
		evidence: ["jellyfin-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-home-assistant-runtime"
			version:     "1.0.0"
			description: "Home Assistant self-hosted container contract bound to one selected site; config is a StackKits backup source. Native product MCP remains /api/mcp on the same listener."
		}
		role:        "workload"
		providerRef: "stackkits-home-assistant"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		computeProfiles:       _architectureV2HomeAssistantComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:     "container"
			delivery: "application-adapter"
			engine:   "docker"
			image: [for component in components if component.id == entryComponentRef {component.image}][0]
			entryComponentRef: "home-assistant"
			components: [{
				id: "home-assistant", role: "application", lifecycle: "daemon"
				entrypoint: ["/bin/sh", "/config/stackkits-init.sh"]
				image: {
					ref:    "ghcr.io/home-assistant/home-assistant:2026.9.4"
					digest: "sha256:3e6710a7ab2a61311d9d899b719f6c3657791c63e8f4942cec4ebc42401d6b76"
				}
				dependsOn: []
				networkRefs: ["home-assistant-internal"]
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE"]}
				pocketIDClient: {
					publicClient: true
					callbackPath: "/auth/oidc/callback"
					environment: {}
					configuration: {
						target: "/config/stackkit-oidc.yaml"
						body: """
                            client_id: "{{clientId}}"
                            discovery_url: "{{issuer}}/.well-known/openid-configuration"
                            roles:
                              admin: admins
                              user: household
                            claims:
                              username: sub
                              groups: groups
                            features:
                              automatic_user_linking: false
                              force_https: true
                              default_redirect: false
                            network:
                              tls_verify: true
                              tls_ca_path: /etc/stackkit/ca-bundle.pem
                            """
					}
				}
				homeAssistantOIDC: {
					version:        "1.2.1"
					sha256:         "sha256:e5badaaacaa63cfd6fe733924a05e76d75058836190398598fb24de57cd47ccd"
					patch:          "stackkit-owner-binding-v1"
					patchSHA256:    "sha256:052c4e0b85b962a5fad74e395f250f4d5cf9eff63fa5be68fc1c4494535d1a8a"
					aiofilesSHA256: "sha256:abe311e527c862958650f9438e859c1fa7568a141b22abcd015e120e86a85695"
					joserfcSHA256:  "sha256:17e5d7a5a35e65442b05efc435a3d5d46696ffa2c8a2ed0eea6f63fc268e3224"
				}
				// Opt-in kombify notify: inert until the owner sets
				// workloads.smart-home.settings.kombify-notify to true.
				homeAssistantNotify: {settingRef: "kombify-notify", target: "/config/stackkit-notify"}
				volumes: [for allocation in _architectureV2SmartHomeInfrastructure.storageAllocation.allocations if allocation.componentRef == "home-assistant" {
					id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
				}]
				health: {kind: "http", path: "/", port: 8123}
				resources: {memoryLimit: "2g", memoryReservation: "512m"}
			}, {
				// Opt-in one-shot initializer (requires lan-discovery=true and
				// matter-server=true on a Home site). Sets 1000:1000 0700 on
				// the isolated named socket volume before matter-server or
				// home-assistant starts so unprivileged matterjs-server can
				// bind /run/matter-server/ws.sock without host root or races.
				id:               "matter-socket-init", role: "database-init", lifecycle: "one-shot"
				enabledBySetting: "matter-server"
				image: {
					ref:    "ghcr.io/home-assistant/home-assistant:2026.9.4"
					digest: "sha256:3e6710a7ab2a61311d9d899b719f6c3657791c63e8f4942cec4ebc42401d6b76"
				}
				dependsOn: []
				networkRefs: ["home-assistant-internal"]
				command: [
					"/bin/sh",
					"-ec",
					"test -d /run/matter-server && test ! -L /run/matter-server && chown 1000:1000 /run/matter-server && chmod 0700 /run/matter-server",
				]
				volumes: [{
					id:         "socket"
					target:     "/run/matter-server"
					class:      "cache"
					backup:     false
					sharedFrom: {componentRef: "matter-server", volumeRef: "socket"}
				}]
				health: {kind: "completion"}
				resources: {memoryLimit: "64m", memoryReservation: "16m"}
			}, {
				// Opt-in home-only Matter.js Server companion (requires
				// lan-discovery=true and matter-server=true on a Home site).
				// Runs in host networking for IPv6/mDNS Matter discovery while
				// binding its unauthenticated WebSocket control socket
				// exclusively to the private Unix socket (/run/matter-server/ws.sock)
				// shared only with Home Assistant's container-local loopback
				// adapter, with zero TCP listeners and the dashboard disabled.
				id:               "matter-server", role: "application", lifecycle: "daemon"
				enabledBySetting: "matter-server"
				image: {
					ref:    "ghcr.io/matter-js/matterjs-server:1.6.1"
					digest: "sha256:5591f9f65926ca4b13b34cfd9c9888cb9d9ee9f147fe0b04c8e025cbeeee0eb7"
				}
				dependsOn: ["matter-socket-init"]
				networkRefs: []
				hostNetwork: true
				environment: {
					DISABLE_DASHBOARD: "true"
					LISTEN_ADDRESS:    "/run/matter-server/ws.sock"
					LOG_LEVEL:         "info"
					NODE_OPTIONS:      "--max-old-space-size=512"
					STORAGE_PATH:      "/data"
				}
				volumes: list.Concat([
					[for allocation in _architectureV2SmartHomeInfrastructure.storageAllocation.allocations if allocation.componentRef == "matter-server" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}],
					[{id: "socket", target: "/run/matter-server", class: "cache", backup: false}],
				])
				health: {kind: "command", command: ["/usr/local/bin/healthcheck.sh"]}
				resources: {memoryLimit: "512m", memoryReservation: "128m"}
			}, {
				// Only the announcer can reach the home LAN. The renderer binds
				// its fixed program and one owner-selected RFC 1918 IPv4 address
				// after explicit opt-in (lan-discovery=true + homekit-bridge-ip).
				id: "homekit-bridge-lan", role: "application", lifecycle: "daemon"
				enabledBySetting: "homekit-bridge-ip"
				image: {
					ref:    "ghcr.io/home-assistant/home-assistant:2026.9.4"
					digest: "sha256:3e6710a7ab2a61311d9d899b719f6c3657791c63e8f4942cec4ebc42401d6b76"
				}
				dependsOn: ["home-assistant"]
				networkRefs: []
				hostNetwork: true
				volumes: [{
					id: "homekit-socket", target: "/run/stackkit-homekit", class: "cache", backup: false
					sharedFrom: {componentRef: "home-assistant", volumeRef: "homekit-socket"}
				}]
				health: {
					kind: "command"
					command: [
						"/bin/sh",
						"-ec",
						"kill -0 1 && test -d /run/stackkit-homekit && test ! -L /run/stackkit-homekit && test -r /run/stackkit-homekit && test -w /run/stackkit-homekit && test -x /run/stackkit-homekit",
					]
				}
				resources: {memoryLimit: "128m", memoryReservation: "32m"}
			}]
		}
		renderUnits: [{
			id:          "home-assistant"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/home-assistant/bundle/v2.json"
			version:      "2.0.0"
			contractHash: "sha256:85be8df2aa557985d08768758c912d0696f863166b8c77f88988596ed3b9221b"
			publicInputRefs: ["delivery-route", "kombify-notify", "lan-discovery", "matter-server", "homekit-bridge-ip"]
			inputBindings: [{
				targetRef: "delivery-route", sourceRef:                    "network.moduleRoute"
				valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null
			}]
			secretInputRefs: []
			outputs: ["workloads/home-assistant/bundle.json"]
			placement: {
				scope:       "node-local"
				cardinality: "one-per-node"
			}
			serviceEndpoints: [{
				serviceRef:       "smart-home"
				upstreamProtocol: "http"
				targetPort:       8123
				ingressAuth:      "forward-auth"
				allowedIngressProtocols: ["http", "https"]
				allowedExposures: ["local", "remote-private", "public"]
				originSelector: "control-authority-site"
				healthRef:      "home-assistant-http"
				data: {
					bindingRef:      _architectureV2SmartHomeInfrastructure.dataBinding.bindingRef
					requiredClasses: _architectureV2SmartHomeInfrastructure.dataBinding.classes
					locality:        _architectureV2SmartHomeInfrastructure.dataBinding.locality
				}
			}]
		}, _architectureV2HomeAssistantTerramateStack.unit]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:158d52e1794a9dddf5a1b6ca134c51f115a6d721b1afea22f8b89add28108695"
				unitRefs: ["home-assistant"], artifactRefs: ["home-assistant-workload-bundle"]
				publicInputRefs: ["delivery-route", "kombify-notify", "lan-discovery", "matter-server", "homekit-bridge-ip"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:d15f978c9b540c10de3c1cd311a97aed52f5bf4eef99c75ecda2c5cc0e718fb5"
				unitRefs: ["home-assistant"], artifactRefs: ["home-assistant-workload-bundle"]
				publicInputRefs: ["delivery-route", "kombify-notify", "lan-discovery", "matter-server", "homekit-bridge-ip"], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "terramate", target: "terramate", rendererRef: "stackkit"
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs: ["home-assistant", "terramate-stack"], artifactRefs: ["home-assistant-workload-bundle", _architectureV2HomeAssistantTerramateStack.contract.id]
				publicInputRefs: ["delivery-route", "kombify-notify", "lan-discovery", "matter-server", "homekit-bridge-ip"], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2HomeAssistantSupport
		health: [{
			id:             "home-assistant-http"
			phase:          "continuous"
			kind:           "http"
			path:           "/"
			port:           8123
			timeoutSeconds: 10
			// A fresh install answers 302 to /onboarding.html until native owner
			// setup completes: reachable and installed, not yet usable.
			expectedStatuses: [200, 302]
		}]
		evidence: ["home-assistant-selected-paas-runtime-contract"]
	},
	{
		metadata: {
			id:          "stackkits-coolify-runtime"
			version:     "1.0.0"
			description: "Workload-scoped Coolify adapter contract; provider lifecycle, endpoints, leases, and credential material remain outside StackKits."
		}
		role:        "platform"
		providerRef: "stackkits-coolify"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "control-authority-site"
			requiredRoles: ["worker"]
		}
		runtimeAdapter: {
			id: "coolify"
			supportedKinds: ["container"]
			supportedDeliveries: ["application-adapter"]
			operations: ["apply", "observe", "remove"]
			capabilities: ["application-setup-local-api"]
			credentialCustody: "external-owner"
			providerLifecycle: "not-owned"
			evidenceRequired:  true
		}
		runtime: {execution: "contract-handoff", kind: "control-plane", delivery: "external-control-plane"}
		renderUnits: [{
			id:          "coolify-adapter"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://platform/coolify/runtime-adapter/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:2606489918fbc55b503b305369fcb7c6efa33fc5010ab6f949ea66eef3033233"
			publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			outputs: ["platform/coolify/runtime-adapter.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:3860bf406244e848711a32034420330018147993188eeaa43fa6b7f9428cff86"
				unitRefs: ["coolify-adapter"], artifactRefs: ["coolify-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b9331740d5a3ab65809133c45bb771fa671ad9c2c74c8b504c862c542e267d09"
				unitRefs: ["coolify-adapter"], artifactRefs: ["coolify-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2CoolifyAdapterSupport
		health: [{id: "coolify-runtime-contract", kind: "contract"}]
		evidence: ["coolify-adapter-contract"]
	},
	{
		metadata: {
			id:          "stackkits-standalone-compose-runtime"
			version:     "1.0.0"
			description: "StackKits-owned no-PaaS workload adapter over an admitted Docker host; host and server-provider lifecycle remain outside this contract."
		}
		role:        "platform"
		providerRef: "stackkits-standalone-compose"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority: "any"
			requiredRoles: ["worker"]
		}
		runtimeAdapter: {
			id: "standalone-compose"
			supportedKinds: ["container"]
			supportedDeliveries: ["application-adapter"]
			operations: ["apply", "observe", "remove"]
			credentialCustody: "local-owner"
			providerLifecycle: "not-owned"
			evidenceRequired:  true
			// application-setup-local-api admits native `stackkit setup` for
			// this adapter across every generation target that binds to it
			// (compose, opentofu, terramate). The coolify and komodo adapters
			// declare it too: their managers run the same bundle, so setup
			// reuses this loopback session under the verified manager custody.
			capabilities: ["application-setup-local-api"]
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "stackkit"}
		renderUnits: [{
			id:          "standalone-compose-adapter"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://platform/standalone-compose/runtime-adapter/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:89e663f95a086364872e6ac2273422513bbeac1ffc2d56cba9b46e611101d031"
			publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			outputs: ["platform/standalone-compose/runtime-adapter.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:75a6431c0ad93a09a27d454c7f29712b910287b5b03668a5c1f5f089ef0daba5"
				unitRefs: ["standalone-compose-adapter"], artifactRefs: ["standalone-compose-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:b98d542d03eaf368279943dbffbd6641ddc49df854e13f988b59289ac62f067d"
				unitRefs: ["standalone-compose-adapter"], artifactRefs: ["standalone-compose-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2StandaloneComposeAdapterSupport
		health: [{id: "standalone-compose-runtime-contract", kind: "contract"}]
		evidence: ["standalone-compose-adapter-contract"]
	},
	{
		metadata: {
			id:          "stackkits-komodo-core-runtime"
			version:     "1.0.0"
			description: "Workload-scoped Komodo Core API adapter; StackKits bootstraps its own node-local dependency and retains node custody; server-provider lifecycle remains external."
		}
		role:        "platform"
		providerRef: "stackkits-komodo"
		provides: []
		requires: ["stackkits-komodo-bootstrap-runtime"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "only"
			requiredRoles: ["worker"]
		}
		runtimeAdapter: {
			id: "komodo"
			supportedKinds: ["container"]
			supportedDeliveries: ["application-adapter"]
			operations: ["apply", "observe"]
			capabilities: ["application-setup-local-api"]
			agentRefs: ["komodo-periphery"]
			credentialCustody: "external-owner"
			providerLifecycle: "not-owned"
			evidenceRequired:  true
		}
		runtime: {execution: "contract-handoff", kind: "control-plane", delivery: "external-control-plane"}
		renderUnits: [{
			id:          "komodo-core-adapter"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://platform/komodo/core-runtime-adapter/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:c9f14e4bd228574a3a4c26465141fcc0f57f1eddf8d24aa5d418f28df8095c34"
			publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			outputs: ["platform/komodo/core-runtime-adapter.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:2c3b41071fea2cc762fe0051473e2b8dca24c7469964b875cd1bc8b5e3697274"
				unitRefs: ["komodo-core-adapter"], artifactRefs: ["komodo-core-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:3a03864406d17b324d61c923ce55c12616364e9cdb8a844c699b81da8badaaff"
				unitRefs: ["komodo-core-adapter"], artifactRefs: ["komodo-core-runtime-adapter"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2KomodoCoreAdapterSupport
		health: [{id: "komodo-core-runtime-contract", kind: "contract", scope: "each-node"}]
		evidence: ["komodo-core-adapter-contract"]
	},
	{
		metadata: {
			id:          "stackkits-komodo-periphery-runtime"
			version:     "1.0.0"
			description: "Komodo Periphery node-agent handoff for control-authority-site workers; host execution and all trust material remain executor-mediated."
		}
		role:        "platform"
		providerRef: "stackkits-komodo"
		provides: []
		requires: ["stackkits-komodo-core-runtime"]
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {
			authority:           "control-authority-site"
			controlPlaneMembers: "any"
			requiredRoles: ["worker"]
		}
		runtimeAdapterAgent: {
			id:          "komodo-periphery"
			adapterRef:  "komodo"
			role:        "node-agent"
			targetScope: "control-authority-site-workers"
			connection: {
				direction:         "outbound-to-control-plane"
				transport:         "tls"
				minimumTLSVersion: "TLS1.3"
				authentication:    "mutual-key"
			}
			credentialCustody: "external-owner"
			hostExecution:     "executor-mediated"
			providerLifecycle: "not-owned"
			evidenceRequired:  true
		}
		runtime: {execution: "contract-handoff", kind: "host", delivery: "external-control-plane"}
		renderUnits: [{
			id:          "komodo-periphery-agent"
			kind:        "native-config"
			rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://platform/komodo/periphery-agent/v1.json"
			version:      "1.0.0"
			contractHash: "sha256:73f2410689ff511901d9e8a255022f4a499816662fb5f387a3f2a16f9e0e6b95"
			publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			outputs: ["platform/komodo/periphery-agent.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		renderVariants: [
			{
				id:           "compose", target: "compose", rendererRef: "stackkit"
				contractHash: "sha256:6ad3cfd8d11856955479bce39d0d06219cf4df410f3d5395c0b24d42c698c58a"
				unitRefs: ["komodo-periphery-agent"], artifactRefs: ["komodo-periphery-runtime-agent"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
			{
				id:           "opentofu", target: "opentofu", rendererRef: "stackkit"
				contractHash: "sha256:08fd20fcd5a4d80d0c6b3c3a8ec41dc872aa3effc1b8d33435c1d665eb280aa3"
				unitRefs: ["komodo-periphery-agent"], artifactRefs: ["komodo-periphery-runtime-agent"]
				publicInputRefs: [], secretInputRefs: [], planInputRefs: []
			},
		]
		realizationSupport: _architectureV2KomodoPeripheryAgentSupport
		health: [{id: "komodo-periphery-runtime-contract", kind: "contract", scope: "each-node"}]
		evidence: ["komodo-periphery-agent-contract"]
	},
],
	_architectureV2ProfileExtensionModules,
	[for haRealization in _architectureV2HARealizations {
		metadata: {
			id:          haRealization.moduleID
			version:     "1.0.0"
			description: "Kit and mode specific high-availability realization bound exclusively to explicit control-plane members."
		}
		role:               "operations"
		providerRef:        haRealization.providerID
		provides:           _architectureV2HACapabilities
		supportedSiteKinds: haRealization.supportedSiteKinds
		nodeSelection: {
			authority:           haRealization.authoritySelection
			controlPlaneMembers: "only"
		}
		runtime: {execution: "executable", kind: "host", delivery: "stackkit"}
		renderUnits: [{
			id:           "executor-contract", kind:                                      "native-config", rendererRef: "stackkit"
			templateRef:  "builtin://availability/ha/executor-contract/v1.json", version: "1.0.0"
			contractHash: "sha256:0a7aa7b06915bb94c8846f653c8e8fad37849f35a29642f5b11bc60ec0127784"
			publicInputRefs: [], secretInputRefs: []
			planInputRefs: ["stackId", "kit", "sites", "controlPlane", "moduleTargets", "moduleCapabilities", "availability"]
			outputs: ["availability/ha/\(haRealization.moduleID)/executor-contract.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
		}]
		realizationSupport: _architectureV2HAAvailabilityRuntimeSupport & {
			artifacts: {
				requiredRefs: ["\(haRealization.moduleID)-executor-contract"]
				outputBindings: [{artifactRef: "\(haRealization.moduleID)-executor-contract", unitRef: "executor-contract", outputRef: "availability/ha/\(haRealization.moduleID)/executor-contract.json"}]
				contracts: [{
					id: "\(haRealization.moduleID)-executor-contract", kind: "native-config", format: "json", mode: "0640", required: true
					compatibleTargets: ["opentofu", "compose"]
					unitRef: "executor-contract", outputRef: "availability/ha/\(haRealization.moduleID)/executor-contract.json"
				}]
			}
		}
		health: [{id: haRealization.healthID, kind: "contract", scope: "each-node"}]
		evidence: [haRealization.evidenceRef]
	}],
])

_architectureV2AddOns: [{
	metadata: {
		id:          "ha"
		version:     "1.0.0"
		description: "High availability policy and topology overlay; never a standalone kit."
	}
	supportedKits: [for profile in ArchitectureV2AuthorityProfiles {profile.slug}]
	provides: ["availability-ha"]
	requires: [{id: "topology-core"}]
	availability: {
		policyAuthority: "kit-definition"
		supportedModes: ["warm-standby", "quorum"]
		selector: "control-plane-members"
	}
}]

_architectureV2PrivilegedInterfaceApprovals: list.Concat([[
	{
		id:            "approve-socket-proxy-backing"
		kind:          "docker-socket-direct-v1"
		moduleRef:     "socket-proxy"
		unitRef:       "compose"
		providerRef:   "stackkits-basement-compose"
		daemonRef:     "docker-default"
		policyProfile: "docker-provider-backing"
		reasonCode:    "provider-backing"
		evidenceRef:   "socket-proxy-provider-backing-governance"
	},
	{
		// ADR-0043: Wings owns game-server containers; no other workload
		// component can request the Docker socket.
		id:            "approve-pterodactyl-wings-lifecycle-owner"
		kind:          "docker-socket-direct-v1"
		moduleRef:     "stackkits-pterodactyl-runtime"
		unitRef:       "pterodactyl"
		providerRef:   "stackkits-pterodactyl"
		daemonRef:     "docker-default"
		policyProfile: "docker-game-node-lifecycle"
		reasonCode:    "lifecycle-owner"
		evidenceRef:   "pterodactyl-wings-lifecycle-owner-governance"
	},
	{
		// ADR-0048: Calagopus Wings owns its game-server containers.
		id:            "approve-calagopus-wings-lifecycle-owner"
		kind:          "docker-socket-direct-v1"
		moduleRef:     "stackkits-calagopus-runtime"
		unitRef:       "calagopus"
		providerRef:   "stackkits-calagopus"
		daemonRef:     "docker-default"
		policyProfile: "docker-game-node-lifecycle"
		reasonCode:    "lifecycle-owner"
		evidenceRef:   "calagopus-wings-lifecycle-owner-governance"
	},
	{
		// ADR-0048: Pelican Wings owns its game-server containers.
		id:            "approve-pelican-wings-lifecycle-owner"
		kind:          "docker-socket-direct-v1"
		moduleRef:     "stackkits-pelican-runtime"
		unitRef:       "pelican"
		providerRef:   "stackkits-pelican"
		daemonRef:     "docker-default"
		policyProfile: "docker-game-node-lifecycle"
		reasonCode:    "lifecycle-owner"
		evidenceRef:   "pelican-wings-lifecycle-owner-governance"
	},
], _architectureV2ProfileExtensionPrivilegedInterfaceApprovals])

_architectureV2RILActionPrimitives: [
	{
		id:      "plan-drift-repair", version: "1.0.0", title:     "Plan a governed drift repair", category: "plan"
		support: "contract-only", mutation:    false, destructive: false, risk:                              "read-only"
		owner: {authority: "stackkits", operationClass: "plan-inspection"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "owner-step-up", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-plan"], connectorBindingRequired: true}
		target: {scope: "stack", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: []
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["readback"]}
		recovery: {kind: "none", requiredOnFailure: false}
	},
	{
		id:      "apply-stackkit-change", version: "1.0.0", title:    "Apply an approved StackKit change", category: "apply"
		support: "contract-only", mutation:        true, destructive: false, risk:                                   "high"
		owner: {authority: "stackkits", operationClass: "product-apply"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "owner-step-up", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-apply"], connectorBindingRequired: true}
		target: {scope: "stack", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: [{id: "approved-change-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "primitive", requiredOnFailure: true, primitiveRef: "rollback-stackkit-change"}
	},
	{
		id:      "verify-stackkit-state", version: "1.0.0", title:                                   "Verify governed StackKit state", category: "verify"
		support: "executor-bound", executorRef:    "stackkits-governed-state-verifier-v1", mutation: false, destructive:                         false, risk: "read-only"
		owner: {authority: "stackkits", operationClass: "product-verify"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-verify"], connectorBindingRequired: false}
		target: {scope: "stack", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: []
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["readback"]}
		recovery: {kind: "none", requiredOnFailure: false}
	},
	{
		id:      "rollback-stackkit-change", version: "1.0.0", title:    "Roll back an approved StackKit change", category: "rollback"
		support: "contract-only", mutation:           true, destructive: true, risk:                                        "critical"
		owner: {authority: "stackkits", operationClass: "product-rollback"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "break-glass", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-rollback"], connectorBindingRequired: true}
		target: {scope: "stack", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: [{id: "checkpoint-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "restart-service", version:    "1.0.0", title:                                    "Restart one governed runtime service", category: "service"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: true, destructive:                                false, risk: "high"
		owner: {authority: "stackkits", operationClass: "runtime-service-action"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-service-restart"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// application-ref names the exact adopted application container
		// (object:application/<container id>) when the service is an adopted
		// application; the node then runs application control for it.
		inputs: [
			{id: "application-ref", type: "opaque-reference", required: false, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
			{id: "runtime-instance-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
		]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "start-service", version:      "1.0.0", title:                                    "Start one governed runtime service", category: "service"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: true, destructive:                              false, risk: "high"
		owner: {authority: "stackkits", operationClass: "runtime-service-start"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-service-start"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// application-ref names the exact adopted application container
		// (object:application/<container id>) when the service is an adopted
		// application; the node then runs application control for it.
		inputs: [
			{id: "application-ref", type: "opaque-reference", required: false, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
			{id: "runtime-instance-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
		]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "stop-service", version:       "1.0.0", title:                                    "Stop one governed runtime service", category: "service"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: true, destructive:                             false, risk: "high"
		owner: {authority: "stackkits", operationClass: "runtime-service-stop"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-service-stop"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// application-ref names the exact adopted application container
		// (object:application/<container id>) when the service is an adopted
		// application; the node then runs application control for it.
		inputs: [
			{id: "application-ref", type: "opaque-reference", required: false, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
			{id: "runtime-instance-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
		]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "update-service", version:     "1.0.0", title:                                    "Update one governed runtime service to the managed target release", category: "service"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: true, destructive:                                                             false, risk: "high"
		owner: {authority: "stackkits", operationClass: "runtime-service-update"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-service-update"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		inputs: [
			{id: "runtime-instance-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
			{id: "target-release-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false},
		]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "rotate-certificate", version: "1.0.0", title:    "Rotate one governed certificate binding", category: "certificate"
		support: "contract-only", mutation:     true, destructive: false, risk:                                         "high"
		owner: {authority: "stackkits", operationClass: "certificate-action"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "owner-step-up", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-certificate-rotate"], connectorBindingRequired: true}
		target: {scope: "module-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: false}
		inputs: [{id: "certificate-binding-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "check-backup", version:       "1.0.0", title:                                    "Check governed backup and restore evidence", category: "backup"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: false, destructive:                                     false, risk: "read-only"
		owner: {authority: "stackkits", operationClass: "backup-evidence"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-backup-check"], connectorBindingRequired: false}
		target: {scope: "module-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: [{id: "backup-contract-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["readback"]}
		recovery: {kind: "none", requiredOnFailure: false}
	},
	{
		id:      "run-backup", version:         "1.0.0", title:                                    "Run one governed out-of-band backup of the stack", category: "backup"
		support: "executor-bound", executorRef: "stackkits-managed-service-executor-v1", mutation: true, destructive:                                            false, risk: "high"
		owner: {authority: "stackkits", operationClass: "backup-run"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-backup-run"], connectorBindingRequired: false}
		target: {scope: "module-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: false, requiresRuntimeInstanceRef: false}
		inputs: [{id: "backup-contract-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "start-host-container", version: "1.0.0", title:                               "Start one unmanaged container of a connected server's host", category: "service"
		support: "executor-bound", executorRef:   "stackkits-guard-host-executor-v1", mutation: true, destructive:                                                      false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-container-start"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-container-start"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-container-ref names the exact unmanaged container (object:container/<container name or id>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-container-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "stop-host-container", version: "1.0.0", title:                               "Stop one unmanaged container of a connected server's host", category: "service"
		support: "executor-bound", executorRef:  "stackkits-guard-host-executor-v1", mutation: true, destructive:                                                     false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-container-stop"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-container-stop"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-container-ref names the exact unmanaged container (object:container/<container name or id>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-container-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "restart-host-container", version: "1.0.0", title:                               "Restart one unmanaged container of a connected server's host", category: "service"
		support: "executor-bound", executorRef:     "stackkits-guard-host-executor-v1", mutation: true, destructive:                                                        false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-container-restart"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-container-restart"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-container-ref names the exact unmanaged container (object:container/<container name or id>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-container-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "start-host-unit", version:    "1.0.0", title:                               "Start one service unit of a connected server's host", category: "service"
		support: "executor-bound", executorRef: "stackkits-guard-host-executor-v1", mutation: true, destructive:                                               false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-unit-start"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-unit-start"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-unit-ref names the exact service unit (object:unit/<unit name>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-unit-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "stop-host-unit", version:     "1.0.0", title:                               "Stop one service unit of a connected server's host", category: "service"
		support: "executor-bound", executorRef: "stackkits-guard-host-executor-v1", mutation: true, destructive:                                              false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-unit-stop"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-unit-stop"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-unit-ref names the exact service unit (object:unit/<unit name>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-unit-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
	{
		id:      "restart-host-unit", version:  "1.0.0", title:                               "Restart one service unit of a connected server's host", category: "service"
		support: "executor-bound", executorRef: "stackkits-guard-host-executor-v1", mutation: true, destructive:                                                 false, risk: "high"
		owner: {authority: "stackkits", operationClass: "host-unit-restart"}
		approval: {required: true, authority: "homelab", policyAuthority: "gateway", class: "agent-equipment", receiptRequired: true}
		grant: {required: true, audience: "stackkits", scopes: ["stackkit-host-unit-restart"], connectorBindingRequired: false}
		target: {scope: "runtime-instance", requiresStackID: true, requiresResolvedPlanHash: true, requiresNodeRef: true, requiresRuntimeInstanceRef: true}
		// host-unit-ref names the exact service unit (object:unit/<unit name>); the Guard refuses a StackKits-managed or protected target and runs the one verb of this primitive.
		inputs: [{id: "host-unit-ref", type: "opaque-reference", required: true, source: "approved-action-card", opaqueReferenceOnly: true, inlineMaterial: false}]
		verification: {required: true, evidenceSchema: "stackkit.ril-action-evidence/v1", phases: ["preflight", "post-action", "readback"]}
		recovery: {kind: "manual", requiredOnFailure: true}
	},
]

_architectureV2RILActionExecutors: [{
	schemaVersion: "stackkit.ril-action-executor/v1"
	ref:           "stackkits-governed-state-verifier-v1"
	version:       "1.0.0"
	owner: authority: "stackkits"
	operationClasses: ["product-verify"]
	prohibitions: {
		providerLifecycle:    true
		providerInputs:       true
		leaseAuthority:       true
		credentialResolution: true
		transport:            true
		callerCommands:       true
		arbitraryPaths:       true
	}
}, {
	schemaVersion: "stackkit.ril-action-executor/v1"
	ref:           "stackkits-managed-service-executor-v1"
	version:       "1.0.0"
	owner: authority: "stackkits"
	operationClasses: ["backup-evidence", "backup-run", "runtime-service-action", "runtime-service-start", "runtime-service-stop", "runtime-service-update"]
	prohibitions: {
		providerLifecycle:    true
		providerInputs:       true
		leaseAuthority:       true
		credentialResolution: true
		transport:            true
		callerCommands:       true
		arbitraryPaths:       true
	}
}, {
	schemaVersion: "stackkit.ril-action-executor/v1"
	ref:           "stackkits-guard-host-executor-v1"
	version:       "1.0.0"
	owner: authority: "stackkits"
	operationClasses: ["host-container-restart", "host-container-start", "host-container-stop", "host-unit-restart", "host-unit-start", "host-unit-stop"]
	prohibitions: {
		providerLifecycle:    true
		providerInputs:       true
		leaseAuthority:       true
		credentialResolution: true
		transport:            true
		callerCommands:       true
		arbitraryPaths:       true
	}
}]

// Internal-only authority sources (architecture/v2/authority-manifest.json
// internalSources) append their entries through these lists. Private builds
// compile them into this one catalog; the public export removes those sources,
// so the defaults below keep the public catalog complete without them.
_architectureV2InternalProviders: *[] | [...]
_architectureV2InternalModules: *[] | [...]
_architectureV2InternalWorkloadContracts: *[] | [...]
_architectureV2InternalApplicationLifecycleContracts: *[] | [...]
_architectureV2InternalHomeWorkloadRefs: *[] | [...string]

// ArchitectureV2RoutelessAddOnWorkloadRefs are optional add-on workloads that
// use internal networks or an explicit upstream transport; kits give them no
// initial route.
ArchitectureV2RoutelessAddOnWorkloadRefs: ["ai-search", "ai-documents", "ai-speech", "ai-vectors"]

// ArchitectureV2InternalHomeWorkloadRefs lets the home kits offer the optional
// internal-only workloads without naming them in public sources.
ArchitectureV2InternalHomeWorkloadRefs: _architectureV2InternalHomeWorkloadRefs

ArchitectureV2Catalog: #ArchitectureV2CatalogContract & {
	capabilities: [for contract in _architectureV2Capabilities {#CapabilityContract & contract}]
	providers: [for contract in list.Concat([_architectureV2Providers, _architectureV2MarketplaceProviders, _architectureV2DokployProviders, _architectureV2HomeAssistantInstanceProviders, _architectureV2NtfyLiveProviders, _architectureV2N8nProviders, _architectureV2ActivepiecesProviders, _architectureV2WorkbenchHostProviders, _architectureV2OpenCodeProviders, _architectureV2DevCIProviders, _architectureV2DevTestEmulatorProviders, _architectureV2WikiProviders, _architectureV2AdguardHomeProviders, _architectureV2SingleServiceProviders, _architectureV2InternalProviders]) {#CapabilityProvider & contract}]
	addons: [for contract in _architectureV2AddOns {#AddOnContract & contract}]
	modules: [for contract in list.Concat([_architectureV2Modules, _architectureV2MarketplaceModules, _architectureV2KomodoBootstrapModules, _architectureV2DokployModules, _architectureV2HomeAssistantInstanceModules, _architectureV2NtfyLiveModules, _architectureV2N8nModules, _architectureV2ActivepiecesModules, _architectureV2WorkbenchHostModules, _architectureV2OpenCodeModules, _architectureV2DevCIModules, _architectureV2DevTestEmulatorModules, _architectureV2WikiModules, _architectureV2AdguardHomeModules, _architectureV2SingleServiceModules, _architectureV2InternalModules]) {#ModuleContractV2 & contract}]
	workloads: list.Concat([_architectureV2WorkloadContracts, _architectureV2MarketplaceWorkloads, _architectureV2NtfyLiveWorkloads, _architectureV2N8nWorkloads, _architectureV2WorkbenchHostWorkloads, _architectureV2DevCIWorkloads, _architectureV2DevTestEmulatorWorkloads, _architectureV2WikiWorkloads, _architectureV2AdguardHomeWorkloads, _architectureV2InternalWorkloadContracts])
	applicationLifecycles: list.Concat([_architectureV2ApplicationLifecycleContracts, _architectureV2NtfyLiveLifecycles, _architectureV2N8nLifecycles, _architectureV2WorkbenchHostLifecycles, _architectureV2DevCILifecycles, _architectureV2DevTestEmulatorLifecycles, _architectureV2WikiLifecycles, _architectureV2AdguardHomeLifecycles, _architectureV2MarketplaceLifecycles, _architectureV2InternalApplicationLifecycleContracts])
	privilegedInterfaceApprovals: [for contract in _architectureV2PrivilegedInterfaceApprovals {#PrivilegedInterfaceApprovalV2 & contract}]
	rilActionExecutors: [for contract in _architectureV2RILActionExecutors {#RILActionExecutorContractV1 & contract}]
	rilActionPrimitives: list.Concat([
		[for contract in _architectureV2RILActionPrimitives {
			#RILActionPrimitiveContractV1 & contract & {extensionAuthority?: _|_}
		}],
		[for module in modules for contract in module.rilActionPrimitives {contract}],
	])
	planArtifacts: _architectureV2PlanArtifacts

	_capabilityIDsUnique: list.UniqueItems([for contract in capabilities {contract.metadata.id}]) & true
	_providerIDsUnique: list.UniqueItems([for contract in providers {contract.metadata.id}]) & true
	_addOnIDsUnique: list.UniqueItems([for contract in addons {contract.metadata.id}]) & true
}

// ArchitectureV2ModuleImages projects the immutable runtime image authority for
// legacy module consumers. It does not own a second set of version values.
ArchitectureV2ModuleImages: {
	for module in ArchitectureV2Catalog.modules if module.runtime.components != _|_ {
		(module.metadata.id): {
			for component in module.runtime.components if component.image.digest != _|_ {
				(component.id): {
					let parts = strings.Split(component.image.ref, ":")
					image: strings.Join(parts[:len(parts)-1], ":")
					tag:   "\(parts[len(parts)-1])@\(component.image.digest)"
				}
			}
		}
	}
}

// OpenCloud owns its filesystem metadata and identity state; this module
// introduces no SQL server or competing backup/custody lifecycle.
_architectureV2OpencloudInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "files", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "opencloud", volumeRef: "config", target: "/etc/opencloud", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "files"},
		{componentRef: "opencloud", volumeRef: "data", target: "/var/lib/opencloud", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "files"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}
_architectureV2OpencloudTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "opencloud", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2OpencloudSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["owner-password"]}
	artifacts: {
		requiredRefs: ["opencloud-workload-bundle", _architectureV2OpencloudTerramateStack.contract.id]
		outputBindings: [{
			artifactRef: "opencloud-workload-bundle"
			unitRef:     "opencloud"
			outputRef:   "workloads/opencloud/bundle.json"
		}, _architectureV2OpencloudTerramateStack.binding]
		contracts: [{
			id:       "opencloud-workload-bundle"
			kind:     "native-config"
			format:   "json"
			mode:     "0640"
			required: true
			compatibleTargets: ["compose", "opentofu"]
			unitRef:   "opencloud"
			outputRef: "workloads/opencloud/bundle.json"
		}, _architectureV2OpencloudTerramateStack.contract]
	}
	evidence: requiredRefs: ["opencloud-selected-paas-runtime-contract"]
}
