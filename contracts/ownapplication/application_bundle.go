package ownapplication

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Installation is supplied by verified applied state, never by a live write's
// caller. Offline rendering accepts an explicit installation for inspection.
type Installation struct {
	Domain        string `json:"domain"`
	SiteRef       string `json:"siteRef"`
	NodeRef       string `json:"nodeRef"`
	CoreModuleRef string `json:"coreModuleRef"`
	TLSIssuerRef  string `json:"tlsIssuerRef"`
	TLSProfileRef string `json:"tlsProfileRef"`
	Exposure      string `json:"exposure"`
}

// Bundle adapts desired state into the common application delivery graph.
// ResolvedImage is registry-observed before approval; execution uses that digest.
type Bundle struct {
	APIVersion    string       `json:"apiVersion"`
	Application   Application  `json:"application"`
	Installation  Installation `json:"installation"`
	ResolvedImage string       `json:"resolvedImage,omitempty"`
	// ImageID is derived from the verified manifest/config by the node, never desired state.
	ImageID string `json:"imageID,omitempty"`
	// ResolvedImages and ImageIDs carry the image custody of every service of a
	// homelab.own-application/v3 or v5 project, keyed by service name. A project
	// never carries the single-container custody above.
	ResolvedImages map[string]string `json:"resolvedImages,omitempty"`
	ImageIDs       map[string]string `json:"imageIDs,omitempty"`
}

// ValidateRegistry is the single image-host admission rule. It performs no DNS
// lookup; transport additionally rejects non-public resolved addresses.
func ValidateRegistry(registry string) error {
	host, port, explicit := strings.Cut(registry, ":")
	if explicit && port != "443" {
		return errors.New("own image registry permits only HTTPS port 443")
	}
	if len(host) > 253 || !strings.Contains(host, ".") {
		return errors.New("own image registry requires a public DNS name over HTTPS")
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return errors.New("IP-literal image registries are forbidden")
	}
	for _, part := range strings.Split(host, ".") {
		if !dnsLabel.MatchString(part) {
			return errors.New("image registry must use canonical public DNS labels")
		}
	}
	suffix, _ := publicsuffix.PublicSuffix(host)
	_, icann := publicsuffix.PublicSuffix(host[strings.LastIndex(host, ".")+1:])
	if !icann || suffix == host {
		return errors.New("private, reserved and unknown registry DNS suffixes are forbidden")
	}
	// Special-use names nested beneath an otherwise public suffix are private too.
	for _, suffix := range []string{"localhost", "local", "localdomain", "lan", "home", "internal", "test", "invalid", "example", "onion", "alt", "arpa", "home.arpa"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return errors.New("private registry DNS suffix is forbidden")
		}
	}
	return nil
}

func SplitImage(image string) (string, string, error) {
	registry, _, _ := strings.Cut(image, "/")
	if err := ValidateRegistry(registry); err != nil {
		return "", "", err
	}
	if image != strings.TrimSpace(image) || len(image) > 512 {
		return "", "", errors.New("image reference is not canonical")
	}
	if repo, d, ok := strings.Cut(image, "@"); ok {
		if repository.MatchString(repo) && digest.MatchString(d) {
			return repo, d, nil
		}
	} else if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") && i > 0 {
		if repository.MatchString(image[:i]) && tag.MatchString(image[i+1:]) {
			return image, "", nil
		}
	}
	return "", "", errors.New("image must be registry/repository:tag or registry/repository@sha256:<64 lowercase hex>; schemes, implicit tags and builds are forbidden")
}

func (b Bundle) Validate() error {
	if b.ImageID != "" && (!digest.MatchString(b.ImageID) || b.ResolvedImage == "") {
		return errors.New("invalid node-derived image identity")
	}
	if b.APIVersion != BundleVersion {
		return errors.New("own application bundle version is invalid")
	}
	if err := b.Application.Validate(); err != nil {
		return err
	}
	i := b.Installation
	if b.Application.Hostname != b.Application.WorkloadRef()+"."+i.Domain || !label.MatchString(i.SiteRef) || !label.MatchString(i.NodeRef) {
		return errors.New("own application must bind the installation domain and exact local node")
	}
	switch i.CoreModuleRef {
	case HomeCoreModuleRef:
	case CloudCoreModuleRef:
		if err := b.Application.AdmitCloudServer(); err != nil {
			return err
		}
		if i.Exposure != "remote-private" {
			return errors.New("an own application on a cloud server answers signed-in members over the Internet only")
		}
	default:
		return errors.New("own applications require an installed Direct Compose Home core or Cloud Kit core")
	}
	if i.TLSIssuerRef == "" || i.TLSProfileRef == "" || (i.Exposure != "local-only" && i.Exposure != "remote-private" && i.Exposure != "public") {
		return errors.New("own application requires existing routing, TLS and exposure authority")
	}
	if b.Application.IsProject() {
		if b.ResolvedImage != "" || b.ImageID != "" {
			return errors.New("a project carries the image custody of every service, not of a single container")
		}
		return b.validateProjectImages()
	}
	if b.Application.IsLocalBuild() {
		// A local build is pinned on the node: nothing is resolved from a
		// registry and the node-derived image ID must be the pinned digest.
		if b.ResolvedImage != "" && b.ResolvedImage != b.Application.Image {
			return errors.New("a local build resolves to its own pinned local-build reference only")
		}
		if b.ImageID != "" && b.ImageID != b.Application.LocalBuild.ImageDigest {
			return errors.New("node-observed local build image differs from localBuild.imageDigest")
		}
		return nil
	}
	if b.ResolvedImage != "" {
		if err := validateResolvedImage(b.Application.Image, b.ResolvedImage); err != nil {
			return err
		}
	}
	return nil
}

// validateProjectImages admits the node-observed image custody of every
// service of a project. An unresolved project is still a valid desired state,
// and node-derived ImageIDs are checked once admitted (matching single-container
// ImageID).
func (b Bundle) validateProjectImages() error {
	if len(b.ResolvedImages) == 0 && len(b.ImageIDs) == 0 {
		return nil
	}
	if len(b.ResolvedImages) != len(b.Application.Services) || (len(b.ImageIDs) != 0 && len(b.ImageIDs) != len(b.Application.Services)) {
		return errors.New("a resolved project carries the image custody of every service")
	}
	for _, s := range b.Application.Services {
		resolved, ok := b.ResolvedImages[s.Name]
		if !ok {
			return fmt.Errorf("service %s has no resolved image", s.Name)
		}
		if err := validateResolvedImage(s.Image, resolved); err != nil {
			return fmt.Errorf("service %s: %w", s.Name, err)
		}
		if len(b.ImageIDs) != 0 {
			id, ok := b.ImageIDs[s.Name]
			if !ok || !digest.MatchString(id) {
				return fmt.Errorf("service %s has an invalid node-derived image identity", s.Name)
			}
		}
	}
	return nil
}

// ImagesResolved reports whether every declared container of the bundle
// carries its node-observed image custody.
func (b Bundle) ImagesResolved() bool {
	if b.Application.IsProject() {
		if len(b.ResolvedImages) != len(b.Application.Services) || (len(b.ImageIDs) != 0 && len(b.ImageIDs) != len(b.Application.Services)) {
			return false
		}
		for _, s := range b.Application.Services {
			if b.ResolvedImages[s.Name] == "" || (len(b.ImageIDs) != 0 && b.ImageIDs[s.Name] == "") {
				return false
			}
		}
		return true
	}
	return b.ResolvedImage != ""
}

// ProjectRelease is the release identity of a project: the resolved image of
// every service in declared order. It names the whole project, not one
// container.
func (b Bundle) ProjectRelease() string {
	parts := make([]string, 0, len(b.Application.Services))
	for _, s := range b.Application.Services {
		image := s.Image
		if pinned := b.ResolvedImages[s.Name]; pinned != "" {
			image = pinned
		}
		parts = append(parts, s.Name+"="+image)
	}
	return strings.Join(parts, ",")
}

// validateResolvedImage admits a node-observed image against the desired
// reference: the resolved image must be pinned by digest and must name the
// same repository as the desired image.
func validateResolvedImage(desired, resolved string) error {
	repo, d, err := SplitImage(resolved)
	if err != nil || d == "" {
		return errors.New("resolved image must be pinned by digest")
	}
	want, _, _ := SplitImage(desired)
	if colon := strings.LastIndex(want, ":"); colon > strings.LastIndex(want, "/") {
		want = want[:colon]
	}
	_, desiredDigest, _ := SplitImage(desired)
	if desiredDigest != "" && desiredDigest != d {
		return errors.New("resolved image differs from desired digest")
	}
	if repo != want {
		return errors.New("resolved image repository differs from desired reference")
	}
	return nil
}

// AdmitImageConfiguration closes authority inherited from an image rather
// than the desired document. In particular Dockerfile routing labels must not
// create a second ingress path outside the reviewed router and Access Gate.
func (a Application) AdmitImageConfiguration(raw []byte) error {
	var mounts []string
	if a.Volume != nil {
		mounts = []string{a.Volume.MountPath}
	}
	return admitImageConfiguration(raw, mounts)
}

// AdmitImageConfiguration closes the authority inherited from the image of
// one project service rather than from the user contract.
func (s Service) AdmitImageConfiguration(raw []byte) error {
	var mounts []string
	for _, volume := range s.VolumeList() {
		mounts = append(mounts, volume.MountPath)
	}
	return admitImageConfiguration(raw, mounts)
}

// KeepsImageVolume reports whether the admitted mount path keeps the volume an
// image declares. Images may write the path with a trailing slash; Docker mounts
// both spellings at the same place.
func KeepsImageVolume(mountPath, declared string) bool {
	return mountPath != "" && path.Clean(declared) == mountPath
}

// admitImageConfiguration refuses an image that declares a volume the
// contract did not admit, and an image that carries routing labels.
func admitImageConfiguration(raw []byte, mounts []string) error {
	if len(raw) == 0 || len(raw) > 256<<10 {
		return errors.New("image configuration is unavailable or exceeds its bound")
	}
	var config struct {
		Labels  map[string]string          `json:"Labels"`
		Volumes map[string]json.RawMessage `json:"Volumes"`
	}
	if err := json.Unmarshal(raw, &config); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("image configuration is malformed")
	}
	for label := range config.Labels {
		if strings.HasPrefix(strings.ToLower(label), "traefik.") {
			return errors.New("image inherits routing labels; use an image without traefik.* labels")
		}
	}
	for mount := range config.Volumes {
		if !slices.ContainsFunc(mounts, func(kept string) bool { return KeepsImageVolume(kept, mount) }) {
			return fmt.Errorf("image declares an unmanaged volume at %.120q; it must match an admitted named volume", mount)
		}
	}
	return nil
}
