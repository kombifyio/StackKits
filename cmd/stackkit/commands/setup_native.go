package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/spf13/cobra"
)

type nativeSetupOptions struct {
	credentialsFile, operationID                  string
	mediaFile                                     string
	mediaLibraryCreate                            func() (bool, error)
	papraFirstOwnerRegister                       func() (bool, error)
	ownerApproved, completeOnboarding, outputJSON bool
	confirmManualRecovery                         bool
	rotateImmichKey                               bool
	degradeOnFailure                              bool
	connectorRequest                              *appsetup.HomeAssistantConnectorRequest
	connectorIntent                               string
	recordConnectorDispatch                       func() error
	connectorDependencies                         *homeAssistantConnectorDependencies
	homeAssistantMQTT                             *homeAssistantMQTTSetup
	nextcloudEuroOffice                           *nextcloudEuroOfficeSetup
	wikiStarterSeeded                             bool
	// automaticPlanBinding is set only by the automatic Tier-2 setup. It binds
	// the run to the exact applied plan its bootstrap levels were read from and
	// re-checks the workload's applied level under the execution lock; an
	// explicit owner `stackkit setup` leaves it nil.
	automaticPlanBinding *generationartifact.PlanBinding
	// verifiedAuthority carries an already-verified applied authority from an
	// enclosing setup pass so per-workload setup re-verifies exact file/custody
	// digests under the output lock instead of recompiling CUE 3*N times.
	verifiedAuthority *nativeV2AppliedAuthority
}

func newSetupCommand() *cobra.Command {
	options := &nativeSetupOptions{}
	command := &cobra.Command{
		Use: "setup <workload>", Short: "Set up the owner account of an applied application",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long:        "Run a Plan-declared setup action on the existing local application. Read the private credential JSON fields and file path from the selected application's setup guide or status action. Credentials are never written into lifecycle evidence. Re-running after interruption re-observes the application before completing the same pending setup operation.",
		Example: `  # Create the Photos owner from the private credentials in .stackkit/setup/owner.json
  stackkit setup photos --owner-approve

  # Also finish the application's onboarding after the owner login is verified
  stackkit setup photos --owner-approve --complete-onboarding

  # Create the Files owner from a workspace-relative credentials file of your choice
  stackkit setup files --owner-approve --credentials-file private/files-owner.json`,
		RunE: func(cmd *cobra.Command, args []string) error { return runNativeSetup(cmd, args[0], *options) },
	}
	command.Flags().StringVar(&options.credentialsFile, "credentials-file", "", "Workspace-relative private owner credential JSON file (defaults to the selected application's setup guide)")
	command.Flags().StringVar(&options.mediaFile, "media-file", "", "Import one owner-supplied file from media-import/ into the applied Jellyfin named library, then scan it")
	command.Flags().StringVar(&options.operationID, "operation-id", "", "Resume a pending setup operation; defaults to the current pending setup or a new ID")
	command.Flags().BoolVar(&options.rotateImmichKey, "rotate-immich-key", false, "Replace the Kiosk or Power Tools key in Immich. This revokes the existing key until the next approved apply delivers its replacement")
	command.Flags().BoolVar(&options.ownerApproved, "owner-approve", false, "Approve this Plan-bound application setup")
	command.Flags().BoolVar(&options.completeOnboarding, "complete-onboarding", false, "Complete the app user and administrator onboarding after verifying the owner login")
	command.Flags().BoolVar(&options.confirmManualRecovery, "confirm-manual-recovery", false, "Confirm manual inspection and recovery of an ambiguous setup effect before re-observing and retrying")
	command.Flags().BoolVar(&options.outputJSON, "json", false, "Emit the secret-free verified setup result")
	command.AddCommand(newSetupAIConnectCommand(), newSetupAIProviderCommand(), newHomeAssistantConnectorCommand(nil), newHomeGraphCommand(nil), newHomeGraphAdoptCommand(nil), newSmartHomeIntegrationsCommand(nil), newSetupIdentityCommand(), newSetupTailorCommand())
	return command
}

func init() { rootCmd.AddCommand(newSetupCommand()) }

func runNativeSetup(cmd *cobra.Command, workload string, options nativeSetupOptions) error {
	if !options.ownerApproved {
		return errors.New("application setup requires --owner-approve")
	}
	timeout := 3 * time.Minute
	switch workload {
	case "game":
		// Installing and first-starting a game server downloads its release.
		timeout = 20 * time.Minute
	case "ai-image-video", "ai":
		// A model preset or an Ollama model is up to 25 GB; an interrupted
		// download resumes.
		timeout = 3 * time.Hour
	}
	ctx, cancel := context.WithTimeout(commandContext(cmd), timeout)
	defer cancel()
	result, err := executeNativeSetup(ctx, getWorkDir(), workload, options)
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	if options.outputJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}
	if result.Preparation == applicationlifecycle.AdguardHomePolicyPreparation {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: installed selected-client DNS policy and owner API access verified. Client DNS reachability still needs a query from the intended client.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	if result.Preparation == applicationlifecycle.PiholeFilterListsPreparation {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: Pi-hole custodied owner login verified and installed filter, resolver and DHCP policy read back; no policy was changed. Client DNS reachability and LAN-side filtering still need a query from the intended client.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	if result.Preparation == applicationlifecycle.NtfyLiveDeliveryPreparation {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: ntfy delivered the live check and retained no replay. Durable delivery and application accounts are not configured.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	if result.Preparation == applicationlifecycle.NextcloudEuroOfficePreparation && result.NextcloudEuroOffice != nil {
		obs := result.NextcloudEuroOffice
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: Nextcloud %s connector %s configured for %s (DocumentServer %s) and verified via occ eurooffice:documentserver --check.\nPlan: %s\n",
			workload, obs.ConnectorAppID, obs.ConnectorVersion, obs.DocumentServerURL, obs.DocumentServerVersion, result.Authority.PlanHash)
		return err
	}
	if result.Preparation == applicationlifecycle.WikiStarterSetupPreparation {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: private HTML reader, lexical search, relation graph and read-only MCP (wiki_read) verified with unauthenticated and read-bearer write refusals.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	if result.Preparation == "immich-api-key-issued" {
		if options.rotateImmichKey {
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: An Immich key is pending. A rotation revokes the previous key immediately. Run the next approved apply to deliver the pending key.\nPlan: %s\n", workload, result.Authority.PlanHash)
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: Immich add-on key verified. If status lists a pending activation, run the next approved apply to deliver it.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	if preset, ok := strings.CutPrefix(result.Preparation, "model-preset-"); ok {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: model preset %s is downloaded, verified and listed by ComfyUI.\nPlan: %s\n", workload, preset, result.Authority.PlanHash)
		return err
	}
	if operation, ok := strings.CutPrefix(result.Preparation, applicationlifecycle.OllamaModelsPreparation); ok {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: model manager %s completed and verified against Ollama's model list.\nPlan: %s\n", workload, operation, result.Authority.PlanHash)
		return err
	}
	if result.Preparation != "" {
		if result.EmailVerification == applicationlifecycle.OwnerEmailVerificationPending {
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s setup preparation %q recorded. Open the vault through the Homelab Hub and create the encrypted account there with the owner email and a master password. Single sign-on with the passkey waits until PocketID has recorded the owner email as confirmed; the next stackkit apply does that.\nPlan: %s\n", workload, result.Preparation, result.Authority.PlanHash)
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s setup preparation %q recorded; owner email confirmation is verified. Open the vault through the Homelab Hub, choose single sign-on, sign in with the passkey and set the master password for the encrypted account.\nPlan: %s\n", workload, result.Preparation, result.Authority.PlanHash)
		return err
	}
	if result.NextcloudOIDC != nil {
		obs := result.NextcloudOIDC
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s owner login verified; Nextcloud %s %s configured for Pocket ID (%s) with verified PKCE login flow (%s). Onboarding complete: %t\nPlan: %s\n",
			workload, obs.AppID, obs.AppVersion, obs.ClientID, obs.CallbackURL, result.OnboardingComplete, result.Authority.PlanHash)
		return err
	}
	if result.ActionRef == appsetup.OpenHABOwnerBootstrapAction && !result.OnboardingComplete {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s owner login verified. Onboarding complete: false\nComplete openHAB's regional, location and add-on wizard in Main UI behind the private route, then re-run setup without allowFirstOwnerRegistration to verify.\nPlan: %s\n", workload, result.Authority.PlanHash)
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s owner login verified. Onboarding complete: %t\nPlan: %s\n", workload, result.OnboardingComplete, result.Authority.PlanHash)
	return err
}

// executeNativeSetup runs one Plan-declared setup action of an applied
// workload under the setup lifecycle mutation and records it in the
// application lifecycle. `stackkit setup` and the automatic owner setup after
// Apply, change-set apply and Advanced reconcile share it.
func executeNativeSetup(ctx context.Context, workspace, workload string, options nativeSetupOptions) (applicationlifecycle.SetupResult, error) {
	inspectionOptions := nativeV2InspectionOptions{requireApply: true, ownerSetup: true}
	inspectAuthority := inspectNativeV2OwnerSetupAuthority
	if options.connectorRequest != nil {
		// Home Assistant connector provisioning verifies and persists its
		// connector state via closed inspectNativeV2AppliedAuthority paths;
		// keep the whole command closed on Modern Homelab so it never mutates
		// Home Assistant and then fails on the follow-up verification.
		inspectionOptions.ownerSetup = false
		inspectAuthority = inspectNativeV2AppliedAuthority
	}
	var initial nativeV2AppliedAuthority
	if options.verifiedAuthority != nil && options.connectorRequest == nil {
		initial = *options.verifiedAuthority
	} else {
		var err error
		initial, err = inspectAuthority(ctx, workspace, specFile)
		if err != nil {
			return applicationlifecycle.SetupResult{}, err
		}
	}
	var result applicationlifecycle.SetupResult
	execute := func() error {
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			current := initial
			if verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, initial, inspectionOptions) != nil {
				var err error
				current, err = inspectAuthority(ctx, workspace, specFile)
				if err != nil {
					return err
				}
				if initial.Plan.Binding() != current.Plan.Binding() || initial.Lineage != current.Lineage {
					return errors.New("application setup authority changed while acquiring the output lock")
				}
			}
			if options.automaticPlanBinding != nil && *options.automaticPlanBinding != current.Plan.Binding() {
				return errors.New("the applied plan changed after automatic setup read its bootstrap levels; rerun it against the current applied plan")
			}
			resolved, err := resolvedplan.DecodeCanonicalPlan(current.Plan.Canonical())
			if err != nil {
				return err
			}
			contract, err := applicationlifecycle.ContractFromResolvedPlan(resolved, workload)
			if err != nil {
				return err
			}
			setup := architectureV2SetupInput(resolved, contract, nil)
			if setup.Policy != "on-demand" || len(setup.ActionRefs) != 1 {
				return errors.New("the current Plan does not declare one on-demand owner setup action")
			}
			if options.automaticPlanBinding != nil {
				levels, err := stackspecintent.BootstrapLevelsFromResolvedPlan(resolved)
				if err != nil {
					return err
				}
				if level := levels.ForWorkload(workload); !automaticSetupRuns(level.Level, setup.ActionRefs[0]) {
					return fmt.Errorf("%s is applied at bootstrap level %s (%s); automatic setup never overrides it", workload, level.Level, level.Source)
				}
			}
			deployment, err := nativeAppliedWorkloadDeployment(current, workload)
			if err != nil {
				return err
			}
			setupAdapter, err := nativeApplicationSetupAdapter(deployment)
			if err != nil {
				return err
			}
			description, supported := appsetup.DescribeNativeAction(setup.ActionRefs[0], setupAdapter)
			if !supported {
				return errors.New("the selected runtime adapter has no executable native action for this application; follow its declared setup guide")
			}
			if options.credentialsFile == "" {
				options.credentialsFile = description.CredentialsFile
			}
			if err := validateNativeOwnerSetupAction(deployment, setup.ActionRefs[0], options); err != nil {
				return err
			}
			if setup.ActionRefs[0] == "home-assistant-owner-bootstrap" && options.connectorRequest == nil {
				if architectureV2ModernPlan(current.Plan) {
					requested, requestErr := requestedHomeAssistantConnector(current.WorkspaceRoot, options.credentialsFile)
					if requestErr != nil {
						return requestErr
					}
					if requested {
						return modernLocalLifecycleRefusal(current.WorkspaceRoot)
					}
				}
				options.homeAssistantMQTT, err = homeAssistantAppliedMQTT(current, deployment)
				if err != nil {
					return err
				}
				if options.homeAssistantMQTT != nil {
					defer func() { options.homeAssistantMQTT.Request.Password = "" }()
				}
			}
			if setup.ActionRefs[0] == appsetup.NextcloudEuroOfficeSetupAction {
				options.nextcloudEuroOffice, err = nextcloudAppliedEuroOffice(current, deployment)
				if err != nil {
					return err
				}
			}
			store := applicationlifecycle.Store{Workspace: workspace}
			intent := options.connectorIntent
			if options.mediaFile != "" {
				// The library resource survives setup retries, different imported
				// files and source-version transitions. A new operation ID must
				// not erase an earlier unknown create outcome for this resource.
				raw, err := json.Marshal([]string{"jellyfin-import-library/v1", deployment.InstanceRef, deployment.SiteRef, deployment.NodeRef, "/media/Imports"})
				if err != nil {
					return err
				}
				hash := sha256.Sum256(raw)
				intent = "sha256:" + hex.EncodeToString(hash[:])
			}
			if setup.ActionRefs[0] == appsetup.PapraOwnerBootstrapAction {
				var err error
				intent, err = papraFirstOwnerIntent(deployment)
				if err != nil {
					return err
				}
			}
			// A reviewed connector command has one immutable job ID. Never
			// resume an earlier attempt as a new change. The Guard reconciles
			// missing acknowledgements by verification of that ID alone.
			operationID := options.operationID
			reviewed := options.connectorRequest != nil
			resumingManualRecovery := false
			if reviewed {
				if !options.connectorRequest.ReviewedChange || setup.ActionRefs[0] != "home-assistant-owner-bootstrap" || intent == "" {
					return errors.New("reviewed Home Assistant connector intent required")
				}
				_, err = store.Begin(contract, applicationlifecycle.BeginRequest{ID: operationID, IntentDigest: intent,
					Stage: "setup", OperationRef: "stackkit.setup", Now: time.Now().UTC()})
			} else {
				operationID, resumingManualRecovery, err = beginNativeSetupWithIntent(store, contract, operationID, intent, options.confirmManualRecovery)
			}
			if err != nil {
				return err
			}
			dispatchAttempted := false
			if reviewed {
				options.recordConnectorDispatch = func() error {
					dispatchAttempted = true
					allowed, err := store.MarkSetupCreateDispatch(contract, operationID, intent)
					if err != nil {
						return err
					}
					if !allowed {
						return errors.New("an earlier connector change requires verification")
					}
					return nil
				}
			}
			if options.mediaFile != "" {
				options.mediaLibraryCreate = func() (bool, error) {
					return store.MarkSetupCreateDispatch(contract, operationID, intent)
				}
			}
			if setup.ActionRefs[0] == appsetup.PapraOwnerBootstrapAction {
				options.papraFirstOwnerRegister = func() (bool, error) {
					return store.MarkFirstOwnerRegistration(contract, operationID, intent)
				}
			}
			fail := func(cause error) error {
				status := applicationlifecycle.StatusFailed
				recoveryRef := ""
				diagnostic := "application setup did not complete; retry the same operation after correcting its reported cause"
				if errors.Is(cause, applicationlifecycle.ErrManualRecoveryRequired) || resumingManualRecovery {
					status = applicationlifecycle.StatusRecoveryRequired
					recoveryRef = "urn:stackkit:setup-recovery:" + operationID
					if errors.Is(cause, applicationlifecycle.ErrManualRecoveryRequired) {
						diagnostic = "application setup encountered an ambiguous effect and requires manual recovery: " + cause.Error()
					} else {
						diagnostic = "application setup manual recovery did not complete; recovery remains required: " + cause.Error()
					}
				} else if options.degradeOnFailure {
					status = applicationlifecycle.StatusBootstrapDegraded
					diagnostic = fmt.Sprintf(
						"Tier-2 app personalization degraded (%s); application remains private behind Access Gate. Retry with `stackkit retry-appsetup %s` or `stackkit setup %s --owner-approve`",
						cause.Error(), workload, workload,
					)
				}
				if reviewed && !dispatchAttempted {
					diagnostic = errConnectorBeforeChange.Error()
				}
				state, journalErr := store.Transition(contract, applicationlifecycle.TransitionRequest{ID: operationID, Status: status, LastError: diagnostic, RecoveryRef: recoveryRef, Now: time.Now().UTC()})
				if journalErr == nil && reviewed && connectorRefusedBeforeChange(state, operationID, intent) {
					return errors.Join(errConnectorBeforeChange, cause)
				}
				return errors.Join(cause, journalErr)
			}
			var observed nativeOwnerSetupObservation
			// The Immich add-on key is issued by Immich itself, so its HTTP
			// target is the applied photos workload on the same node.
			httpDeployment := deployment
			httpAdapter := setupAdapter
			if setup.ActionRefs[0] == immichAddOnAPIKeyAction {
				if httpDeployment, err = nativeAppliedWorkloadDeployment(current, "photos"); err != nil {
					return fail(fmt.Errorf("the Immich add-on API key needs the applied photos workload: %w", err))
				}
				if httpAdapter, err = nativeApplicationSetupAdapter(httpDeployment); err != nil {
					return fail(fmt.Errorf("the Immich add-on API key needs executable photos setup access: %w", err))
				}
			}
			withHTTP := httpAdapter.WithHTTP
			if options.connectorDependencies != nil {
				withHTTP = options.connectorDependencies.withHTTP
			}
			if setup.ActionRefs[0] == appsetup.WikiStarterSetupAction {
				seeded, seedErr := seedEmptyLocalWikiIfNeeded(ctx, withHTTP, current.WorkspaceRoot, deployment)
				if seedErr != nil {
					return fail(seedErr)
				}
				options.wikiStarterSeeded = seeded
			}
			err = withHTTP(ctx, workspace, httpDeployment, func(client *http.Client, baseURL string) error {
				value, setupErr := executeNativeOwnerSetupAction(ctx, client, baseURL, current.WorkspaceRoot, deployment, deployment.Release, setup.ActionRefs[0], options)
				observed = value
				return setupErr
			})
			if err != nil {
				return fail(err)
			}
			if setup.ActionRefs[0] == appsetup.NextcloudOwnerLoginAction {
				if err := offerNextcloudStarter(ctx, current, deployment); err != nil {
					printWarning("Nextcloud works, but new people do not find the homelab's logo and templates there: %v", err)
				}
			}
			if verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, current, inspectionOptions) != nil {
				latest, err := inspectAuthority(ctx, workspace, specFile)
				if err != nil {
					return fail(err)
				}
				if latest.Plan.Binding() != current.Plan.Binding() || latest.Lineage != current.Lineage {
					return fail(errors.New("application setup authority changed before result verification"))
				}
			}
			var evidence applicationlifecycle.Evidence
			result, evidence, err = saveNativeOwnerSetupResult(store, contract, deployment, operationID, setup.ActionRefs[0], current.Lineage.ApplyResultHash, observed)
			if err != nil {
				return fail(err)
			}
			_, err = store.Transition(contract, applicationlifecycle.TransitionRequest{ID: operationID, Status: applicationlifecycle.StatusSucceeded, Evidence: []applicationlifecycle.Evidence{evidence}, Now: result.VerifiedAt})
			return err
		})
	}
	if err := withLifecycleMutation(workspace, "setup", execute); err != nil {
		return applicationlifecycle.SetupResult{}, err
	}
	return result, nil
}

// saveNativeOwnerSetupResult keeps application observations and their signed
// lifecycle receipt on the same result boundary for every native owner action.
// The caller owns current signed-Apply admission and the terminal transition.
func saveNativeOwnerSetupResult(store applicationlifecycle.Store, contract applicationlifecycle.Contract, deployment nativehost.SelectedPaaSWorkloadDeployment, operationID, action, applyResultHash string, observed nativeOwnerSetupObservation) (applicationlifecycle.SetupResult, applicationlifecycle.Evidence, error) {
	result := applicationlifecycle.SetupResult{
		APIVersion:  applicationlifecycle.SetupResultAPIVersion,
		Authority:   applicationlifecycle.Authority{PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash, LifecycleVersion: contract.Version, PackageRef: contract.PackageRef},
		WorkloadRef: contract.WorkloadRef, OperationID: operationID, ActionRef: action, ApplyResultHash: applyResultHash,
		ArtifactDigest: deployment.ArtifactDigest, InstanceRef: deployment.InstanceRef, ApplicationVersion: deployment.Release,
		AccountRef: observed.AccountRef, Initialized: observed.Initialized, AdminLoginVerified: observed.AdminLoginVerified,
		OnboardingComplete: observed.OnboardingComplete, Preparation: observed.Preparation,
		EmailVerification: observed.EmailVerification, VerifiedAt: time.Now().UTC(),
		HomeAssistantConnector: observed.HomeAssistantConnector,
		HomeAssistantMQTT:      observed.HomeAssistantMQTT,
		EmbyOwner:              observed.EmbyOwner,
		NextcloudEuroOffice:    observed.NextcloudEuroOffice,
		NextcloudOIDC:          observed.NextcloudOIDC,
	}
	evidence, err := store.SaveSetupResult(contract, result)
	return result, evidence, err
}

func nativeApplicationSetupAdapter(deployment nativehost.SelectedPaaSWorkloadDeployment) (nativehost.ApplicationSetupAdapter, error) {
	return nativehost.ResolveApplicationSetupAdapter(deployment.RuntimeAdapter, deployment.RuntimeAdapterCapabilities)
}

func beginNativeSetupWithIntent(store applicationlifecycle.Store, contract applicationlifecycle.Contract, requested, intent string, confirmManualRecovery bool) (string, bool, error) {
	state, err := store.Load(contract)
	if err != nil {
		return "", false, err
	}
	authority := applicationlifecycle.Authority{PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash, LifecycleVersion: contract.Version, PackageRef: contract.PackageRef}
	for _, operation := range state.Operations {
		if operation.ID != state.CurrentOperation {
			continue
		}
		if operation.Stage == "setup" && operation.OperationRef == "stackkit.setup" && operation.Status == applicationlifecycle.StatusRecoveryRequired {
			if !confirmManualRecovery {
				return "", false, fmt.Errorf("%w: inspect remote state for %s, then run `stackkit setup %s --owner-approve --confirm-manual-recovery`", applicationlifecycle.ErrManualRecoveryRequired, contract.WorkloadRef, contract.WorkloadRef)
			}
			if operation.Authority == authority {
				if operation.IntentDigest != intent {
					return "", false, errors.New("setup operation intent changed")
				}
				if requested == "" || requested == operation.ID {
					_, err := store.Transition(contract, applicationlifecycle.TransitionRequest{
						ID:                    operation.ID,
						Status:                applicationlifecycle.StatusRunning,
						ConfirmManualRecovery: true,
						Now:                   time.Now().UTC(),
					})
					return operation.ID, true, err
				}
			}
			// After a re-apply with a new plan hash (or when starting a new
			// operation ID), supersede the prior recovery-required setup
			// operation by starting a fresh running operation under the current
			// Plan authority.
			if requested == "" || requested == operation.ID {
				requested, err = applicationlifecycle.NewOperationID("stackkit.setup")
				if err != nil {
					return "", false, err
				}
			}
			_, err = store.Begin(contract, applicationlifecycle.BeginRequest{
				ID:                    requested,
				IntentDigest:          intent,
				Stage:                 "setup",
				OperationRef:          "stackkit.setup",
				ConfirmManualRecovery: true,
				Now:                   time.Now().UTC(),
			})
			return requested, true, err
		}
		if operation.Stage == "setup" && operation.OperationRef == "stackkit.setup" && operation.Authority == authority && (requested == "" || requested == operation.ID) {
			if (operation.Status == applicationlifecycle.StatusRunning || operation.Status == applicationlifecycle.StatusFailed || operation.Status == applicationlifecycle.StatusBootstrapDegraded) && operation.IntentDigest != intent {
				return "", false, errors.New("setup operation intent changed")
			}
			if operation.Status == applicationlifecycle.StatusRunning {
				// Continue the interrupted setup as its owner; refuses while
				// another live process still runs it.
				return operation.ID, false, store.ClaimRunningOperation(contract, operation.ID)
			}
			if operation.Status == applicationlifecycle.StatusFailed ||
				operation.Status == applicationlifecycle.StatusBootstrapDegraded ||
				(operation.Status == applicationlifecycle.StatusSkippedCleanRollout && operation.IntentDigest == intent) {
				_, err := store.Transition(contract, applicationlifecycle.TransitionRequest{ID: operation.ID, Status: applicationlifecycle.StatusRunning, Now: time.Now().UTC()})
				return operation.ID, false, err
			}
		}
	}
	if requested == "" {
		requested, err = applicationlifecycle.NewOperationID("stackkit.setup")
		if err != nil {
			return "", false, err
		}
	}
	_, err = store.Begin(contract, applicationlifecycle.BeginRequest{ID: requested, IntentDigest: intent, Stage: "setup", OperationRef: "stackkit.setup", Now: time.Now().UTC()})
	return requested, false, err
}

// Keep the registration intent stable across plan and credential changes.
// Papra cannot distinguish an empty database from a failed login.
func papraFirstOwnerIntent(deployment nativehost.SelectedPaaSWorkloadDeployment) (string, error) {
	raw, err := json.Marshal([]string{"papra-first-owner/v1", deployment.InstanceRef, deployment.SiteRef, deployment.NodeRef})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(hash[:]), nil
}

func readNativeSetupCredentialJSON(workspace, path string, value any) error {
	return readNativeSetupPrivateJSON(workspace, path, value, 64<<10)
}

// readNativeSetupPrivateJSON is the confined reader behind every setup input
// file: workspace-relative, private, stable, closed JSON object, bounded by
// limit bytes.
func readNativeSetupPrivateJSON(workspace, path string, value any, limit int) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer transaction.Close()
	if !filepath.IsLocal(path) {
		return errors.New("setup credential file must be workspace-relative")
	}
	if err := backupcustody.RequirePrivatePath(filepath.Join(root.Name(), path), false); err != nil {
		return err
	}
	raw, _, err := transaction.ReadStableBounded(filepath.ToSlash(path), int64(limit)+1)
	if err != nil {
		return err
	}
	defer clear(raw)
	if len(raw) > limit {
		return fmt.Errorf("setup credential file exceeds %d KiB", limit>>10)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return errors.New("setup credential file must be a closed JSON object for the selected application")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("setup credential file has trailing data")
	}
	return nil
}

// nativeAppliedWorkloadDeployment narrows the shared signed-Apply authority to
// one owner-local application bundle. Setup and backup use the same selector.
func nativeAppliedWorkloadDeployment(authority nativeV2AppliedAuthority, workload string) (nativehost.SelectedPaaSWorkloadDeployment, error) {
	data := nativeAppliedWorkloadData{WorkspaceRoot: authority.WorkspaceRoot, Owner: authority.Owner, Manifest: authority.Manifest, AppliedWorkloads: authority.AppliedWorkloads}
	deployment, err := nativeAppliedWorkloadDeploymentData(data, authority.Plan.ApplyRequirements(), func(module, unit string) (string, bool, error) {
		return architecturev2renderer.PlanRuntimeEntryComponentRef(authority.Plan, module, unit)
	}, workload)
	if err != nil {
		return deployment, err
	}
	deployment.GenerationTarget, err = upgradelifecycle.GenerationTargetForPlan(authority.Plan)
	return deployment, err
}

type nativeAppliedWorkloadData struct {
	WorkspaceRoot    string
	Owner            localevidence.OwnerCustody
	Manifest         generationartifact.ArtifactManifest
	AppliedWorkloads []architecturev2.AppliedWorkloadIdentity
}

// This selector consumes already authenticated immutable placement data. Its
// result is observation input, never fresh setup or execution authorization.
func nativeAppliedWorkloadDeploymentData(authority nativeAppliedWorkloadData, requirements generationartifact.ApplyRequirements, entry func(string, string) (string, bool, error), workload string) (nativehost.SelectedPaaSWorkloadDeployment, error) {
	return nativeAppliedWorkloadDeploymentDataForLifecycle(authority, requirements, entry, workload, true)
}

func nativeAppliedWorkloadDeploymentDataForLifecycle(authority nativeAppliedWorkloadData, requirements generationartifact.ApplyRequirements, entry func(string, string) (string, bool, error), workload string, requireLocalAPI bool) (nativehost.SelectedPaaSWorkloadDeployment, error) {
	root, err := confinedfs.Open(authority.WorkspaceRoot)
	if err != nil {
		return nativehost.SelectedPaaSWorkloadDeployment{}, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nativehost.SelectedPaaSWorkloadDeployment{}, err
	}
	defer transaction.Close()
	var selected *nativehost.SelectedPaaSWorkloadDeployment
	for _, target := range requirements.RuntimeInstances {
		if target.WorkloadRef != workload {
			continue
		}
		if requireLocalAPI && !target.RuntimeAdapter.HasCapability(generationartifact.ApplicationSetupLocalAPICapability) {
			return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("local application operation requires a runtime adapter with the %q capability, which the selected adapter does not declare", generationartifact.ApplicationSetupLocalAPICapability)
		}
		if target.RuntimeAdapter == nil {
			continue
		}
		if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || target.SiteRefs[0] != authority.Owner.Binding.SiteRef || target.NodeRefs[0] != authority.Owner.Binding.NodeRef {
			return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("native application setup requires the exact local owner-bound placement")
		}
		// The existing verifier has already authenticated the complete Plan,
		// artifact graph and runtime-owner result. Narrow that signed result to
		// this local placement; do not derive an execution channel from a name.
		var applied *architecturev2.AppliedWorkloadIdentity
		for _, candidate := range authority.AppliedWorkloads {
			if candidate.WorkloadRef == workload && candidate.RequirementID == target.ID && candidate.InstanceRef == target.InstanceRef {
				if applied != nil {
					return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup has ambiguous applied workload identity")
				}
				applied = &candidate
			}
		}
		if applied == nil || applied.RuntimeOwnerRef != target.RuntimeAdapter.ID || len(applied.Placements) != 1 || applied.Placements[0].SiteRef != authority.Owner.Binding.SiteRef || applied.Placements[0].NodeRef != authority.Owner.Binding.NodeRef || (applied.Placements[0].ExecutionChannelRef != "" && applied.Placements[0].ExecutionChannelRef != authority.Owner.Binding.ChannelRef) {
			return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup has no signed Apply for the exact local execution channel")
		}
		if applied.Placements[0].ExecutionChannelRef == "" {
			// A native local host carries its channel in verified Owner custody;
			// external hosts must retain their explicit signed channel instead.
			localHost := false
			for _, host := range requirements.Hosts {
				if host.SiteRef == authority.Owner.Binding.SiteRef && host.NodeRef == authority.Owner.Binding.NodeRef && !host.External {
					localHost = true
				}
			}
			if !localHost {
				return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup cannot infer an external execution channel")
			}
		}
		for _, artifact := range authority.Manifest.Artifacts {
			if !slices.Contains(target.ArtifactRefs, artifact.ID) {
				continue
			}
			raw, _, err := transaction.ReadStable(artifact.Path)
			if err != nil {
				return nativehost.SelectedPaaSWorkloadDeployment{}, err
			}
			digest := sha256.Sum256(raw)
			if "sha256:"+hex.EncodeToString(digest[:]) != artifact.SHA256 {
				return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup bundle differs from the admitted generation artifact")
			}
			bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(raw)
			if err != nil {
				var envelope struct {
					Kind string `json:"kind"`
				}
				if json.Unmarshal(raw, &envelope) == nil && envelope.Kind == "HomeAssistantWorkloadBundle" {
					return nativehost.SelectedPaaSWorkloadDeployment{}, fmt.Errorf("Home Assistant bundle failed local setup admission: %w", err)
				}
				continue
			}
			if !slices.Contains(applied.Artifacts, architecturev2.AppliedArtifactIdentity{Ref: artifact.ID, Digest: artifact.SHA256}) {
				return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup artifact differs from the signed applied workload")
			}
			// The verified Plan's CUE runtime names the entry component (the
			// Pterodactyl Panel, Open WebUI for Private AI); a unit without one
			// is entered through the component named after the unit.
			expectedEntry, declared, err := entry(target.ModuleRef, target.UnitRef)
			if err != nil {
				return nativehost.SelectedPaaSWorkloadDeployment{}, err
			}
			if !declared {
				expectedEntry = target.UnitRef
			}
			if bundle.WorkloadRef != workload || bundle.ModuleRef != target.ModuleRef || bundle.InstanceRef != target.InstanceRef || bundle.EntryComponent != expectedEntry || bundle.SiteRef != target.SiteRefs[0] || bundle.NodeRef != target.NodeRefs[0] {
				return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application bundle is outside its exact applied workload contract")
			}
			if selected != nil {
				return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("application setup has ambiguous local runtime bundles")
			}
			adapter := target.RuntimeAdapter
			selected = &nativehost.SelectedPaaSWorkloadDeployment{WorkloadRef: workload, ModuleRef: target.ModuleRef, UnitRef: target.UnitRef, Release: bundle.Release, SiteRef: bundle.SiteRef, NodeRef: bundle.NodeRef, InstanceRef: target.InstanceRef,
				ExecutionChannelRef: authority.Owner.Binding.ChannelRef, ArtifactRef: artifact.ID, ArtifactDigest: artifact.SHA256, Bundle: raw, Route: bundle.Route,
				RuntimeAdapter:             runtimeexecutor.RuntimeAdapterBinding{ID: adapter.ID, ProviderRef: adapter.ProviderRef, ProviderVersion: adapter.ProviderVersion, ProviderContractHash: adapter.ProviderContractHash, ModuleRef: adapter.ModuleRef, ModuleVersion: adapter.ModuleVersion, ModuleContractHash: adapter.ModuleContractHash},
				RuntimeAdapterCapabilities: append([]string(nil), adapter.Capabilities...),
			}
		}
	}
	if selected == nil {
		return nativehost.SelectedPaaSWorkloadDeployment{}, errors.New("no admitted local application setup bundle is available")
	}
	return *selected, nil
}
