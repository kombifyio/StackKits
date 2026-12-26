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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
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

// Outcomes of the automatic owner setup (Tier 2) of one workload.
const (
	automaticSetupSucceeded           = "succeeded"
	automaticSetupFailed              = "failed"
	automaticSetupBootstrapDegraded   = applicationlifecycle.StatusBootstrapDegraded
	automaticSetupSkippedCleanRollout = applicationlifecycle.StatusSkippedCleanRollout
	automaticSetupAlreadyDone         = "already-set-up"
	automaticSetupOwnerRequired       = "owner-input-required"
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

// automaticOwnerSetupOutcome is the secret-free result for one workload.
type automaticOwnerSetupOutcome struct {
	WorkloadRef    string `json:"workloadRef"`
	ActionRef      string `json:"actionRef,omitempty"`
	BootstrapLevel string `json:"bootstrapLevel,omitempty"`
	Status         string `json:"status"`
	Detail         string `json:"detail,omitempty"`
}

const lifecycleTiersSchemaVersion = "stackkit.lifecycle-tiers/v1"

// lifecycleTiersReport is the secret-free ADR-0055 two-tier rollout summary
// emitted under `data.lifecycle` by `stackkit apply --json`.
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
	Status       string                    `json:"status"`
	Applications []lifecycleTier2AppReport `json:"applications"`
}

type lifecycleTier2AppReport struct {
	Application    string `json:"application"`
	BootstrapLevel string `json:"bootstrapLevel,omitempty"`
	Status         string `json:"status"`
	Exposure       string `json:"exposure"`
	RetryAction    string `json:"retryAction,omitempty"`
}

// buildLifecycleTiersReport summarizes Tier 1 and Tier 2 from the applied
// ResolvedPlan. A clean or owner-input-required workload is not retried by
// retry-appsetup: the owner runs `stackkit setup <workload> --owner-approve`
// or raises the workload's level in the StackSpec and applies it.
func buildLifecycleTiersReport(workspace string, outcomes []automaticOwnerSetupOutcome) *lifecycleTiersReport {
	return buildLifecycleTiersReportWithLevels(workspace, outcomes, nil)
}

func buildLifecycleTiersReportWithLevels(workspace string, outcomes []automaticOwnerSetupOutcome, levels *stackspecintent.AppliedBootstrapLevels) *lifecycleTiersReport {
	return buildLifecycleTiersReportWithAuthority(workspace, outcomes, levels, nil)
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
	} else if isModernCloudMember(workspace) {
		report.BootstrapLevel = "unresolved"
	} else if setup, err := newAutomaticOwnerSetup(context.Background(), workspace); err == nil {
		report.BootstrapLevel = string(setup.levels.Install.Level)
		report.BootstrapLevelSource = string(setup.levels.Install.Source)
	} else {
		report.BootstrapLevel = "unresolved"
	}
	apps := make([]lifecycleTier2AppReport, 0, len(outcomes))
	anyDegraded, allSkipped := false, true
	for _, outcome := range outcomes {
		if strings.TrimSpace(outcome.WorkloadRef) == "" {
			continue
		}
		app := lifecycleTier2AppReport{
			Application:    outcome.WorkloadRef,
			BootstrapLevel: outcome.BootstrapLevel,
			Exposure:       "access-gate",
		}
		ownerSetup := "stackkit setup " + outcome.WorkloadRef + " --owner-approve"
		if outcome.Status != automaticSetupSkippedCleanRollout {
			allSkipped = false
		}
		switch outcome.Status {
		case automaticSetupSucceeded, automaticSetupAlreadyDone:
			app.Status = "passed"
		case automaticSetupSkippedCleanRollout:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup + " (or raise its bootstrapLevel in the StackSpec, then generate and apply)"
		case automaticSetupOwnerRequired:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup
		case automaticSetupBootstrapDegraded, automaticSetupFailed:
			app.Status = automaticSetupBootstrapDegraded
			app.RetryAction = "stackkit retry-appsetup " + outcome.WorkloadRef
			anyDegraded = true
		default:
			app.Status = "setup-pending"
			app.RetryAction = ownerSetup
		}
		apps = append(apps, app)
	}
	tier2Status := "passed"
	if anyDegraded {
		tier2Status = automaticSetupBootstrapDegraded
	} else if (len(apps) > 0 && allSkipped) || (len(apps) == 0 && report.BootstrapLevel == string(stackspecintent.BootstrapLevelClean)) {
		tier2Status = automaticSetupSkippedCleanRollout
	}
	report.Tier2 = lifecycleTier2Report{Status: tier2Status, Applications: apps}
	return report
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
	workspace      string
	owner          localevidence.OwnerProjection
	contracts      []applicationlifecycle.Contract
	plan           resolvedplan.ResolvedPlan
	supports       map[string]appsetup.NativeActionSupport
	levels         stackspecintent.AppliedBootstrapLevels
	workloadFilter string
	onlyDegraded   bool
	execute        func(ctx context.Context, workload string, options nativeSetupOptions) error
	// keepFilesSignIn gives the Access Gate the kept owner account of a Files
	// that an earlier version already set up.
	keepFilesSignIn func(credentialsFile string) error
	// keepVaultSignIn checks the owner's account and sign-in link in a vault
	// that is already set up: a restored backup or a failed release can leave a
	// link single sign-on refuses.
	keepVaultSignIn func(ctx context.Context) error
	modernPlan      bool
}

// runAutomaticOwnerSetup runs Tier-2 application setup after a converged
// top-level Apply, change-set apply, or Advanced reconcile at the bootstrap
// levels of the applied ResolvedPlan.
func runAutomaticOwnerSetup(ctx context.Context, workspace string) []automaticOwnerSetupOutcome {
	// The Cloud member of a Modern Homelab has no local owner custody and hosts
	// no secret-bearing applications; owner setup runs on the Home server.
	if isModernCloudMember(workspace) {
		return nil
	}
	return runAutomaticOwnerSetupWithOptions(ctx, workspace, automaticOwnerSetupOptions{})
}

// runAutomaticOwnerSetupWithOptions runs Tier-2 application setup with
// optional workload filters. Tier-2 failures NEVER fail
// Core/OpenTofu apply: each degraded workload is recorded as
// `bootstrap_degraded` in applicationlifecycle and stays private behind Access
// Gate until retried with `stackkit retry-appsetup [workload]` or `stackkit
// setup <workload> --owner-approve`.
func runAutomaticOwnerSetupWithOptions(ctx context.Context, workspace string, opts automaticOwnerSetupOptions) []automaticOwnerSetupOutcome {
	outcomes, _ := runAutomaticOwnerSetupWithAuthority(ctx, workspace, opts, nil)
	return outcomes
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
		return []automaticOwnerSetupOutcome{{Status: automaticSetupBootstrapDegraded, Detail: err.Error()}}, nil
	}
	levels := setup.levels
	setup.workloadFilter = strings.TrimSpace(opts.WorkloadFilter)
	setup.onlyDegraded = opts.OnlyDegraded
	if !setup.declared() {
		return nil, &levels
	}

	rolloutEvent("owner-setup", "started", "setting up application owners", map[string]string{
		"bootstrapLevel":       string(setup.levels.Install.Level),
		"bootstrapLevelSource": string(setup.levels.Install.Source),
	})
	outcomes := setup.run(ctx)
	degraded, skipped := 0, 0
	for _, outcome := range outcomes {
		attributes := map[string]string{
			"workloadRef":    outcome.WorkloadRef,
			"actionRef":      outcome.ActionRef,
			"outcome":        outcome.Status,
			"bootstrapLevel": outcome.BootstrapLevel,
		}
		status := "succeeded"
		if outcome.Status == automaticSetupSkippedCleanRollout {
			status = "skipped"
			skipped++
		}
		if outcome.Status == automaticSetupBootstrapDegraded || outcome.Status == automaticSetupFailed {
			status = "degraded"
			attributes["state"] = automaticSetupBootstrapDegraded
			degraded++
			printWarning(
				"%s Tier-2 app setup degraded (%s): %s; application remains private behind Access Gate. Retry with `stackkit retry-appsetup %s` or `stackkit setup %s --owner-approve`, or complete its first-run wizard behind Access Gate",
				outcome.WorkloadRef, automaticSetupBootstrapDegraded, outcome.Detail, outcome.WorkloadRef, outcome.WorkloadRef,
			)
		}
		rolloutEvent("owner-setup.workload", status, outcome.WorkloadRef+" "+outcome.Status, attributes)
	}
	if skipped > 0 {
		printInfo(
			"Bootstrap level clean: Tier-1 core safety init completed; skipped Tier-2 application setup for %d app(s). They remain private behind Access Gate for their own first-run wizards (or run `stackkit setup <workload> --owner-approve`).",
			skipped,
		)
	}
	if degraded > 0 {
		rolloutEvent("owner-setup", "degraded", fmt.Sprintf("%d application Tier-2 setups degraded; Core/Tier-1 remains healthy", degraded), map[string]string{
			"state":         automaticSetupBootstrapDegraded,
			"degradedCount": strconv.Itoa(degraded),
		})
	} else {
		rolloutEvent("owner-setup", "succeeded", "application owners set up", map[string]string{
			"bootstrapLevel": string(setup.levels.Install.Level),
		})
	}
	return outcomes, &levels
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
		workspace: authority.WorkspaceRoot, owner: authority.Owner.PocketID, contracts: contracts, plan: plan,
		supports: supports, levels: levels, modernPlan: architectureV2ModernPlan(authority.Plan),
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
						vaultOwnerCredentials{Email: authority.Owner.PocketID.Email})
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

// declared reports whether any workload declares a native owner setup.
func (s *automaticOwnerSetup) declared() bool {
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
	sort.Slice(contracts, func(i, j int) bool { return contracts[i].WorkloadRef < contracts[j].WorkloadRef })
	store := applicationlifecycle.Store{Workspace: s.workspace}
	var outcomes []automaticOwnerSetupOutcome
	degrade := func(contract applicationlifecycle.Contract, action, detail string) automaticOwnerSetupOutcome {
		recordBootstrapDegradedIfMissing(store, contract, detail)
		return automaticOwnerSetupOutcome{
			WorkloadRef:    contract.WorkloadRef,
			ActionRef:      action,
			BootstrapLevel: string(s.levels.ForWorkload(contract.WorkloadRef).Level),
			Status:         automaticSetupBootstrapDegraded,
			Detail:         detail,
		}
	}
	for _, contract := range contracts {
		if s.workloadFilter != "" && contract.WorkloadRef != s.workloadFilter {
			continue
		}
		action, description, supported := s.action(contract)
		if !supported {
			continue
		}
		if s.onlyDegraded {
			needsRetry, _, retryErr := store.NeedsAppSetupRetry(contract)
			if retryErr != nil {
				outcomes = append(outcomes, degrade(contract, action, retryErr.Error()))
				continue
			}
			if !needsRetry {
				continue
			}
		}
		level := s.levels.ForWorkload(contract.WorkloadRef).Level
		outcome := automaticOwnerSetupOutcome{WorkloadRef: contract.WorkloadRef, ActionRef: action, BootstrapLevel: string(level)}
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
			if action == applicationlifecycle.VaultOwnerInviteActionRef && s.keepVaultSignIn != nil {
				if err := s.keepVaultSignIn(ctx); err != nil {
					printWarning("The vault stays as it is, but its sign-in link could not be checked; the next apply tries again: %v", err)
				}
			}
			if action == "cloudreve-owner-bootstrap" && s.keepFilesSignIn != nil {
				if err := s.keepFilesSignIn(description.CredentialsFile); err != nil {
					printWarning("Files stays as it is, but its page will ask the owner to sign in: %v", err)
				}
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
				outcomes = append(outcomes, degrade(contract, action, err.Error()))
			} else {
				outcome.Status = automaticSetupSucceeded
				outcomes = append(outcomes, outcome)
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
			outcomes = append(outcomes, degrade(contract, action, detail))
			continue
		}
		outcome.Status = automaticSetupSucceeded
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

// automaticSetupRuns reports whether automatic setup runs the action at this
// level. Vaultwarden keeps sign-ups closed, so only the owner's invitation opens
// its own first-run page: it runs at every level.
func automaticSetupRuns(level stackspecintent.BootstrapLevel, action string) bool {
	return level.RunsTier2a() || action == applicationlifecycle.VaultOwnerInviteActionRef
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
