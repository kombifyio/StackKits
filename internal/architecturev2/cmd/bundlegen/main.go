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
	appModuleFactsFlag := flag.Bool("app-module-facts", false, "emit AppModuleV3 catalog facts as JSON")
	flag.Parse()
	var err error
	if *appModuleFactsFlag {
		err = emitAppModuleFacts(*repoFlag)
	} else if *contractFixtureFlag {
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

// goldenComposeModules maps runtime modules whose golden Compose references
// have their immutable image pins kept in step by bundlegen.
var goldenComposeModules = map[string]string{
	"stackkits-jellyfin-runtime":    "jellyfin",
	"stackkits-vaultwarden-runtime": "vaultwarden",
	"stackkits-private-ai-runtime":  "ollama",
	"stackkits-immich-runtime":      "immich",
	"stackkits-n8n-runtime":         "n8n",
	"stackkits-pterodactyl-runtime": "pterodactyl",
	"stackkits-stalwart-runtime":    "stalwart",
}

var rendererWorkloadImages = []rendererWorkloadImage{
	{moduleID: "stackkits-basement-core-lite-runtime", goPrefix: "basementCA", componentRef: "step-ca"},
	{moduleID: "stackkits-basement-core-lite-runtime", goPrefix: "basementDNS", componentRef: "lan-dns"},
	{moduleID: "stackkits-home-assistant-runtime", goPrefix: "homeAssistant"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "privateAI"},
	{moduleID: "stackkits-passbolt-runtime", goPrefix: "passbolt"},
	{moduleID: "stackkits-passbolt-runtime", goPrefix: "passboltMariaDB", componentRef: "passbolt-mariadb"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloud"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloudPostgres", componentRef: "nextcloud-postgres"},
	{moduleID: "stackkits-nextcloud-runtime", goPrefix: "nextcloudValkey", componentRef: "nextcloud-valkey"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteGateway"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteWeb", componentRef: "ente-web"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteMuseum", componentRef: "ente-museum"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "entePostgres", componentRef: "ente-postgres"},
	{moduleID: "stackkits-ente-photos-runtime", goPrefix: "enteS3", componentRef: "ente-s3"},
	{moduleID: "stackkits-mosquitto-runtime", goPrefix: "mosquitto"},
	{moduleID: "stackkits-zigbee2mqtt-runtime", goPrefix: "zigbee2mqtt"},
	{moduleID: "stackkits-comfyui-runtime", goPrefix: "comfyui"},
	{moduleID: "stackkits-openhands-runtime", goPrefix: "openhands", entrypoint: true},
	{moduleID: "stackkits-paperclip-runtime", goPrefix: "paperclip", entrypoint: true},
	{moduleID: "stackkits-paperclip-runtime", goPrefix: "paperclipPostgres", componentRef: "paperclip-postgres"},
	{moduleID: "stackkits-speechkit-runtime", goPrefix: "speechkit"},
	{moduleID: "stackkits-speechkit-runtime", goPrefix: "speechkitTTS", componentRef: "speechkit-tts"},
	{moduleID: "stackkits-woodpecker-runtime", goPrefix: "woodpecker"},
	{moduleID: "stackkits-woodpecker-runtime", goPrefix: "woodpeckerAgent", componentRef: "woodpecker-agent"},
	{moduleID: "stackkits-redroid-runtime", goPrefix: "redroid"},
	{moduleID: "stackkits-adguard-home-runtime", goPrefix: "adguardHome"},
	{moduleID: "stackkits-forgejo-runtime", goPrefix: "forgejo"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "ollama", componentRef: "ollama"},
	{moduleID: "stackkits-anythingllm-runtime", goPrefix: "anythingLLM", entrypoint: true},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "kombifyAIConnector", componentRef: "kombify-ai-connector"},
	{moduleID: "stackkits-private-ai-runtime", goPrefix: "ollamaModelPull", componentRef: "ollama-model-general"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylPanel"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylWings", componentRef: "wings"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylDatabase", componentRef: "panel-database"},
	{moduleID: "stackkits-pterodactyl-runtime", goPrefix: "pterodactylCache", componentRef: "panel-cache"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusPanel"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusWings", componentRef: "wings"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusDatabase", componentRef: "panel-database"},
	{moduleID: "stackkits-calagopus-runtime", goPrefix: "calagopusCache", componentRef: "panel-cache"},
	{moduleID: "stackkits-pelican-runtime", goPrefix: "pelicanPanel"},
	{moduleID: "stackkits-pelican-runtime", goPrefix: "pelicanWings", componentRef: "wings"},
	{moduleID: "stackkits-stalwart-runtime", goPrefix: "stalwart", entrypoint: true},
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
