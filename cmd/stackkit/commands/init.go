package commands

import (
	"strings"

	"github.com/kombifyio/stackkits/internal/publicpath"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
)

var (
	initAPIVersion                string
	initCatalogDefaults           bool
	initComputeTier               string
	initModuleComputeProfiles     []string
	initModuleStorageProfiles     []string
	initModuleAcceleratorProfiles []string
	initUseCaseAlternatives       []string
	initUseCaseCapabilities       []string
	initPlatformServices          []string
	initDataCapacity              []string
	initWorkloadSites             []string
	initCloudDataConsent          []string
	initHardwareProfile           string
	initNotifyNtfyTopic           string
	initNotifyNtfyServer          string
	initName                      string
	initDomain                    string
	initSignInOrigin              string
	initAddressZone               string
	initLocalOnly                 bool
	initBootstrapLevel            string
	initTimezone                  string
	initLocale                    string

	initExpectedSpecHash string
	initCandidateSpec    string
	initNonInteractive   bool
	// Native v2 authoring overrides (validated by the CUE authority).
	initPlatform           string
	initEnableCapabilities []string
	initUseCases           []string

	initOwnerSource      string
	initOwnerEmail       string
	initOwnerUsername    string
	initOwnerDisplayName string
)

var initCmd = &cobra.Command{
	Use:   "init [stackkit]",
	Short: "Initialize a new deployment from a StackKit",
	Long: `Create a stack-spec.yaml in your deployment directory.
This saves your choices; it does not install services or change the host.
The standalone local path works without a kombify account or Homelab.

Start with the selected Kit's catalog defaults. --owner-source=local keeps the
owner on this machine and needs --owner-email for the local PocketID owner.
Remote access is the default: without --domain or --local-only, Basement Kit
registers this homelab at kombify Me (no kombify account needed), waits for
email verification and allocates <base>.kombify.me. Pass --domain to use your
own domain, or --local-only (STACKKIT_LOCAL_ONLY=1) for an explicitly LAN-only
lab.home setup with no outbound registration or remote access.
Cloud Kit local ownership requires --domain with your own domain or an
allocated <zone>.kombify.me install zone. The shared kombify.me parent cannot
isolate this installation's login cookies. DNS may be configured after init.

Review the saved configuration before generating or applying it. Defaults
are recorded as explicit intent and validated by the Kit's CUE contract.
Required information, such as a domain, is requested when the Kit needs it.
Use --non-interactive in scripts to fail instead of prompting.

For precise control, use --use-case-alternative and --module-compute-profile
instead of --catalog-defaults. These selections come from the chosen Kit.
A use case built from capability modules (Private AI) takes
--use-case-capability <use-case>.<capability>=<option|off>; omitted modules
keep their defaults, and planned modules are refused until they install.
Native authoring uses stackkit/v2alpha2; --api-version stackkit/v2alpha1
selects the explicit legacy graph adapter.`,
	Example: initExamples(),
	Args:    cobra.MaximumNArgs(1),
	RunE:    runInit,
}

func init() {
	initCmd.Flags().StringVar(&initPreinstalledManifest, "preinstalled-manifest", "", "Reverify a neutral image cache before fresh per-clone initialization")
	initCmd.Flags().StringVar(&initName, "name", "", "Deployment contract ID (defaults to a normalized working-directory name)")
	initCmd.Flags().StringVar(&initAPIVersion, "api-version", stackspecmigration.APIVersionV2Alpha2, "StackSpec contract (stackkit/v2alpha2; explicit legacy adapter: stackkit/v2alpha1)")
	initCmd.Flags().StringVar(&initComputeTier, "compute-tier", "", "Legacy v2alpha1 only: declared kit graph (low, standard, high)")
	initCmd.Flags().StringArrayVar(&initModuleComputeProfiles, "module-compute-profile", nil, "Native v2alpha2: module-id=profile; repeat for every selected workload module")
	initCmd.Flags().StringArrayVar(&initModuleStorageProfiles, "module-storage-profile", nil, "Native v2alpha2: module-id=storage-profile for a declared storage dimension")
	initCmd.Flags().StringArrayVar(&initModuleAcceleratorProfiles, "module-accelerator-profile", nil, "Native v2alpha2: module-id=accelerator-profile for a declared accelerator dimension")
	initCmd.Flags().StringArrayVar(&initUseCaseAlternatives, "use-case-alternative", nil, "Native v2alpha2: use-case-id=alternative; include required core workloads")
	initCmd.Flags().StringArrayVar(&initPlatformServices, "platform-service", nil, "Native v2alpha2: service=option from use-cases platform. Reach and VPN require separate activation after apply")
	initCmd.Flags().StringArrayVar(&initUseCaseCapabilities, "use-case-capability", nil, "Native v2alpha2: use-case.capability=option or off (e.g. ai.chat=open-webui); requires --use-case")
	initCmd.Flags().StringArrayVar(&initDataCapacity, "data-capacity", nil, "Native v2alpha2: binding=JSON with explicit initialGiB, growthGiBPerMonth, horizonMonths and reservePercent; repeat per selected data binding")
	initCmd.Flags().StringArrayVar(&initWorkloadSites, "workload-site", nil, "Native v2alpha2: workload=site from the Kit's initial sites; repeatable. Only a Kit with a Cloud site for workloads (Modern Homelab) accepts it")
	initCmd.Flags().StringArrayVar(&initCloudDataConsent, "cloud-data", nil, "Native v2alpha2: workload whose data you consent to keep on its cloud site; repeatable. Required for every data-holding workload placed on a cloud site")
	initCmd.Flags().BoolVar(&initCatalogDefaults, "catalog-defaults", false, "Accept CUE catalog defaults for omitted native alternatives and compute profiles; persist explicit intent")
	initCmd.Flags().StringVar(&initHardwareProfile, "hardware-profile", "", "Device class for nodes[0].hardware.profile (standard, pi, gpu, storage). pi is a constrained homelab device, not Raspberry-only. Not auto-detected from inventory")
	initCmd.Flags().StringVar(&initNotifyNtfyTopic, "notify-ntfy-topic", "", "Declare an ntfy owner notification channel (spec.notifications); interactive init asks when omitted")
	initCmd.Flags().StringVar(&initNotifyNtfyServer, "notify-ntfy-server", "", "ntfy server URL for --notify-ntfy-topic (default https://ntfy.sh)")
	initCmd.Flags().StringVar(&initDomain, "domain", "", "Domain override for the generated stack spec")
	initCmd.Flags().StringVar(&initSignInOrigin, "sign-in-origin", "", "Sign-in origin host (also STACKKIT_SIGN_IN_ORIGIN; this release serves only the derived id.<domain> host and refuses differing values)")
	initCmd.Flags().StringVar(&initAddressZone, "address-zone", "", "Address zone axis (custom-domain, kombify-me, or local-only); inferred from --domain and Kit when omitted")
	initCmd.Flags().BoolVar(&initLocalOnly, "local-only", false, "Explicitly choose local-only mode (lab.home, LAN only, no remote access or kombify Me registration; also STACKKIT_LOCAL_ONLY=1)")
	initCmd.Flags().StringVar(&initBootstrapLevel, "bootstrap-level", "", "Application setup depth persisted as install.bootstrapLevel: clean (Tier-1 safety only), identity (plus declared owner/OIDC setup) or tailored (plus personalization); default tailored")
	initCmd.Flags().StringVar(&initTimezone, "timezone", "", "Host timezone for system.timezone (IANA name such as Europe/Berlin; default UTC)")
	initCmd.Flags().StringVar(&initLocale, "locale", "", "Host locale for system.locale (such as de_DE.UTF-8; default en_US.UTF-8)")
	initCmd.Flags().StringVar(&initExpectedSpecHash, "expected-spec-hash", "", "Native v2 only: exact current CUE-normalized spec hash required for replacement")
	initCmd.Flags().StringVar(&initCandidateSpec, "candidate-spec", "", "Native v2 only: preserve a complete CUE-valid StackSpec from a file or - for stdin; excludes authoring overrides")
	initCmd.Flags().StringVar(&initPlatform, "platform", "", "Native v2 only: explicit workload runtime adapter; otherwise reuse a compatible selected platform or the catalog default")
	initCmd.Flags().StringSliceVar(&initUseCases, "use-case", nil, "Optional kit workloads to enable (e.g. photos,files,vault); v2alpha2 requires explicit alternatives")
	initCmd.Flags().StringSliceVar(&initEnableCapabilities, "enable", nil, "Native v2 only: optional kit capabilities to enable (capabilities.enable, e.g. lan-dns,internal-pki)")
	initCmd.Flags().BoolVar(&initNonInteractive, "non-interactive", false, "Run in non-interactive mode (fail if input is required)")

	initCmd.Flags().StringVar(&initOwnerSource, "owner-source", "", "Owner custody source (native standalone: local, implied by an --owner-* flag or by a terminal that asks for the owner)")
	initCmd.Flags().StringVar(&initOwnerEmail, "owner-email", "", "Desired PocketID owner email for the standalone local owner (needed on first init; implies --owner-source=local on native init)")
	initCmd.Flags().StringVar(&initOwnerUsername, "owner-username", "", "Desired PocketID owner username for --owner-source=local")
	initCmd.Flags().StringVar(&initOwnerDisplayName, "owner-display-name", "", "Desired PocketID owner display name for --owner-source=local")
}

func runInit(cmd *cobra.Command, args []string) error {
	return runArchitectureV2Init(cmd, args, getWorkDir())
}

// initExamples renders the help examples from the public path source, so the
// printed commands are the ones a fresh workspace accepts.
func initExamples() string {
	basement := func(extra string) string {
		command := publicpath.InitCommand(publicpath.InitOptions{Kit: "basement-kit"})
		if extra != "" {
			command += " " + extra
		}
		return command
	}
	cloud := func(domain string, nonInteractive bool) string {
		return publicpath.InitCommand(publicpath.InitOptions{Kit: "cloud-kit", Domain: domain, NonInteractive: nonInteractive})
	}
	explicit := publicpath.InitCommand(publicpath.InitOptions{Kit: "basement-kit"})
	explicit = strings.Replace(explicit, " --catalog-defaults", "", 1)
	return strings.Join([]string{
		"  # Basement Kit for a home server, with the Kit's catalog defaults",
		"  mkdir my-homelab && cd my-homelab",
		"  " + basement(""),
		"",
		"  # Basement Kit with the optional Photos and Files use cases",
		"  " + basement("--use-case photos,files"),
		"",
		"  # Cloud Kit for a public VPS with an allocated kombify.me install zone",
		"  mkdir my-cloud && cd my-cloud",
		"  " + cloud("your-zone.kombify.me", false),
		"",
		"  # Cloud Kit on your own domain, without prompts (for scripts)",
		"  " + cloud("example.com", true),
		"",
		"  # Private AI with its default modules (inference with Ollama, chat with Open WebUI) named explicitly",
		"  " + basement("--use-case ai --use-case-capability ai.inference=ollama --use-case-capability ai.chat=open-webui"),
		"",
		"  # Pick the core alternative and module profile explicitly instead of catalog defaults",
		"  " + explicit + " --use-case-alternative basement-core=standalone-compose --module-compute-profile stackkits-basement-core-lite-runtime=standard",
		"",
		"  # Give an existing StackSpec its local owner (apply refuses a workspace without one)",
		"  " + publicpath.CustodyRepairCommand(""),
	}, "\n")
}
