package nativehost

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"path"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
)

// ResolveOwnApplicationImage observes only a public HTTPS registry manifest,
// before approval. It pulls no layers and starts no daemon or container.
//
// A local-build reference is already pinned to its local image ID: it resolves
// to itself without any network access, or is refused when malformed.
func ResolveOwnApplicationImage(ctx context.Context, image string) (string, error) {
	if IsLocalBuildImage(image) {
		if _, _, e := ParseLocalBuildImage(image); e != nil {
			return "", e
		}
		return image, nil
	}
	_, digest, e := ownapplication.SplitImage(image)
	if e != nil {
		return "", e
	}
	if digest != "" {
		return image, nil
	}
	ref, e := name.ParseReference(image, name.StrictValidation)
	if e != nil {
		return "", errors.New("image registry reference is invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	registry := newOwnRegistryTransport()
	defer registry.next.CloseIdleConnections()
	manifest, e := remote.Get(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithTransport(registry))
	if e != nil {
		return "", errors.New("public HTTPS registry manifest resolution failed; supply an accessible image or its immutable digest")
	}
	repository, _, _ := ownapplication.SplitImage(image)
	repository = repository[:strings.LastIndex(repository, ":")]
	pinned := repository + "@" + manifest.Digest.String()
	if _, d, e := ownapplication.SplitImage(pinned); e != nil || d == "" {
		return "", errors.New("registry did not return an admitted SHA-256 manifest")
	}
	return pinned, nil
}

// VerifyOwnApplicationImageDigest observes that a public HTTPS registry still
// serves the exact digest-pinned manifest, through the same address policy as
// tag resolution. It pulls no layers. Adoption uses it to refuse an image that
// exists only on this host.
func VerifyOwnApplicationImageDigest(ctx context.Context, image string) error {
	if IsLocalBuildImage(image) {
		return localBuildRefusal(LocalBuildRefusalRegistryForbidden, "a local build is verified in the local container engine, never against a registry")
	}
	_, digest, e := ownapplication.SplitImage(image)
	if e != nil {
		return e
	}
	if digest == "" {
		return errors.New("adoption requires a digest-pinned registry image")
	}
	ref, e := name.ParseReference(image, name.StrictValidation)
	if e != nil {
		return errors.New("image registry reference is invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	registry := newOwnRegistryTransport()
	defer registry.next.CloseIdleConnections()
	descriptor, e := remote.Head(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithTransport(registry))
	if e != nil {
		return errors.New("the public HTTPS registry does not serve this image digest; a local-only or built image cannot be adopted")
	}
	if descriptor.Digest.String() != digest {
		return errors.New("the registry answered a different manifest digest")
	}
	return nil
}

// ownRegistryAnswerLimit bounds every answer of a registry that is read into
// memory: manifests, tokens, errors and image configurations. Real ones are far
// smaller, and registries accept no larger manifest themselves.
const ownRegistryAnswerLimit = 4 << 20

// ownImageLayerLimit is far above any real layer. With it the sum of all layers
// a manifest can name stays a number.
const ownImageLayerLimit = 1 << 40

// ownRegistryTransport reaches public HTTPS registries only and reads no answer
// beyond its bound. A registry is as untrusted as the image it serves.
type ownRegistryTransport struct {
	next *http.Transport
	// layers holds the size of each layer the manifest declares, by digest. Only
	// layers are larger than an answer; they are streamed to disk.
	layers map[string]int64
}

func newOwnRegistryTransport() *ownRegistryTransport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // A proxy must not bypass address admission.
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	transport.DialContext = dialOwnRegistry
	// Nothing unpacks an answer on the way: the bytes counted are those sent.
	transport.DisableCompression = true
	return &ownRegistryTransport{next: transport}
}

func (t *ownRegistryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Applies to manifests, bearer-token realms and every redirect; the library's
	// automatic plain HTTP fallback is rejected before any dial.
	if r.URL.Scheme != "https" || r.URL.User != nil || ownapplication.ValidateRegistry(r.URL.Host) != nil {
		return nil, errors.New("registry transport requires public DNS over HTTPS port 443")
	}
	response, e := t.next.RoundTrip(r)
	if e != nil {
		return nil, e
	}
	limit := int64(ownRegistryAnswerLimit)
	if response.StatusCode == http.StatusOK {
		// A registry redirects a layer to its storage, whose URL names no digest.
		asked := r
		for asked.Response != nil && asked.Response.Request != nil {
			asked = asked.Response.Request
		}
		if size, layer := t.layers[path.Base(asked.URL.Path)]; layer {
			limit = size
		}
	}
	response.Body = http.MaxBytesReader(nil, response.Body, limit)
	return response, nil
}

// admitManifest refuses an image whose manifest declares sizes no real image
// has, before anything it names is read, and returns the size of its layers. A
// size below zero means "unknown" to the library, which then reads without end;
// one of zero is a manifest that names none, because no layer is empty.
func (t *ownRegistryTransport) admitManifest(manifest *v1.Manifest) (uint64, error) {
	if size := manifest.Config.Size; size <= 0 || size > ownRegistryAnswerLimit {
		return 0, fmt.Errorf("the image declares a configuration of %d bytes; at most %d MiB are read", size, ownRegistryAnswerLimit>>20)
	}
	total := uint64(0)
	t.layers = map[string]int64{}
	for _, layer := range manifest.Layers {
		digest := layer.Digest.String()
		if _, repeated := t.layers[digest]; repeated {
			continue
		}
		if layer.Size <= 0 {
			return 0, errors.New("the registry names no size for a layer of the image, so nobody can tell whether it fits on the disk")
		}
		if layer.Size > ownImageLayerLimit {
			return 0, fmt.Errorf("the image declares a layer of %d bytes", layer.Size)
		}
		t.layers[digest] = layer.Size
		total += uint64(layer.Size) // #nosec G115 -- not negative
	}
	return total, nil
}

func dialOwnRegistry(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil || port != "443" || ownapplication.ValidateRegistry(host) != nil {
		return nil, errors.New("registry dial address is not admitted")
	}
	addresses, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil || len(addresses) == 0 {
		return nil, errors.New("public registry DNS unavailable")
	}
	for _, ip := range addresses {
		if !publicRegistryAddress(ip) {
			return nil, errors.New("registry DNS resolves to a non-public address")
		}
	}
	// Dial the already checked address, never resolve the hostname a second time.
	var last error
	for _, ip := range addresses {
		conn, e := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
		last = e
	}
	return nil, last
}

func publicRegistryAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	// IANA special-use ranges, including CGNAT, documentation, benchmarking,
	// transition prefixes and IPv6 translation paths to private IPv4 targets.
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return false
		}
	}
	return ip.Is4() || netip.MustParsePrefix("2000::/3").Contains(ip)
}

// AdmitImage fetches the approved manifest and every blob through the same
// public-address HTTPS transport. The daemon only imports a private archive;
// it never follows user-selected registry URLs or pulls an image itself.
//
// A project imports the approved image of every service it declares, except
// one the caller already names by the local image ID the application runs.
//
// A local-build image is never fetched: it must already exist in the local
// engine with the exact pinned image ID, under mandatory firewall confinement.
//
// An image that does not fit on the disk is refused before the engine gets it.
func (r *OwnApplicationRuntime) AdmitImage(ctx context.Context, b ownapplication.Bundle) (ownapplication.Bundle, error) {
	return r.AdmitImageBeside(ctx, b, 0)
}

// AdmitImageBeside is AdmitImage for a caller that next writes that many bytes
// to the volumes of the engine; they have to fit as well.
func (r *OwnApplicationRuntime) AdmitImageBeside(ctx context.Context, b ownapplication.Bundle, bytes uint64) (ownapplication.Bundle, error) {
	room := &importRoom{runtime: r, bundle: b, beside: bytes}
	if e := ownApplicationLocalBuildAdmitted(b); e != nil {
		return b, e
	}
	if b.Application.IsProject() {
		resolved := map[string]string{}
		identities := map[string]string{}
		for _, s := range b.Application.Services {
			image, ok := b.ResolvedImages[s.Name]
			if !ok {
				return b, errors.New("secure import of approved own application image failed at reference")
			}
			if kept := b.ImageIDs[s.Name]; ownLocalImageID(kept) && r.ownImagePresent(ctx, kept) {
				resolved[s.Name] = image
				identities[s.Name] = kept
				continue
			}
			id, e := r.admitImage(ctx, image, room, func(metadata []byte) error {
				return s.AdmitImageConfiguration(metadata)
			})
			if e != nil {
				return b, e
			}
			resolved[s.Name] = image
			identities[s.Name] = id
		}
		b.ResolvedImages = resolved
		b.ImageIDs = identities
		if e := r.admitImageConfiguration(ctx, b); e != nil {
			return b, e
		}
		return b, nil
	}
	id, e := r.admitImage(ctx, b.ResolvedImage, room, b.Application.AdmitImageConfiguration)
	if e != nil {
		return b, e
	}
	b.ImageID = id
	if e = r.admitImageConfiguration(ctx, b); e != nil {
		return b, e
	}
	return b, nil
}

// RestoreImages brings back the exact images a signed record names, for a
// server that lost them. An image that is still here stays as it is.
func (r *OwnApplicationRuntime) RestoreImages(ctx context.Context, b ownapplication.Bundle) (ownapplication.Bundle, error) {
	if !b.Application.IsProject() && ownLocalImageID(b.ImageID) && r.ownImagePresent(ctx, b.ImageID) {
		return b, nil
	}
	return r.AdmitImage(ctx, b)
}

// ownImagePresent reports whether the local engine still holds the image with
// this exact content-addressed ID.
func (r *OwnApplicationRuntime) ownImagePresent(ctx context.Context, id string) bool {
	_, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", "{{json .Config}}", id}, r.ops.workspaceRoot)
	return err == nil
}

// Reason codes of an own application image the node does not run.
const (
	// ImageRefusalImport: the image could not be fetched or loaded.
	ImageRefusalImport = "image_import_failed"
	// ImageRefusalUnsupported: the image keeps data the document does not name,
	// carries router labels or declares sizes no image has.
	ImageRefusalUnsupported = "image_unsupported"
	// ImageRefusalDisk: the image does not fit on the disk of the node.
	ImageRefusalDisk = TrialDiskInsufficient
)

// ownImportRepository names the images this node imported for own applications.
const ownImportRepository = "stackkit.invalid/own-import"

// ImageRefusal is a refused image with the reason code a caller can act on.
// Nothing of the application changed yet.
type ImageRefusal struct {
	Code string
	Err  error
}

func (e *ImageRefusal) Error() string { return e.Err.Error() }
func (e *ImageRefusal) Unwrap() error { return e.Err }

// admitImage imports one approved image and returns its local image identity.
// It refuses anything that is not already pinned by digest.
func (r *OwnApplicationRuntime) admitImage(ctx context.Context, resolved string, room *importRoom, admit func([]byte) error) (string, error) {
	phase := "reference"
	fail := func() (string, error) {
		return "", &ImageRefusal{Code: ImageRefusalImport, Err: errors.New("secure import of approved own application image failed at " + phase)}
	}
	if IsLocalBuildImage(resolved) {
		return r.admitLocalBuildImage(ctx, resolved, admit)
	}
	if _, d, e := ownapplication.SplitImage(resolved); e != nil || d == "" {
		return fail()
	}
	trial := r.ops.trial
	if trial != nil {
		if image, ok := trial.imported[resolved]; ok {
			if e := admit(image.config); e != nil {
				return "", &ImageRefusal{Code: ImageRefusalUnsupported, Err: e}
			}
			return image.id, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	registry := newOwnRegistryTransport()
	defer registry.next.CloseIdleConnections()
	ref, e := name.ParseReference(resolved, name.StrictValidation)
	if e != nil {
		return fail()
	}
	phase = "manifest"
	image, e := remote.Image(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithTransport(registry), remote.WithPlatform(v1.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}))
	if e != nil {
		return fail()
	}
	manifest, e := image.Manifest()
	if e != nil {
		return fail()
	}
	compressed, e := registry.admitManifest(manifest)
	if e != nil {
		return "", &ImageRefusal{Code: ImageRefusalUnsupported, Err: e}
	}
	if trial != nil {
		// The archive and the copy the engine makes of it.
		if e = trial.disks.admit(trialSpace{bytes: compressed}.times(2)); e != nil {
			return "", e
		}
	}
	phase = "config"
	config, e := image.ConfigFile()
	if e != nil {
		return fail()
	}
	raw, e := json.Marshal(config.Config)
	if e != nil {
		return fail()
	}
	if e = admit(raw); e != nil {
		return "", &ImageRefusal{Code: ImageRefusalUnsupported, Err: e}
	}
	id, e := image.ConfigName()
	if e != nil {
		return fail()
	}
	tag, e := name.NewTag(ownImportRepository+":"+id.Hex, name.StrictValidation)
	if e != nil {
		return fail()
	}
	stored := false
	if trial == nil {
		// An image that is here already is not fetched again: the way back of an
		// update must not depend on free space.
		var identity string
		if identity, stored = storedImage(ctx, tag.String(), id.String(), resolved, config); identity != "" {
			return identity, nil
		}
		phase = "local engine"
		if e = room.prepare(ctx); e != nil {
			return fail()
		}
		if e = room.admitDownload(compressed); e != nil {
			return "", e
		}
	}
	archive, e := r.importArchive()
	if e != nil {
		return fail()
	}
	defer archive.Close()
	phase = "archive"
	if e = tarball.Write(tag, image, archive); e != nil {
		return fail()
	}
	load := ctx
	if trial == nil && !stored {
		if e = room.admitImport(ctx, archive, manifest, compressed, room.mounts[resolved]); e != nil {
			return "", e
		}
	}
	if trial != nil {
		if e = trial.admitImport(ctx, archive, manifest, compressed, trial.mounts[resolved]); e != nil {
			return "", e
		}
		// The engine finishes an import nobody waits for any more. Wait, so that
		// the removal of the trial finds the image.
		var loaded context.CancelFunc
		load, loaded = context.WithTimeout(context.WithoutCancel(ctx), TrialLimit)
		defer loaded()
	}
	phase = "local archive load"
	if _, e = archive.Seek(0, io.SeekStart); e != nil {
		return fail()
	}
	loading := ownDocker(load, "image", "load")
	loading.Stdin = archive
	if e = loading.Run(); e != nil {
		return fail()
	}
	phase = "local image identity"
	local, e := ownDocker(ctx, "image", "inspect", tag.String()).Output()
	if e != nil {
		return fail()
	}
	identity, e := loadedImageIdentity(local, config)
	if e != nil {
		return fail()
	}
	if trial != nil {
		trial.imported[resolved] = trialImport{id: identity, config: raw}
	}
	return identity, nil
}

// loadedImageIdentity returns the ID the local engine gave the image it just
// loaded. The classic image store names an image by its configuration digest;
// the containerd store, the default of a new Docker 29, by a manifest digest it
// computes on import. Only that ID finds the image afterwards, so it is
// observed instead of derived, and the unpacked layers have to be the ones the
// approved configuration lists.
func loadedImageIdentity(inspected []byte, approved *v1.ConfigFile) (string, error) {
	var images []struct {
		ID     string `json:"Id"`
		RootFS struct {
			Layers []string `json:"Layers"`
		} `json:"RootFS"`
	}
	if err := json.Unmarshal(inspected, &images); err != nil || len(images) != 1 || !ownLocalImageID(images[0].ID) {
		return "", errors.New("the local engine reports no immutable image identity")
	}
	layers := make([]string, 0, len(approved.RootFS.DiffIDs))
	for _, layer := range approved.RootFS.DiffIDs {
		layers = append(layers, layer.String())
	}
	if len(layers) == 0 || !slices.Equal(layers, images[0].RootFS.Layers) {
		return "", errors.New("the local image differs from the approved image")
	}
	return images[0].ID, nil
}

func ownDocker(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "docker", append([]string{"--host", ownLocalDockerEndpoint()}, args...)...)
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	return command
}

func ownLocalDockerEndpoint() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}
	return "unix:///var/run/docker.sock"
}

// LocalBuildImagePrefix is the image trust class of an image built on this
// node (D-2026-12-25-10). It is not a DNS name: a local-build reference never
// reaches a registry, a tag lookup or a pull.
const LocalBuildImagePrefix = "local-build/"

// Typed refusal codes of the local-build importer. Every refusal fails closed:
// there is no tag fallback and no remote pull.
const (
	LocalBuildRefusalReferenceInvalid  = "local_build_image_reference_invalid"
	LocalBuildRefusalMissing           = "local_build_image_missing"
	LocalBuildRefusalDigestMismatch    = "local_build_image_digest_mismatch"
	LocalBuildRefusalInspectFailed     = "local_build_image_inspect_failed"
	LocalBuildRefusalOutboundForbidden = "local_build_outbound_internet_forbidden"
	LocalBuildRefusalEgressRequired    = "local_build_egress_allowlist_required"
	LocalBuildRefusalRegistryForbidden = "local_build_registry_lookup_forbidden"
)

// LocalBuildRefusal is the typed refusal of one local-build admission step.
type LocalBuildRefusal struct {
	Code   string
	Reason string
}

func (e *LocalBuildRefusal) Error() string { return e.Code + ": " + e.Reason }

// Is matches refusals by code, so callers can test errors.Is(err, &LocalBuildRefusal{Code: ...}).
func (e *LocalBuildRefusal) Is(target error) bool {
	t, ok := target.(*LocalBuildRefusal)
	return ok && t.Code == e.Code
}

func localBuildRefusal(code, reason string) error {
	return &LocalBuildRefusal{Code: code, Reason: reason}
}

// IsLocalBuildImage reports whether image claims the local-build trust class.
// A claimed but malformed reference is still a local build: it is refused by
// ParseLocalBuildImage and never handed to the registry importer.
func IsLocalBuildImage(image string) bool { return strings.HasPrefix(image, LocalBuildImagePrefix) }

// ParseLocalBuildImage admits only local-build/<name>@sha256:<64 lowercase hex>.
func ParseLocalBuildImage(image string) (string, string, error) {
	rest, ok := strings.CutPrefix(image, LocalBuildImagePrefix)
	if !ok {
		return "", "", localBuildRefusal(LocalBuildRefusalReferenceInvalid, "image is not a local-build reference")
	}
	name, digest, ok := strings.Cut(rest, "@")
	if !ok || !ownapplication.ValidName(name) || !ownLocalImageID(digest) {
		return "", "", localBuildRefusal(LocalBuildRefusalReferenceInvalid, "a local build is local-build/<name>@sha256:<64 lowercase hex>")
	}
	return name, digest, nil
}

// AdmitLocalBuildIsolation requires the managed own-application firewall
// confinement of a local build before it is imported, rendered or started:
// outbound Internet off unless the owner named an elevation (either explicitly
// via ownerOutboundApproval or on a.LocalBuild.OutboundApprovalRef), and a
// non-empty allowlist of pinned RFC1918 IPv4 targets that the ownappfirewall
// compiler accepts. The allowlist puts the container on the default-deny
// firewalled bridge, never on an unmanaged network.
func AdmitLocalBuildIsolation(a ownapplication.Application, ownerOutboundApproval string) error {
	contractApproval := a.LocalBuildOutboundApprovalRef()
	approval := ownerOutboundApproval
	if approval == "" {
		approval = contractApproval
	}
	if a.OutboundEnabled() {
		if !ownapplication.ValidOutboundApprovalRef(approval) {
			return localBuildRefusal(LocalBuildRefusalOutboundForbidden, "outbound Internet for a local build requires the owner's named elevation")
		}
		if ownerOutboundApproval != "" && contractApproval != "" && ownerOutboundApproval != contractApproval {
			return localBuildRefusal(LocalBuildRefusalOutboundForbidden, "localBuild.outboundApprovalRef conflicts with the owner's named elevation")
		}
	} else if contractApproval != "" {
		return localBuildRefusal(LocalBuildRefusalOutboundForbidden, "localBuild.outboundApprovalRef elevates outbound Internet; set outboundInternet true or omit it")
	}
	if len(a.EgressAllowlist) == 0 {
		return localBuildRefusal(LocalBuildRefusalEgressRequired, "a local build requires a non-empty egressAllowlist of pinned RFC1918 IPv4 targets")
	}
	targets := make([]ownappfirewall.AllowTarget, 0, len(a.EgressAllowlist))
	for _, t := range a.EgressAllowlist {
		if err := ownapplication.ValidateEgressTarget(t); err != nil {
			return localBuildRefusal(LocalBuildRefusalEgressRequired, err.Error())
		}
		ip, err := netip.ParseAddr(t.Host)
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return localBuildRefusal(LocalBuildRefusalEgressRequired, "local build egress target "+t.Host+" must be a pinned RFC1918 IPv4 address")
		}
		targets = append(targets, ownappfirewall.AllowTarget{Host: t.Host, Port: t.Port, Protocol: t.Protocol})
	}
	if _, err := ownappfirewall.ValidateAllowlist(targets); err != nil {
		return localBuildRefusal(LocalBuildRefusalEgressRequired, err.Error())
	}
	if !a.Firewalled() {
		return localBuildRefusal(LocalBuildRefusalEgressRequired, "a local build runs only on the managed own-application firewall bridge")
	}
	return nil
}

// ownApplicationLocalBuildAdmitted applies the isolation gate to every
// local-build image of a bundle. Bundles without a local build pass unchanged.
func ownApplicationLocalBuildAdmitted(b ownapplication.Bundle) error {
	images := []string{b.Application.Image, b.ResolvedImage}
	for _, s := range b.Application.Services {
		images = append(images, s.Image, b.ResolvedImages[s.Name])
	}
	for _, image := range images {
		if IsLocalBuildImage(image) {
			if _, _, err := ParseLocalBuildImage(image); err != nil {
				return err
			}
			return AdmitLocalBuildIsolation(b.Application, b.Application.LocalBuildOutboundApprovalRef())
		}
	}
	return nil
}

// admitLocalBuildImage verifies a node-built image in the local engine only.
// It inspects the exact pinned image ID (never the mutable local-build tag),
// requires the engine to report that same immutable ID and admits its
// configuration. It never contacts a registry and never pulls.
func (r *OwnApplicationRuntime) admitLocalBuildImage(ctx context.Context, image string, admit func([]byte) error) (string, error) {
	_, digest, err := ParseLocalBuildImage(image)
	if err != nil {
		return "", err
	}
	raw, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", ownLocalImageIDFormat, digest}, r.ops.workspaceRoot)
	if err != nil {
		var process *standaloneComposeProcessError
		if errors.As(err, &process) && strings.Contains(strings.ToLower(process.output), "no such image") {
			return "", localBuildRefusal(LocalBuildRefusalMissing, "the pinned local build image is not present in the local container engine")
		}
		return "", localBuildRefusal(LocalBuildRefusalInspectFailed, "the local container engine could not be observed for the pinned local build")
	}
	var observed string
	if json.Unmarshal(bytes.TrimSpace(raw), &observed) != nil || !ownLocalImageID(observed) {
		return "", localBuildRefusal(LocalBuildRefusalInspectFailed, "the local container engine returned no immutable image ID")
	}
	if observed != digest {
		return "", localBuildRefusal(LocalBuildRefusalDigestMismatch, "the local image ID differs from the pinned local build digest")
	}
	metadata, err := r.ops.runner.Run(ctx, []string{"image", "inspect", "--format", "{{json .Config}}", digest}, r.ops.workspaceRoot)
	if err != nil {
		return "", localBuildRefusal(LocalBuildRefusalInspectFailed, "own application image configuration observation failed")
	}
	if err = admit(metadata); err != nil {
		return "", err
	}
	return digest, nil
}
