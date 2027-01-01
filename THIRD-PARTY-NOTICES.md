# Notices for bundled third-party software

StackKits distributes the following unmodified executables alongside its own
code. Their upstream licenses do not change the StackKits license choice in
[LICENSING.md](LICENSING.md). The complete MPL-2.0 text is in
[LICENSE-MPL-2.0](LICENSE-MPL-2.0).

| Component | Bundled version | License | Source and upstream notice |
| --- | --- | --- | --- |
| Terramate CLI | 0.17.4 | MPL-2.0 | [Source](https://github.com/terramate-io/terramate/tree/v0.17.4), [LICENSE](https://github.com/terramate-io/terramate/blob/v0.17.4/LICENSE), [ThirdPartyNotice.txt](https://github.com/terramate-io/terramate/blob/v0.17.4/ThirdPartyNotice.txt) (reproduced below) |
| OpenTofu CLI | 1.13.13 | MPL-2.0 | [Source](https://github.com/opentofu/opentofu/tree/v1.13.13), [LICENSE](https://github.com/opentofu/opentofu/blob/v1.13.13/LICENSE) |
| OpenTofu `hashicorp/local` provider | 2.9.1 | MPL-2.0 | [Source](https://github.com/opentofu/terraform-provider-local/tree/v2.9.1), [LICENSE](https://github.com/opentofu/terraform-provider-local/blob/v2.9.1/LICENSE); upstream LICENSE is also present beside each bundled provider binary |
| OpenTofu `kreuzwerker/docker` provider | 4.7.0 | MPL-2.0 | [Source](https://github.com/kreuzwerker/terraform-provider-docker/tree/v4.7.0), [LICENSE](https://github.com/kreuzwerker/terraform-provider-docker/blob/v4.7.0/LICENSE); upstream LICENSE is also present beside each bundled provider binary. Used only by roots of modules explicitly opted in to the ADR-0045 Stage 2 pilot |
| OpenTofu `coolify-terraform/coolify` provider | 0.1.42 | MPL-2.0 | [Source](https://github.com/coolify-terraform/terraform-provider-coolify/tree/v0.1.42), [LICENSE](https://github.com/coolify-terraform/terraform-provider-coolify/blob/v0.1.42/LICENSE); upstream LICENSE is also present beside each bundled provider binary |
| immich-go (Photos import, Google Photos Takeout importer) | 0.32.0 | AGPL-3.0 | [Source](https://github.com/simulot/immich-go/tree/v0.32.0), [LICENSE](https://github.com/simulot/immich-go/blob/v0.32.0/LICENSE); the upstream LICENSE travels as `licenses/immich-go/LICENSE` in every archive and package. Unmodified upstream release executable, run as its own process, never linked (see the section below) |

The pinned upstream LICENSE files carry these copyright notices:

```text
OpenTofu:
Copyright (c) The OpenTofu Authors
Copyright (c) 2014 HashiCorp, Inc.

OpenTofu hashicorp/local provider:
Copyright (c) 2017 HashiCorp, Inc.
```

The component versions match `scripts/release/fetch-terramate.sh`,
`scripts/release/fetch-opentofu.sh`,
`scripts/release/fetch-opentofu-providers.sh`, and
`scripts/release/fetch-immich-go.sh`. The release archive check
requires one provider row per entry in `internal/tofu/provider_manifest.json`.
Source remains available at the pinned upstream tags above. Terramate's
upstream third-party notice follows verbatim.

## Optional upstream platform applications

The application images below are fetched for explicitly selected integrations;
they are not executables bundled with the CLI. Version pins remain in the
owning contracts and do not establish runtime support. Existing legacy
installations retain their selected pin until an admitted transition.

| Application | Current declared pin | License | Source and upstream license |
| --- | --- | --- | --- |
| Komodo Core and Periphery | 2.3.0 together (legacy bootstrap templates and ADR-0003) | GPL-3.0 | [Source](https://github.com/moghtech/komodo/tree/v2.3.0), [LICENSE](https://github.com/moghtech/komodo/blob/v2.3.0/LICENSE) |
| Headscale (VPN add-on, Headscale tool) | 0.29.7 (exact container digest in `addons/vpn/tools.cue`) | BSD-3-Clause | [Source](https://github.com/juanfont/headscale/tree/v0.29.7), [LICENSE](https://github.com/juanfont/headscale/blob/v0.29.7/LICENSE) |
| Tailscale node (VPN add-on, Headscale and Tailscale tools) | 1.104.4 (exact container digest in `addons/vpn/tools.cue`) | BSD-3-Clause | [Source](https://github.com/tailscale/tailscale/tree/v1.104.4), [LICENSE](https://github.com/tailscale/tailscale/blob/v1.104.4/LICENSE) |
| cloudflared (remote reach connector of `stackkit reach`; the same pin as the kombify AI connector) | 2026.9.3 (exact container digest in the CUE catalog) | Apache-2.0 | [Source](https://github.com/cloudflare/cloudflared/tree/2026.9.3), [LICENSE](https://github.com/cloudflare/cloudflared/blob/2026.9.3/LICENSE) |
| Newt (VPN add-on, Pangolin tool) | 1.19.1 (exact container digest in `addons/vpn/tools.cue`) | AGPL-3.0-only | [Source](https://github.com/fosrl/newt/tree/1.19.1), [LICENSE](https://github.com/fosrl/newt/blob/1.19.1/LICENSE); run unmodified, its source is the pinned upstream tag |

The VPN add-on runs these images unmodified, each with its base image's own
notices inside it. Its WireGuard tool runs the host distribution's own
`wireguard-tools` (GPL-2.0-only) and bundles nothing; the link between the two
servers of a Modern Homelab installs and runs the same package. The coordination servers
of the Tailscale and Pangolin tools are the Owner's own account or server
(Tailscale's terms; Pangolin community edition, AGPL-3.0, with files under the
Fossorial Commercial License where their header says so); device clients
(WireGuard apps, Tailscale, Olm) are installed by the person from upstream.

Marketplace runs Coolify 4.7.13 (`coollabsio/coolify:4.7.13`, image index
`sha256:2a6d994513284cae8b5d8a07ae02f981d78fd286e096a0157a2fd38e482191f4`,
Apache-2.0, [Source](https://github.com/coollabsio/coolify/tree/v4.7.13),
[LICENSE](https://github.com/coollabsio/coolify/blob/v4.7.13/LICENSE)) unmodified,
digest-pinned with `AUTOUPDATE=false` (ADR-0049), with PostgreSQL 15 and
Redis 7 from the same catalog entry. It replaces the earlier 4.4.6 pin.

## coolify-mirror relocation engine

`third_party/coolify-mirror` is a pinned, modified fork of
[mtalavi/coolify-mirror](https://github.com/mtalavi/coolify-mirror) at upstream
commit `f46fa093644268759fc0802e7d098e9e45dee984` (release 1.9.3), fork
revision `kombify.6`. It is MIT licensed; the upstream
[LICENSE](third_party/coolify-mirror/LICENSE) is kept beside the source and
must accompany every distributed engine binary. The kombify changes are listed
in [KOMBIFY-FORK.md](third_party/coolify-mirror/KOMBIFY-FORK.md).

```text
Copyright (c) 2026 mtalavi
```

## fdlibm sine and cosine (Stack Identity logo)

`internal/resolvedplan/brand_logo_math.go` is a Go port of the fdlibm
`__kernel_sin`, `__kernel_cos` and `__ieee754_rem_pio2` routines as V8 carries
them in `src/base/ieee754.cc` (BSD-3-Clause), so the node renders the Stack
Identity logo with the same coordinates as JavaScript's `Math.sin` and
`Math.cos`. It is compiled into the StackKits binaries; no upstream file is
bundled.

Upstream: [fdlibm](http://www.netlib.org/fdlibm),
[V8 ieee754.cc](https://chromium.googlesource.com/v8/v8/+/refs/heads/main/src/base/ieee754.cc),
[V8 LICENSE](https://chromium.googlesource.com/v8/v8/+/refs/heads/main/LICENSE).
The V8 terms below are the BSD-3-Clause part of V8's `LICENSE`, which covers
`ieee754.cc`, with the copyright line of that file.

```text
fdlibm:
Copyright (C) 1993-2004 by Sun Microsystems, Inc. All rights reserved.
Developed at SunSoft, a Sun Microsystems, Inc. business.
Permission to use, copy, modify, and distribute this software is freely
granted, provided that this notice is preserved.

V8:
Copyright 2016 the V8 project authors. All rights reserved.
Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

    * Redistributions of source code must retain the above copyright
      notice, this list of conditions and the following disclaimer.
    * Redistributions in binary form must reproduce the above
      copyright notice, this list of conditions and the following
      disclaimer in the documentation and/or other materials provided
      with the distribution.
    * Neither the name of Google Inc. nor the names of its
      contributors may be used to endorse or promote products derived
      from this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## Fonts in the Stack Identity pictures: Inter and Nunito Sans (SIL Open Font License 1.1)

`internal/brandpicture/inter-800.ttf` (Inter 4.001, "Copyright 2016 The Inter
Project Authors") and `internal/brandpicture/nunito-sans-900.ttf` (Nunito Sans
3.101, "Copyright 2016 The Nunito Sans Project Authors") are subsets that hold
one weight and the letters a monogram may use. They are compiled into the
StackKits binaries to draw the letters of a logo as a picture. Each file carries
its copyright and licence in its own name table.

Upstream: [Inter](https://github.com/rsms/inter),
[Nunito Sans](https://github.com/Fonthausen/NunitoSans),
[SIL Open Font License 1.1](https://openfontlicense.org).

## Example photos for a new photo library

`internal/startercontent/photos/*.jpg` are four pictures generated for kombify
with OpenAI image generation (source masters and provenance:
`assets/product-media-manifest.json` in kombify-Brand). No real person was asked
for. The files say in their own metadata that they are AI-generated, and are
compiled into the StackKits binaries.

## Go browser capacity runtime

The WebMCP build includes Go's unmodified `lib/wasm/wasm_exec.js` and the
compiled standard runtime with the shared StackKits capacity engine. The Go
version follows `go.mod`; the build copies the JavaScript from that exact
toolchain's `GOROOT` and includes its unmodified BSD-3-Clause `LICENSE` as
`assets/GO-LICENSE`. `assets/manifest.json` records the Go version, engine source
digest and hashes of the WASM module, JavaScript runtime and license. Published
npm consumers receive these static artifacts and need no Go source checkout.

Upstream: [Go source](https://github.com/golang/go),
[license](https://github.com/golang/go/blob/master/LICENSE).

## Terramate v0.17.4 upstream ThirdPartyNotice.txt

```text
NOTICES

This repository incorporates material as listed below or described in the code.

---------------------------------------------------------
./tg v0.55.0 - MIT
https://github.com/gruntwork-io/terragrunt

The MIT License (MIT)
Copyright (c) 2016 Gruntwork, LLC

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
```

## Apache Guacamole Remote application

Apache Guacamole client and guacd are selected upstream container images,
version 1.6.0 under Apache-2.0. The immutable image refs and index digests are
owned by `foundation/architecture_v2_guacamole.cue`; a pin is not runtime support.
The initial profile uses upstream static XML authentication, without a database.

Client: [source](https://github.com/apache/guacamole-client/tree/1.6.0),
[license](https://github.com/apache/guacamole-client/blob/1.6.0/LICENSE),
[notice](https://github.com/apache/guacamole-client/blob/1.6.0/NOTICE).
Daemon: [source](https://github.com/apache/guacamole-server/tree/1.6.0),
[license](https://github.com/apache/guacamole-server/blob/1.6.0/LICENSE),
[notice](https://github.com/apache/guacamole-server/blob/1.6.0/NOTICE).

## AdGuard Home Network application

AdGuard Home v0.107.80 is an upstream GPL-3.0 application selected as the
Network DNS filter, not vendored application code. The immutable multi-platform
image is `docker.io/adguard/adguardhome:v0.107.80@sha256:e2e1b48c832f7705be915873f95de0d5114de573736441d7f2923a8a6293027c`.
Source and license: https://github.com/AdguardTeam/AdGuardHome/tree/v0.107.80
and https://github.com/AdguardTeam/AdGuardHome/blob/v0.107.80/LICENSE.txt.
Upstream configuration reference: https://adguard-dns.io/kb/adguard-home/configuration/.

## OpenCloud Files application

The optional Files alternative uses OpenCloud server 9.3.0, Apache-2.0, from https://github.com/opencloud-eu/opencloud/releases/tag/v9.3.0. The canonical image is docker.io/opencloudeu/opencloud-rolling:9.3.0 at sha256:2d3d00e9715293da453c06a5120624eb502fc78ecfe82226da6cb56ff0963278. The renderer derives image and release values from the CUE catalog. Upstream retains its file, sharing, WebDAV and collaboration features and their licenses. This integration grants no provider lifecycle or SQL-server ownership.

## ntfy live notification relay

The optional explicitly selected ntfy-live workload uses the unmodified upstream
ntfy v2.41.0 container image, pinned to multi-platform digest
`sha256:08ef0c00ff7d0d6b2bbd706944fdd3e0da30f317905426ffbc76c3d73d33cb90`.
Source: [ntfy v2.41.0](https://github.com/binwiederhier/ntfy/tree/v2.41.0).
The upstream [LICENSE](https://github.com/binwiederhier/ntfy/blob/v2.41.0/LICENSE)
is Apache-2.0, copyright2021 Philipp C. Heckel. No ntfy feature is reimplemented
by StackKits; the upstream image retains its bundled dependency notices.

## n8n visual workflow editor (owner hardware)

The optional explicitly selected `automation-workflows` (`n8n`) workload uses the
unmodified upstream n8n `3.7.9` container image (`ghcr.io/n8n-io/n8n:3.7.9`),
pinned to multi-platform digest
`sha256:99c1425f3661ec39acabcb81d0155957a928e4b56a484c29cf15272bb1153bdc`,
paired with the pinned PostgreSQL 18 image.
Source: [n8n 3.7.9](https://github.com/n8n-io/n8n/tree/n8n%403.7.9).
The upstream [LICENSE.md](https://github.com/n8n-io/n8n/blob/n8n%403.7.9/LICENSE.md)
is the n8n Sustainable Use License (personal, non-commercial and internal
business use on owner-operated hardware; enterprise files carry separate terms).
StackKits generates self-hosted configuration for the owner's own node only,
bundles no n8n executable, enables no enterprise features and never offers n8n
as a kombify-managed hosted service without a vendor agreement.

## Activepieces visual workflow editor (MIT Community Edition)

The optional `automation-workflows` alternative `activepieces` uses the
unmodified upstream Activepieces `0.95.0` Community Edition container image
(`ghcr.io/activepieces/activepieces:0.95.0`), pinned to multi-platform digest
`sha256:bd0e6e935689f8a644a912db9511c2d71b944d90a15e128b1eff7535eb1adf39`,
paired with the pinned PostgreSQL 18 and Valkey 9 images and forced to
`AP_EDITION=ce` (MIT core).
Source: [Activepieces 0.95.0](https://github.com/activepieces/activepieces/tree/0.95.0).
The upstream Community Edition core is licensed under the MIT License (enterprise
directories under `ee/` carry separate terms and are disabled by `AP_EDITION=ce`).
StackKits bundles no Activepieces executable and configures self-hosted
containers only.

## PocketID membership CAS compatibility derivative

The optional `modules/pocketid/compat` source recipe builds PocketID 3.6.0, upstream commit `aae038b0e39bfe2f3f33d3379e999b20afb64bdd`, with the reviewed membership CAS patch. PocketID remains BSD-2-Clause, copyright (c) 2024 Elias Schneider. The complete [upstream license](modules/pocketid/compat/UPSTREAM-LICENSE), pinned [source provenance](modules/pocketid/compat/provenance.json), and [build recipe](modules/pocketid/compat/build-recipe.json) accompany the derivative. The native image contains the full notice at `/usr/share/licenses/pocket-id/LICENSE`. Its version is `3.6.0-kombify-cas.1`; the application reports the retained upstream version and the CAS capability identifies the extension. The catalog adopts a published derivative only after authenticated native publication and both platform qualifications.

## kombify SpeechKit voice server (Private AI speech)

The optional Private AI speech module runs the unmodified public image
`ghcr.io/kombifyio/speechkit-server:v0.78.12` (Apache-2.0), pinned to its
image-index digest
`sha256:0085fd65a566708977169b30c4d8d15509935b9b8c85f6a7afebb98135ae2617`.
Source: [SpeechKit v0.78.12](https://github.com/kombifyio/SpeechKit/tree/v0.78.12).
The image carries the sherpa-onnx v1.13.8 runtime (Apache-2.0) and ONNX Runtime
1.17.1 (MIT); its own notices ship in the image and in SpeechKit's
`THIRD-PARTY-NOTICES.md`. StackKits starts the same image three ways: the
server, the `speechkit-stt-sherpa` transcription sidecar and the announce-only
mDNS mode.

The image contains no model. The transcription sidecar downloads, on first
start and only on an owner-selected speech module, the four Parakeet Ultra int8
files (about 670 MB) of
[tpmaerk/parakeet-ultra-sherpa-onnx-int8](https://huggingface.co/tpmaerk/parakeet-ultra-sherpa-onnx-int8)
at revision `b86784a3a5356cbd126f710b61cd90c5fe5898f1` and verifies each by
SHA-256 before use (`encoder.int8.onnx` `f4d06712d32431b1718eceba2153c314ac4425e8fe708a3534f5e56c5ad53697`,
`decoder.int8.onnx` `94373c6405c8149d1c9d1e9862514e0e3e88dab1c7de18fac9d5df9c6ba5efdd`,
`joiner.int8.onnx` `8a71aaccfdba3d451775507a889afd2257d2e754463fd81095a8c8f290f924c2`,
`tokens.txt` `d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d`).
The weights are NVIDIA Parakeet TDT 0.6B v3
([CC-BY-4.0](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3), (c) NVIDIA
Corporation), post-trained by Moondream as
[Parakeet Ultra](https://huggingface.co/moondream/parakeet-ultra) (CC-BY-4.0,
(c) Moondream) and converted to the sherpa-onnx int8 layout by a community
author; the conversion is not made or endorsed by NVIDIA or Moondream and is
provided as-is. StackKits does not redistribute the weights; the node downloads
them from the URL above.

Text-to-speech uses the unmodified Kokoro-FastAPI v0.9.0 CPU image
(Apache-2.0, digest in the CUE catalog) with the Kokoro-82M weights
(Apache-2.0) baked in; it runs espeak-ng (GPL-3.0) as a separate phonemizer
program.

## Optional Workbench host

The Dev toggle downloads the unmodified Workbench Cloud Linux x64 host archive
`kombify-workbench-host-cloud-0.8.16-linux-x64.tar.gz` from the public release
`workbench-host-cloud-v0.8.16` of `kombifyio/Workbench-Desktop`, SHA256
`c0b389aec8289c9e4387060bba65d3d940f1e4913ca355ed79a3c8478dd07c92`.
The archive retains its upstream T3 attribution, Node/runtime dependency licenses
and generated `THIRD-PARTY-NOTICES.md`/`third-party-licenses.json`. Workbench's
source stays private and its own license terms remain applicable; StackKits does
not redistribute the archive, the node downloads it from that release.
The launcher uses unmodified Python 3.14.11 (PSF-2.0) in
`docker.io/library/python:3.14.11-trixie`, image index
`sha256:1a2244eb9c1f40330594e20bc12c862ec8c3aba4ad6f8d027305f24e5330f561`.
Python and Debian dependency notices remain in the upstream image;
[Python's license](https://docs.python.org/3.14/license.html) applies.

## immich-go Photos importer

Every release archive and the Debian package carry the unmodified
[immich-go](https://github.com/simulot/immich-go) v0.32.0 executable of the
upstream GitHub release (`immich-go_<OS>_<arch>.tar.gz`, Windows `.zip`).
`scripts/release/fetch-immich-go.sh` pins the version and the SHA-256 of each
archive (the values of that release's `checksums.txt`; Linux x86_64
`6e2ad86bafdadb9466d6515de7cb882726c0aea1a21d51164dff361d7d480a97`, Linux
arm64 `2c35d9284baae407ef9540bdac5f488971b0bdc7be758a4d7c05ab270af09fdb`) and
fails the release on any other bytes. `install.sh` and the package place it at
`lib/stackkit/immich-go` beside the CLI (`/usr/local/lib/stackkit/immich-go`
by default) with the upstream license at `lib/stackkit/licenses/immich-go/LICENSE`.

immich-go is licensed under the GNU Affero General Public License v3.0. It is
a separate program: kombify-connect runs it as its own process for a Photos
import (`apps.photos.importer`), passing the Immich address and key, and reads
its output; no kombify code links it or is linked into it, and StackKits does
not modify it. Its complete corresponding source is the upstream tag
[v0.32.0](https://github.com/simulot/immich-go/tree/v0.32.0).

## Windows client Home Node root filesystem

The signed Homelab Windows client (MSI, Burn setup and zip, built by
`homelab/scripts/package-windows-client.ps1`) carries one unmodified
Canonical file, `ubuntu-26.04.1-wsl-amd64.wsl` (Ubuntu 26.04.1 LTS WSL root
filesystem, a gzip tar of the Ubuntu filesystem, 418495746 bytes), SHA256
`48d56724b5c8e60f24893e83e73bbb58c60b3ca22fba3da977075420acd54104`, from
[releases.ubuntu.com/26.04.1](https://releases.ubuntu.com/26.04.1/)
(checked against that directory's `SHA256SUMS` before every use by
`homelab/scripts/read-home-node-rootfs.ps1`). It is staged as
`home-node\ubuntu-base-amd64.tar.gz` beside a generated
`home-node-rootfs-carry.json` and is imported into a dedicated `kombify-home-node`
WSL2 distribution on the person's own PC only when they choose "Set up Home
Node". It is not linked into any kombify binary.

The image is a collection of Ubuntu packages, each under its own free-software
license (GPL-2.0, GPL-3.0, LGPL, BSD, MIT, Apache-2.0 and others); the
copyright and license text of every package stays in the image under
`/usr/share/doc/<package>/copyright`, `/usr/share/common-licenses` and
`/usr/share/doc/base-files/copyright`. The corresponding source of each package
is available from the Ubuntu archive (`apt source <package>` inside the
distribution, or [archive.ubuntu.com](https://archive.ubuntu.com/ubuntu/)).
"Ubuntu" is a trademark of Canonical Ltd.; the file is redistributed
unmodified under [Canonical's intellectual property policy](https://ubuntu.com/legal/intellectual-property-policy).

## Go module linked into the `stackkit` CLI

Facts only: a Go module compiled into the CLI binary (not a separate bundled
executable), unmodified (`go.mod` has no `replace` directive).

| Module | Version | Licence | Source and upstream license |
| --- | --- | --- | --- |
| `github.com/hashicorp/hcl/v2` (packages `hcl/v2`, `hclsyntax`, `hclwrite`) | v2.25.0 (`go.mod`) | MPL-2.0 (`LICENSE` at the tag: "Copyright IBM Corp. 2014, 2026 / Mozilla Public License, version 2.0") | [Source](https://github.com/hashicorp/hcl/tree/v2.25.0), [LICENSE](https://github.com/hashicorp/hcl/blob/v2.25.0/LICENSE) |

The module is imported by `internal/architecturev2renderer`, `internal/engine`,
`internal/tofu`, `internal/terramatehost` and `internal/restoreactivation`; the
import chain `cmd/stackkit` -> `cmd/stackkit/commands` ->
`internal/architecturev2renderer` reaches it (static import check on
2026-12-04, build tags not evaluated). The complete MPL-2.0 text is in
[LICENSE-MPL-2.0](LICENSE-MPL-2.0).

## Optional Ente operator container

The node operator supplies the [official Ente CLI](https://github.com/ente-io/ente)
when building the optional operator container. The repository includes no
CLI executable. The upstream project publishes its source under the
[GNU Affero General Public License v3](https://github.com/ente-io/ente/blob/main/LICENSE).
Keep the license, notices and corresponding source of the chosen release
with any distributed image. The adapter uses the existing Go MCP SDK.
