// Command bundlegen builds the deterministic embedded Architecture v2
// authority projection. CUE remains the source of truth; this command hashes
// the canonical schemas and exports the concrete JSON documents.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2/authoritysources"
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

// stackActionOpenAPIRegions are owned by the StackAction generator, whose drift
// check rejects any byte change between the markers. The YAML re-encoder drops
// their blank lines and re-indents the END markers, so the projection restores
// them verbatim. The profile projection never edits inside them.
var stackActionOpenAPIRegions = [][2]string{
	{"# BEGIN GENERATED: stackaction paths", "# END GENERATED: stackaction paths"},
	{"# BEGIN GENERATED: stackaction schemas", "# END GENERATED: stackaction schemas"},
}
