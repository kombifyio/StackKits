// Command bundlegen builds the deterministic embedded Architecture v2
// authority projection. CUE remains the source of truth; this command hashes
// the canonical schemas and exports the concrete JSON documents.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	cueapi "cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/kombifyio/stackkits/internal/architecturev2/authoritysources"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/scaffold"
	"gopkg.in/yaml.v3"
)

const (
	bundleSchemaVersion         = "stackkit.architecture-authority-bundle/v2"
	sourceSchemaVersion         = "stackkit.architecture-authority-source/v1"
	projectedSourceManifestPath = "architecture/v2/authority-manifest.json"
)

var contractFixtureSourceAllowlist = authoritysources.ContractFixture()

var modernPrivateOpenAPISchemas = []string{
	"ArchitectureV2FederationLinkRequirement",
	"ArchitectureV2ExternalFederationLinkBinding",
	"ArchitectureV2ModulePlanBridge",
	"ArchitectureV2ModulePlanBridgeOverlay",
	"ArchitectureV2ModulePlanBridgePolicy",
	"ArchitectureV2ModulePlanBridgeFlow",
	"ArchitectureV2ModulePlanPublication",
	"ArchitectureV2ModulePlanPublicationTLS",
	"ArchitectureV2ModulePlanPublicationAuth",
	"ArchitectureV2ModulePlanPublicationOrigin",
	"ArchitectureV2ModulePlanPublicationRateLimit",
	"ArchitectureV2ModulePlanPublicationAccess",
	"ArchitectureV2ModulePlanControlAgent",
	"ArchitectureV2ModulePlanRemoteAction",
}

type sourceManifest struct {
	SchemaVersion string   `json:"schemaVersion"`
	ProfileSource string   `json:"profileSource"`
	BaseSources   []string `json:"baseSources"`
	// InternalSources are authority sources that only the private build
	// compiles; projecting a public export removes them from the tree and
	// the projected manifest.
	InternalSources []string        `json:"internalSources,omitempty"`
	OpenAPI         string          `json:"openAPI"`
	Profiles        []sourceProfile `json:"profiles"`
}

type sourceProfile struct {
	Slug            string   `json:"slug"`
	Package         string   `json:"package"`
	Visibility      string   `json:"visibility"`
	ContractSources []string `json:"contractSources"`
}

type manifest struct {
	SchemaVersion  string            `json:"schemaVersion"`
	Module         string            `json:"module"`
	ProfileScope   string            `json:"profileScope,omitempty"`
	SourceHashes   map[string]string `json:"sourceHashes"`
	Documents      map[string]string `json:"documents"`
	DocumentHashes map[string]string `json:"documentHashes,omitempty"`
	Profiles       map[string]string `json:"profiles"`
}

// readCanonicalSource binds emitted source and its hash to the LF bytes Git
// distributes, even when a Windows editor wrote CRLF into the working tree.
func readCanonicalSource(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), nil
}

func main() {
	repoFlag := flag.String("repo", "../..", "StackKits CUE module root")
	outFlag := flag.String("out", "authority_bundle", "generated bundle output directory")
	sourceFlag := flag.String("manifest", "", "authority source manifest (defaults beneath -repo)")
	profilesFlag := flag.String("profiles", "all", "comma-separated authority profile slugs, public, or all")
	projectFlag := flag.Bool("project", false, "project the target repo to the selected profile set before bundling")
	contractFixtureFlag := flag.Bool("contract-fixture", false, "generate the isolated non-product contract-fixture authority bundle")
	contractFixtureOutFlag := flag.String("contract-fixture-out", "", "also generate the isolated contract-fixture bundle at this path after the product bundle")
	productKitsGoOutputFlag := flag.String("product-kits-go-output", "", "optional repo-relative generated Go inventory derived from the product authority bundle")
	rendererImagesGoOutputFlag := flag.String("renderer-images-go-output", "", "optional repo-relative generated renderer workload image constants derived from the product authority catalog")
	flag.Parse()
	var err error
	if *contractFixtureFlag {
		if strings.TrimSpace(*sourceFlag) != "" || *profilesFlag != "all" || *projectFlag || strings.TrimSpace(*contractFixtureOutFlag) != "" ||
			strings.TrimSpace(*productKitsGoOutputFlag) != "" || strings.TrimSpace(*rendererImagesGoOutputFlag) != "" {
			err = fmt.Errorf("-contract-fixture cannot be combined with -manifest, -profiles, -project, -contract-fixture-out, -product-kits-go-output, or -renderer-images-go-output")
		} else {
			err = runContractFixture(*repoFlag, *outFlag)
		}
	} else {
		err = runWithOptions(*repoFlag, *outFlag, *sourceFlag, *profilesFlag, *projectFlag)
		if err == nil && strings.TrimSpace(*productKitsGoOutputFlag) != "" {
			err = writeProductKitsGo(*repoFlag, *outFlag, *productKitsGoOutputFlag)
		}
		if err == nil && strings.TrimSpace(*rendererImagesGoOutputFlag) != "" {
			err = writeRendererWorkloadImagesGo(*repoFlag, *outFlag, *rendererImagesGoOutputFlag)
			if err == nil {
				err = writeReferencedModuleScaffolds(*repoFlag, *outFlag)
			}
			if err == nil {
				err = writeAppModuleDeclarations(*repoFlag)
			}
		}
		if err == nil && strings.TrimSpace(*contractFixtureOutFlag) != "" {
			err = runContractFixture(*repoFlag, *contractFixtureOutFlag)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "bundlegen:", err)
		os.Exit(1)
	}
}

func writeProductKitsGo(repoFlag, bundleOut, relativeOutput string) error {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return err
	}
	bundleRoot, err := filepath.Abs(bundleOut)
	if err != nil {
		return err
	}
	manifestBytes, err := os.ReadFile(filepath.Join(bundleRoot, "manifest.json"))
	if err != nil {
		return fmt.Errorf("read generated product authority manifest: %w", err)
	}
	var generated manifest
	if err := json.Unmarshal(manifestBytes, &generated); err != nil {
		return fmt.Errorf("decode generated product authority manifest: %w", err)
	}
	if generated.SchemaVersion != bundleSchemaVersion || len(generated.Profiles) == 0 {
		return fmt.Errorf("generated product authority manifest has no valid product profiles")
	}
	slugs := make([]string, 0, len(generated.Profiles))
	for slug := range generated.Profiles {
		if strings.TrimSpace(slug) == "" {
			return fmt.Errorf("generated product authority manifest contains an empty profile slug")
		}
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	var source bytes.Buffer
	source.WriteString("// Code generated by architecture-v2 bundlegen from the compiled CUE authority; DO NOT EDIT.\n")
	source.WriteString("// Authority bundle manifest " + contentHash(manifestBytes) + ".\n\n")
	source.WriteString("package productkits\n\n")
	source.WriteString("var active = []string{\n")
	for _, slug := range slugs {
		fmt.Fprintf(&source, "\t%q,\n", slug)
	}
	source.WriteString("}\n")
	formatted, err := format.Source(source.Bytes())
	if err != nil {
		return fmt.Errorf("format generated product kit inventory: %w", err)
	}
	return writeProjectedSource(repoRoot, filepath.Clean(relativeOutput), formatted)
}

// rendererWorkloadImages names the selected-PaaS workload modules whose exact
// image identity the Architecture v2 renderer closes over. Refs, digests and
// releases come only from the compiled catalog.
type rendererWorkloadImage struct {
	moduleID, goPrefix, componentRef string
	// goldenModule owns the AppModuleV3 Compose reference for this runtime.
	goldenModule string
	// entrypoint also projects the entry component's governed entrypoint.
	entrypoint bool
}

// internalRendererWorkloadImages names the images of internal-only workloads
// (authority manifest internalSources). They are written to a separate
// generated file that the public export removes with their renderers.
var internalRendererWorkloadImages []rendererWorkloadImage

var rendererWorkloadImages = []rendererWorkloadImage{
	{moduleID: "stackkits-home-assistant-runtime", goPrefix: "homeAssistant"},
	{moduleID: "stackkits-jellyfin-runtime", goPrefix: "jellyfin", goldenModule: "jellyfin"},
	{moduleID: "stackkits-vaultwarden-runtime", goPrefix: "vaultwarden", goldenModule: "vaultwarden"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "privateAI", goldenModule: "ollama"},
	{moduleID: "stackkits-emby-runtime", goPrefix: "emby"},
	{moduleID: "stackkits-passbolt-runtime", goPrefix: "passbolt"},
	{moduleID: "stackkits-passbolt-runtime", goPrefix: "passboltMariaDB", componentRef: "passbolt-mariadb"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloud"},
	{moduleID: "stackkits-opencloud-runtime", goPrefix: "opencloud"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloudPostgres", componentRef: "nextcloud-postgres"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloudValkey", componentRef: "nextcloud-valkey"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteGateway"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteWeb", componentRef: "ente-web"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteMuseum", componentRef: "ente-museum"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "entePostgres", componentRef: "ente-postgres"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteS3", componentRef: "ente-s3"},
	{moduleID: "stackkits-navidrome-runtime", goPrefix: "navidrome"},
	{moduleID: "stackkits-audiobookshelf-runtime", goPrefix: "audiobookshelf"},
	{moduleID: "stackkits-esphome-runtime", goPrefix: "esphome"},
	{moduleID: "stackkits-euro-office-runtime", goPrefix: "eurooffice"},
	{moduleID: "stackkits-mosquitto-runtime", goPrefix: "mosquitto"},
	{moduleID: "stackkits-zigbee2mqtt-runtime", goPrefix: "zigbee2mqtt"},
	{moduleID: "stackkits-immich-runtime", goPrefix: "immichServer", goldenModule: "immich"},
	{moduleID: "stackkits-immich-public-proxy-runtime", goPrefix: "immichPublicProxy"},
	{moduleID: "stackkits-immich-kiosk-runtime", goPrefix: "immichKiosk"},
	{moduleID: "stackkits-comfyui-runtime", goPrefix: "comfyui"},
	{moduleID: "stackkits-openhands-runtime", goPrefix: "openhands", entrypoint: true},
	{moduleID: "stackkits-paperclip-runtime", goPrefix: "paperclip", entrypoint: true},
	{moduleID: "stackkits-paperclip-runtime", goPrefix: "paperclipPostgres", componentRef: "paperclip-postgres"},
	{moduleID: "stackkits-hermes-runtime", goPrefix: "hermes"},
	{moduleID: "stackkits-speechkit-runtime", goPrefix: "speechkit"},
	{moduleID: "stackkits-speechkit-runtime", goPrefix: "speechkitTTS", componentRef: "speechkit-tts"},
	{moduleID: "stackkits-immich-power-tools-runtime", goPrefix: "immichPowerTools"},
	{moduleID: "stackkits-searxng-runtime", goPrefix: "searxng"},
	{moduleID: "stackkits-tika-runtime", goPrefix: "tika"},
	{moduleID: "stackkits-ntfy-live-runtime", goPrefix: "ntfyLive"},
	{moduleID: "stackkits-n8n-runtime", goPrefix: "n8n", goldenModule: "n8n"},
	{moduleID: "stackkits-n8n-runtime", goPrefix: "n8nPostgres", componentRef: "n8n-postgres"},
	{moduleID: "stackkits-activepieces-runtime", goPrefix: "activepieces"},
	{moduleID: "stackkits-activepieces-runtime", goPrefix: "activepiecesPostgres", componentRef: "activepieces-postgres"},
	{moduleID: "stackkits-activepieces-runtime", goPrefix: "activepiecesValkey", componentRef: "activepieces-valkey"},
	{moduleID: "stackkits-workbench-host-runtime", goPrefix: "workbenchHost"},
	{moduleID: "stackkits-opencode-runtime", goPrefix: "opencode"},
	{moduleID: "stackkits-woodpecker-runtime", goPrefix: "woodpecker"},
	{moduleID: "stackkits-woodpecker-runtime", goPrefix: "woodpeckerAgent", componentRef: "woodpecker-agent"},
	{moduleID: "stackkits-forgejo-runner-runtime", goPrefix: "forgejoRunner"},
	{moduleID: "stackkits-redroid-runtime", goPrefix: "redroid"},
	{moduleID: "stackkits-dockur-windows-runtime", goPrefix: "dockurWindows"},
	{moduleID: "stackkits-browserless-runtime", goPrefix: "browserless"},
	{moduleID: "stackkits-docling-runtime", goPrefix: "docling"},
	{moduleID: "stackkits-litellm-runtime", goPrefix: "litellm"},
	{moduleID: "stackkits-qdrant-runtime", goPrefix: "qdrant"},
	{moduleID: "stackkits-gitea-runtime", goPrefix: "gitea"},
	{moduleID: "stackkits-adguard-home-runtime", goPrefix: "adguardHome"},
	{moduleID: "stackkits-forgejo-runtime", goPrefix: "forgejo"},
	{moduleID: "stackkits-paperless-runtime", goPrefix: "paperless"},
	{moduleID: "stackkits-paperless-runtime", goPrefix: "paperlessPostgres", componentRef: "paperless-postgres"},
	{moduleID: "stackkits-paperless-runtime", goPrefix: "paperlessValkey", componentRef: "paperless-valkey"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "ollama", componentRef: "ollama"},
	{moduleID: "stackkits-anythingllm-runtime", goPrefix: "anythingLLM", entrypoint: true},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "kombifyAIConnector", componentRef: "kombify-ai-connector"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "ollamaModelPull", componentRef: "ollama-model-general"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylPanel", goldenModule: "pterodactyl"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylWings", componentRef: "wings"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylDatabase", componentRef: "panel-database"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylCache", componentRef: "panel-cache"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusPanel"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusWings", componentRef: "wings"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusDatabase", componentRef: "panel-database"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusCache", componentRef: "panel-cache"},
	{moduleID: "stackkits-pelican-runtime", goPrefix: "pelicanPanel"},
	{moduleID: "stackkits-pelican-runtime", goPrefix: "pelicanWings", componentRef: "wings"},
	{moduleID: "stackkits-roundcube-runtime", goPrefix: "roundcube"},
	{moduleID: "stackkits-stalwart-runtime", goPrefix: "stalwart", goldenModule: "stalwart", entrypoint: true},
}

type catalogImage struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}

type catalogRendererModule struct {
	Metadata struct {
		ID string `json:"id"`
	} `json:"metadata"`
	Runtime struct {
		Image             *catalogImage              `json:"image"`
		EntryComponentRef string                     `json:"entryComponentRef"`
		Components        []catalogRendererComponent `json:"components"`
	} `json:"runtime"`
}

type catalogRendererComponent struct {
	// EnabledBySetting names the owner setting that selects the component.
	EnabledBySetting string `json:"enabledBySetting"`
	raw              json.RawMessage
	ID               string       `json:"id"`
	Image            catalogImage `json:"image"`
	Command          []string     `json:"command"`
	Entrypoint       []string     `json:"entrypoint"`
	Role             string       `json:"role"`
	Lifecycle        string       `json:"lifecycle"`
	Volumes          []struct {
		ID     string `json:"id"`
		Target string `json:"target"`
	} `json:"volumes"`
	Releases []struct {
		Image catalogImage `json:"image"`
	} `json:"releases"`
}

func writeRendererWorkloadImagesGo(repoFlag, bundleOut, relativeOutput string) error {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return err
	}
	bundleRoot, err := filepath.Abs(bundleOut)
	if err != nil {
		return err
	}
	catalogBytes, err := os.ReadFile(filepath.Join(bundleRoot, "catalog.json"))
	if err != nil {
		return fmt.Errorf("read generated product authority catalog: %w", err)
	}
	var catalog struct {
		Modules []catalogRendererModule `json:"modules"`
	}
	if err := json.Unmarshal(catalogBytes, &catalog); err != nil {
		return fmt.Errorf("decode generated product authority catalog: %w", err)
	}
	moduleIndex := make(map[string]int, len(catalog.Modules))
	for index, module := range catalog.Modules {
		if _, duplicate := moduleIndex[module.Metadata.ID]; duplicate {
			return fmt.Errorf("generated product authority catalog repeats module %q", module.Metadata.ID)
		}
		moduleIndex[module.Metadata.ID] = index
	}

	internalModules := map[string]bool{}
	for _, image := range internalRendererWorkloadImages {
		internalModules[image.moduleID] = true
	}
	public := func(moduleID string) bool { return !internalModules[moduleID] }
	output := filepath.Clean(relativeOutput)
	if err := writeRendererWorkloadImageConstants(repoRoot, output, rendererWorkloadImages, catalog.Modules, moduleIndex, public, false); err != nil {
		return err
	}
	if err := writeComponentReleaseTracks(repoRoot, catalog.Modules, public); err != nil {
		return err
	}
	internalOutput := strings.TrimSuffix(output, "_gen.go") + "_internal_gen.go"
	if len(internalRendererWorkloadImages) == 0 {
		return removeProjectedSource(repoRoot, internalOutput)
	}
	return writeRendererWorkloadImageConstants(repoRoot, internalOutput, internalRendererWorkloadImages, catalog.Modules, moduleIndex, func(moduleID string) bool { return internalModules[moduleID] }, true)
}

func writeRendererWorkloadImageConstants(repoRoot, relativeOutput string, images []rendererWorkloadImage, modules []catalogRendererModule, moduleIndex map[string]int, include func(string) bool, internal bool) error {
	var releases bytes.Buffer
	if !internal {
		if err := writeEntryReleases(&releases, modules, include); err != nil {
			return err
		}
	}
	catalog := struct{ Modules []catalogRendererModule }{Modules: modules}
	var source bytes.Buffer
	source.WriteString("// Code generated by architecture-v2 bundlegen from the compiled CUE authority; DO NOT EDIT.\n")
	source.WriteString("// Exact selected-PaaS workload images from foundation.ArchitectureV2Catalog.\n\n")
	source.WriteString("package architecturev2renderer\n\nconst (\n")
	for _, selected := range images {
		index, ok := moduleIndex[selected.moduleID]
		if !ok {
			return fmt.Errorf("generated product authority catalog omits renderer workload module %q", selected.moduleID)
		}
		if selected.goldenModule != "" {
			if err := projectComposeImages(repoRoot, selected.goldenModule, catalog.Modules[index]); err != nil {
				return err
			}
		}
		runtime := catalog.Modules[index].Runtime
		if selected.componentRef != "" {
			runtime.Image = nil
			runtime.EntryComponentRef = selected.componentRef
			for _, component := range runtime.Components {
				if component.ID == selected.componentRef {
					image := component.Image
					runtime.Image = &image
				}
			}
		}
		if runtime.Image == nil {
			return fmt.Errorf("module %q declares no runtime image", selected.moduleID)
		}
		release, err := pinnedImageRelease(*runtime.Image)
		if err != nil {
			return fmt.Errorf("module %q runtime image: %w", selected.moduleID, err)
		}
		entryMatches := false
		for _, component := range runtime.Components {
			if component.ID == runtime.EntryComponentRef {
				entryMatches = component.Image == *runtime.Image
			}
		}
		if !entryMatches {
			return fmt.Errorf("module %q entry component %q image differs from its runtime image", selected.moduleID, runtime.EntryComponentRef)
		}
		fmt.Fprintf(&source, "\t%sImageRef = %q\n", selected.goPrefix, runtime.Image.Ref)
		fmt.Fprintf(&source, "\t%sImageDigest = %q\n", selected.goPrefix, runtime.Image.Digest)
		fmt.Fprintf(&source, "\t%sRelease = %q\n", selected.goPrefix, release)
		for _, component := range runtime.Components {
			if component.ID == runtime.EntryComponentRef && len(component.Command) > 0 {
				command, err := json.Marshal(component.Command)
				if err != nil {
					return err
				}
				fmt.Fprintf(&source, "\t%sCommandJSON = %q\n", selected.goPrefix, command)
			}
			if component.ID == runtime.EntryComponentRef && selected.entrypoint {
				if len(component.Entrypoint) == 0 {
					return fmt.Errorf("module %q entry component declares no governed entrypoint", selected.moduleID)
				}
				entrypoint, err := json.Marshal(component.Entrypoint)
				if err != nil {
					return err
				}
				fmt.Fprintf(&source, "\t%sEntrypointJSON = %q\n", selected.goPrefix, entrypoint)
			}
		}
	}
	source.WriteString(")\n")
	if !internal {
		source.WriteString("\n// workloadEntryReleases lists, per catalog module, its entry component and\n// its default entry image first, then every release the catalog has tested.\nvar workloadEntryReleases = map[string]workloadEntryRelease{\n")
		source.Write(releases.Bytes())
		source.WriteString("}\n")
		if err := writeCompanionReleases(&source, modules, include); err != nil {
			return err
		}
		if err := writeServiceComponents(&source, modules, include); err != nil {
			return err
		}
	}
	formatted, err := format.Source(source.Bytes())
	if err != nil {
		return fmt.Errorf("format generated renderer workload images: %w", err)
	}
	return writeProjectedSource(repoRoot, relativeOutput, formatted)
}

// pinnedImageRelease returns the upstream release named by an exact tag and
// OCI digest pin. The catalog carries the release only as the image tag.
func pinnedImageRelease(image catalogImage) (string, error) {
	digest, isSHA256 := strings.CutPrefix(image.Digest, "sha256:")
	if decoded, err := hex.DecodeString(digest); !isSHA256 || err != nil || len(decoded) != sha256.Size || digest != strings.ToLower(digest) {
		return "", fmt.Errorf("digest %q is not a lowercase sha256 OCI digest", image.Digest)
	}
	tagSeparator := strings.LastIndex(image.Ref, ":")
	if strings.Contains(image.Ref, "@") || tagSeparator <= strings.LastIndex(image.Ref, "/") || tagSeparator == len(image.Ref)-1 {
		return "", fmt.Errorf("ref %q has no exact release tag", image.Ref)
	}
	return image.Ref[tagSeparator+1:], nil
}

func run(repoFlag, outFlag string) error {
	return runWithOptions(repoFlag, outFlag, "", "all", false)
}

func runWithOptions(repoFlag, outFlag, sourceFlag, profilesFlag string, project bool) error {
	repoRoot, source, profiles, err := resolveBundleInputs(repoFlag, sourceFlag, profilesFlag, project)
	if err != nil {
		return err
	}
	outRoot, parent, base, staging, err := prepareBundleOutput(outFlag)
	if err != nil {
		return err
	}
	defer func() {
		if staging != "" {
			_ = removeGuardedTree(staging, parent, "."+base+"-staging-")
		}
	}()
	if err := generateBundleProjection(repoRoot, staging, source, profiles); err != nil {
		return err
	}
	if err := replaceGeneratedDirectory(staging, outRoot, parent, base); err != nil {
		return err
	}
	staging = ""
	return nil
}

func runContractFixture(repoFlag, outFlag string) error {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return err
	}
	source, err := readSourceManifest(filepath.Join(repoRoot, projectedSourceManifestPath))
	if err != nil {
		return err
	}
	outRoot, parent, base, staging, err := prepareBundleOutput(outFlag)
	if err != nil {
		return err
	}
	if base != "contract_fixture_bundle" {
		return fmt.Errorf("contract fixture bundle output directory must be named contract_fixture_bundle, got %q", base)
	}
	defer func() {
		if staging != "" {
			_ = removeGuardedTree(staging, parent, "."+base+"-staging-")
		}
	}()
	if err := generateContractFixtureBundle(repoRoot, staging, source); err != nil {
		return err
	}
	if err := replaceGeneratedDirectory(staging, outRoot, parent, base); err != nil {
		return err
	}
	staging = ""
	return nil
}

func resolveBundleInputs(repoFlag, sourceFlag, profilesFlag string, project bool) (string, sourceManifest, []sourceProfile, error) {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	sourcePath := strings.TrimSpace(sourceFlag)
	if sourcePath == "" {
		sourcePath = filepath.Join(repoRoot, "architecture", "v2", "authority-manifest.json")
	} else if sourcePath, err = filepath.Abs(sourcePath); err != nil {
		return "", sourceManifest{}, nil, err
	}
	source, err := readSourceManifest(sourcePath)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	profiles, err := selectProfiles(source.Profiles, profilesFlag)
	if err != nil {
		return "", sourceManifest{}, nil, err
	}
	if !project && len(profiles) != len(source.Profiles) {
		return "", sourceManifest{}, nil, fmt.Errorf("a subset profile bundle requires -project so CUE and OpenAPI are projected consistently")
	}
	if project {
		if pathIsWithin(repoRoot, sourcePath) {
			return "", sourceManifest{}, nil, fmt.Errorf("refusing to project the authority source repository in place; use a separate materialized export tree")
		}
		if err := projectRepository(repoRoot, source, profiles); err != nil {
			return "", sourceManifest{}, nil, err
		}
		source.InternalSources = nil
	}
	return repoRoot, source, profiles, nil
}

func prepareBundleOutput(outFlag string) (outRoot, parent, base, staging string, err error) {
	outRoot, err = filepath.Abs(outFlag)
	if err != nil {
		return "", "", "", "", err
	}
	parent, base, err = guardedOutput(outRoot)
	if err != nil {
		return "", "", "", "", err
	}
	if err = os.MkdirAll(parent, 0o755); err != nil {
		return "", "", "", "", err
	}
	staging, err = os.MkdirTemp(parent, "."+base+"-staging-")
	return outRoot, parent, base, staging, err
}

//nolint:gocyclo // Projection is an atomic fail-closed pipeline whose source, namespace, catalog, and definition checks must remain visibly ordered.
func generateBundleProjection(repoRoot, staging string, source sourceManifest, profiles []sourceProfile) (returnErr error) {
	stagingRoot, err := os.OpenRoot(staging)
	if err != nil {
		return fmt.Errorf("open guarded bundle staging root: %w", err)
	}
	defer func() {
		if err := stagingRoot.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close guarded bundle staging root: %w", err)
		}
	}()

	result := manifest{
		SchemaVersion:  bundleSchemaVersion,
		Module:         "github.com/kombifyio/stackkits",
		SourceHashes:   make(map[string]string),
		Documents:      map[string]string{"catalog": "catalog.json"},
		DocumentHashes: make(map[string]string),
		Profiles:       make(map[string]string, len(profiles)),
	}
	result.ProfileScope, err = productProfileScope(source.Profiles, profiles)
	if err != nil {
		return err
	}
	sourceFiles := selectedSourceFiles(source, profiles)
	for _, relativePath := range sourceFiles {
		if err := validateProductBundlePath(relativePath); err != nil {
			return err
		}
		data, err := readCanonicalSource(filepath.Join(repoRoot, filepath.FromSlash(relativePath)))
		if err != nil {
			return err
		}
		if err := rejectProductFixtureNamespace(relativePath, data); err != nil {
			return err
		}
		result.SourceHashes[relativePath] = contentHash(data)
	}

	requests := []cueJSONRequest{{Directory: "foundation", Expression: "ArchitectureV2Catalog"}}
	for _, profile := range profiles {
		requests = append(requests, cueJSONRequest{Directory: profile.Package, Expression: "Definition"})
	}
	requests = append(requests, cueJSONRequest{Directory: "foundation", Expression: "NeutralImageProfiles"})
	documents, err := loadCUEJSONDocuments(repoRoot, requests)
	if err != nil {
		return err
	}
	catalog := documents[0]
	if err := rejectProductFixtureValue("catalog.json", catalog); err != nil {
		return err
	}
	catalogPath := "catalog.json"
	if err := writeCanonicalJSON(stagingRoot, catalogPath, catalog); err != nil {
		return err
	}
	catalogBytes, err := canonicalJSONBytes(catalog)
	if err != nil {
		return fmt.Errorf("encode generated catalog for manifest: %w", err)
	}
	result.DocumentHashes[catalogPath] = contentHash(catalogBytes)
	if _, err := decodeResolvedPlanCatalog(catalog); err != nil {
		return err
	}
	provenanceFindings, err := profileProvenanceFindings(catalog)
	if err != nil {
		return err
	}
	if err := applyProvenanceGate(provenanceFindings, measuredProvenanceEnforced, os.Stderr); err != nil {
		return err
	}
	for index, profile := range profiles {
		document := documents[index+1]
		relativePath := filepath.ToSlash(filepath.Join("definitions", profile.Slug+".json"))
		if err := validateProductBundlePath(relativePath); err != nil {
			return err
		}
		if err := rejectProductFixtureValue(relativePath, document); err != nil {
			return err
		}
		if err := writeCanonicalJSON(stagingRoot, relativePath, document); err != nil {
			return err
		}
		definitionBytes, err := canonicalJSONBytes(document)
		if err != nil {
			return fmt.Errorf("encode generated %s for manifest: %w", relativePath, err)
		}
		result.DocumentHashes[relativePath] = contentHash(definitionBytes)
		result.Profiles[profile.Slug] = relativePath
		if _, err := resolvedplan.DecodeDocument[resolvedplan.KitDefinition](document); err != nil {
			return err
		}
	}
	neutralPath := "neutral-image-profiles.json"
	neutral := documents[len(documents)-1]
	if err := writeCanonicalJSON(stagingRoot, neutralPath, neutral); err != nil {
		return err
	}
	neutralBytes, err := canonicalJSONBytes(neutral)
	if err != nil {
		return err
	}
	result.Documents["neutralImageProfiles"] = neutralPath
	result.DocumentHashes[neutralPath] = contentHash(neutralBytes)
	webMCPDocuments, err := generateWebMCPProjectionDocuments(repoRoot)
	if err != nil {
		return err
	}
	for _, document := range webMCPDocuments {
		if err := validateProductBundlePath(document.Path); err != nil {
			return err
		}
		if err := writeGenerated(stagingRoot, document.Path, document.Data); err != nil {
			return err
		}
		result.Documents[webMCPDocumentKey(document.Path)] = document.Path
		result.DocumentHashes[document.Path] = contentHash(document.Data)
	}
	if err := writeGeneratedJSON(stagingRoot, "manifest.json", result); err != nil {
		return err
	}
	return nil
}

func webMCPDocumentKey(path string) string {
	switch path {
	case computeTierFitsDocumentPath:
		return "computeTierFits"
	case operationsDocumentPath:
		return "operations"
	default:
		return path
	}
}

func generateContractFixtureBundle(repoRoot, staging string, source sourceManifest) (returnErr error) {
	stagingRoot, err := os.OpenRoot(staging)
	if err != nil {
		return fmt.Errorf("open guarded contract fixture bundle staging root: %w", err)
	}
	defer func() {
		if err := stagingRoot.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close guarded contract fixture bundle staging root: %w", err)
		}
	}()

	result := manifest{
		SchemaVersion: bundleSchemaVersion,
		Module:        "github.com/kombifyio/stackkits",
		SourceHashes:  make(map[string]string),
		Documents:     map[string]string{"contractFixtureCatalog": "contract-fixture-catalog.json"},
		Profiles:      map[string]string{"basement-kit": "definitions/basement-kit.json"},
	}
	sourceFiles, err := contractFixtureSourceFiles(source)
	if err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(sourceFiles))
	for _, relativePath := range sourceFiles {
		relativePath = filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
		if _, duplicate := seen[relativePath]; duplicate {
			continue
		}
		seen[relativePath] = struct{}{}
		data, err := readCanonicalSource(filepath.Join(repoRoot, filepath.FromSlash(relativePath)))
		if err != nil {
			return err
		}
		result.SourceHashes[relativePath] = contentHash(data)
	}

	documents, err := loadCUEJSONDocuments(repoRoot, []cueJSONRequest{
		{Directory: "architecture/v2/contractfixture", Expression: "ArchitectureV2ContractFixtureCatalog"},
		{Directory: "architecture/v2/contractfixture", Expression: "ContractFixtureDefinition"},
	})
	if err != nil {
		return err
	}
	catalog := documents[0]
	if err := writeCanonicalJSON(stagingRoot, "contract-fixture-catalog.json", catalog); err != nil {
		return err
	}
	definition := documents[1]
	if err := writeCanonicalJSON(stagingRoot, "definitions/basement-kit.json", definition); err != nil {
		return err
	}
	return writeGeneratedJSON(stagingRoot, "manifest.json", result)
}

func productProfileScope(available, selected []sourceProfile) (string, error) {
	public := make([]sourceProfile, 0, len(available))
	for _, profile := range available {
		if profile.Visibility == "public" {
			public = append(public, profile)
		}
	}
	if sameProfileSet(selected, public) {
		return "oss", nil
	}
	if sameProfileSet(selected, available) {
		return "platform", nil
	}
	slugs := make([]string, 0, len(selected))
	for _, profile := range selected {
		slugs = append(slugs, profile.Slug)
	}
	sort.Strings(slugs)
	return "", fmt.Errorf(
		"unsupported product authority profile set %v; expected all public profiles or the complete platform profile set",
		slugs,
	)
}

func sameProfileSet(left, right []sourceProfile) bool {
	if len(left) != len(right) {
		return false
	}
	expected := make(map[string]struct{}, len(right))
	for _, profile := range right {
		expected[profile.Slug] = struct{}{}
	}
	for _, profile := range left {
		if _, ok := expected[profile.Slug]; !ok {
			return false
		}
	}
	return true
}

func decodeResolvedPlanCatalog(data []byte) (resolvedplan.Catalog, error) {
	var wire struct {
		Capabilities                 []resolvedplan.CapabilityContract           `json:"capabilities"`
		Providers                    []resolvedplan.CapabilityProvider           `json:"providers"`
		AddOns                       []resolvedplan.AddOnContract                `json:"addons"`
		Modules                      []resolvedplan.ModuleContract               `json:"modules"`
		Workloads                    []resolvedplan.WorkloadContract             `json:"workloads"`
		ApplicationLifecycles        []resolvedplan.ApplicationLifecycleContract `json:"applicationLifecycles"`
		PrivilegedInterfaceApprovals []resolvedplan.PrivilegedInterfaceApproval  `json:"privilegedInterfaceApprovals"`
		RILActionExecutors           []resolvedplan.RILActionExecutorContract    `json:"rilActionExecutors"`
		RILActionPrimitives          []resolvedplan.RILActionPrimitiveContract   `json:"rilActionPrimitives"`
		PlanArtifacts                []resolvedplan.PlanArtifactContract         `json:"planArtifacts"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&wire); err != nil {
		return resolvedplan.Catalog{}, err
	}
	return resolvedplan.Catalog{
		Capabilities: wire.Capabilities, Providers: wire.Providers, AddOns: wire.AddOns,
		Modules: wire.Modules, Workloads: wire.Workloads, ApplicationLifecycles: wire.ApplicationLifecycles,
		PrivilegedInterfaceApprovals: wire.PrivilegedInterfaceApprovals,
		RILActionExecutors:           wire.RILActionExecutors,
		RILActionPrimitives:          wire.RILActionPrimitives,
		PlanArtifacts:                wire.PlanArtifacts,
	}, nil
}

func contractFixtureSourceFiles(source sourceManifest) ([]string, error) {
	declaredBase := make(map[string]struct{}, len(source.BaseSources))
	for _, relativePath := range source.BaseSources {
		declaredBase[cleanRelativePath(relativePath)] = struct{}{}
	}
	for _, required := range contractFixtureSourceAllowlist[:5] {
		if _, exists := declaredBase[required]; !exists {
			return nil, fmt.Errorf("authority source manifest omits contract-fixture base dependency %s", required)
		}
	}
	return append([]string(nil), contractFixtureSourceAllowlist...), nil
}

func validateProductBundlePath(relativePath string) error {
	clean := strings.ToLower(cleanRelativePath(relativePath))
	if strings.HasPrefix(clean, "architecture/v2/contractfixture/") ||
		strings.HasSuffix(clean, "/contract-fixture-catalog.json") ||
		clean == "contract-fixture-catalog.json" {
		return fmt.Errorf("product authority cannot include contract-fixture path %s", relativePath)
	}
	return nil
}

func rejectProductFixtureValue(relativePath string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode %s for product namespace validation: %w", relativePath, err)
	}
	return rejectProductFixtureNamespace(relativePath, data)
}

func rejectProductFixtureNamespace(relativePath string, data []byte) error {
	for _, forbidden := range []string{
		"stackkits-contract-fixture/",
		"stackkit-contract-fixture",
		"ArchitectureV2ContractFixtureCatalog",
		"ContractFixtureDefinition",
	} {
		if bytes.Contains(data, []byte(forbidden)) {
			return fmt.Errorf("product authority source %s contains forbidden contract-fixture namespace %q", relativePath, forbidden)
		}
	}
	return nil
}

func pathIsWithin(root, candidate string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func readSourceManifest(path string) (sourceManifest, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return sourceManifest{}, fmt.Errorf("read authority source manifest: %w", err)
	}
	var source sourceManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&source); err != nil {
		return sourceManifest{}, fmt.Errorf("decode authority source manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return sourceManifest{}, fmt.Errorf("authority source manifest contains trailing JSON values")
		}
		return sourceManifest{}, fmt.Errorf("decode trailing authority source manifest data: %w", err)
	}
	if source.SchemaVersion != sourceSchemaVersion {
		return sourceManifest{}, fmt.Errorf("unsupported authority source schema %q", source.SchemaVersion)
	}
	if len(source.Profiles) == 0 {
		return sourceManifest{}, fmt.Errorf("authority source manifest has no profiles")
	}
	if err := validateRelativeSourcePath(source.ProfileSource); err != nil {
		return sourceManifest{}, fmt.Errorf("profileSource: %w", err)
	}
	if err := validateRelativeSourcePath(source.OpenAPI); err != nil {
		return sourceManifest{}, fmt.Errorf("openAPI: %w", err)
	}
	seenProfiles := make(map[string]struct{}, len(source.Profiles))
	for index, profile := range source.Profiles {
		if strings.TrimSpace(profile.Slug) == "" || strings.TrimSpace(profile.Package) == "" {
			return sourceManifest{}, fmt.Errorf("profiles[%d] requires slug and package", index)
		}
		if _, exists := seenProfiles[profile.Slug]; exists {
			return sourceManifest{}, fmt.Errorf("duplicate authority profile %q", profile.Slug)
		}
		seenProfiles[profile.Slug] = struct{}{}
		if err := validateRelativeSourcePath(profile.Package); err != nil {
			return sourceManifest{}, fmt.Errorf("profile %s package: %w", profile.Slug, err)
		}
		if profile.Visibility != "public" && profile.Visibility != "private" {
			return sourceManifest{}, fmt.Errorf("profile %s has unsupported visibility %q", profile.Slug, profile.Visibility)
		}
		for _, relativePath := range profile.ContractSources {
			if err := validateRelativeSourcePath(relativePath); err != nil {
				return sourceManifest{}, fmt.Errorf("profile %s contract source: %w", profile.Slug, err)
			}
		}
	}
	for _, relativePath := range source.BaseSources {
		if err := validateRelativeSourcePath(relativePath); err != nil {
			return sourceManifest{}, fmt.Errorf("base source: %w", err)
		}
	}
	for _, relativePath := range source.InternalSources {
		if err := validateRelativeSourcePath(relativePath); err != nil {
			return sourceManifest{}, fmt.Errorf("internal source: %w", err)
		}
	}
	return source, nil
}

func validateRelativeSourcePath(relativePath string) error {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relativePath)))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("unsafe repository-relative path %q", relativePath)
	}
	return nil
}

func selectProfiles(available []sourceProfile, raw string) ([]sourceProfile, error) {
	requested := strings.TrimSpace(raw)
	if requested == "" || requested == "all" {
		return append([]sourceProfile(nil), available...), nil
	}
	if requested == "public" {
		selected := make([]sourceProfile, 0, len(available))
		for _, profile := range available {
			if profile.Visibility == "public" {
				selected = append(selected, profile)
			}
		}
		if len(selected) == 0 {
			return nil, fmt.Errorf("authority source manifest has no public profiles")
		}
		return selected, nil
	}
	bySlug := make(map[string]sourceProfile, len(available))
	for _, profile := range available {
		bySlug[profile.Slug] = profile
	}
	seen := make(map[string]struct{})
	selected := make([]sourceProfile, 0)
	for _, slug := range strings.Split(requested, ",") {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			return nil, fmt.Errorf("profiles contains an empty slug")
		}
		profile, exists := bySlug[slug]
		if !exists {
			return nil, fmt.Errorf("unknown authority profile %q", slug)
		}
		if _, duplicate := seen[slug]; duplicate {
			return nil, fmt.Errorf("duplicate selected authority profile %q", slug)
		}
		seen[slug] = struct{}{}
		selected = append(selected, profile)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("at least one authority profile is required")
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Slug < selected[j].Slug })
	return selected, nil
}

func selectedSourceFiles(source sourceManifest, profiles []sourceProfile) []string {
	seen := make(map[string]struct{})
	files := make([]string, 0, len(source.BaseSources)+len(profiles))
	appendFile := func(relativePath string) {
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
		if _, exists := seen[clean]; exists {
			return
		}
		seen[clean] = struct{}{}
		files = append(files, clean)
	}
	for _, relativePath := range source.BaseSources {
		appendFile(relativePath)
	}
	for _, relativePath := range source.InternalSources {
		appendFile(relativePath)
	}
	for _, profile := range profiles {
		for _, relativePath := range profile.ContractSources {
			appendFile(relativePath)
		}
	}
	sort.Strings(files)
	return files
}

func projectRepository(repoRoot string, source sourceManifest, profiles []sourceProfile) error {
	selected := make(map[string]struct{}, len(profiles))
	selectedSources := make(map[string]struct{})
	selectedPackages := make(map[string]struct{}, len(profiles))
	for _, profile := range profiles {
		selected[profile.Slug] = struct{}{}
		selectedPackages[cleanRelativePath(profile.Package)] = struct{}{}
		for _, relativePath := range profile.ContractSources {
			selectedSources[cleanRelativePath(relativePath)] = struct{}{}
		}
	}
	for _, profile := range source.Profiles {
		if _, keep := selected[profile.Slug]; keep {
			continue
		}
		for _, relativePath := range profile.ContractSources {
			clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
			if _, sharedWithSelectedProfile := selectedSources[clean]; sharedWithSelectedProfile {
				continue
			}
			if err := removeProjectedSource(repoRoot, relativePath); err != nil {
				return err
			}
		}
		packagePath := cleanRelativePath(profile.Package)
		for selectedPackage := range selectedPackages {
			if relativePathsOverlap(packagePath, selectedPackage) {
				return fmt.Errorf("cannot safely remove unselected profile package %q because it overlaps selected package %q", packagePath, selectedPackage)
			}
		}
		if err := removeProjectedProfilePackage(repoRoot, packagePath); err != nil {
			return err
		}
	}
	for _, relativePath := range source.InternalSources {
		if err := removeProjectedSource(repoRoot, relativePath); err != nil {
			return err
		}
	}
	profileSource, err := renderProfileSource(profiles)
	if err != nil {
		return err
	}
	if err := writeProjectedSource(repoRoot, source.ProfileSource, profileSource); err != nil {
		return err
	}
	if err := projectOpenAPI(repoRoot, source.OpenAPI, profiles); err != nil {
		return err
	}
	projectedManifest, err := renderProjectedSourceManifest(source, profiles)
	if err != nil {
		return err
	}
	return writeProjectedSource(repoRoot, projectedSourceManifestPath, projectedManifest)
}

func cleanRelativePath(relativePath string) string {
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
}

func relativePathsOverlap(left, right string) bool {
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func renderProjectedSourceManifest(source sourceManifest, profiles []sourceProfile) ([]byte, error) {
	if len(profiles) == 0 {
		return nil, fmt.Errorf("cannot render an empty authority source manifest")
	}
	projected := sourceManifest{
		SchemaVersion: source.SchemaVersion,
		ProfileSource: source.ProfileSource,
		BaseSources:   append([]string(nil), source.BaseSources...),
		OpenAPI:       source.OpenAPI,
		Profiles:      make([]sourceProfile, len(profiles)),
	}
	for index, profile := range profiles {
		profile.ContractSources = append([]string(nil), profile.ContractSources...)
		projected.Profiles[index] = profile
	}
	data, err := json.MarshalIndent(projected, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode projected authority source manifest: %w", err)
	}
	return append(data, '\n'), nil
}

func renderProfileSource(profiles []sourceProfile) ([]byte, error) {
	if len(profiles) == 0 {
		return nil, fmt.Errorf("cannot render an empty authority profile set")
	}
	var output strings.Builder
	output.WriteString("// Code generated from the governed Architecture v2 authority source; DO NOT EDIT.\n")
	output.WriteString("// Package foundation declares the exact product profiles present in this authority.\n")
	output.WriteString("package foundation\n\n#KitSlug: ")
	for index, profile := range profiles {
		if index > 0 {
			output.WriteString(" | ")
		}
		fmt.Fprintf(&output, "%q", profile.Slug)
	}
	output.WriteString("\n\nArchitectureV2AuthorityProfiles: [\n")
	for _, profile := range profiles {
		fmt.Fprintf(&output, "\t{slug: %q, package: %q},\n", profile.Slug, profile.Package)
	}
	output.WriteString("]\n")
	return []byte(output.String()), nil
}

func removeProjectedSource(repoRoot, relativePath string) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove non-regular projected source %s", relativePath)
	}
	return os.Remove(path)
}

func removeProjectedProfilePackage(repoRoot, relativePath string) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("refusing to remove non-directory projected profile package %s", relativePath)
	}
	if err := ensureProjectedDirectory(repoRoot, filepath.Dir(path)); err != nil {
		return err
	}
	if err := validateRegularProjectedTree(path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func validateRegularProjectedTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing projected profile package containing symlink or junction %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("refusing projected profile package containing non-regular entry %s", path)
		}
		return nil
	})
}

func writeProjectedSource(repoRoot, relativePath string, data []byte) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	if err := ensureProjectedDirectory(repoRoot, filepath.Dir(path)); err != nil {
		return err
	}
	if info, statErr := os.Lstat(path); statErr == nil && info.Mode()&os.ModeSymlink != 0 { // #nosec G703 -- path came from guardedRepositoryPath, which refuses any path outside the repository root; this generator runs on the developer or CI checkout
		return fmt.Errorf("refusing to replace symlinked projected source %s", relativePath)
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	// The catalog scaffold owns Contract. ADR-0055 declarations following
	// it are authored by each module and must survive an image refresh.
	if filepath.Base(path) == "module.cue" {
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("expected a regular module file: %s", relativePath)
			}
			current, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(current, []byte("\nAppModuleV3:")) {
				start := bytes.Index(current, []byte("\n// AppModuleV3 "))
				if start < 0 || !bytes.Contains(current[start:], []byte("\nAppModuleV3:")) {
					return fmt.Errorf("cannot locate the authored AppModuleV3 section in %s", relativePath)
				}
				data = append(data, current[start:]...)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".authority-projection-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	installed := false
	defer func() {
		_ = temporary.Close()
		if !installed {
			_ = os.Remove(temporaryPath) // #nosec G703 -- temporaryPath is the name of the temp file os.CreateTemp created beside the guarded target a few lines above
		}
	}()
	if err := temporary.Chmod(0o644); err != nil {
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := atomicReplaceProjectedSource(temporaryPath, path); err != nil {
		return err
	}
	installed = true
	return nil
}

func ensureProjectedDirectory(repoRoot, directory string) error {
	root := filepath.Clean(repoRoot)
	relative, err := filepath.Rel(root, filepath.Clean(directory))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("projected directory escapes repository: %q", directory)
	}
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("projected repository root is not a regular directory: %s", root)
	}
	current := root
	if relative == "." {
		return nil
	}
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if os.IsNotExist(statErr) {
			if err := os.Mkdir(current, 0o755); err != nil {
				return err
			}
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("refusing projected output through non-directory path %s", current)
		}
	}
	return nil
}

func guardedRepositoryPath(repoRoot, relativePath string) (string, error) {
	if err := validateRelativeSourcePath(relativePath); err != nil {
		return "", err
	}
	root := filepath.Clean(repoRoot)
	target := filepath.Clean(filepath.Join(root, filepath.FromSlash(relativePath)))
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("projected source escapes repository: %q", relativePath)
	}
	return target, nil
}

func projectOpenAPI(repoRoot, relativePath string, profiles []sourceProfile) error {
	path, err := guardedRepositoryPath(repoRoot, relativePath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read OpenAPI projection source: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("decode OpenAPI projection source: %w", err)
	}
	kitProfile, err := yamlMappingPath(&document, "components", "schemas", "ArchitectureV2KitProfile")
	if err != nil {
		return err
	}
	enumNode, err := yamlMappingValue(kitProfile, "enum")
	if err != nil {
		return err
	}
	enumNode.Kind = yaml.SequenceNode
	enumNode.Tag = "!!seq"
	enumNode.Content = nil
	for _, profile := range profiles {
		enumNode.Content = append(enumNode.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: profile.Slug})
	}
	if !selectedProfileExists(profiles, "modern-homelab") {
		if err := projectOpenAPIWithoutModern(&document); err != nil {
			return err
		}
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return fmt.Errorf("encode projected OpenAPI: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	projected, err := restoreGeneratedOpenAPIRegions(data, output.Bytes())
	if err != nil {
		return err
	}
	return writeProjectedSource(repoRoot, relativePath, projected)
}

// stackActionOpenAPIRegions are owned by the StackAction generator, whose drift
// check rejects any byte change between the markers. The YAML re-encoder drops
// their blank lines and re-indents the END markers, so the projection restores
// them verbatim. The profile projection never edits inside them.
var stackActionOpenAPIRegions = [][2]string{
	{"# BEGIN GENERATED: stackaction paths", "# END GENERATED: stackaction paths"},
	{"# BEGIN GENERATED: stackaction schemas", "# END GENERATED: stackaction schemas"},
}

func restoreGeneratedOpenAPIRegions(source, projected []byte) ([]byte, error) {
	for _, markers := range stackActionOpenAPIRegions {
		sourceStart, sourceEnd, err := markedLineRegion(source, markers)
		if err != nil {
			return nil, fmt.Errorf("OpenAPI projection source: %w", err)
		}
		projectedStart, projectedEnd, err := markedLineRegion(projected, markers)
		if err != nil {
			return nil, fmt.Errorf("projected OpenAPI: %w", err)
		}
		region := source[sourceStart:sourceEnd]
		if !bytes.Equal(significantYAMLLines(region), significantYAMLLines(projected[projectedStart:projectedEnd])) {
			return nil, fmt.Errorf("OpenAPI projection changed the generated region %q", markers[0])
		}
		restored := make([]byte, 0, len(projected)-(projectedEnd-projectedStart)+len(region))
		restored = append(restored, projected[:projectedStart]...)
		restored = append(restored, region...)
		projected = append(restored, projected[projectedEnd:]...)
	}
	return projected, nil
}

// markedLineRegion returns the byte range from the start of the BEGIN marker
// line through the end of the END marker line; each marker occurs exactly once.
func markedLineRegion(data []byte, markers [2]string) (int, int, error) {
	begin, end := []byte(markers[0]), []byte(markers[1])
	if bytes.Count(data, begin) != 1 || bytes.Count(data, end) != 1 {
		return 0, 0, fmt.Errorf("marker pair %q is not unique", markers[0])
	}
	beginAt, endAt := bytes.Index(data, begin), bytes.Index(data, end)
	if endAt < beginAt {
		return 0, 0, fmt.Errorf("marker pair %q is out of order", markers[0])
	}
	start := bytes.LastIndexByte(data[:beginAt], '\n') + 1
	stop := endAt + len(end)
	if newline := bytes.IndexByte(data[stop:], '\n'); newline >= 0 {
		stop += newline + 1
	} else {
		stop = len(data)
	}
	return start, stop, nil
}

func significantYAMLLines(region []byte) []byte {
	var lines [][]byte
	for _, line := range bytes.Split(region, []byte("\n")) {
		if trimmed := bytes.TrimSpace(line); len(trimmed) != 0 {
			lines = append(lines, trimmed)
		}
	}
	return bytes.Join(lines, []byte("\n"))
}

func selectedProfileExists(profiles []sourceProfile, slug string) bool {
	for _, profile := range profiles {
		if profile.Slug == slug {
			return true
		}
	}
	return false
}

func projectOpenAPIWithoutModern(document *yaml.Node) error {
	schemas, err := yamlMappingPath(document, "components", "schemas")
	if err != nil {
		return err
	}
	for _, schema := range modernPrivateOpenAPISchemas {
		if err := removeYAMLMappingValue(schemas, schema, true); err != nil {
			return fmt.Errorf("remove private OpenAPI schema %s: %w", schema, err)
		}
	}
	for _, target := range []struct {
		schema     string
		properties []string
	}{
		{schema: "ArchitectureV2Inventory", properties: []string{"externalFederationLinkBindings"}},
		{schema: "ArchitectureV2ResolvedPlan", properties: []string{"federationLinkRequirements", "externalFederationLinkBindings"}},
		{schema: "ArchitectureV2ModulePlanInputs", properties: []string{"bridge"}},
	} {
		for _, property := range target.properties {
			if err := removeOpenAPISchemaProperty(schemas, target.schema, property); err != nil {
				return err
			}
		}
	}
	inputRef, err := yamlMappingValue(schemas, "ArchitectureV2ModulePlanInputRef")
	if err != nil {
		return err
	}
	enumNode, err := yamlMappingValue(inputRef, "enum")
	if err != nil {
		return err
	}
	if err := removeYAMLSequenceValue(enumNode, "bridge", true); err != nil {
		return fmt.Errorf("remove private ModulePlan input ref: %w", err)
	}
	return nil
}

func removeOpenAPISchemaProperty(schemas *yaml.Node, schemaName, property string) error {
	schema, err := yamlMappingValue(schemas, schemaName)
	if err != nil {
		return err
	}
	properties, err := yamlMappingValue(schema, "properties")
	if err != nil {
		return err
	}
	if err := removeYAMLMappingValue(properties, property, true); err != nil {
		return fmt.Errorf("remove %s.properties.%s: %w", schemaName, property, err)
	}
	required, requiredErr := yamlMappingValue(schema, "required")
	if requiredErr == nil {
		if err := removeYAMLSequenceValue(required, property, false); err != nil {
			return fmt.Errorf("remove %s.required %s: %w", schemaName, property, err)
		}
	}
	return nil
}

func removeYAMLMappingValue(mapping *yaml.Node, key string, required bool) error {
	if mapping.Kind != yaml.MappingNode {
		return fmt.Errorf("node containing %q is not a mapping", key)
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value != key {
			continue
		}
		mapping.Content = append(mapping.Content[:index], mapping.Content[index+2:]...)
		return nil
	}
	if required {
		return fmt.Errorf("field %q is missing", key)
	}
	return nil
}

func removeYAMLSequenceValue(sequence *yaml.Node, value string, required bool) error {
	if sequence.Kind != yaml.SequenceNode {
		return fmt.Errorf("node containing %q is not a sequence", value)
	}
	for index, item := range sequence.Content {
		if item.Value != value {
			continue
		}
		sequence.Content = append(sequence.Content[:index], sequence.Content[index+1:]...)
		return nil
	}
	if required {
		return fmt.Errorf("value %q is missing", value)
	}
	return nil
}

func yamlMappingPath(root *yaml.Node, keys ...string) (*yaml.Node, error) {
	current := root
	if current.Kind == yaml.DocumentNode && len(current.Content) == 1 {
		current = current.Content[0]
	}
	var err error
	for _, key := range keys {
		current, err = yamlMappingValue(current, key)
		if err != nil {
			return nil, err
		}
	}
	return current, nil
}

func yamlMappingValue(mapping *yaml.Node, key string) (*yaml.Node, error) {
	if mapping.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("OpenAPI node before %q is not a mapping", key)
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1], nil
		}
	}
	return nil, fmt.Errorf("OpenAPI projection field %q is missing", key)
}

type cueJSONRequest struct {
	Directory  string
	Expression string
}

// loadCUEJSONDocuments loads every distinct CUE package once. Product bundle
// generation used to call load.Instances separately for the catalog and each
// Kit Definition, repeatedly parsing the same imported authority graph.
func loadCUEJSONDocuments(moduleRoot string, requests []cueJSONRequest) ([][]byte, error) {
	if len(requests) == 0 {
		return [][]byte{}, nil
	}
	directories := make([]string, 0, len(requests))
	directoryIndex := make(map[string]int, len(requests))
	for _, request := range requests {
		directory, err := cleanCUEPackageDirectory(request.Directory)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(request.Expression) == "" {
			return nil, fmt.Errorf("CUE document request requires an expression for %s", directory)
		}
		if _, exists := directoryIndex[directory]; exists {
			continue
		}
		directoryIndex[directory] = len(directories)
		directories = append(directories, directory)
	}
	args := make([]string, len(directories))
	for index, directory := range directories {
		args[index] = "./" + directory
	}
	instances := load.Instances(args, &load.Config{
		Dir: moduleRoot, ModuleRoot: moduleRoot,
	})
	if len(instances) != len(directories) {
		return nil, fmt.Errorf("CUE loader returned %d instances for %d requested package directories", len(instances), len(directories))
	}
	context := cuecontext.New()
	roots := make([]cueapi.Value, len(instances))
	for index, instance := range instances {
		if instance.Err != nil {
			return nil, fmt.Errorf("load CUE package %s: %w", directories[index], instance.Err)
		}
		roots[index] = context.BuildInstance(instance)
		if err := roots[index].Err(); err != nil {
			return nil, fmt.Errorf("build CUE package %s: %w", directories[index], err)
		}
	}
	result := make([][]byte, len(requests))
	for index, request := range requests {
		directory, err := cleanCUEPackageDirectory(request.Directory)
		if err != nil {
			return nil, err
		}
		root := roots[directoryIndex[directory]]
		value := root.LookupPath(cueapi.ParsePath(request.Expression))
		if err := value.Validate(cueapi.Concrete(true)); err != nil {
			return nil, fmt.Errorf("validate %s.%s: %w", directory, request.Expression, err)
		}
		data, err := value.MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("marshal %s.%s: %w", directory, request.Expression, err)
		}
		result[index] = data
	}
	return result, nil
}

func cleanCUEPackageDirectory(raw string) (string, error) {
	native := filepath.FromSlash(strings.TrimSpace(raw))
	if native == "" || filepath.IsAbs(native) || filepath.VolumeName(native) != "" {
		return "", fmt.Errorf("CUE package directory must be a non-empty repository-relative path")
	}
	directory := filepath.ToSlash(filepath.Clean(native))
	if directory == "." || directory == ".." || strings.HasPrefix(directory, "../") || strings.HasPrefix(directory, "/") {
		return "", fmt.Errorf("CUE package directory escapes the repository: %q", raw)
	}
	return directory, nil
}

func writeGeneratedJSON(root *os.Root, relativePath string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeCanonicalJSON(root, relativePath, data)
}

func writeCanonicalJSON(root *os.Root, relativePath string, data []byte) error {
	var compact any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&compact); err != nil {
		return err
	}
	pretty, err := json.MarshalIndent(compact, "", "  ")
	if err != nil {
		return err
	}
	return writeGenerated(root, relativePath, append(pretty, '\n'))
}

func writeGenerated(root *os.Root, relativePath string, data []byte) error {
	if root == nil {
		return fmt.Errorf("generated output root is required")
	}
	if err := validateRelativeSourcePath(relativePath); err != nil {
		return fmt.Errorf("generated output path: %w", err)
	}
	clean := filepath.Clean(filepath.FromSlash(relativePath))
	if parent := filepath.Dir(clean); parent != "." {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create generated output parent for %s: %w", relativePath, err)
		}
	}
	file, err := root.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create generated output %s: %w", relativePath, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
	}()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("write generated output %s: %w", relativePath, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync generated output %s: %w", relativePath, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close generated output %s: %w", relativePath, err)
	}
	closed = true
	return nil
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func guardedOutput(outRoot string) (string, string, error) {
	clean := filepath.Clean(outRoot)
	if clean == "" || clean == "." || filepath.Dir(clean) == clean {
		return "", "", fmt.Errorf("unsafe bundle output path %q", outRoot)
	}
	parent, base := filepath.Dir(clean), filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "", "", fmt.Errorf("unsafe bundle output directory %q", outRoot)
	}
	if base != "authority_bundle" && base != "contract_fixture_bundle" {
		return "", "", fmt.Errorf("bundle output directory must be named authority_bundle or contract_fixture_bundle, got %q", base)
	}
	return parent, base, nil
}

func replaceGeneratedDirectory(staging, outRoot, parent, base string) error {
	if filepath.Dir(filepath.Clean(staging)) != parent || filepath.Dir(filepath.Clean(outRoot)) != parent {
		return fmt.Errorf("refusing to replace output outside guarded parent %s", parent)
	}
	if _, err := os.Lstat(outRoot); os.IsNotExist(err) {
		return os.Rename(staging, outRoot)
	} else if err != nil {
		return err
	}
	// Readers may hold an embedded bundle open on Windows. An identical
	// generation needs no replacement; retain its complete verified tree.
	if same, err := generatedDirectoriesEqual(staging, outRoot); err != nil {
		return err
	} else if same {
		return removeGuardedTree(staging, parent, "."+base+"-staging-")
	}

	backup, err := os.MkdirTemp(parent, "."+base+"-previous-")
	if err != nil {
		return err
	}
	if err := os.Remove(backup); err != nil {
		return err
	}
	if err := os.Rename(outRoot, backup); err != nil {
		return err
	}
	if err := os.Rename(staging, outRoot); err != nil {
		if rollbackErr := os.Rename(backup, outRoot); rollbackErr != nil {
			return fmt.Errorf("install generated bundle: %v; rollback failed: %w", err, rollbackErr)
		}
		return err
	}
	if err := removeGuardedTree(backup, parent, "."+base+"-previous-"); err != nil {
		return fmt.Errorf("remove previous generated bundle: %w", err)
	}
	return nil
}

func generatedDirectoriesEqual(left, right string) (bool, error) {
	for _, root := range []string{left, right} {
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false, err
		}
	}
	l, err := os.ReadDir(left)
	if err != nil {
		return false, err
	}
	r, err := os.ReadDir(right)
	if err != nil || len(l) != len(r) {
		return false, err
	}
	for i, entry := range l {
		other := r[i]
		if entry.Name() != other.Name() || entry.Type() != other.Type() {
			return false, nil
		}
		lp, rp := filepath.Join(left, entry.Name()), filepath.Join(right, other.Name())
		if entry.IsDir() {
			if same, err := generatedDirectoriesEqual(lp, rp); err != nil || !same {
				return false, err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			return false, nil
		}
		a, err := os.ReadFile(lp)
		if err != nil {
			return false, err
		}
		b, err := os.ReadFile(rp)
		if err != nil || !bytes.Equal(a, b) {
			return false, err
		}
	}
	return true, nil
}

func removeGuardedTree(target, parent, requiredPrefix string) error {
	cleanTarget, cleanParent := filepath.Clean(target), filepath.Clean(parent)
	if target == "" || cleanTarget == "." || filepath.Dir(cleanTarget) != cleanParent ||
		!strings.HasPrefix(filepath.Base(cleanTarget), requiredPrefix) {
		return fmt.Errorf("refusing unsafe recursive removal %q", target)
	}
	return os.RemoveAll(cleanTarget)
}

// Referenced module facts consume the same compiled CUE image authority as the
// runtime renderer. Other legacy facts retain their existing scaffold workflow.
func writeReferencedModuleScaffolds(repoRoot, bundleRoot string) error {
	catalog, err := os.ReadFile(filepath.Join(bundleRoot, "catalog.json"))
	if err != nil {
		return err
	}
	paths, err := filepath.Glob(filepath.Join(repoRoot, "modules", "*", "module_facts.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var raw struct {
			Services []struct {
				ImageSource *scaffold.FactsImageSource `json:"imageSource"`
			} `json:"services"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("read module facts %s: %w", path, err)
		}
		referenced := false
		for _, service := range raw.Services {
			referenced = referenced || service.ImageSource != nil
		}
		if !referenced {
			continue
		}
		facts, err := scaffold.LoadFactsWithCatalog(data, catalog)
		if err != nil {
			return fmt.Errorf("resolve module facts %s: %w", path, err)
		}
		if facts.Slug != filepath.Base(filepath.Dir(path)) {
			return fmt.Errorf("module facts slug differs from directory: %s", path)
		}
		artifacts, err := scaffold.Render(facts)
		if err != nil {
			return err
		}
		// The marker travels with a module-owned journey. Public export removes
		// tests; a later go generate there may create the scaffold baseline.
		testDir := filepath.Join(filepath.Dir(path), "tests")
		if err := ensureProjectedDirectory(repoRoot, testDir); err != nil {
			return err
		}
		marker := filepath.Join(testDir, ".custom-journey")
		customJourney := false
		if info, err := os.Lstat(marker); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("custom journey marker is not a regular file: %s", marker)
			}
			customJourney = true
			for _, name := range []string{"reference-compose.yml", "integration_test.sh"} {
				journey := filepath.Join(filepath.Dir(marker), name)
				info, err := os.Lstat(journey)
				if err != nil || !info.Mode().IsRegular() {
					return fmt.Errorf("custom journey requires a regular %s", journey)
				}
			}
			composePath := filepath.Join(testDir, "reference-compose.yml")
			composeData, err := os.ReadFile(composePath)
			if err != nil {
				return err
			}
			var compose struct {
				Services map[string]struct {
					Image string `yaml:"image"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(composeData, &compose); err != nil {
				return fmt.Errorf("read custom journey compose %s: %w", composePath, err)
			}
			for _, service := range facts.Services {
				if service.ImageSource != nil && compose.Services[service.Name].Image != service.Image+":"+service.Tag {
					return fmt.Errorf("custom journey %s service %s image differs from catalog", composePath, service.Name)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		for name, content := range artifacts {
			if customJourney && (name == "tests/reference-compose.yml" || name == "tests/integration_test.sh") {
				continue
			}
			if err := writeProjectedSource(repoRoot, filepath.Join("modules", facts.Slug, name), []byte(content)); err != nil {
				return err
			}
		}
	}
	return nil
}
