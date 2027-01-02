package commands

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// automaticOwnerSetupTimeout bounds one application's owner setup; it is the
// `stackkit setup` budget for an owner account.
const automaticOwnerSetupTimeout = 3 * time.Minute

// automaticOwnerSetupLockWait bounds the wait for another writer of this node.
// The first scheduled backup starts right after the first Apply and holds the
// lifecycle lock for minutes; giving up at once would leave an application
// without its owner account.
const (
	automaticOwnerSetupLockWait = 15 * time.Minute
	automaticOwnerSetupLockPoll = 5 * time.Second
)

// Outcomes of the automatic owner setup (Tier 2) of one workload or target.
const (
	automaticSetupSucceeded               = "succeeded"
	automaticSetupFailed                  = "failed"
	automaticSetupBootstrapDegraded       = applicationlifecycle.StatusBootstrapDegraded
	automaticSetupPersonalizationDegraded = "personalization_degraded"
	automaticSetupOwnerStopped            = "skipped-owner-stopped"
	automaticSetupGateUnverified          = "gate-unverified"
	automaticSetupGateIsolated            = "gate-isolated"
	automaticSetupRecoveryRequired        = applicationlifecycle.StatusRecoveryRequired
	automaticSetupSkippedCleanRollout     = applicationlifecycle.StatusSkippedCleanRollout
	automaticSetupAlreadyDone             = "already-set-up"
	automaticSetupOwnerRequired           = "owner-input-required"
)

const cleanRolloutSkipDetail = "bootstrap level clean skipped Tier-2 application setup; application remains private behind Access Gate for its own first-run wizard"

// Catalog alternative.setup.mode values the automatic setup admits. The
// catalog mode is a module capability fact, not the operator's bootstrap
// level: automatic-mode refs (marketplace) stay with their own
// optional contracts and are never newly automated here.
const (
	catalogSetupModeOnDemand = "on-demand"
	catalogSetupModeManual   = "manual"
)

// automaticOwnerSetupOptions configures Tier-2 application setup. There is no
// level override: the applied ResolvedPlan is the single authority.
type automaticOwnerSetupOptions struct {
	WorkloadFilter string
	OnlyDegraded   bool
}

// automaticOwnerSetupOutcome is the secret-free result for one global phase,
// workload, mandatory service gate, or personalization target.
type automaticOwnerSetupOutcome struct {
	Scope          string `json:"scope,omitempty"`
	WorkloadRef    string `json:"workloadRef,omitempty"`
	TargetRef      string `json:"targetRef,omitempty"`
	ActionRef      string `json:"actionRef,omitempty"`
	Category       string `json:"category,omitempty"`
	BootstrapLevel string `json:"bootstrapLevel,omitempty"`
	Status         string `json:"status"`
	Isolated       bool   `json:"isolated,omitempty"`
	ManualRecovery bool   `json:"manualRecovery,omitempty"`
	Detail         string `json:"detail,omitempty"`
	// Personalization is "unavailable" when the applied level asks for
	// personalization and the released module has none.
	Personalization string `json:"personalization,omitempty"`
	// Settings is the receipt of a personalization that reports one.
	Settings []engine.PersonalizedSetting `json:"settings,omitempty"`
}

const lifecycleTiersSchemaVersion = "stackkit.lifecycle-tiers/v1"

// lifecycleTiersReport is the secret-free ADR-0055 two-tier rollout summary
// emitted under `data.lifecycle` by `stackkit apply --json` and, without its
// free text, by every other command whose Apply it follows.
type lifecycleTiersReport struct {
	SchemaVersion        string               `json:"schemaVersion"`
	BootstrapLevel       string               `json:"bootstrapLevel"`
	BootstrapLevelSource string               `json:"bootstrapLevelSource,omitempty"`
	Tier1                lifecycleTier1Report `json:"tier1"`
	Tier2                lifecycleTier2Report `json:"tier2"`
}

type lifecycleTier1Report struct {
	Status string `json:"status"`
}

type lifecycleTier2Report struct {
	Status       string                       `json:"status"`
	Global       []lifecycleTier2GlobalReport `json:"global,omitempty"`
	Applications []lifecycleTier2AppReport    `json:"applications"`
	Personalize  []lifecycleTier2TargetReport `json:"personalization,omitempty"`
}

type lifecycleTier2GlobalReport struct {
	Scope          string `json:"scope"`
	ActionRef      string `json:"actionRef,omitempty"`
	Category       string `json:"category,omitempty"`
	Status         string `json:"status"`
	ManualRecovery bool   `json:"manualRecovery,omitempty"`
	Detail         string `json:"detail,omitempty"`
	RetryAction    string `json:"retryAction,omitempty"`
}

type lifecycleTier2AppReport struct {
	Application string `json:"application"`
	// Personalization names a personalization the level asks for and this
	// release does not have; no step ran for it.
	Personalization string `json:"personalization,omitempty"`
	BootstrapLevel  string `json:"bootstrapLevel,omitempty"`
	Status          string `json:"status"`
	Exposure        string `json:"exposure"`
	Isolated        bool   `json:"isolated,omitempty"`
	ManualRecovery  bool   `json:"manualRecovery,omitempty"`
	Detail          string `json:"detail,omitempty"`
	RetryAction     string `json:"retryAction,omitempty"`
}

type lifecycleTier2TargetReport struct {
	Target         string                       `json:"target"`
	WorkloadRef    string                       `json:"workloadRef,omitempty"`
	BootstrapLevel string                       `json:"bootstrapLevel,omitempty"`
	Status         string                       `json:"status"`
	Detail         string                       `json:"detail,omitempty"`
	RetryAction    string                       `json:"retryAction,omitempty"`
	Settings       []engine.PersonalizedSetting `json:"settings,omitempty"`
}

// withoutDetails is the report a dispatched command returns: names, states and
// the next command. The reasons are the words of an application or the host, so
// they stay on this server, where `stackkit status` shows them.
func (r *lifecycleTiersReport) withoutDetails() *lifecycleTiersReport {
	if r == nil {
		return nil
	}
	report := *r
	report.Tier2.Global = slices.Clone(r.Tier2.Global)
	for index := range report.Tier2.Global {
		report.Tier2.Global[index].Detail = ""
	}
	report.Tier2.Applications = slices.Clone(r.Tier2.Applications)
	for index := range report.Tier2.Applications {
		report.Tier2.Applications[index].Detail = ""
	}
	report.Tier2.Personalize = slices.Clone(r.Tier2.Personalize)
	for index := range report.Tier2.Personalize {
		report.Tier2.Personalize[index].Detail = ""
	}
	return &report
}

func buildLifecycleTiersReportWithAuthority(workspace string, outcomes []automaticOwnerSetupOutcome, levels *stackspecintent.AppliedBootstrapLevels, preVerified *nativeV2AppliedAuthority) *lifecycleTiersReport {
	report := &lifecycleTiersReport{SchemaVersion: lifecycleTiersSchemaVersion, Tier1: lifecycleTier1Report{Status: "passed"}}
	if levels == nil && preVerified != nil {
		if plan, err := resolvedplan.DecodeCanonicalPlan(preVerified.Plan.Canonical()); err == nil {
			if decoded, err := stackspecintent.BootstrapLevelsFromResolvedPlan(plan); err == nil {
				levels = &decoded
			}
		}
	}
	if levels != nil {
		report.BootstrapLevel = string(levels.Install.Level)
		report.BootstrapLevelSource = string(levels.Install.Source)
	} else {
		report.BootstrapLevel = "unresolved"
	}
	apps := make([]lifecycleTier2AppReport, 0, len(outcomes))
	var globals []lifecycleTier2GlobalReport
	var personalizations []lifecycleTier2TargetReport
	anyDegraded, anyPersonalizationDegraded, anyRecoveryRequired, allSkipped := false, false, false, true
	for _, outcome := range outcomes {
		workload := strings.TrimSpace(outcome.WorkloadRef)
		target := strings.TrimSpace(outcome.TargetRef)
		isGlobal := strings.EqualFold(strings.TrimSpace(outcome.Scope), "global") || (workload == "" && target == "")
		if isGlobal {
			scope := strings.TrimSpace(outcome.Scope)
			if scope == "" || strings.EqualFold(scope, "global") {
				scope = "tier2.owner-setup"
				if outcome.Category == applyledger.PostApplyCategoryPersonalization {
					scope = "tier2.personalization"
				} else if outcome.Category == applyledger.PostApplyCategoryMandatoryGate {
					scope = "tier1.mandatory-gate"
				}
			}
			global := lifecycleTier2GlobalReport{
				Scope:          scope,
				ActionRef:      strings.TrimSpace(outcome.ActionRef),
				Category:       strings.TrimSpace(outcome.Category),
				Detail:         strings.TrimSpace(outcome.Detail),
				ManualRecovery: outcome.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired,
			}
			switch {
			case global.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired:
				allSkipped = false
				global.Status = automaticSetupRecoveryRequired
				global.ManualRecovery = true
				global.RetryAction = "inspect manual recovery state before retrying setup"
				anyRecoveryRequired = true
			case outcome.Status == "passed" || outcome.Status == automaticSetupSucceeded || outcome.Status == automaticSetupAlreadyDone:
				global.Status = "passed"
			case outcome.Status == automaticSetupPersonalizationDegraded:
				allSkipped = false
				global.Status = automaticSetupPersonalizationDegraded
				global.RetryAction = "stackkit retry-appsetup"
				anyPersonalizationDegraded = true
			default:
				allSkipped = false
				global.Status = automaticSetupBootstrapDegraded
				global.RetryAction = "stackkit retry-appsetup"
				anyDegraded = true
			}
			globals = append(globals, global)
			continue
		}

		if outcome.Category == applyledger.PostApplyCategoryPersonalization || (workload == "" && target != "") {
			targetID := target
			if targetID == "" {
				targetID = workload
			}
			entry := lifecycleTier2TargetReport{
				Target:         targetID,
				WorkloadRef:    workload,
				BootstrapLevel: outcome.BootstrapLevel,
				Detail:         strings.TrimSpace(outcome.Detail),
				Settings:       outcome.Settings,
			}
			if outcome.Status != automaticSetupSkippedCleanRollout {
				allSkipped = false
			}
			switch outcome.Status {
			case automaticSetupSucceeded, automaticSetupAlreadyDone:
				entry.Status = "passed"
			case automaticSetupSkippedCleanRollout:
				entry.Status = "skipped"
			case automaticSetupRecoveryRequired:
				entry.Status = automaticSetupRecoveryRequired
				entry.RetryAction = "inspect manual recovery state before retrying personalization"
				anyRecoveryRequired = true
			default:
				entry.Status = automaticSetupPersonalizationDegraded
				entry.RetryAction = strings.TrimSpace("stackkit retry-appsetup " + workload)
				anyPersonalizationDegraded = true
			}
			personalizations = append(personalizations, entry)
			continue
		}

		app := lifecycleTier2AppReport{
			Application:     workload,
			BootstrapLevel:  outcome.BootstrapLevel,
			Exposure:        "access-gate",
			Personalization: outcome.Personalization,
			Detail:          strings.TrimSpace(outcome.Detail),
		}
		ownerSetup := "stackkit setup " + workload + " --owner-approve"
		if outcome.Status != automaticSetupSkippedCleanRollout {
			allSkipped = false
		}
		switch {
		case outcome.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired:
			app.Status = automaticSetupRecoveryRequired
			app.ManualRecovery = true
			app.RetryAction = "inspect remote state for " + workload + ", then run stackkit setup " + workload + " --owner-approve --confirm-manual-recovery"
			anyRecoveryRequired = true
		case outcome.Isolated || outcome.Status == automaticSetupGateIsolated:
			app.Status = automaticSetupGateIsolated
			app.Exposure = "isolated"
			app.Isolated = true
			app.RetryAction = "resolve the safety gate, then run stackkit service start " + workload + " --owner-approve and stackkit retry-appsetup " + workload
			anyDegraded = true
		case outcome.Status == automaticSetupSucceeded || outcome.Status == automaticSetupAlreadyDone:
			app.Status = "passed"
		case outcome.Status == automaticSetupOwnerStopped:
			app.Status = automaticSetupOwnerStopped
			app.RetryAction = "start " + workload + " before retrying setup"
		case outcome.Status == automaticSetupSkippedCleanRollout:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup + " (or raise its bootstrapLevel in the StackSpec, then generate and apply)"
		case outcome.Status == automaticSetupOwnerRequired:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup
		case outcome.Status == automaticSetupPersonalizationDegraded:
			app.Status = automaticSetupPersonalizationDegraded
			app.RetryAction = "stackkit retry-appsetup " + workload
			anyPersonalizationDegraded = true
		case outcome.Status == automaticSetupGateUnverified:
			app.Status = automaticSetupGateUnverified
			app.RetryAction = "verify the service safety gate and isolation before continuing setup"
			anyDegraded = true
		case outcome.Status == automaticSetupBootstrapDegraded || outcome.Status == automaticSetupFailed:
			app.Status = automaticSetupBootstrapDegraded
			app.RetryAction = "stackkit retry-appsetup " + workload
			anyDegraded = true
		default:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup
		}
		apps = append(apps, app)
	}
	tier2Status := "passed"
	switch {
	case anyRecoveryRequired:
		tier2Status = automaticSetupRecoveryRequired
	case anyDegraded:
		tier2Status = automaticSetupBootstrapDegraded
	case anyPersonalizationDegraded:
		tier2Status = automaticSetupPersonalizationDegraded
	case (len(apps) > 0 || len(personalizations) > 0) && allSkipped:
		tier2Status = automaticSetupSkippedCleanRollout
	case len(apps) == 0 && len(personalizations) == 0 && report.BootstrapLevel == string(stackspecintent.BootstrapLevelClean):
		tier2Status = automaticSetupSkippedCleanRollout
	}
	// A module without a Tier 2a action has no execution outcome. The
	// applied plan still records the requested depth. Report its missing
	// adapter here without creating a fake action or a retry in the ledger.
	if preVerified != nil {
		if plan, err := resolvedplan.DecodeCanonicalPlan(preVerified.Plan.Canonical()); err == nil {
			if graph, err := resolvedplan.SetupGraphFromPlan(plan, engine.SetupDeclarationForModule); err == nil {
				for _, node := range graph.Workloads {
					if node.Personalization != resolvedplan.SetupPersonalizationUnavailable {
						continue
					}
					index := slices.IndexFunc(apps, func(a lifecycleTier2AppReport) bool { return a.Application == node.WorkloadRef })
					if index >= 0 {
						apps[index].Personalization = node.Personalization
					} else if len(node.ActionRefs) == 0 {
						apps = append(apps, lifecycleTier2AppReport{Application: node.WorkloadRef, BootstrapLevel: node.BootstrapLevel,
							Status: "not-applicable", Personalization: node.Personalization})
					}
				}
			}
		}
	}
	report.Tier2 = lifecycleTier2Report{
		Status:       tier2Status,
		Global:       globals,
		Applications: apps,
		Personalize:  personalizations,
	}
	return report
}

// applyPostApplyOutcomesToLedger merges global and per-target Tier-2 outcomes
// into an apply ledger so global start failures without a workload ID, isolated
// gate failures, personalization degradations, and manual-recovery states are
// preserved in outcomes.json and never reported as passed.
func applyPostApplyOutcomesToLedger(ledger applyledger.Ledger, outcomes []automaticOwnerSetupOutcome) applyledger.Ledger {
	return applyledger.WithPostApplyOutcomes(ledger, mapPostApplyOutcomes(outcomes))
}

func mapPostApplyOutcomes(outcomes []automaticOwnerSetupOutcome) []applyledger.PostApplyOutcome {
	mapped := make([]applyledger.PostApplyOutcome, 0, len(outcomes))
	for _, outcome := range outcomes {
		category := strings.TrimSpace(outcome.Category)
		if category == "" {
			category = applyledger.PostApplyCategoryOwnerSetup
		}
		retryAction := ""
		if !outcome.ManualRecovery && !outcome.Isolated {
			retryAction = "stackkit retry-appsetup"
			if workload := strings.TrimSpace(outcome.WorkloadRef); workload != "" {
				retryAction += " " + workload
			}
		}
		mapped = append(mapped, applyledger.PostApplyOutcome{
			Scope:          outcome.Scope,
			WorkloadRef:    outcome.WorkloadRef,
			TargetRef:      outcome.TargetRef,
			ActionRef:      outcome.ActionRef,
			Category:       category,
			Status:         outcome.Status,
			Detail:         outcome.Detail,
			Isolated:       outcome.Isolated,
			ManualRecovery: outcome.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired,
			RetryAction:    retryAction,
		})
	}
	return mapped
}

// outcomesFromPersonalization maps Tier-2b engine.PersonalizationRunner
// outcomes onto automaticOwnerSetupOutcome while keeping optional
// personalization distinct from mandatory Core rollout.
func outcomesFromPersonalization(level stackspecintent.BootstrapLevel, results []engine.PersonalizationOutcome) []automaticOwnerSetupOutcome {
	outcomes := make([]automaticOwnerSetupOutcome, 0, len(results))
	for _, item := range results {
		outcome := automaticOwnerSetupOutcome{
			Scope:          "target",
			TargetRef:      item.AdapterID,
			ActionRef:      item.AdapterID,
			Category:       applyledger.PostApplyCategoryPersonalization,
			BootstrapLevel: string(level),
			Detail:         item.Error,
			Settings:       item.Settings,
		}
		switch item.Status {
		case engine.PersonalizationApplied, engine.PersonalizationCleanedUp:
			outcome.Status = automaticSetupSucceeded
		case engine.PersonalizationSkipped:
			outcome.Status = automaticSetupSkippedCleanRollout
		default:
			outcome.Status = automaticSetupPersonalizationDegraded
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

// automaticOwnerSetup realizes Tier-2 optional application personalization
// (owner account / OIDC bootstrap) after mandatory Tier-1 Core rollout and
// safety initialization have converged.
//
// Each workload runs at the bootstrap level the applied ResolvedPlan resolved
// for it (bare clamp, then workload override, then install.bootstrapLevel).
// A clean workload is skipped (`skipped-clean-rollout`) and stays private
// behind Access Gate for its own first-run wizard.
//
// At identity or tailored, Tier-2a runs after Tier 1 is healthy with every
// existing trigger and approval prerequisite of its action. Any failure records
// `bootstrap_degraded` in applicationlifecycle without ever failing
// Core/OpenTofu apply, keeping the application private behind Access Gate until
// retried via `stackkit retry-appsetup [workload]` or `stackkit setup
// <workload> --owner-approve`.
type automaticOwnerSetup struct {
	authority      nativeV2AppliedAuthority
	workspace      string
	owner          localevidence.OwnerProjection
	contracts      []applicationlifecycle.Contract
	plan           resolvedplan.ResolvedPlan
	supports       map[string]appsetup.NativeActionSupport
	levels         stackspecintent.AppliedBootstrapLevels
	workloadFilter string
	onlyDegraded   bool
	recordedRetry  map[string]bool
	execute        func(ctx context.Context, workload string, options nativeSetupOptions) error
	// keepFilesSignIn gives the Access Gate the kept owner account of a Files
	// that an earlier version already set up.
	keepFilesSignIn func(credentialsFile string) error
	// keepVaultSignIn checks the owner's account and sign-in link in a vault
	// that is already set up: a restored backup or a failed release can leave a
	// link single sign-on refuses.
	keepVaultSignIn func(ctx context.Context) error
	// keepGitSignIn adds the home sign-in to a running Git application and joins
	// the owner's account.
	keepGitSignIn func(ctx context.Context, workload, action string) error
	// checkMandatoryGate verifies mandatory per-service safety gates before
	// optional Tier-2 setup runs. A failed gate isolates only that service.
	checkMandatoryGate func(ctx context.Context, contract applicationlifecycle.Contract) (bool, error)
	// personalize runs optional Tier-2b personalization adapters after Tier-2a
	// setup without ever failing healthy Core.
	personalize func(ctx context.Context, level stackspecintent.BootstrapLevel) []engine.PersonalizationOutcome
	// tailor sets one application up for the household through its own API,
	// as its module declares.
	tailor     func(ctx context.Context, workload string) applicationTailoringResult
	modernPlan bool
}

func runAutomaticOwnerSetupWithAuthority(ctx context.Context, workspace string, opts automaticOwnerSetupOptions, preVerified *nativeV2AppliedAuthority) ([]automaticOwnerSetupOutcome, *stackspecintent.AppliedBootstrapLevels) {
	if strings.TrimSpace(lifecycleJoinOperation) != "" || isModernCloudMember(workspace) {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		setup *automaticOwnerSetup
		err   error
	)
	if preVerified != nil {
		setup, err = newAutomaticOwnerSetupFromAuthority(ctx, workspace, *preVerified)
	} else {
		setup, err = newAutomaticOwnerSetup(ctx, workspace)
	}
	if err != nil {
		rolloutFailure("owner-setup", fmt.Errorf("application owner setup could not start: %w", err))
		outcomes := []automaticOwnerSetupOutcome{{
			Scope:    "global",
			Category: applyledger.PostApplyCategoryOwnerSetup,
			Status:   automaticSetupBootstrapDegraded,
			Detail:   err.Error(),
		}}
		return outcomes, nil
	}
	return runAutomaticOwnerSetupInstance(ctx, setup, opts), &setup.levels
}

func runAutomaticOwnerSetupInstance(ctx context.Context, setup *automaticOwnerSetup, opts automaticOwnerSetupOptions) []automaticOwnerSetupOutcome {
	setup.workloadFilter = strings.TrimSpace(opts.WorkloadFilter)
	setup.onlyDegraded = opts.OnlyDegraded
	if !setup.declared() && setup.personalize == nil {
		return nil
	}

	rolloutEvent("owner-setup", "started", "setting up application owners", map[string]string{
		"bootstrapLevel":       string(setup.levels.Install.Level),
		"bootstrapLevelSource": string(setup.levels.Install.Source),
	})
	outcomes := setup.run(ctx)
	degraded, skipped, manualRecovery := 0, 0, 0
	for _, outcome := range outcomes {
		targetLabel := outcome.WorkloadRef
		if targetLabel == "" {
			targetLabel = outcome.TargetRef
		}
		if targetLabel == "" {
			targetLabel = "global"
		}
		attributes := map[string]string{
			"workloadRef":    outcome.WorkloadRef,
			"targetRef":      outcome.TargetRef,
			"actionRef":      outcome.ActionRef,
			"outcome":        outcome.Status,
			"bootstrapLevel": outcome.BootstrapLevel,
		}
		status := "succeeded"
		switch {
		case outcome.Status == automaticSetupOwnerStopped:
			status = "skipped"
		case outcome.Status == automaticSetupSkippedCleanRollout:
			status = "skipped"
			skipped++
		case outcome.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired:
			status = "degraded"
			attributes["state"] = automaticSetupRecoveryRequired
			manualRecovery++
			printWarning(
				"%s Tier-2 app setup requires manual recovery (%s): %s; refusing automatic retry to avoid duplicating accounts or grants",
				targetLabel, automaticSetupRecoveryRequired, outcome.Detail,
			)
		case outcome.Isolated || outcome.Status == automaticSetupGateIsolated:
			status = "degraded"
			attributes["state"] = automaticSetupGateIsolated
			degraded++
			printWarning(
				"%s failed a mandatory safety gate and has been isolated (%s): %s; Core and other services remain healthy",
				targetLabel, automaticSetupGateIsolated, outcome.Detail,
			)
		case outcome.Status == automaticSetupGateUnverified:
			status = "degraded"
			attributes["state"] = automaticSetupGateUnverified
			degraded++
			printWarning("%s safety gate failed and isolation could not be verified: %s", targetLabel, outcome.Detail)
		case outcome.Status == automaticSetupPersonalizationDegraded:
			status = "degraded"
			attributes["state"] = automaticSetupPersonalizationDegraded
			degraded++
			printWarning(
				"%s optional personalization degraded (%s): %s; Core remains healthy",
				targetLabel, automaticSetupPersonalizationDegraded, outcome.Detail,
			)
		case outcome.Status == automaticSetupBootstrapDegraded || outcome.Status == automaticSetupFailed:
			status = "degraded"
			attributes["state"] = automaticSetupBootstrapDegraded
			degraded++
			printWarning(
				"%s Tier-2 app setup degraded (%s): %s; application remains private behind Access Gate. Retry with `stackkit retry-appsetup %s` or `stackkit setup %s --owner-approve`, or complete its first-run wizard behind Access Gate",
				targetLabel, automaticSetupBootstrapDegraded, outcome.Detail, targetLabel, targetLabel,
			)
		}
		if set := describeTailoring(outcome.Settings, engine.PersonalizedSet); set != "" {
			printInfo("%s is set up for this household: %s", targetLabel, set)
		}
		rolloutEvent("owner-setup.workload", status, targetLabel+" "+outcome.Status, attributes)
	}
	if skipped > 0 {
		printInfo(
			"Bootstrap level clean: Tier-1 core safety init completed; skipped Tier-2 application setup for %d app(s). They remain private behind Access Gate for their own first-run wizards (or run `stackkit setup <workload> --owner-approve`).",
			skipped,
		)
	}
	if manualRecovery > 0 {
		rolloutEvent("owner-setup", "degraded", fmt.Sprintf("%d application Tier-2 setups require manual recovery; Core/Tier-1 remains healthy", manualRecovery), map[string]string{
			"state":               automaticSetupRecoveryRequired,
			"manualRecoveryCount": strconv.Itoa(manualRecovery),
		})
	} else if degraded > 0 {
		rolloutEvent("owner-setup", "degraded", fmt.Sprintf("%d application Tier-2 setups degraded; Core/Tier-1 remains healthy", degraded), map[string]string{
			"state":         automaticSetupBootstrapDegraded,
			"degradedCount": strconv.Itoa(degraded),
		})
	} else {
		rolloutEvent("owner-setup", "succeeded", "application owners set up", map[string]string{
			"bootstrapLevel": string(setup.levels.Install.Level),
		})
	}
	return outcomes
}

// newAutomaticOwnerSetup reads the APPLIED Plan (signed Apply receipt
// required) and owner custody. The bootstrap levels come only from that exact
// plan; a plan compiled before the bootstrap-level cutover fails closed. Each
// setup it runs re-admits the same applied plan under the lifecycle execution
// lock through executeNativeSetup.
func newAutomaticOwnerSetup(ctx context.Context, workspace string) (*automaticOwnerSetup, error) {
	authority, err := inspectNativeV2OwnerSetupAuthority(ctx, workspace, specFile)
	if err != nil {
		return nil, err
	}
	return newAutomaticOwnerSetupFromAuthority(ctx, workspace, authority)
}

func newAutomaticOwnerSetupFromAuthority(ctx context.Context, workspace string, authority nativeV2AppliedAuthority) (*automaticOwnerSetup, error) {
	plan, err := resolvedplan.DecodeCanonicalPlan(authority.Plan.Canonical())
	if err != nil {
		return nil, err
	}
	levels, err := stackspecintent.BootstrapLevelsFromResolvedPlan(plan)
	if err != nil {
		return nil, err
	}
	appliedBinding := authority.Plan.Binding()
	appliedAuthority := authority
	allContracts, err := applicationlifecycle.ContractsFromResolvedPlan(plan)
	if err != nil {
		return nil, err
	}
	requirements := authority.Plan.ApplyRequirements()
	contracts := make([]applicationlifecycle.Contract, 0, len(allContracts))
	for _, contract := range allContracts {
		if workloadPlacedOnBinding(requirements, contract.WorkloadRef, authority.Owner.Binding) {
			contracts = append(contracts, contract)
		}
	}
	supports := make(map[string]appsetup.NativeActionSupport, len(contracts))
	for _, contract := range contracts {
		if adapter, ok := nativeApplicationSetupAdapterForWorkload(requirements, contract.WorkloadRef); ok {
			supports[contract.WorkloadRef] = adapter
		}
	}
	lockWait := automaticOwnerSetupLockWait // of all applications together
	return &automaticOwnerSetup{
		authority: authority, workspace: authority.WorkspaceRoot, owner: authority.Owner.PocketID, contracts: contracts, plan: plan,
		supports: supports, levels: levels, modernPlan: architectureV2ModernPlan(authority.Plan),
		checkMandatoryGate: func(ctx context.Context, contract applicationlifecycle.Contract) (bool, error) {
			return checkAppliedWorkloadGate(ctx, authority, contract.WorkloadRef, &lockWait)
		},
		personalize: func(ctx context.Context, _ stackspecintent.BootstrapLevel) []engine.PersonalizationOutcome {
			var outcomes []engine.PersonalizationOutcome
			err := waitForNodeWriter(ctx, "personalization", &lockWait, func() error {
				return withLifecycleMutation(workspace, "setup", func() error {
					return withArchitectureV2OutputLock(workspace, authority.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
						ctx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
						defer cancel()
						if err := verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, authority, nativeV2InspectionOptions{requireApply: true, ownerSetup: true}); err != nil {
							return err
						}
						outcomes = applyTailoredPersonalization(ctx, plan, authority, levels, engine.PersonalizationPaths{})
						return nil
					})
				})
			})
			if err != nil {
				outcomes = append(outcomes, engine.PersonalizationOutcome{AdapterID: "tailored", Status: engine.PersonalizationFailed, Error: err.Error()})
			}
			return outcomes
		},
		tailor: func(ctx context.Context, workload string) applicationTailoringResult {
			var result applicationTailoringResult
			_ = waitForNodeWriter(ctx, workload, &lockWait, func() error {
				ctx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
				defer cancel()
				var err error
				result, err = tailorApplication(ctx, applicationTailoringRun{authority: authority, plan: plan, workload: workload})
				return err
			})
			return result
		},
		execute: func(ctx context.Context, workload string, options nativeSetupOptions) error {
			options.automaticPlanBinding = &appliedBinding
			options.verifiedAuthority = &appliedAuthority
			return waitForNodeWriter(ctx, workload, &lockWait, func() error {
				ctx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
				defer cancel()
				_, err := executeNativeSetup(ctx, workspace, workload, options)
				return err
			})
		},
		keepFilesSignIn: func(credentialsFile string) error {
			credentials, err := readFilesOwnerCredentials(authority.WorkspaceRoot, credentialsFile)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			deployment, err := nativeAppliedWorkloadDeployment(authority, "files")
			if err != nil {
				return err
			}
			return refreshFilesOwnerSignIn(ctx, authority.WorkspaceRoot, deployment, credentials)
		},
		keepGitSignIn: func(ctx context.Context, workload, action string) error {
			return waitForNodeWriter(ctx, workload, &lockWait, func() error {
				ctx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
				defer cancel()
				return keepGitOwnerSignIn(ctx, authority, workload, action)
			})
		},
		keepVaultSignIn: func(ctx context.Context) error {
			deployment, err := nativeAppliedWorkloadDeployment(authority, "vault")
			if err != nil {
				return err
			}
			adapter, err := nativeApplicationSetupAdapter(deployment)
			if err != nil {
				return err
			}
			return waitForNodeWriter(ctx, "vault", &lockWait, func() error {
				ctx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
				defer cancel()
				check := func(client *http.Client, baseURL string) error {
					_, err := inviteVaultOwner(ctx, client, baseURL, authority.WorkspaceRoot, deployment, deployment.Release,
						vaultOwnerCredentials{Email: authority.Owner.PocketID.Email}, false)
					return err
				}
				return withLifecycleMutation(workspace, "setup", func() error {
					return withArchitectureV2OutputLock(workspace, authority.OutputRoot, func(*confinedfs.Transaction, *confinedfs.OutputLock) error {
						return adapter.WithHTTP(ctx, authority.WorkspaceRoot, deployment, check)
					})
				})
			})
		},
	}, nil
}

// workloadPlacedOnBinding reports whether the verified plan places workload on
// the exact local owner-bound site and node. On a Modern Homelab, Home sets up
// only workloads placed at Home and skips workloads placed on the Cloud node.
func workloadPlacedOnBinding(requirements generationartifact.ApplyRequirements, workload string, binding localevidence.LocalBinding) bool {
	for _, target := range requirements.RuntimeInstances {
		if target.WorkloadRef != workload || target.RuntimeAdapter == nil {
			continue
		}
		if len(target.SiteRefs) == 1 && len(target.NodeRefs) == 1 &&
			target.SiteRefs[0] == binding.SiteRef && target.NodeRefs[0] == binding.NodeRef {
			return true
		}
	}
	return false
}

// waitForNodeWriter repeats one owner setup while another writer of this node,
// such as a running backup, holds the lock the setup needs. Any other error,
// and a writer that outlasts the wait, is returned unchanged. left is what
// remains of the wait; callers that share it wait for that long together.
func waitForNodeWriter(ctx context.Context, workload string, left *time.Duration, setup func() error) error {
	for announced := false; ; announced = true {
		attempt := time.Now()
		err := setup()
		if err == nil || !errors.Is(err, confinedfs.ErrOutputLockBusy) || *left <= 0 {
			return err
		}
		if !announced {
			printInfo("%s waits for the running backup or change on this server", workload)
			rolloutEvent("owner-setup.workload", "started", workload+" waits for the running backup or change on this server", map[string]string{"workloadRef": workload})
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(automaticOwnerSetupLockPoll):
			*left -= time.Since(attempt)
		}
	}
}

// declared reports whether any workload declares a native owner setup or
// optional personalization targets are attached.
func (s *automaticOwnerSetup) declared() bool {
	if s.personalize != nil {
		return true
	}
	for _, contract := range s.contracts {
		if _, _, ok := s.action(contract); ok {
			return true
		}
	}
	return false
}

func (s *automaticOwnerSetup) action(contract applicationlifecycle.Contract) (string, appsetup.NativeActionDescription, bool) {
	setup := architectureV2SetupInput(s.plan, contract, nil)
	if _, staged := contract.Stages["setup"]; !staged || (setup.Policy != catalogSetupModeOnDemand && setup.Policy != catalogSetupModeManual) || len(setup.ActionRefs) != 1 {
		return "", appsetup.NativeActionDescription{}, false
	}
	description, supported := appsetup.DescribeNativeAction(setup.ActionRefs[0], s.supports[contract.WorkloadRef])
	return setup.ActionRefs[0], description, supported
}

func (s *automaticOwnerSetup) run(ctx context.Context) []automaticOwnerSetupOutcome {
	contracts := append([]applicationlifecycle.Contract(nil), s.contracts...)
	store := applicationlifecycle.Store{Workspace: s.workspace}
	var outcomes []automaticOwnerSetupOutcome
	graph, err := resolvedplan.SetupGraphFromPlan(s.plan, engine.SetupDeclarationForModule)
	if err != nil {
		return append(outcomes, automaticOwnerSetupOutcome{
			Scope: "global", Category: applyledger.PostApplyCategoryOwnerSetup, Status: automaticSetupBootstrapDegraded, Detail: err.Error(),
		})
	}
	nodes := make(map[string]resolvedplan.SetupWorkload, len(graph.Workloads))
	for _, node := range graph.Workloads {
		nodes[node.WorkloadRef] = node
	}
	// A prerequisite is set up before the applications that need it.
	sort.Slice(contracts, func(i, j int) bool {
		return slices.Index(graph.Order, contracts[i].WorkloadRef) < slices.Index(graph.Order, contracts[j].WorkloadRef)
	})
	degrade := func(contract applicationlifecycle.Contract, action, detail string) automaticOwnerSetupOutcome {
		recordBootstrapDegradedIfMissing(store, contract, detail)
		return automaticOwnerSetupOutcome{
			Scope:          "target",
			WorkloadRef:    contract.WorkloadRef,
			ActionRef:      action,
			Category:       applyledger.PostApplyCategoryOwnerSetup,
			BootstrapLevel: string(s.levels.ForWorkload(contract.WorkloadRef).Level),
			Status:         automaticSetupBootstrapDegraded,
			Detail:         detail,
		}
	}
	classifySetupErr := func(contract applicationlifecycle.Contract, action string, cause error, detail string) automaticOwnerSetupOutcome {
		if errors.Is(cause, applicationlifecycle.ErrManualRecoveryRequired) {
			return automaticOwnerSetupOutcome{
				Scope:          "target",
				WorkloadRef:    contract.WorkloadRef,
				ActionRef:      action,
				Category:       applyledger.PostApplyCategoryOwnerSetup,
				BootstrapLevel: string(s.levels.ForWorkload(contract.WorkloadRef).Level),
				Status:         automaticSetupRecoveryRequired,
				ManualRecovery: true,
				Detail:         detail,
			}
		}
		return degrade(contract, action, detail)
	}
	for _, contract := range contracts {
		if s.workloadFilter != "" && contract.WorkloadRef != s.workloadFilter {
			continue
		}
		action, description, supported := s.action(contract)
		if !supported {
			continue
		}
		needsRetry, prior, retryErr := store.NeedsAppSetupRetry(contract)
		if retryErr != nil {
			outcomes = append(outcomes, degrade(contract, action, retryErr.Error()))
			continue
		}
		if prior.Status == applicationlifecycle.StatusRecoveryRequired {
			outcomes = append(outcomes, classifySetupErr(contract, action, applicationlifecycle.ErrManualRecoveryRequired, prior.LastError))
			continue
		}
		if s.onlyDegraded && !needsRetry && !s.recordedRetry[contract.WorkloadRef] {
			continue
		}
		level := s.levels.ForWorkload(contract.WorkloadRef).Level
		outcome := automaticOwnerSetupOutcome{
			Scope:          "target",
			WorkloadRef:    contract.WorkloadRef,
			ActionRef:      action,
			Category:       applyledger.PostApplyCategoryOwnerSetup,
			BootstrapLevel: string(level),
		}
		if s.checkMandatoryGate != nil {
			if isolated, gateErr := s.checkMandatoryGate(ctx, contract); gateErr != nil {
				if errors.Is(gateErr, errBootstrapWorkloadOwnerStopped) {
					outcome.Status, outcome.Detail = automaticSetupOwnerStopped, gateErr.Error()
					outcomes = append(outcomes, outcome)
					continue
				}
				status := automaticSetupGateUnverified
				if isolated {
					status = automaticSetupGateIsolated
				}
				recordBootstrapDegradedIfMissing(store, contract, "mandatory safety gate failed: "+gateErr.Error())
				outcomes = append(outcomes, automaticOwnerSetupOutcome{
					Scope:          "target",
					WorkloadRef:    contract.WorkloadRef,
					ActionRef:      action,
					Category:       applyledger.PostApplyCategoryMandatoryGate,
					BootstrapLevel: string(level),
					Status:         status,
					Isolated:       isolated,
					Detail:         gateErr.Error(),
				})
				continue
			}
		}
		done, previouslySetUp, err := automaticSetupCompletion(store, contract, description.SupportsOnboardingCompletion)
		if err == nil && done && !s.modernPlan && action == "home-assistant-owner-bootstrap" {
			requested, requestErr := requestedHomeAssistantConnector(s.workspace, description.CredentialsFile)
			if requestErr != nil {
				err = requestErr
			} else if requested {
				done = false
			}
		}
		if err != nil {
			outcomes = append(outcomes, degrade(contract, action, err.Error()))
			continue
		} else if done {
			var refreshErr error
			var refreshCalled bool
			switch {
			case action == applicationlifecycle.VaultOwnerInviteActionRef && s.keepVaultSignIn != nil:
				refreshCalled, refreshErr = true, s.keepVaultSignIn(ctx)
			case action == "cloudreve-owner-bootstrap" && s.keepFilesSignIn != nil:
				refreshCalled, refreshErr = true, s.keepFilesSignIn(description.CredentialsFile)
			case gitOwnerSetup(action) && s.keepGitSignIn != nil:
				refreshCalled, refreshErr = true, s.keepGitSignIn(ctx, contract.WorkloadRef, action)
			}
			if refreshCalled {
				outcomes = append(outcomes, signInRefreshOutcome(contract.WorkloadRef, level, refreshErr))
			}
			outcome.Status = automaticSetupAlreadyDone
			outcomes = append(outcomes, outcome)
			continue
		}
		if !automaticSetupRuns(level, action) {
			_, _ = store.RecordSkippedCleanRollout(contract, cleanRolloutSkipDetail, time.Now().UTC())
			outcome.Status = automaticSetupSkippedCleanRollout
			outcome.Detail = cleanRolloutSkipDetail
			outcomes = append(outcomes, outcome)
			continue
		}
		if waiting, err := s.unfinishedPrerequisite(store, nodes[contract.WorkloadRef]); err != nil {
			outcomes = append(outcomes, degrade(contract, action, err.Error()))
			continue
		} else if waiting != "" {
			detail := fmt.Sprintf("%s needs the owner setup of %s, which has not completed; nothing was changed in %s", contract.WorkloadRef, waiting, contract.WorkloadRef)
			outcomes = append(outcomes, degrade(contract, action, detail))
			continue
		}
		if appsetup.CustodiedOwnerLoginAction(action) || action == appsetup.NextcloudEuroOfficeSetupAction {
			// The application already bootstrapped from its sealed workload
			// secret (or pairs two applied workloads using existing custody).
			// Observe/configure through the same setup lifecycle; never
			// generate a replacement password or credential document.
			printInfo("Setting up %s owner...", contract.WorkloadRef)
			rolloutEvent("owner-setup.workload", "started", "setting up "+contract.WorkloadRef+" owner", map[string]string{
				"workloadRef":    contract.WorkloadRef,
				"actionRef":      action,
				"bootstrapLevel": string(level),
			})
			if err := s.execute(ctx, contract.WorkloadRef, nativeSetupOptions{ownerApproved: true, degradeOnFailure: true}); err != nil {
				outcomes = append(outcomes, classifySetupErr(contract, action, err, err.Error()))
			} else {
				outcome.Status = automaticSetupSucceeded
				outcomes = append(outcomes, outcome)
				if gitOwnerSetup(action) && s.keepGitSignIn != nil {
					outcomes = append(outcomes, signInRefreshOutcome(contract.WorkloadRef, level, s.keepGitSignIn(ctx, contract.WorkloadRef, action)))
				}
			}
			continue
		}
		credentials, automatic := automaticOwnerCredentials(action, s.owner)
		if !automatic {
			outcome.Status = automaticSetupOwnerRequired
			outcomes = append(outcomes, outcome)
			continue
		}
		if previouslySetUp && action != applicationlifecycle.VaultOwnerInviteActionRef {
			// A changed contract needs fresh SSO readback, not a replacement owner.
			// The vault invitation holds no password that could be replaced.
			if _, err := os.Lstat(filepath.Join(s.workspace, description.CredentialsFile)); err != nil {
				detail := fmt.Sprintf("restore the existing application owner credentials to %s and retry setup; an established owner password is never regenerated", description.CredentialsFile)
				outcomes = append(outcomes, degrade(contract, action, detail))
				continue
			}
		}
		if err := ensureAutomaticSetupCredentials(s.workspace, description.CredentialsFile, credentials); err != nil {
			outcomes = append(outcomes, degrade(contract, action, err.Error()))
			continue
		}
		printInfo("Setting up %s owner...", contract.WorkloadRef)
		rolloutEvent("owner-setup.workload", "started", "setting up "+contract.WorkloadRef+" owner", map[string]string{
			"workloadRef":    contract.WorkloadRef,
			"actionRef":      action,
			"bootstrapLevel": string(level),
		})
		err = s.execute(ctx, contract.WorkloadRef, nativeSetupOptions{
			credentialsFile:    description.CredentialsFile,
			ownerApproved:      true,
			completeOnboarding: description.SupportsOnboardingCompletion,
			degradeOnFailure:   true,
		})
		if err != nil {
			detail := err.Error()
			if action == "jellyfin-owner-bootstrap" || action == "home-assistant-owner-bootstrap" {
				detail += fmt.Sprintf("; if this application already has an owner, restore that owner’s credentials to %s and retry; setup does not reset existing passwords", description.CredentialsFile)
			}
			outcomes = append(outcomes, classifySetupErr(contract, action, err, detail))
			continue
		}
		outcome.Status = automaticSetupSucceeded
		outcomes = append(outcomes, outcome)
	}
	// Cover gate, retry and degraded outcomes as well as successful actions.
	for i := range outcomes {
		if nodes[outcomes[i].WorkloadRef].Personalization == resolvedplan.SetupPersonalizationUnavailable {
			outcomes[i].Personalization = resolvedplan.SetupPersonalizationUnavailable
		}
	}
	outcomes = append(outcomes, s.tailorAfterOwnerSetup(ctx, outcomes, nodes)...)
	if s.personalize != nil && s.workloadFilter == "" {
		outcomes = append(outcomes, outcomesFromPersonalization(s.levels.Install.Level, s.personalize(ctx, s.levels.Install.Level))...)
	}
	return outcomes
}

func gitOwnerSetup(action string) bool {
	return action == appsetup.GiteaOwnerLoginAction || action == appsetup.ForgejoOwnerLoginAction
}

// signInRefreshOutcome reports the owner's sign-in of an application that is
// set up: a failure there never undoes the setup.
func signInRefreshOutcome(workload string, level stackspecintent.BootstrapLevel, err error) automaticOwnerSetupOutcome {
	refresh := automaticOwnerSetupOutcome{
		Scope: "target", WorkloadRef: workload, TargetRef: workload + "-owner-sign-in",
		ActionRef: "refresh-owner-sign-in", Category: applyledger.PostApplyCategoryPersonalization,
		BootstrapLevel: string(level), Status: automaticSetupSucceeded,
	}
	if err != nil {
		refresh.Status, refresh.Detail = automaticSetupPersonalizationDegraded, err.Error()
	}
	return refresh
}

// unfinishedPrerequisite names a workload whose recorded setup does not yet
// cover what node needs. It reads the lifecycle records, so an interrupted or
// filtered run judges the same facts as a complete one; an owner setup finished
// under an earlier plan still counts, because the account stays.
func (s *automaticOwnerSetup) unfinishedPrerequisite(store applicationlifecycle.Store, node resolvedplan.SetupWorkload) (string, error) {
	for _, requirement := range node.Requires {
		if requirement.MinFunctionalLevel == string(stackspecintent.BootstrapLevelClean) {
			continue
		}
		found := false
		for _, contract := range s.contracts {
			if contract.WorkloadRef != requirement.WorkloadRef {
				continue
			}
			found = true
			needsRetry, latest, err := store.NeedsAppSetupRetry(contract)
			if err != nil {
				return "", err
			}
			if latest.Status == applicationlifecycle.StatusRecoveryRequired {
				return requirement.WorkloadRef, nil
			}
			_, description, _ := s.action(contract)
			current, previous, err := automaticSetupCompletion(store, contract, description.SupportsOnboardingCompletion)
			if err != nil {
				return "", err
			}
			if !current && (!previous || needsRetry) {
				return requirement.WorkloadRef, nil
			}
		}
		if !found {
			return requirement.WorkloadRef, nil
		}
	}
	return "", nil
}

// automaticSetupRuns reports whether automatic setup runs the action at this
// level. Vaultwarden keeps sign-ups closed, so only the owner's invitation opens
// its own first-run page: it runs at every level.
func automaticSetupRuns(level stackspecintent.BootstrapLevel, action string) bool {
	return resolvedplan.SetupActionRuns(string(level), action)
}

func recordBootstrapDegradedIfMissing(store applicationlifecycle.Store, contract applicationlifecycle.Contract, detail string) {
	if needsRetry, op, err := store.NeedsAppSetupRetry(contract); err == nil && needsRetry && op.Status == applicationlifecycle.StatusBootstrapDegraded {
		return
	}
	_, _ = store.RecordBootstrapDegraded(contract, detail, time.Now().UTC())
}

// Historical setup cannot prove a new Plan's identity/plugin configuration.
// When requireOnboardingComplete is true, a manual setup that verified owner
// credentials while leaving app onboarding open does not satisfy automatic
// Tier-2 completion (including post-onboarding SSO configuration). A vault whose
// signed result still calls the owner's address unconfirmed is set up again, so
// that the result states what is true now.
func automaticSetupCompletion(store applicationlifecycle.Store, contract applicationlifecycle.Contract, requireOnboardingComplete bool) (current, previous bool, err error) {
	state, err := store.Load(contract)
	if err != nil {
		return false, false, err
	}
	authority := applicationlifecycle.Authority{PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash, LifecycleVersion: contract.Version, PackageRef: contract.PackageRef}
	for _, operation := range state.Operations {
		if operation.DataDeleted {
			current, previous = false, false
		}
		if operation.Stage != "setup" {
			continue
		}
		// A later failed/pending setup invalidates an earlier successful
		// observation; its next retry must not be skipped.
		succeeded := operation.Status == applicationlifecycle.StatusSucceeded
		current = succeeded && operation.Authority == authority
		if current && (requireOnboardingComplete || contract.WorkloadRef == "vault") {
			receipt, ok, readErr := store.ReadSetupOperationResult(contract, operation)
			if readErr != nil {
				return false, previous || succeeded, readErr
			}
			if ok && (requireOnboardingComplete && !receipt.OnboardingComplete ||
				receipt.EmailVerification == applicationlifecycle.OwnerEmailVerificationPending) {
				current = false
			}
		}
		previous = previous || succeeded
	}
	return current, previous, nil
}

// automaticOwnerCredentials derives the closed credential document of one
// owner setup action from the owner custody identity. Only owner-account
// actions qualify; the others need decisions only the owner can make.
func automaticOwnerCredentials(action string, owner localevidence.OwnerProjection) (func() (map[string]any, error), bool) {
	email, username, displayName := strings.TrimSpace(owner.Email), strings.TrimSpace(owner.Username), strings.TrimSpace(owner.DisplayName)
	if displayName == "" {
		displayName = username
	}
	withPassword := func(values map[string]any) func() (map[string]any, error) {
		return func() (map[string]any, error) {
			password, err := automaticOwnerPassword()
			if err != nil {
				return nil, err
			}
			values["password"] = password
			return values, nil
		}
	}
	switch action {
	case "cloudreve-owner-bootstrap":
		// The owner approved the Plan that selects Files, which authorizes
		// its first owner registration.
		return withPassword(map[string]any{"email": email, "allowFirstOwnerRegistration": true}), email != ""
	case "immich-owner-bootstrap":
		return withPassword(map[string]any{"email": email, "displayName": displayName}), email != "" && displayName != ""
	case "jellyfin-owner-bootstrap", appsetup.NavidromeOwnerBootstrapAction, appsetup.AudiobookshelfOwnerBootstrapAction:
		return withPassword(map[string]any{"username": username}), username != ""
	case "home-assistant-owner-bootstrap":
		return withPassword(map[string]any{"username": username, "displayName": displayName, "language": "en"}), username != "" && displayName != ""
	case applicationlifecycle.VaultOwnerInviteActionRef:
		// The invitation of the owner's own address needs no mail delivery: the
		// owner opens the account with it in the Web Vault. Single sign-on needs
		// none either: Apply confirms the bound owner's address in Pocket ID.
		return func() (map[string]any, error) { return map[string]any{"email": email}, nil }, email != ""
	case immichAddOnAPIKeyAction:
		// Reuses the Immich owner credentials of the photos owner setup, which
		// runs first; without them the key cannot be issued.
		return func() (map[string]any, error) {
			return nil, errors.New("the photos owner setup has not stored the Immich owner credentials yet")
		}, true
	default:
		return nil, false
	}
}

func automaticOwnerPassword() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate the application owner password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// ensureAutomaticSetupCredentials keeps an existing private credentials file
// (placed by the owner or orchestrator, or by an earlier automatic setup)
// and otherwise writes the derived one owner-only.
func ensureAutomaticSetupCredentials(workspace, relative string, derive func() (map[string]any, error)) error {
	if !filepath.IsLocal(relative) {
		return errors.New("setup credential file must be workspace-relative")
	}
	target := filepath.Join(workspace, relative)
	if info, err := os.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("setup credential file is not a regular file")
		}
		return backupcustody.RequirePrivatePath(target, false)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	values, err := derive()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return err
	}
	defer clear(encoded)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("create the private setup directory: %w", err)
	}
	root, err := confinedfs.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// Validate the plain confined parent before restricting its ACL, and secure
	// it before any secret or atomic staging file is persisted. Unix modes
	// alone do not create an owner-only DACL on Windows.
	if err := backupcustody.ProtectPrivatePath(filepath.Dir(target), true); err != nil {
		return fmt.Errorf("protect the private setup directory: %w", err)
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(filepath.Base(target), encoded)
	if err != nil {
		return fmt.Errorf("write the private setup credentials: %w", err)
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("private setup credentials were not durably installed")
	}
	return backupcustody.ProtectPrivatePath(target, false)
}
