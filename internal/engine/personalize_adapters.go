package engine

// Tier-2b personalize/* executors (ADR-0055 Tier 2b, D-2026-12-02-07).
//
// Every executor here writes one closed set of managed fragment files into a
// directory it owns, re-renders the same bytes on VerifyReadback and removes
// exactly those files (in reverse order) on Cleanup. A fragment carries only
// values derived from the validated BrandProjection (display name, accent and
// mark) and, for Homepage, from validated workload slugs; there is no URL, CSS
// or other free-form field, and every text reaches its sink only through the
// resolvedplan escapers (EscapeHTML, EscapeJSON, EscapeYAML, CSSColor).
//
// Base Hub, Homepage and Homarr additionally receive the Stack Identity logo
// as logo.svg, rendered on the node by resolvedplan (BrandProjection.LogoSVG)
// from the closed mark selection; no person-authored SVG ever reaches it. A
// projection without a renderable mark (a stack_identity.v1 fallback, or a
// monogram without its wordmark) has no logo: the file is then absent, and a
// logo left by an earlier run is removed on Apply and reported as drift on
// VerifyReadback. TinyAuth has no logo setting at its pin, and Uptime Kuma
// takes a raster status-page icon only, so neither receives the file.
//
// The executors never write outside their managed directory. The Homepage
// executor additionally refuses a managed directory that overlaps the
// person- or agent-owned overlay directory (/etc/stackkit/homepage/custom):
// overlay files are never written, replaced or deleted by Apply or Cleanup
// (A0.1, overlay-wins). The fragments are an additional managed layer and
// never a second writer of the OpenTofu-generated configuration.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Registered Tier-2b adapter references with a shipped executor.
const (
	PersonalizeBaseHubBranding     = "personalize/base-hub-branding"
	PersonalizeTinyAuthBranding    = "personalize/tinyauth-branding"
	PersonalizeHomepageTailoring   = "personalize/homepage-tailoring"
	PersonalizeUptimeKumaTailoring = "personalize/uptime-kuma-tailoring"
	PersonalizeHomarrTailoring     = "personalize/homarr-tailoring"
	// PersonalizePocketIDBranding gives the sign-in page the household's look;
	// internal/identity owns it.
	PersonalizePocketIDBranding = "personalize/pocketid-branding"
	// PersonalizeApplicationSettings executes the tailoring an application
	// module declares; internal/appsetup owns it.
	PersonalizeApplicationSettings = "personalize/application-settings"
)

// Default node paths of the managed personalization directories. The
// Homepage overlay directory is the A0.1 user/agent-owned overlay.
const (
	DefaultBaseHubPersonalizeDir    = "/etc/stackkit/base-hub/personalize"
	DefaultTinyAuthPersonalizeDir   = "/etc/stackkit/tinyauth/personalize"
	DefaultHomepagePersonalizeDir   = "/etc/stackkit/homepage/personalize"
	DefaultHomepageOverlayDir       = "/etc/stackkit/homepage/custom"
	DefaultUptimeKumaPersonalizeDir = "/etc/stackkit/uptime-kuma/personalize"
	DefaultHomarrPersonalizeDir     = "/etc/stackkit/homarr/personalize"

	personalizeFileMode fs.FileMode = 0o644
	personalizeDirMode  fs.FileMode = 0o755
	// maxPersonalizationWorkloads bounds the Homepage tailoring group.
	maxPersonalizationWorkloads = 64
)

// PersonalizationInput is the input every executor in this file accepts,
// either by value or by pointer.
type PersonalizationInput struct {
	// Brand is the validated projection (resolvedplan.ParseBrandProjection).
	Brand *resolvedplan.BrandProjection
	// Workloads are the workloads resolved to tailored, in display order.
	// Only the Homepage tailoring reads them.
	Workloads []PersonalizationWorkload
}

// PersonalizationWorkload is one tailored workload tile. ID is the workload
// slug and doubles as the Docker container name for the health badge.
type PersonalizationWorkload struct {
	ID          string
	DisplayName string
}

// PersonalizationPaths places every managed directory below Root (empty is
// the node root "/"). OverlayDir overrides the Homepage overlay directory.
type PersonalizationPaths struct {
	Root       string
	OverlayDir string
}

// NewPersonalizationExecutor returns the registered executor for ref.
func NewPersonalizationExecutor(ref string, paths PersonalizationPaths) (PersonalizationExecutor, error) {
	if _, ok := LookupAdapter(AdapterPersonalize, ref); !ok {
		return nil, fail(ErrUnknownAdapter, "personalization.adapterId", "%q is not a registered personalization adapter", ref)
	}
	root := paths.Root
	if root == "" {
		root = string(filepath.Separator)
	}
	at := func(dir string) string { return filepath.Join(root, dir) }
	switch ref {
	case PersonalizeBaseHubBranding:
		return NewBaseHubBrandingExecutor(at(DefaultBaseHubPersonalizeDir))
	case PersonalizeTinyAuthBranding:
		return NewTinyAuthBrandingExecutor(at(DefaultTinyAuthPersonalizeDir))
	case PersonalizeHomepageTailoring:
		overlay := paths.OverlayDir
		if overlay == "" {
			overlay = at(DefaultHomepageOverlayDir)
		}
		return NewHomepageTailoringExecutor(at(DefaultHomepagePersonalizeDir), overlay)
	case PersonalizeUptimeKumaTailoring:
		return NewUptimeKumaTailoringExecutor(at(DefaultUptimeKumaPersonalizeDir))
	case PersonalizeHomarrTailoring:
		return NewHomarrTailoringExecutor(at(DefaultHomarrPersonalizeDir))
	}
	return nil, fail(ErrUnknownAdapter, "personalization.adapterId", "%q has no executor in this package", ref)
}

// NewBaseHubBrandingExecutor writes branding.html: an HTML-escaped title meta
// element, the accent as one CSS custom property and, with a logo, a meta
// element naming logo.svg next to it.
func NewBaseHubBrandingExecutor(dir string) (PersonalizationExecutor, error) {
	return newManagedFragmentExecutor(PersonalizeBaseHubBranding, dir, nil, []string{"branding.html"}, brandLogoFiles, renderBaseHubBranding)
}

// NewTinyAuthBrandingExecutor writes branding.env for the TinyAuth env_file.
func NewTinyAuthBrandingExecutor(dir string) (PersonalizationExecutor, error) {
	return newManagedFragmentExecutor(PersonalizeTinyAuthBranding, dir, nil, []string{"branding.env"}, nil, renderTinyAuthBranding)
}

// NewHomepageTailoringExecutor writes settings.yaml, services.yaml and, with a
// logo, logo.svg into dir. overlayDir is protected: it must not overlap dir
// and is never touched.
func NewHomepageTailoringExecutor(dir, overlayDir string) (PersonalizationExecutor, error) {
	if strings.TrimSpace(overlayDir) == "" {
		return nil, fail(ErrInvalidPersonalization, "personalization.homepage.overlayDir", "the Homepage overlay directory is required")
	}
	return newManagedFragmentExecutor(PersonalizeHomepageTailoring, dir, []string{overlayDir}, []string{"settings.yaml", "services.yaml"}, brandLogoFiles, renderHomepageTailoring)
}

// NewUptimeKumaTailoringExecutor writes status-page.json.
func NewUptimeKumaTailoringExecutor(dir string) (PersonalizationExecutor, error) {
	return newManagedFragmentExecutor(PersonalizeUptimeKumaTailoring, dir, nil, []string{"status-page.json"}, nil, renderUptimeKumaTailoring)
}

// NewHomarrTailoringExecutor writes branding.json and, with a logo, logo.svg.
func NewHomarrTailoringExecutor(dir string) (PersonalizationExecutor, error) {
	return newManagedFragmentExecutor(PersonalizeHomarrTailoring, dir, nil, []string{"branding.json"}, brandLogoFiles, renderHomarrTailoring)
}

// brandLogoFiles is the optional managed file of the adapters that take the
// Stack Identity logo.
var brandLogoFiles = []string{resolvedplan.BrandLogoFileName}

// --- managed fragment executor -----------------------------------------------

type fragmentRenderer func(PersonalizationInput) (map[string][]byte, error)

// managedFragmentExecutor manages files (always rendered) and optional
// (rendered only when the input has one, such as the logo). Optional files
// come first, so a logo is in place before the fragment that names it and is
// removed after it.
type managedFragmentExecutor struct {
	ref       string
	dir       string
	protected []string
	files     []string
	optional  []string
	render    fragmentRenderer
}

func newManagedFragmentExecutor(ref, dir string, protected, files, optional []string, render fragmentRenderer) (*managedFragmentExecutor, error) {
	path := "personalization." + ref
	if !filepath.IsAbs(dir) || filepath.Clean(dir) == string(filepath.Separator) {
		return nil, fail(ErrInvalidPersonalization, path+".dir", "managed directory %q must be an absolute, non-root path", dir)
	}
	executor := &managedFragmentExecutor{ref: ref, dir: filepath.Clean(dir), files: files, optional: optional, render: render}
	for _, other := range protected {
		if !filepath.IsAbs(other) {
			return nil, fail(ErrInvalidPersonalization, path+".protected", "protected directory %q must be absolute", other)
		}
		executor.protected = append(executor.protected, filepath.Clean(other))
	}
	if err := executor.checkPlacement(); err != nil {
		return nil, err
	}
	return executor, nil
}

// checkPlacement refuses a managed directory that is, contains or lies in a
// protected directory, also after resolving symlinks of existing paths.
func (e *managedFragmentExecutor) checkPlacement() error {
	managed := []string{e.dir, resolveExisting(e.dir)}
	for _, protected := range e.protected {
		for _, other := range []string{protected, resolveExisting(protected)} {
			for _, dir := range managed {
				if pathWithin(dir, other) || pathWithin(other, dir) {
					return fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q overlaps the protected directory %q", e.dir, protected)
				}
			}
		}
	}
	return nil
}

// resolveExisting resolves symlinks of the longest existing prefix of path.
func resolveExisting(path string) string {
	rest := ""
	for current := path; ; current = filepath.Dir(current) {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = filepath.Join(filepath.Base(current), rest)
	}
}

func pathWithin(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (e *managedFragmentExecutor) rendered(input any) (map[string][]byte, error) {
	var value PersonalizationInput
	switch typed := input.(type) {
	case PersonalizationInput:
		value = typed
	case *PersonalizationInput:
		if typed == nil {
			return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref+".input", "input is nil")
		}
		value = *typed
	default:
		return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref+".input", "unsupported input type %T", input)
	}
	if value.Brand == nil {
		return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref+".brand", "a brand projection is required")
	}
	files, err := e.render(value)
	if err != nil {
		return nil, wrap(ErrInvalidPersonalization, "personalization."+e.ref, "render managed fragment", err)
	}
	for _, name := range e.files {
		if _, ok := files[name]; !ok {
			return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref, "renderer produced no %s", name)
		}
	}
	known := len(e.files)
	for _, name := range e.optional {
		if _, ok := files[name]; ok {
			known++
		}
	}
	if len(files) != known {
		return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref, "renderer produced unmanaged files")
	}
	return files, nil
}

// managedNames lists every file the executor manages, optional files first.
func (e *managedFragmentExecutor) managedNames() []string {
	return append(append(make([]string, 0, len(e.optional)+len(e.files)), e.optional...), e.files...)
}

// openManagedRoot opens a kernel-pinned os.Root handle for e.dir and verifies
// the opened handle itself (via os.SameFile and symlink-free path checks)
// against every protected directory before returning. All subsequent reads,
// writes, renames and removals execute strictly relative to the returned Root
// so a concurrent parent-directory symlink swap cannot redirect I/O into a
// protected overlay directory.
func (e *managedFragmentExecutor) openManagedRoot(create bool) (*os.Root, error) {
	if err := e.checkPlacement(); err != nil {
		return nil, err
	}
	if create {
		if err := os.MkdirAll(e.dir, personalizeDirMode); err != nil {
			return nil, fmt.Errorf("%s: create managed directory: %w", e.ref, err)
		}
	}
	if info, err := os.Lstat(e.dir); err != nil {
		return nil, err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return nil, fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q must not be a symlink", e.dir)
	}
	root, err := os.OpenRoot(e.dir)
	if err != nil {
		return nil, err
	}
	if err := e.verifyOpenedRoot(root); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

func (e *managedFragmentExecutor) verifyOpenedRoot(root *os.Root) error {
	if err := e.checkPlacement(); err != nil {
		return err
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("%s: stat managed directory: %w", e.ref, err)
	}
	if !rootInfo.IsDir() {
		return fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q is not a directory", e.dir)
	}
	if pathInfo, err := os.Lstat(e.dir); err != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(rootInfo, pathInfo) {
		return fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q changed during open", e.dir)
	}
	for _, protected := range e.protected {
		if protInfo, err := os.Stat(protected); err == nil && os.SameFile(rootInfo, protInfo) {
			return fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q overlaps the protected directory %q", e.dir, protected)
		}
		// Walk parents of the opened root's resolved path against protected
		// inodes to guard against mounting or symlinking inside protected.
		if resolved := resolveExisting(e.dir); resolved != "" {
			for current := resolved; ; current = filepath.Dir(current) {
				if info, err := os.Stat(current); err == nil {
					if protInfo, perr := os.Stat(protected); perr == nil && os.SameFile(info, protInfo) {
						return fail(ErrInvalidPersonalization, "personalization."+e.ref+".dir", "managed directory %q overlaps the protected directory %q", e.dir, protected)
					}
				}
				parent := filepath.Dir(current)
				if parent == current {
					break
				}
			}
		}
	}
	return nil
}

// Apply writes every rendered file atomically through a pinned directory
// handle, optional files first, and only then removes an optional file the
// input no longer renders, so no fragment ever names a missing file;
// unchanged files are left alone.
func (e *managedFragmentExecutor) Apply(ctx context.Context, input any) error {
	files, err := e.rendered(input)
	if err != nil {
		return err
	}
	root, err := e.openManagedRoot(true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, name := range e.managedNames() {
		content, ok := files[name]
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeManagedFileInRoot(root, name, content); err != nil {
			return fmt.Errorf("%s: %w", e.ref, err)
		}
	}
	for _, name := range e.optional {
		if _, ok := files[name]; ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := removeManagedFileInRoot(root, name); err != nil {
			return fmt.Errorf("%s: remove stale %s: %w", e.ref, name, err)
		}
	}
	return nil
}

// VerifyReadback re-renders the fragment and compares it with the node through
// a pinned directory handle.
func (e *managedFragmentExecutor) VerifyReadback(_ context.Context, input any) error {
	files, err := e.rendered(input)
	if err != nil {
		return err
	}
	root, err := e.openManagedRoot(false)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: managed directory is missing: %w", e.ref, ErrReadbackMismatch)
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, name := range e.managedNames() {
		expected, rendered := files[name]
		info, err := root.Lstat(name)
		if !rendered {
			if err == nil {
				return fmt.Errorf("%s: %s is stale: %w", e.ref, name, ErrReadbackMismatch)
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s: read back %s: %w", e.ref, name, err)
			}
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %s is missing: %w", e.ref, name, ErrReadbackMismatch)
		}
		if err != nil {
			return fmt.Errorf("%s: read back %s: %w", e.ref, name, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s: %s is not a regular file: %w", e.ref, name, ErrReadbackMismatch)
		}
		actual, err := root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("%s: read back %s: %w", e.ref, name, err)
		}
		if !bytes.Equal(actual, expected) {
			return fmt.Errorf("%s: %s differs from the managed fragment: %w", e.ref, name, ErrReadbackMismatch)
		}
	}
	return nil
}

func removeManagedFileInRoot(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", name)
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Cleanup removes the managed files in reverse order through a pinned directory
// handle and then the managed directory when it is empty. Nothing else in or
// outside it is removed.
func (e *managedFragmentExecutor) Cleanup(_ context.Context, _ any) error {
	root, err := e.openManagedRoot(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	rootInfo, statErr := root.Stat(".")
	var errs []error
	names := e.managedNames()
	for index := len(names) - 1; index >= 0; index-- {
		if err := removeManagedFileInRoot(root, names[index]); err != nil {
			errs = append(errs, err)
		}
	}
	empty := false
	if len(errs) == 0 {
		if entries, err := fs.ReadDir(root.FS(), "."); err == nil && len(entries) == 0 {
			empty = true
		}
	}
	_ = root.Close()
	if empty && statErr == nil {
		if pathInfo, err := os.Lstat(e.dir); err == nil && pathInfo.Mode()&os.ModeSymlink == 0 && os.SameFile(rootInfo, pathInfo) {
			if err := os.Remove(e.dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%s: cleanup: %w", e.ref, err)
	}
	return nil
}

// writeManagedFileInRoot replaces name inside root through a same-directory
// temp file and an atomic rename relative to the pinned root handle.
func writeManagedFileInRoot(root *os.Root, name string, content []byte) error {
	if info, err := root.Lstat(name); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s is a directory", name)
		}
		if info.Mode().IsRegular() && info.Mode().Perm() == personalizeFileMode {
			if current, err := root.ReadFile(name); err == nil && bytes.Equal(current, content) {
				return nil
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tempName := "." + name + ".tmp-" + hex.EncodeToString(suffix[:])
	temp, err := root.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, personalizeFileMode)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = root.Remove(tempName)
		}
	}()
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Chmod(personalizeFileMode); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := root.Rename(tempName, name); err != nil {
		return err
	}
	committed = true
	if dir, err := root.Open("."); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// --- renderers ---------------------------------------------------------------

func managedHeader(comment, ref string) string {
	return fmt.Sprintf("%s Managed by StackKits %s (Tier-2b, tailored). Rewritten on every personalization run; do not edit.\n", comment, ref)
}

// brandLogo renders the Stack Identity logo, or returns nil when the
// projection has none (resolvedplan.ErrNoBrandLogo).
func brandLogo(brand *resolvedplan.BrandProjection) ([]byte, error) {
	logo, err := brand.LogoSVG()
	if errors.Is(err, resolvedplan.ErrNoBrandLogo) {
		return nil, nil
	}
	return logo, err
}

func renderBaseHubBranding(input PersonalizationInput) (map[string][]byte, error) {
	accent, err := input.Brand.CSSColor()
	if err != nil {
		return nil, err
	}
	title, err := input.Brand.HTMLDisplayName()
	if err != nil {
		return nil, err
	}
	logo, err := brandLogo(input.Brand)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	out.WriteString("<!-- " + strings.TrimSpace(managedHeader("", PersonalizeBaseHubBranding)) + " -->\n")
	fmt.Fprintf(&out, "<meta name=\"stackkit-brand-title\" content=\"%s\">\n", title)
	if logo != nil {
		fmt.Fprintf(&out, "<meta name=\"stackkit-brand-logo\" content=\"%s\">\n", resolvedplan.BrandLogoFileName)
	}
	fmt.Fprintf(&out, "<style>:root{--stackkit-brand-accent:%s}</style>\n", accent)
	files := map[string][]byte{"branding.html": []byte(out.String())}
	if logo != nil {
		files[resolvedplan.BrandLogoFileName] = logo
	}
	return files, nil
}

// renderTinyAuthBranding writes the TinyAuth UI title. The value is
// single-quoted (no interpolation or escape processing in Compose env_file
// and systemd EnvironmentFile) and HTML-escaped, which also escapes every
// single quote. TinyAuth has no accent setting at its pin; the accent is
// recorded under a StackKits-owned key for readback only.
func renderTinyAuthBranding(input PersonalizationInput) (map[string][]byte, error) {
	accent, err := input.Brand.CSSColor()
	if err != nil {
		return nil, err
	}
	title, err := input.Brand.HTMLDisplayName()
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(title, "'\n\r") {
		return nil, fmt.Errorf("escaped TinyAuth title is not a single-quoted env value")
	}
	var out strings.Builder
	out.WriteString(managedHeader("#", PersonalizeTinyAuthBranding))
	fmt.Fprintf(&out, "TINYAUTH_UI_TITLE='%s'\n", title)
	fmt.Fprintf(&out, "STACKKIT_BRAND_ACCENT='%s'\n", accent)
	return map[string][]byte{"branding.env": []byte(out.String())}, nil
}

// homepageColors maps the closed Brand colors to Homepage's closed palette.
var homepageColors = map[string]string{
	"green": "green", "mint": "emerald", "teal": "teal", "blue": "blue", "violet": "violet",
	"rose": "rose", "red": "red", "orange": "orange", "yellow": "yellow",
}

// homarrColors maps the closed Brand colors to Homarr's closed palette.
var homarrColors = map[string]string{
	"green": "green", "mint": "teal", "teal": "cyan", "blue": "blue", "violet": "violet",
	"rose": "pink", "red": "red", "orange": "orange", "yellow": "yellow",
}

// brandColorID returns the closed color of a v2 projection, or the color
// whose canonical accent a v1 projection carries; "" when none matches.
func brandColorID(brand *resolvedplan.BrandProjection) string {
	if brand.Color != "" {
		return brand.Color
	}
	for id, hex := range resolvedplan.BrandColorAccentHex {
		if hex == brand.AccentHex {
			return id
		}
	}
	return ""
}

var personalizationWorkloadID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func renderHomepageTailoring(input PersonalizationInput) (map[string][]byte, error) {
	if _, err := input.Brand.CSSColor(); err != nil {
		return nil, err
	}
	title, err := input.Brand.YAMLDisplayName()
	if err != nil {
		return nil, err
	}
	color := homepageColors[brandColorID(input.Brand)]
	if color == "" {
		color = "zinc"
	}
	var settings strings.Builder
	settings.WriteString(managedHeader("#", PersonalizeHomepageTailoring))
	fmt.Fprintf(&settings, "title: %s\n", title)
	fmt.Fprintf(&settings, "color: %s\n", color)

	if len(input.Workloads) > maxPersonalizationWorkloads {
		return nil, fmt.Errorf("at most %d tailored workloads", maxPersonalizationWorkloads)
	}
	var services strings.Builder
	services.WriteString(managedHeader("#", PersonalizeHomepageTailoring))
	if len(input.Workloads) == 0 {
		services.WriteString("{}\n")
	} else {
		fmt.Fprintf(&services, "%s:\n", title)
		seenIDs, seenNames := map[string]bool{}, map[string]bool{}
		for _, workload := range input.Workloads {
			if !personalizationWorkloadID.MatchString(workload.ID) {
				return nil, fmt.Errorf("workload id %q is not a slug", workload.ID)
			}
			display := workload.DisplayName
			if strings.TrimSpace(display) == "" {
				display = workload.ID
			}
			name, err := resolvedplan.EscapeYAML(display)
			if err != nil {
				return nil, fmt.Errorf("workload %q display name: %w", workload.ID, err)
			}
			if seenIDs[workload.ID] || seenNames[name] {
				return nil, fmt.Errorf("duplicate tailored workload %q", workload.ID)
			}
			seenIDs[workload.ID], seenNames[name] = true, true
			fmt.Fprintf(&services, "  %s:\n    server: stackkit\n    container: %s\n", name, workload.ID)
		}
	}
	logo, err := brandLogo(input.Brand)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"settings.yaml": []byte(settings.String()),
		"services.yaml": []byte(services.String()),
	}
	if logo != nil {
		files[resolvedplan.BrandLogoFileName] = logo
	}
	return files, nil
}

func renderJSONBranding(ref string, input PersonalizationInput, titleKey, colorKey string, palette map[string]string, logo bool) ([]byte, error) {
	accent, err := input.Brand.CSSColor()
	if err != nil {
		return nil, err
	}
	title, err := input.Brand.JSONDisplayName()
	if err != nil {
		return nil, err
	}
	managedBy, err := json.Marshal("StackKits " + ref)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	out.WriteString("{\n")
	fmt.Fprintf(&out, "  \"managedBy\": %s,\n", managedBy)
	fmt.Fprintf(&out, "  %q: %s,\n", titleKey, title)
	if colorKey != "" {
		if color := palette[brandColorID(input.Brand)]; color != "" {
			fmt.Fprintf(&out, "  %q: %q,\n", colorKey, color)
		}
	}
	if logo {
		fmt.Fprintf(&out, "  \"logoFile\": %q,\n", resolvedplan.BrandLogoFileName)
	}
	fmt.Fprintf(&out, "  \"accentHex\": %q\n", accent)
	out.WriteString("}\n")
	return []byte(out.String()), nil
}

// renderUptimeKumaTailoring writes the status page title and accent. Whether
// the pinned Kuma 2.x consumes it through its API, AutoKuma or a file is B5's
// spike; the fragment itself is non-destructive.
func renderUptimeKumaTailoring(input PersonalizationInput) (map[string][]byte, error) {
	content, err := renderJSONBranding(PersonalizeUptimeKumaTailoring, input, "statusPageTitle", "", nil, false)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"status-page.json": content}, nil
}

// renderHomarrTailoring writes the board title, primary color and, with a
// logo, logoFile naming logo.svg next to it for the board logo and favicon.
func renderHomarrTailoring(input PersonalizationInput) (map[string][]byte, error) {
	logo, err := brandLogo(input.Brand)
	if err != nil {
		return nil, err
	}
	content, err := renderJSONBranding(PersonalizeHomarrTailoring, input, "boardTitle", "primaryColor", homarrColors, logo != nil)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"branding.json": content}
	if logo != nil {
		files[resolvedplan.BrandLogoFileName] = logo
	}
	return files, nil
}
