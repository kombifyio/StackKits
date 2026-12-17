package architecturev2

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits"
	"github.com/kombifyio/stackkits/internal/architecturev2/authoritysources"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

const (
	embeddedProductBundleRoot         = "authority_bundle"
	embeddedContractFixtureBundleRoot = "contract_fixture_bundle"
	embeddedBundleSchemaVersion       = "stackkit.architecture-authority-bundle/v2"
)

//go:embed authority_bundle
var embeddedBundleFS embed.FS

//go:embed contract_fixture_bundle
var embeddedFixtureBundleFS embed.FS

type authorityBundleManifest struct {
	SchemaVersion  string            `json:"schemaVersion"`
	Module         string            `json:"module"`
	ProfileScope   string            `json:"profileScope,omitempty"`
	SourceHashes   map[string]string `json:"sourceHashes"`
	Documents      map[string]string `json:"documents"`
	DocumentHashes map[string]string `json:"documentHashes,omitempty"`
	Profiles       map[string]string `json:"profiles"`
}

type embeddedAuthorityRole struct {
	name            string
	root            string
	document        string
	planAuthority   resolvedplan.PlanAuthority
	requiredSources []string
	fixture         bool
}

var productAuthorityRole = embeddedAuthorityRole{
	name:          "product",
	root:          embeddedProductBundleRoot,
	document:      "catalog",
	planAuthority: resolvedplan.ProductPlanAuthority(),
	requiredSources: []string{
		"cue.mod/module.cue",
		"foundation/architecture_v2_profiles.cue",
		"foundation/architecture_v2.cue",
		"foundation/platform_catalog.cue",
		"foundation/placement.cue",
		"foundation/architecture_v2_module_profiles.cue",
		"foundation/architecture_v2_storage.cue",
		"foundation/architecture_v2_backup.cue",
		"foundation/application_lifecycle.cue",
		"foundation/architecture_v2_definition_binding.cue",
		"foundation/architecture_v2_catalog.cue",
		"foundation/architecture_v2_komodo_bootstrap.cue",
		"foundation/architecture_v2_dokploy.cue",
		"foundation/architecture_v2_marketplace.cue",
		"foundation/architecture_v2_runtipi.cue",
		"foundation/architecture_v2_marketplace_backup.cue",
		"foundation/architecture_v2_cloud_core.cue",
	},
}

var contractFixtureAuthorityRole = embeddedAuthorityRole{
	name:            "contract fixture",
	root:            embeddedContractFixtureBundleRoot,
	document:        "contractFixtureCatalog",
	planAuthority:   resolvedplan.ContractFixturePlanAuthority(),
	requiredSources: authoritysources.ContractFixture(),
	fixture:         true,
}

var (
	embeddedProductAuthorityOnce sync.Once
	embeddedProductAuthority     *cueAuthority
	embeddedProductAuthorityErr  error

	embeddedContractFixtureAuthorityOnce sync.Once
	embeddedContractFixtureAuthority     *cueAuthority
	embeddedContractFixtureAuthorityErr  error
)

func loadEmbeddedAuthority() (*cueAuthority, error) {
	embeddedProductAuthorityOnce.Do(func() {
		embeddedProductAuthority, embeddedProductAuthorityErr = loadEmbeddedAuthorityForRole(productAuthorityRole)
	})
	return embeddedProductAuthority, embeddedProductAuthorityErr
}

func loadEmbeddedContractFixtureAuthority() (*cueAuthority, error) {
	embeddedContractFixtureAuthorityOnce.Do(func() {
		embeddedContractFixtureAuthority, embeddedContractFixtureAuthorityErr = loadEmbeddedAuthorityForRole(contractFixtureAuthorityRole)
	})
	return embeddedContractFixtureAuthority, embeddedContractFixtureAuthorityErr
}

func loadEmbeddedAuthorityForRole(role embeddedAuthorityRole) (*cueAuthority, error) {
	manifest, bundleFiles, err := readEmbeddedManifestAndFilesForRole(role)
	if err != nil {
		return nil, err
	}
	if err := verifyEmbeddedDocumentHashesFromBytes(role.root, manifest, bundleFiles); err != nil {
		return nil, err
	}
	contractSources, err := verifiedEmbeddedSources(role, manifest)
	if err != nil {
		return nil, err
	}
	digest, err := embeddedBundleDigestFromBytes(role, contractSources, bundleFiles)
	if err != nil {
		return nil, err
	}

	catalogPath, err := cleanBundleRelativePath(manifest.Documents[role.document])
	if err != nil {
		return nil, fmt.Errorf("read embedded %s catalog: %w", role.name, err)
	}
	catalogRaw, ok := bundleFiles[catalogPath]
	if !ok {
		return nil, fmt.Errorf("read embedded %s catalog: missing %s", role.name, catalogPath)
	}
	catalog, err := decodeCatalogBytes(catalogRaw)
	if err != nil {
		return nil, fmt.Errorf("decode embedded %s catalog: %w", role.name, err)
	}
	modulesByID, err := indexCatalogModules(catalog)
	if err != nil {
		return nil, fmt.Errorf("index embedded %s catalog: %w", role.name, err)
	}
	workloadsByID, err := indexCatalogWorkloads(catalog)
	if err != nil {
		return nil, fmt.Errorf("index embedded %s catalog: %w", role.name, err)
	}
	authority := &cueAuthority{
		moduleRoot:      embeddedVirtualModuleRoot(role.name, digest),
		contractSources: contractSources,
		definitions:     make(map[stackspecmigration.KitProfile]resolvedplan.KitDefinition, len(manifest.Profiles)),
		catalog:         catalog,
		modulesByID:     modulesByID,
		workloadsByID:   workloadsByID,
		planAuthority:   role.planAuthority,
		// The product catalog is the manifest-hashed bundlegen export of the
		// CUE catalog; TestEmbeddedProductCatalogIsItsCUENormalization gates
		// that it equals its own normalization.
		catalogIsNormalizedExport: !role.fixture,
	}
	if path := manifest.Documents["computeTierFits"]; path != "" {
		cleanPath, err := cleanBundleRelativePath(path)
		if err != nil {
			return nil, fmt.Errorf("read embedded %s use-case capabilities: %w", role.name, err)
		}
		err = authority.decodeEmbeddedUseCaseProjection(bundleFiles[cleanPath])
		if err != nil {
			return nil, fmt.Errorf("read embedded %s use-case capabilities: %w", role.name, err)
		}
	}
	profileSlugs := make([]string, 0, len(manifest.Profiles))
	for slug := range manifest.Profiles {
		profileSlugs = append(profileSlugs, slug)
	}
	sort.Strings(profileSlugs)
	for _, slug := range profileSlugs {
		profile := stackspecmigration.KitProfile(slug)
		cleanPath, err := cleanBundleRelativePath(manifest.Profiles[slug])
		if err != nil {
			return nil, fmt.Errorf("read embedded %s %s Definition: %w", role.name, profile, err)
		}
		rawDef, ok := bundleFiles[cleanPath]
		if !ok {
			return nil, fmt.Errorf("read embedded %s %s Definition: missing %s", role.name, profile, cleanPath)
		}
		document, err := resolvedplan.DecodeDocument[map[string]any](rawDef)
		if err != nil {
			return nil, fmt.Errorf("read embedded %s %s Definition: %w", role.name, profile, err)
		}
		metadata, ok := document["metadata"].(map[string]any)
		documentSlug, slugOK := metadata["slug"].(string)
		if !ok || !slugOK || documentSlug != string(profile) {
			return nil, fmt.Errorf("embedded %s %s Definition exports metadata.slug %q", role.name, profile, metadata["slug"])
		}
		authority.definitions[profile] = resolvedplan.KitDefinition(document)
	}
	return authority, nil
}

// readEmbeddedManifest is the product-only compatibility wrapper used by
// existing bundle drift tests. Fixture tests use the explicitly named helper.
func readEmbeddedManifest() (authorityBundleManifest, error) {
	return readEmbeddedManifestForRole(productAuthorityRole)
}

func bundleDocuments(root string) embed.FS {
	if root == embeddedContractFixtureBundleRoot {
		return embeddedFixtureBundleFS
	}
	return embeddedBundleFS
}

func readEmbeddedManifestForRole(role embeddedAuthorityRole) (authorityBundleManifest, error) {
	manifest, _, err := readEmbeddedManifestAndFilesForRole(role)
	return manifest, err
}

//nolint:gocyclo // Manifest decoding intentionally validates every role-specific allowlist and embedded-file invariant before returning authority data.
func readEmbeddedManifestAndFilesForRole(role embeddedAuthorityRole) (authorityBundleManifest, map[string][]byte, error) {
	documents := bundleDocuments(role.root)
	data, err := documents.ReadFile(role.root + "/manifest.json")
	if err != nil {
		return authorityBundleManifest{}, nil, err
	}
	var manifest authorityBundleManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return authorityBundleManifest{}, nil, fmt.Errorf("decode embedded %s authority manifest: %w", role.name, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority manifest contains multiple JSON values", role.name)
		}
		return authorityBundleManifest{}, nil, fmt.Errorf("decode trailing embedded %s authority manifest data: %w", role.name, err)
	}
	if manifest.SchemaVersion != embeddedBundleSchemaVersion {
		return authorityBundleManifest{}, nil, fmt.Errorf("unsupported embedded %s authority schema %q", role.name, manifest.SchemaVersion)
	}
	if manifest.Module != "github.com/kombifyio/stackkits" {
		return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority module is %q", role.name, manifest.Module)
	}
	for _, required := range role.requiredSources {
		if manifest.SourceHashes[required] == "" {
			return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority manifest has no hash for %s", role.name, required)
		}
	}
	if manifest.Documents[role.document] == "" {
		return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority manifest has no %s document", role.name, role.document)
	}
	if role.fixture && len(manifest.Documents) != 1 {
		return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority manifest must contain exactly the %s document", role.name, role.document)
	}
	if role.fixture {
		if manifest.ProfileScope != "" {
			return authorityBundleManifest{}, nil, fmt.Errorf("embedded contract fixture authority cannot claim a product scope")
		}
		if len(manifest.Profiles) != 1 || manifest.Profiles[string(stackspecmigration.KitProfileBasement)] == "" {
			return authorityBundleManifest{}, nil, fmt.Errorf("embedded contract fixture authority must contain exactly its Basement fixture Definition")
		}
	} else if len(manifest.Profiles) == 0 {
		return authorityBundleManifest{}, nil, fmt.Errorf("embedded product authority manifest has no profiles")
	}
	for slug, relativePath := range manifest.Profiles {
		if strings.TrimSpace(slug) == "" || strings.TrimSpace(relativePath) == "" {
			return authorityBundleManifest{}, nil, fmt.Errorf("embedded %s authority manifest contains an empty profile or definition path", role.name)
		}
	}
	if err := validateAuthorityRoleManifest(role, manifest); err != nil {
		return authorityBundleManifest{}, nil, err
	}
	bundleFiles, err := readAndVerifyBundleFileSet(documents, role.root, manifest, data)
	if err != nil {
		return authorityBundleManifest{}, nil, err
	}
	if !role.fixture {
		for relativePath, fileData := range bundleFiles {
			if relativePath == "manifest.json" {
				continue
			}
			if err := rejectEmbeddedFixtureNamespace(relativePath, fileData); err != nil {
				return authorityBundleManifest{}, nil, err
			}
		}
	}
	return manifest, bundleFiles, nil
}

//nolint:gocyclo // Product and fixture roles share this exhaustive fail-closed allowlist validator to prevent namespace or scope drift.
func validateAuthorityRoleManifest(role embeddedAuthorityRole, manifest authorityBundleManifest) error {
	if role.fixture {
		if manifest.Documents[role.document] != "contract-fixture-catalog.json" ||
			manifest.Profiles[string(stackspecmigration.KitProfileBasement)] != "definitions/basement-kit.json" {
			return fmt.Errorf("embedded contract fixture authority uses a non-allowlisted document or Definition path")
		}
		allowed := make(map[string]struct{}, len(role.requiredSources))
		for _, relativePath := range role.requiredSources {
			allowed[filepath.ToSlash(relativePath)] = struct{}{}
		}
		if len(manifest.SourceHashes) != len(allowed) {
			return fmt.Errorf("embedded contract fixture authority source set is not the exact fixture allowlist")
		}
		for relativePath := range manifest.SourceHashes {
			clean, err := cleanBundleRelativePath(relativePath)
			if err != nil {
				return err
			}
			if _, ok := allowed[clean]; !ok {
				return fmt.Errorf("embedded contract fixture authority contains non-allowlisted source %s", clean)
			}
		}
		return nil
	}

	if manifest.Documents[role.document] != "catalog.json" {
		return fmt.Errorf("embedded product authority catalog must use catalog.json")
	}
	switch manifest.ProfileScope {
	case "platform", "oss":
	default:
		return fmt.Errorf("embedded product authority uses unsupported profile scope %q", manifest.ProfileScope)
	}
	if len(manifest.Profiles) == 0 {
		return fmt.Errorf("embedded product authority does not declare profiles")
	}
	paths := make([]string, 0, len(manifest.SourceHashes)+len(manifest.Documents)+len(manifest.Profiles))
	for relativePath := range manifest.SourceHashes {
		paths = append(paths, relativePath)
	}
	for _, relativePath := range manifest.Documents {
		paths = append(paths, relativePath)
	}
	for slug, relativePath := range manifest.Profiles {
		if relativePath != "definitions/"+slug+".json" {
			return fmt.Errorf("embedded product authority profile %s uses non-canonical Definition path %s", slug, relativePath)
		}
		paths = append(paths, relativePath)
	}
	for _, relativePath := range paths {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return err
		}
		if isContractFixtureBundlePath(clean) {
			return fmt.Errorf("embedded product authority references contract-fixture path %s", clean)
		}
	}
	for relativePath := range manifest.DocumentHashes {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return err
		}
		if _, ok := manifest.SourceHashes[clean]; ok {
			return fmt.Errorf("embedded product authority hashes a source as a generated document %s", clean)
		}
		known := false
		for _, documentPath := range manifest.Documents {
			if clean == documentPath {
				known = true
				break
			}
		}
		if !known {
			for _, profilePath := range manifest.Profiles {
				if clean == profilePath {
					known = true
					break
				}
			}
		}
		if !known {
			return fmt.Errorf("embedded product authority hashes an unknown generated document %s", clean)
		}
	}
	for _, relativePath := range append(documentPaths(manifest), profilePaths(manifest)...) {
		if manifest.DocumentHashes[relativePath] == "" {
			return fmt.Errorf("embedded product authority manifest has no hash for generated document %s", relativePath)
		}
	}
	return nil
}

func documentPaths(manifest authorityBundleManifest) []string {
	paths := make([]string, 0, len(manifest.Documents))
	for _, relativePath := range manifest.Documents {
		paths = append(paths, filepath.ToSlash(filepath.Clean(relativePath)))
	}
	return paths
}

func profilePaths(manifest authorityBundleManifest) []string {
	paths := make([]string, 0, len(manifest.Profiles))
	for _, relativePath := range manifest.Profiles {
		paths = append(paths, filepath.ToSlash(filepath.Clean(relativePath)))
	}
	return paths
}

func isContractFixtureBundlePath(relativePath string) bool {
	clean := strings.ToLower(filepath.ToSlash(relativePath))
	return strings.HasPrefix(clean, "architecture/v2/contractfixture/") ||
		strings.HasSuffix(clean, "/contract-fixture-catalog.json") ||
		clean == "contract-fixture-catalog.json"
}

func rejectEmbeddedFixtureNamespace(relativePath string, data []byte) error {
	for _, forbidden := range []string{
		"stackkits-contract-fixture/",
		"stackkit-contract-fixture",
		"ArchitectureV2ContractFixtureCatalog",
		"ContractFixtureDefinition",
	} {
		if bytes.Contains(data, []byte(forbidden)) {
			return fmt.Errorf("embedded product authority file %s contains forbidden contract-fixture namespace %q", relativePath, forbidden)
		}
	}
	return nil
}

func readAndVerifyBundleFileSet(bundleFS fs.ReadFileFS, bundleRoot string, manifest authorityBundleManifest, manifestBytes []byte) (map[string][]byte, error) {
	expected, err := expectedBundleFiles(manifest)
	if err != nil {
		return nil, err
	}
	prefix := filepath.ToSlash(bundleRoot) + "/"
	files := make(map[string][]byte, len(expected))
	err = fs.WalkDir(bundleFS, bundleRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relativePath := strings.TrimPrefix(filepath.ToSlash(path), prefix)
		if _, ok := expected[relativePath]; !ok {
			return fmt.Errorf("embedded authority %s contains unexpected file %s", bundleRoot, relativePath)
		}
		if relativePath == "manifest.json" && manifestBytes != nil {
			files[relativePath] = manifestBytes
			return nil
		}
		data, readErr := bundleFS.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		files[relativePath] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	for relativePath := range expected {
		if _, ok := files[relativePath]; !ok {
			return nil, fmt.Errorf("embedded authority %s is missing %s", bundleRoot, relativePath)
		}
	}
	return files, nil
}

func expectedBundleFiles(manifest authorityBundleManifest) (map[string]struct{}, error) {
	expected := map[string]struct{}{"manifest.json": {}}
	for _, relativePath := range manifest.Documents {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return nil, err
		}
		expected[clean] = struct{}{}
	}
	for _, relativePath := range manifest.Profiles {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return nil, err
		}
		expected[clean] = struct{}{}
	}
	return expected, nil
}

func cleanBundleRelativePath(relativePath string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(relativePath))
	if clean == "." || strings.HasPrefix(clean, "../") || filepath.IsAbs(relativePath) {
		return "", fmt.Errorf("unsafe embedded authority path %q", relativePath)
	}
	return clean, nil
}

func (a *cueAuthority) decodeEmbeddedUseCaseProjection(data []byte) error {
	var document struct {
		UseCases        []usecasecatalog.UseCase       `json:"useCases"`
		PlatformCatalog usecasecatalog.PlatformCatalog `json:"platformCatalog"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	if document.PlatformCatalog.APIVersion != usecasecatalog.PlatformSchema || len(document.PlatformCatalog.Entries) == 0 {
		return fmt.Errorf("missing or unsupported platform catalog")
	}
	a.platformCatalog = document.PlatformCatalog
	a.pickerUseCases = document.UseCases
	a.useCaseCapabilities = map[string][]usecasecatalog.Capability{}
	for _, useCase := range document.UseCases {
		if len(useCase.Capabilities) > 0 {
			a.useCaseCapabilities[useCase.ID] = useCase.Capabilities
		}
	}
	a.moduleLoads = usecasecatalog.ModuleLoads(document.UseCases)
	return nil
}

func embeddedBundleDigestFromBytes(role embeddedAuthorityRole, sources map[string][]byte, bundleFiles map[string][]byte) (string, error) {
	root := role.root
	paths := make([]string, 0, len(sources)+len(bundleFiles))
	for path := range sources {
		paths = append(paths, root+"/"+path)
	}
	for relativePath := range bundleFiles {
		paths = append(paths, root+"/"+relativePath)
	}
	sort.Strings(paths)
	hash := sha256.New()
	prefix := root + "/"
	var zero [1]byte
	for _, path := range paths {
		rel := strings.TrimPrefix(path, prefix)
		data, ok := sources[rel]
		if !ok {
			data, ok = bundleFiles[rel]
			if !ok {
				return "", fmt.Errorf("embedded authority %s is missing %s", root, rel)
			}
		}
		_, _ = hash.Write([]byte(path))
		_, _ = hash.Write(zero[:])
		_, _ = hash.Write(data)
		_, _ = hash.Write(zero[:])
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func verifyEmbeddedDocumentHashesFromBytes(root string, manifest authorityBundleManifest, bundleFiles map[string][]byte) error {
	for relativePath, wantHash := range manifest.DocumentHashes {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return err
		}
		data, ok := bundleFiles[clean]
		if !ok {
			return fmt.Errorf("read embedded generated document %s/%s: missing from bundle", root, clean)
		}
		if gotHash := sha256ContentHash(data); gotHash != wantHash {
			return fmt.Errorf("embedded generated document %s/%s hash is %s, manifest requires %s", root, clean, gotHash, wantHash)
		}
	}
	return nil
}

func verifiedEmbeddedSources(role embeddedAuthorityRole, manifest authorityBundleManifest) (map[string][]byte, error) {
	sources := make(map[string][]byte, len(manifest.SourceHashes))
	for relativePath, wantHash := range manifest.SourceHashes {
		clean, err := cleanBundleRelativePath(relativePath)
		if err != nil {
			return nil, err
		}
		if clean != relativePath {
			return nil, fmt.Errorf("non-canonical embedded %s source path %q", role.name, relativePath)
		}
		data, err := stackkits.ReadAuthorityCUESource(clean, role.fixture)
		if err != nil {
			return nil, fmt.Errorf("read embedded %s source %s: %w", role.name, clean, err)
		}
		if gotHash := sha256ContentHash(data); gotHash != wantHash {
			return nil, fmt.Errorf("embedded %s source %s hash is %s, manifest requires %s", role.name, clean, gotHash, wantHash)
		}
		if !role.fixture {
			if err := rejectEmbeddedFixtureNamespace(clean, data); err != nil {
				return nil, err
			}
		}
		sources[clean] = data
	}
	return sources, nil
}

func embeddedVirtualModuleRoot(role, digest string) string {
	role = strings.ReplaceAll(role, " ", "-")
	if runtime.GOOS == "windows" {
		return filepath.Clean(`C:\__stackkits_cue_overlay__\` + role + `\` + digest)
	}
	return filepath.Join(string(filepath.Separator), "__stackkits_cue_overlay__", role, digest)
}

func sha256ContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func cloneJSONValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneJSONMap(typed)
	case []any:
		if typed == nil {
			return nil
		}
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = cloneJSONValue(elem)
		}
		return out
	default:
		return v
	}
}

func cloneJSONMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneJSONValue(v)
	}
	return out
}

// EmbeddedKitDefinition returns the decoded KitDefinition one kit declares in
// the embedded product authority.
//
// Host admission needs the kit-declared floor before a plan is executed, and
// that floor must come from the same authority the plan is bound to rather
// than from a second copy maintained in Go.
func EmbeddedKitDefinition(slug string) (resolvedplan.KitDefinition, error) {
	authority, err := loadEmbeddedAuthority()
	if err != nil {
		return nil, err
	}
	definition, known := authority.definitions[stackspecmigration.KitProfile(slug)]
	if !known {
		return nil, fmt.Errorf("embedded product authority has no kit definition for %q", slug)
	}
	return resolvedplan.KitDefinition(cloneJSONMap(map[string]any(definition))), nil
}

// EmbeddedCatalogModule returns one decoded Architecture v2 module contract of
// the embedded product authority. Host admission reads a selected module's
// accelerator requirement from it, never from a copy maintained in Go.
func EmbeddedCatalogModule(moduleID string) (map[string]any, error) {
	authority, err := loadEmbeddedAuthority()
	if err != nil {
		return nil, err
	}
	module, found := authority.modulesByID[moduleID]
	if !found {
		return nil, fmt.Errorf("embedded product authority has no module %q", moduleID)
	}
	return cloneJSONMap(module), nil
}
