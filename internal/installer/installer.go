package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/pkg/models"
)

// Options configures one Go `stackkit install` execution replacing the legacy
// shell installers (base-install.sh, cloud-install.sh, install-host-bootstrap.sh)
// per Blueprint v5.1 §6.2 & ADR-0044 (zero local docker build).
type Options struct {
	Kit              string   `json:"kit"`         // basement-kit | cloud-kit | modern-homelab
	AddressZone      string   `json:"addressZone"` // custom-domain | kombify-me | local-only
	LocalOnly        bool     `json:"localOnly,omitempty"`
	Domain           string   `json:"domain,omitempty"` // e.g. example.com, demo.kombify.me, lab.home
	BootstrapLevel   string   `json:"bootstrapLevel"`   // clean | identity | tailored; empty = system default tailored
	Timezone         string   `json:"timezone,omitempty"`
	Locale           string   `json:"locale,omitempty"`
	UseCases         []string `json:"useCases,omitempty"`
	WorkspaceDir     string   `json:"workspaceDir"`
	OwnerEmail       string   `json:"ownerEmail,omitempty"`
	Language         string   `json:"language"`
	CLIOnly          bool     `json:"cliOnly"`
	PrepareHost      bool     `json:"prepareHost"`
	InstallSystemd   bool     `json:"installSystemd"`
	NonInteractive   bool     `json:"nonInteractive"`
	PlanOnly         bool     `json:"planOnly"`
	AllowInteractive bool     `json:"allowInteractiveSudo"`
}

// Step describes one deterministic host or workspace step in the install plan.
type Step struct {
	ID           string   `json:"id"`
	Summary      string   `json:"summary"`
	RequiresRoot bool     `json:"requiresRoot"`
	Command      []string `json:"command,omitempty"`
	Skipped      bool     `json:"skipped,omitempty"`
	SkipReason   string   `json:"skipReason,omitempty"`
}

// Plan is the secret-free, machine-readable installation plan built before any
// host mutation runs.
type Plan struct {
	SchemaVersion    string   `json:"schemaVersion"`
	Kit              string   `json:"kit"`
	AddressZone      string   `json:"addressZone"`
	Domain           string   `json:"domain"`
	BootstrapLevel   string   `json:"bootstrapLevel"`
	BootstrapSource  string   `json:"bootstrapLevelSource"`
	Language         string   `json:"language"`
	WorkspaceDir     string   `json:"workspaceDir"`
	OS               string   `json:"os"`
	Arch             string   `json:"arch"`
	LocalDockerBuild bool     `json:"localDockerBuild"` // ALWAYS false (ADR-0044)
	Steps            []Step   `json:"steps"`
	NextCommands     []string `json:"nextCommands"`
}

// BuildPlan validates the 3-axis onboarding inputs and produces a complete
// zero-local-docker-build installation plan.
func BuildPlan(opts Options) (Plan, error) {
	lang := ResolveLanguage(opts.Language)
	kit := strings.ToLower(strings.TrimSpace(opts.Kit))
	if kit == "" {
		kit = "basement-kit"
	}
	if kit == "base-kit" {
		return Plan{}, errors.New(Msg(lang, "retired_base"))
	}
	switch kit {
	case "basement-kit", "cloud-kit", "modern-homelab":
	default:
		return Plan{}, errors.New(Msg(lang, "invalid_kit", kit))
	}

	zone := strings.ToLower(strings.TrimSpace(opts.AddressZone))
	domain := strings.ToLower(strings.Trim(strings.TrimSpace(opts.Domain), "."))
	if opts.LocalOnly {
		if zone != "" && zone != "local-only" && zone != "local" {
			return Plan{}, fmt.Errorf("--local-only conflicts with --address-zone=%s", zone)
		}
		if domain != "" && domain != "lab.home" {
			return Plan{}, fmt.Errorf("--local-only conflicts with --domain=%s", domain)
		}
		zone = "local-only"
		domain = "lab.home"
	}
	if zone == "" {
		switch {
		case domain == models.DomainHomeLab:
			zone = "local-only"
		case models.IsManagedAddressDomain(domain):
			zone = "kombify-me"
		case domain != "":
			zone = "custom-domain"
		case kit == "cloud-kit":
			zone = "custom-domain"
		default:
			zone = "kombify-me"
		}
	}
	switch zone {
	case "local-only", "local":
		if kit == "cloud-kit" {
			return Plan{}, errors.New("cloud-kit requires a public address zone (custom-domain or kombify-me); local-only is only valid for basement-kit")
		}
		if domain != "" && domain != models.DomainHomeLab {
			return Plan{}, fmt.Errorf("--address-zone=local-only conflicts with --domain=%s (local-only uses %s)", domain, models.DomainHomeLab)
		}
		zone = "local-only"
		domain = models.DomainHomeLab
	case "custom-domain", "custom", "own-domain":
		zone = "custom-domain"
		if domain == "" && !opts.CLIOnly {
			return Plan{}, errors.New("address zone custom-domain requires --domain (e.g. example.com)")
		}
		if models.IsManagedAddressDomain(domain) {
			return Plan{}, fmt.Errorf("custom-domain must not use %s; use --address-zone=kombify-me instead", models.DomainKombifyMe)
		}
	case "kombify-me", models.DomainKombifyMe:
		if domain != "" && !models.IsManagedAddressDomain(domain) {
			return Plan{}, fmt.Errorf("--address-zone=kombify-me conflicts with --domain=%s (expected <base>.%s)", domain, models.DomainKombifyMe)
		}
		zone = "kombify-me"
	default:
		return Plan{}, fmt.Errorf("invalid address zone %q: expected custom-domain, kombify-me, or local-only", zone)
	}

	// install always materializes an explicit level through init: the
	// operator's choice, or the system default tailored.
	level, source := strings.ToLower(strings.TrimSpace(opts.BootstrapLevel)), "explicit_stack_override"
	switch level {
	case "":
		level, source = "tailored", "system_default"
	case "clean", "identity", "tailored":
	default:
		return Plan{}, fmt.Errorf("invalid bootstrap level %q: expected clean, identity or tailored", opts.BootstrapLevel)
	}

	ws := strings.TrimSpace(opts.WorkspaceDir)
	if ws == "" {
		ws = "my-homelab"
	}
	absWS, err := filepath.Abs(ws)
	if err != nil {
		return Plan{}, err
	}

	steps := []Step{
		{
			ID:           "verify-host-runtime",
			Summary:      "Verify Linux container runtime (Docker/Compose) and release-pinned OpenTofu binary (zero local docker build)",
			RequiresRoot: false,
		},
	}
	if opts.PrepareHost {
		steps = append(steps, Step{
			ID:           "prepare-host-packages",
			Summary:      "Ensure host Docker Engine / Compose plugin and runtime prerequisites via interactive sudo",
			RequiresRoot: true,
			Command:      []string{"stackkit", "host", "prepare"},
		})
	}
	if opts.InstallSystemd {
		steps = append(steps, Step{
			ID:           "install-systemd-units",
			Summary:      "Install host-side ADR-0051 stackkit-watchdog.timer and stackkit-host-exec.path units",
			RequiresRoot: true,
		})
	}
	if !opts.CLIOnly {
		initCmd := []string{
			"stackkit", "init", kit,
			"--catalog-defaults",
			"--owner-source=local",
		}
		if zone == "local-only" {
			initCmd = append(initCmd, "--local-only")
		} else if domain != "" {
			initCmd = append(initCmd, "--domain="+domain)
		}
		if strings.TrimSpace(opts.OwnerEmail) != "" {
			initCmd = append(initCmd, "--owner-email="+strings.TrimSpace(opts.OwnerEmail))
		}
		if source == "explicit_stack_override" {
			initCmd = append(initCmd, "--bootstrap-level="+level)
		}
		if timezone := strings.TrimSpace(opts.Timezone); timezone != "" {
			initCmd = append(initCmd, "--timezone="+timezone)
		}
		if locale := strings.TrimSpace(opts.Locale); locale != "" {
			initCmd = append(initCmd, "--locale="+locale)
		}
		if opts.NonInteractive {
			initCmd = append(initCmd, "--non-interactive")
		}
		domainLabel := domain
		if domainLabel == "" {
			domainLabel = "allocated during init"
		}
		steps = append(steps,
			Step{
				ID:      "init-workspace",
				Summary: fmt.Sprintf("Initialize %s workspace (%s, %s, bootstrap level %s)", kit, zone, domainLabel, level),
				Command: initCmd,
			},
			Step{
				ID:      "apply-stack",
				Summary: "Converge Core and selected curated apps via OpenTofu Stage 1",
				Command: []string{"stackkit", "apply"},
			},
		)
	}

	return Plan{
		SchemaVersion:    "stackkit.install-plan/v1",
		Kit:              kit,
		AddressZone:      zone,
		Domain:           domain,
		BootstrapLevel:   level,
		BootstrapSource:  source,
		Language:         lang,
		WorkspaceDir:     absWS,
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		LocalDockerBuild: false,
		Steps:            steps,
		NextCommands: []string{
			fmt.Sprintf("cd %s", absWS),
			"stackkit apply",
			"stackkit status",
		},
	}, nil
}

// RunElevated runs argv directly when already UID 0, or via interactive `sudo`
// when permitted (failing closed in non-interactive mode without root/sudo -n).
func RunElevated(ctx context.Context, argv []string, nonInteractive bool) error {
	if len(argv) == 0 {
		return errors.New("elevated command argv is empty")
	}
	if os.Geteuid() == 0 {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	sudoPath, err := exec.LookPath("sudo")
	if err != nil {
		return errors.New("root privileges required and sudo is not installed")
	}
	sudoArgs := make([]string, 0, len(argv)+2)
	if nonInteractive {
		sudoArgs = append(sudoArgs, "-n")
	}
	sudoArgs = append(sudoArgs, "--")
	sudoArgs = append(sudoArgs, argv...)
	cmd := exec.CommandContext(ctx, sudoPath, sudoArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
