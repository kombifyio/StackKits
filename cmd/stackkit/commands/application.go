package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

type applicationOptions struct {
	workload                                                            string
	containerID, planDigest, operationID, adoptionID, ownerFile, action string
	approved, json                                                      bool
}

func newApplicationCommand() *cobra.Command {
	command := &cobra.Command{Use: "application", Short: "Adopt supported existing applications without replacing their accounts or data", Annotations: map[string]string{noDeployObservabilityAnnotation: "true"}}
	for _, verb := range []string{"inspect", "adopt", "verify", "release", "control"} {
		verb := verb
		o := &applicationOptions{}
		child := &cobra.Command{Use: verb + " [workload]", Short: map[string]string{"inspect": "Assess the exact existing application and current configuration", "adopt": "Bind the reviewed existing application to its declared lifecycle", "verify": "Verify the signed adoption binding and current source", "release": "Release lifecycle custody while retaining the application", "control": "Start, stop or restart the exact adopted container"}[verb], Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(commandContext(cmd), 3*time.Minute)
			defer cancel()
			workload := o.workload
			if len(args) == 1 {
				if workload != "" {
					return errors.New("select workload once")
				}
				workload = args[0]
			}
			if workload == "" {
				return errors.New("application operation requires a workload")
			}
			result, err := executeApplication(ctx, getWorkDir(), workload, verb, *o)
			if err != nil {
				return machineAwareCommandError(cmd, applicationCommandError(err))
			}
			return writeCommandResult(cmd, cmd.CommandPath(), result)
		}}
		child.Flags().BoolVar(&o.json, "json", false, "Emit the versioned secret-free application evidence")
		child.Flags().StringVar(&o.workload, "workload", "", "Exact selected application workload (alternative to positional workload)")
		child.Flags().StringVar(&o.containerID, "container-id", "", "Exact immutable 64-character Docker container ID")
		if verb == "verify" {
			child.Flags().StringVar(&o.operationID, "operation-id", "", "Read correlation identifier")
		}
		if verb == "inspect" || verb == "adopt" || verb == "verify" {
			child.Flags().StringVar(&o.ownerFile, "owner-file", ".stackkit/setup/home-assistant-owner.json", "Workspace-relative existing private owner grant file containing accessToken")
		}
		if verb == "adopt" {
			child.Flags().StringVar(&o.planDigest, "plan-digest", "", "Exact reviewed source-bound adoption plan digest")
		}
		if verb == "release" {
			child.Flags().StringVar(&o.adoptionID, "adoption-id", "", "Exact adoption operation ID to release")
		}
		if verb == "adopt" || verb == "release" || verb == "control" {
			child.Flags().BoolVar(&o.approved, "owner-approve", false, "Approve this exact owner-bound application operation")
			child.Flags().StringVar(&o.operationID, "operation-id", "", "Stable operation identifier for idempotent resume")
		}
		if verb == "control" {
			child.Flags().StringVar(&o.action, "action", "", "Admitted power action: start, stop or restart")
			// The power action selects the executor-bound primitive
			// (start-service, stop-service or restart-service) whose
			// --expected-ril-primitive-hash this command checks.
			bindRILPrimitiveByAction(child, "action", map[string]string{"start": "start-service", "stop": "stop-service", "restart": "restart-service"})
		}
		command.AddCommand(child)
	}
	return command
}

func init() { rootCmd.AddCommand(newApplicationCommand()) }

func loadAdoptionContract(workspace, workload string) (applicationlifecycle.Contract, error) {
	profile, ok := applicationlifecycle.LookupAdoptionProfileByWorkload(workload)
	if !ok {
		return applicationlifecycle.Contract{}, errors.New("unsupported_source: selected module has no executable application adoption profile")
	}
	workload = profile.WorkloadRef
	service, err := newArchitectureV2CLIService(workspace, "", os.Getenv(architectureAuthorityRootEnv))
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	// The retained plan supplies only hash-verified baseline intent/inventory.
	// Current execution authority always comes from this build's CUE resolver,
	// including when an older release compiled the running stack's plan.
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	defer tx.Close()
	rawPlan, _, err := tx.ReadStable("deploy/.stackkit/resolved-plan.json")
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	baseline, err := resolvedplan.DecodeCanonicalPlan(rawPlan)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	rawSpec, _, handled, err := classifyArchitectureV2ExecutionSpec(workspace, specFile)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	if !handled {
		return applicationlifecycle.Contract{}, errors.New("unsupported_source: native canonical StackSpec is required for adoption")
	}
	validated, err := service.ValidateStackSpec(rawSpec)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	if validated.SpecHash != baseline["specHash"] {
		return applicationlifecycle.Contract{}, errors.New("stale_revision: current StackSpec differs from the retained canonical plan")
	}
	prepared, err := service.PrepareApplicationAdoption(validated.CanonicalStackSpec, workload, owner.Binding.SiteRef, owner.Binding.NodeRef)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	source, _ := baseline["source"].(map[string]any)
	inventory, _ := source["inventory"].(map[string]any)
	document, ok := inventory["document"].(map[string]any)
	if !ok {
		return applicationlifecycle.Contract{}, errors.New("missing_preservation_evidence: retained plan has no bound inventory")
	}
	inventoryJSON, err := resolvedplan.CanonicalJSON(document)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	resolved, err := service.Resolve(architecturev2.ResolveInput{StackSpec: prepared.CanonicalStackSpec, Inventory: inventoryJSON})
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	plan, err := service.VerifyCanonicalPlan(resolved.CanonicalPlan)
	if err != nil {
		return applicationlifecycle.Contract{}, err
	}
	selected := false
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		if target.WorkloadRef == workload {
			if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || target.SiteRefs[0] != owner.Binding.SiteRef || target.NodeRefs[0] != owner.Binding.NodeRef {
				return applicationlifecycle.Contract{}, errors.New("source_identity_conflict: application placement is not bound to this local Owner execution channel")
			}
			selected = true
		}
	}
	if !selected {
		return applicationlifecycle.Contract{}, errors.New("unsupported_source: no exact local application placement exists")
	}
	contract, err := applicationlifecycle.ContractFromResolvedPlan(resolved.Plan, workload)
	if err != nil {
		return contract, err
	}
	if contract.Adoption == nil {
		imageRef, imageDigest, version := resolveWorkloadImageFromPlan(resolved.Plan, workload)
		contract.Adoption = &applicationlifecycle.AdoptionContract{
			ProfileRef:      profile.ProfileRef,
			Mode:            "adopt_in_place",
			SourceRuntime:   "docker-compose",
			ImageRef:        imageRef,
			ImageDigest:     imageDigest,
			Version:         version,
			OwnedFields:     []string{"container.power-state"},
			PreservedFields: []string{"accounts", "configuration", "persistentData"},
			Operations:      []string{"verify", "start", "stop", "restart", "release"},
		}
	}
	if _, hasAdopt := contract.Stages["adopt"]; !hasAdopt {
		if contract.Stages == nil {
			contract.Stages = map[string]applicationlifecycle.StageContract{}
		}
		contract.Stages["adopt"] = applicationlifecycle.DefaultAdoptionStage()
	}
	if !applicationlifecycle.IsSupportedAdoptionProfile(contract.Adoption.ProfileRef) || contract.Delivery.AdapterRef != "standalone-compose" {
		return contract, errors.New("unsupported_source: selected module has no executable application adoption profile")
	}
	contract.AdoptionBaselinePlanHash, _ = baseline["planHash"].(string)
	return contract, nil
}

func resolveWorkloadImageFromPlan(plan resolvedplan.ResolvedPlan, workloadRef string) (imageRef, imageDigest, version string) {
	workloads, _ := plan["workloads"].([]any)
	moduleRef := ""
	for _, item := range workloads {
		w, _ := item.(map[string]any)
		if id, _ := w["id"].(string); id == workloadRef {
			moduleRef, _ = w["moduleRef"].(string)
			break
		}
	}
	if moduleRef == "" {
		return "", "", ""
	}
	modules, _ := plan["modules"].([]any)
	for _, item := range modules {
		m, _ := item.(map[string]any)
		id, _ := m["id"].(string)
		if id != moduleRef {
			if meta, _ := m["metadata"].(map[string]any); meta != nil {
				id, _ = meta["id"].(string)
			}
		}
		if id != moduleRef {
			continue
		}
		runtimeObj, _ := m["runtime"].(map[string]any)
		imgObj, _ := runtimeObj["image"].(map[string]any)
		imageRef, _ = imgObj["ref"].(string)
		imageDigest, _ = imgObj["digest"].(string)
		if _, tag, ok := strings.Cut(imageRef, ":"); ok {
			version = tag
		}
		return imageRef, imageDigest, version
	}
	return "", "", ""
}

func inspectApplicationPlan(ctx context.Context, workspace string, contract applicationlifecycle.Contract, o applicationOptions) (applicationlifecycle.AdoptionPlan, error) {
	profile, ok := applicationlifecycle.LookupAdoptionProfile(contract.Adoption.ProfileRef)
	if !ok {
		return applicationlifecycle.AdoptionPlan{}, errors.New("unsupported_source: selected module has no executable application adoption profile")
	}
	observed, err := nativehost.InspectApplicationAdoption(ctx, o.containerID, *contract.Adoption, true)
	if err != nil {
		return applicationlifecycle.AdoptionPlan{}, err
	}
	verifiedOwnerRef := observed.NativeOwnerRef
	verifiedOwnerVersion := ""
	if profile.RequiresOwnerGrant {
		var grant struct {
			AccessToken string `json:"accessToken"`
		}
		if err := readNativeSetupCredentialJSON(workspace, o.ownerFile, &grant); err != nil {
			return applicationlifecycle.AdoptionPlan{}, fmt.Errorf("missing_native_grant: existing private native Owner grant is unavailable: %w", err)
		}
		defer func() { grant.AccessToken = "" }()
		expectedVersion := contract.Adoption.Version
		if observed.Source.VersionDrift || observed.Source.SourceOrigin == applicationlifecycle.InstallationSupervisor {
			expectedVersion = ""
		}
		owner, err := appsetup.VerifyHomeAssistantExistingOwner(ctx, nil, observed.Endpoint, grant.AccessToken, expectedVersion)
		if err != nil {
			return applicationlifecycle.AdoptionPlan{}, fmt.Errorf("missing_native_grant: existing native Owner grant could not be verified: %w", err)
		}
		if owner.UserID != observed.NativeOwnerRef {
			return applicationlifecycle.AdoptionPlan{}, errors.New("source_identity_conflict: authenticated native Owner does not belong to the inspected source account store")
		}
		verifiedOwnerRef = owner.UserID
		verifiedOwnerVersion = owner.Version
	} else {
		if err := nativehost.ProbeAdoptedApplicationHealth(ctx, profile.ProfileRef, observed.Endpoint); err != nil {
			return applicationlifecycle.AdoptionPlan{}, err
		}
	}
	final, err := nativehost.InspectApplicationAdoption(ctx, o.containerID, *contract.Adoption, true)
	if err != nil {
		return applicationlifecycle.AdoptionPlan{}, err
	}
	if !final.Source.Equal(observed.Source) {
		return applicationlifecycle.AdoptionPlan{}, errors.New("stale_revision: application changed during source assessment; inspect again")
	}
	// If the live authenticated Home Assistant API disagrees with the version
	// reported from /config, retain the version and settings as explicitly
	// unknown rather than propagating an unproven version claim.
	if final.Source.Instance != nil && final.Source.Instance.Version != "" && verifiedOwnerVersion != "" && final.Source.Instance.Version != verifiedOwnerVersion {
		final.Source.Instance.Version = ""
		if final.Contents != nil {
			final.Contents.Settings = nil
			if final.Contents.Unproven == nil {
				final.Contents.Unproven = map[string]string{}
			}
			final.Contents.Unproven["setting"] = "version_differs"
		}
	}
	contentsDigest, err := final.Contents.Digest()
	if err != nil {
		return applicationlifecycle.AdoptionPlan{}, err
	}
	plan, err := applicationlifecycle.NewAdoptionPlan(contract, final.Source, verifiedOwnerRef, contentsDigest)
	plan.Contents = final.Contents
	return plan, err
}

func executeApplication(ctx context.Context, workspace, workload, verb string, o applicationOptions) (any, error) {
	contract, err := loadAdoptionContract(workspace, workload)
	if err != nil {
		return nil, err
	}
	store := applicationlifecycle.Store{Workspace: workspace}
	authority := applicationlifecycle.Authority{PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash, LifecycleVersion: contract.Version, PackageRef: contract.PackageRef}
	if verb == "inspect" {
		return inspectApplicationPlan(ctx, workspace, contract, o)
	}
	if verb == "verify" {
		if _, pending, err := store.PendingAdoptionRelease(workload); err != nil {
			return nil, err
		} else if pending {
			return nil, errors.New("operation_conflict: an interrupted application release is pending; complete release before verifying")
		}
		receipt, bound, err := store.AdoptionBinding(workload)
		if err != nil {
			return nil, err
		}
		if !bound {
			return nil, errors.New("application has no verified adoption binding")
		}
		if o.containerID != "" && o.containerID != receipt.Result.Source.ContainerID {
			return nil, errors.New("source_identity_conflict: requested source differs from adoption binding")
		}
		if receipt.Result.Authority != authority {
			return nil, errors.New("stale_revision: adoption binding belongs to another resolved authority")
		}
		o.containerID = receipt.Result.Source.ContainerID
		plan, err := inspectApplicationPlan(ctx, workspace, contract, o)
		if err != nil {
			return nil, err
		}
		// The parts may be updated after the adoption; the source may not change.
		adopted, err := applicationlifecycle.NewAdoptionPlan(contract, plan.Source, plan.VerifiedOwnerRef, receipt.Result.ContentsDigest)
		if err != nil {
			return nil, err
		}
		if !plan.Source.Equal(receipt.Result.Source) || plan.VerifiedOwnerRef != receipt.Result.VerifiedOwnerRef || adopted.PlanDigest != receipt.Result.PlanDigest {
			return nil, errors.New("stale_revision: adopted source or native Owner changed")
		}
		return map[string]any{"schemaVersion": applicationlifecycle.AdoptionSchemaVersion, "apiVersion": "stackkit.application-adoption-verification/v1", "signatureVerified": true, "receipt": receipt, "currentSource": plan.Source}, nil
	}
	if !o.approved {
		return nil, errors.New("owner_approval_required: application operation requires --owner-approve")
	}
	if verb == "release" && strings.TrimSpace(o.adoptionID) == "" {
		return nil, errors.New("stale_revision: application release requires --adoption-id")
	}
	if verb == "control" && o.action != "start" && o.action != "stop" && o.action != "restart" {
		return nil, errors.New("unsupported application power action")
	}
	var result applicationlifecycle.AdoptionReceipt
	err = withLifecycleMutation(workspace, "application "+verb, func() error {
		current, err := loadAdoptionContract(workspace, workload)
		if err != nil {
			return err
		}
		if current.PlanHash != contract.PlanHash || current.ContractHash != contract.ContractHash || current.AdoptionBaselinePlanHash != contract.AdoptionBaselinePlanHash {
			return errors.New("stale_revision: application authority changed before mutation")
		}
		state, err := store.Load(contract)
		if err != nil {
			return err
		}
		if verb != "release" {
			if _, pending, err := store.PendingAdoptionRelease(workload); err != nil {
				return err
			} else if pending {
				return errors.New("operation_conflict: an interrupted application release is pending; complete release before any other application operation")
			}
		}
		grantID := ""
		if verb == "release" {
			grantID, err = store.AdoptionGrantID(workload)
			if err != nil {
				return err
			}
			if grantID == "" {
				return errors.New("application has no verified adoption binding")
			}
			if grantID != o.adoptionID {
				return errors.New("stale_revision: adoption binding belongs to a different adoption grant")
			}
		}
		for _, op := range state.Operations {
			if o.operationID != "" && op.ID == o.operationID && op.Status == applicationlifecycle.StatusSucceeded {
				receipt, _, err := store.AdoptionBinding(workload)
				if err != nil {
					return err
				}
				if (verb == "release" || verb == "control") && o.containerID != "" && receipt.Result.Source.ContainerID != o.containerID {
					return errors.New("source_identity_conflict: requested source differs from adoption binding")
				}
				if receipt.Result.OperationID != o.operationID || op.OperationRef != "stackkit.application."+verb || (verb == "adopt" && (receipt.Result.PlanDigest != o.planDigest || receipt.Result.Source.ContainerID != o.containerID)) || (verb == "control" && receipt.Result.Action != o.action) {
					return errors.New("operation_conflict: idempotency key belongs to different application intent")
				}
				result = receipt
				return nil
			}
		}
		binding, bound, err := store.AdoptionBinding(workload)
		if err != nil {
			return err
		}
		alreadyReleased := !bound && binding.Result.Status == "released"
		if (bound || (verb == "release" && alreadyReleased)) && verb != "adopt" && o.containerID != "" && o.containerID != binding.Result.Source.ContainerID {
			return errors.New("source_identity_conflict: requested source differs from adoption binding")
		}
		var adopted applicationlifecycle.AdoptionResult
		if verb == "adopt" {
			if bound {
				// The owner's own update replaces the container. Its record cannot
				// be released through a container that is gone, so the newly
				// reviewed and approved one takes its place.
				gone, err := nativehost.AdoptedContainerGone(ctx, binding.Result.Source.ContainerID)
				if err != nil {
					return err
				}
				if !gone {
					return errors.New("operation_conflict: application already has an adopted source; release it before another adoption")
				}
			}
			plan, err := inspectApplicationPlan(ctx, workspace, contract, o)
			if err != nil {
				return err
			}
			if plan.Mode != applicationlifecycle.AdoptionModeInPlace {
				return errors.New("unsupported_source: Home Assistant managed by a Supervisor can only be read")
			}
			if plan.PlanDigest != o.planDigest {
				return errors.New("stale_revision: reviewed adoption plan no longer matches source and resolved authority")
			}
			adopted = applicationlifecycle.AdoptionResult{APIVersion: "stackkit.application-adoption-result/v1", Authority: plan.Authority, WorkloadRef: workload, ProfileRef: plan.ProfileRef, Mode: plan.Mode, ContentsDigest: plan.ContentsDigest, PlanDigest: plan.PlanDigest, Source: plan.Source, OwnedFields: plan.OwnedFields, PreservedFields: plan.PreservedFields, AdmittedOperations: plan.AdmittedOperations, VerifiedOwnerRef: plan.VerifiedOwnerRef, Notices: plan.Notices, Status: "verified"}
		} else {
			if !bound && !(verb == "release" && alreadyReleased) {
				return errors.New("application has no verified adoption binding")
			}
			adopted = binding.Result
			switch verb {
			case "release":
				// The signed receipt alone names what ends, and a release changes
				// nothing on the source. It must stay possible after another
				// StackKits version resolves a new plan, and repeating it for an
				// already-released container confirms release without touching
				// the installation. The receipt records the authority that ended it.
				adopted.Status = "released"
				adopted.Authority = authority
			case "control":
				boundPlan, err := applicationlifecycle.NewAdoptionPlan(contract, adopted.Source, adopted.VerifiedOwnerRef, adopted.ContentsDigest)
				if err != nil {
					return err
				}
				if boundPlan.PlanDigest != adopted.PlanDigest {
					return errors.New("stale_revision: retained stack baseline differs from adopted lifecycle binding")
				}
				if adopted.Authority != authority {
					return errors.New("stale_revision: adopted lifecycle authority changed")
				}
			default:
				return errors.New("unsupported application operation")
			}
			// The latest verified receipt is the owner's intent. Re-read it
			// under the lifecycle lock before creating or resuming a restart.
			if verb == "control" && o.action == "restart" && (adopted.Action == "stop" || adopted.PowerState == "stopped") {
				return errors.New("application_stopped_by_owner: an explicit start is required after an owner stop")
			}
		}
		id := o.operationID
		if id == "" {
			id, err = applicationlifecycle.NewOperationID("stackkit.application." + verb)
			if err != nil {
				return err
			}
		}
		// A failed attempt is safe to retry: adoption/release have no source
		// writes. A dispatched control only reconciles; it never redispatches.
		resumed := false
		dispatched := false
		var dispatchStarted time.Time
		intent, err := applicationlifecycle.AdoptionIntentDigest(verb, o.action, o.adoptionID, adopted)
		if err != nil {
			return err
		}
		for _, op := range state.Operations {
			if op.ID == id {
				if op.OperationRef != "stackkit.application."+verb || op.IntentDigest != intent {
					return errors.New("operation_conflict: operation belongs to another application action")
				}
				if op.Status == applicationlifecycle.StatusFailed {
					if state.CurrentOperation != op.ID {
						return errors.New("operation_conflict: operation was superseded by a newer application action")
					}
					// A refused restart stays refused for this ID even if the
					// native owner has brought the container back up since.
					if verb == "control" && o.action == "restart" && !op.Dispatched && strings.HasPrefix(op.LastError, nativehost.AdoptedApplicationNotRunning+":") {
						return errors.New(op.LastError)
					}
					_, err = store.Transition(contract, applicationlifecycle.TransitionRequest{ID: id, Status: applicationlifecycle.StatusRunning})
					if err != nil {
						return err
					}
				} else if op.Status == applicationlifecycle.StatusRunning {
					// Resume as the operation's owner; refuses while another live
					// process still runs it.
					if err = store.ClaimRunningOperation(contract, id); err != nil {
						return err
					}
				}
				if op.Status != applicationlifecycle.StatusRunning && op.Status != applicationlifecycle.StatusFailed {
					return errors.New("operation_conflict: operation requires reconciliation")
				}
				resumed = true
				dispatched = op.Dispatched
				dispatchStarted = op.StartedAt
			}
		}
		if !resumed {
			if _, err = store.Begin(contract, applicationlifecycle.BeginRequest{ID: id, Stage: "adopt", OperationRef: "stackkit.application." + verb, IntentDigest: intent}); err != nil {
				return err
			}
		}
		fail := func(cause error) error {
			_, journalErr := store.Transition(contract, applicationlifecycle.TransitionRequest{ID: id, Status: applicationlifecycle.StatusFailed, LastError: cause.Error()})
			return errors.Join(cause, journalErr)
		}
		if verb == "control" {
			var observation nativehost.AdoptionObservation
			if dispatched {
				observation, err = nativehost.InspectApplicationAdoption(ctx, adopted.Source.ContainerID, *contract.Adoption, false)
				if err == nil && (observation.Source.Revision != adopted.Source.Revision || observation.Running != (o.action != "stop") || (o.action == "restart" && !observation.StartedAt.After(dispatchStarted))) {
					err = errors.New("outcome_unknown: retained application control was dispatched; observed source does not prove its intended result; read-only reconciliation cannot repeat it")
				}
			} else {
				observation, err = nativehost.ControlAdoptedApplication(ctx, *contract.Adoption, adopted.Source, o.action, func() error {
					return store.MarkAdoptionDispatch(contract, id, intent)
				})
			}
			if err != nil {
				return fail(err)
			}
			adopted.Action = o.action
			adopted.PowerState = "stopped"
			if observation.Running {
				adopted.PowerState = "running"
			}
		}
		adopted.OperationID = id
		adopted.VerifiedAt = time.Now().UTC()
		result, err = store.SaveAdoptionResult(contract, adopted)
		if err != nil {
			return fail(err)
		}
		_, err = store.Transition(contract, applicationlifecycle.TransitionRequest{ID: id, Status: applicationlifecycle.StatusSucceeded, Evidence: []applicationlifecycle.Evidence{result.Evidence}, Now: adopted.VerifiedAt})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("application %s: %w", verb, err)
	}
	return result, nil
}

type applicationFailure struct {
	cause                     error
	reason, message, guidance string
}

func (e *applicationFailure) Error() string { return e.cause.Error() }
func (e *applicationFailure) Unwrap() error { return e.cause }
func (e *applicationFailure) ActionableError() actionableerror.Contract {
	if e.reason == "application_stopped_by_owner" || e.reason == nativehost.AdoptedApplicationNotRunning {
		return actionableerror.New("stackkit_command_failed", e.reason, e.message, []string{e.guidance}, false)
	}
	return actionableerror.New("stackkit_command_failed", e.reason, e.message, []string{e.guidance, "The application remains under its native ownership; no successful adoption is inferred."}, false)
}

func applicationCommandError(err error) error {
	if err == nil {
		return nil
	}
	for _, detail := range []struct{ reason, message, guidance string }{
		{"application_stopped_by_owner", "The owner stopped this adopted application.", "Leave it stopped until the owner explicitly requests a start."},
		{nativehost.AdoptedApplicationNotRunning, "The adopted container was stopped when this restart was requested.", "Check why it stopped. If it is still stopped, request an explicit start from the owner. Use a new operation ID for a new restart."},
		{"unsupported_source", "The existing application is outside the supported adoption profile.", "Use an admitted official container for a supported First-Class profile (smart-home/Home Assistant, vault/Vaultwarden, or files/Cloudreve) with one exclusive persistent data mount, non-privileged runtime, and supported listener or host networking."},
		{"missing_native_grant", "The existing native Owner grant is missing, private custody is invalid, or authentication could not be verified.", "Place a current existing native Owner accessToken in the private workspace-relative --owner-file; keep native sign-in and token issuance in the application."},
		{"source_identity_conflict", "The inspected application does not match the approved source identity.", "Select the full immutable container ID, exact admitted image and matching native Owner, then inspect again."},
		{"stale_revision", "The application or resolved lifecycle authority changed after approval.", "Inspect the current source and authority and review the new plan digest before a new adoption attempt."},
		{"operation_conflict", "The operation identifier belongs to another application intent or needs reconciliation.", "Reconcile the existing operation before approving another action; do not reuse its identifier for different intent."},
		{"outcome_unknown", "A retained application control dispatch has no proven outcome.", "Read back the retained operation and exact source. Do not repeat the dispatched power action."},
		{"missing_preservation_evidence", "Preservation of the existing application could not be proved.", "Restore readable supported configuration and exclusive source access, then inspect again."},
		{"source_unavailable", "The existing application is unavailable for authenticated inspection.", "Restore the native application to its running state, then inspect it again."},
		{"owner_approval_required", "The application operation has no explicit Owner approval.", "Review the exact application intent and submit --owner-approve for that operation."},
	} {
		if strings.Contains(err.Error(), detail.reason+":") {
			return &applicationFailure{err, detail.reason, detail.message, detail.guidance}
		}
	}
	return &applicationFailure{err, "application_adoption_unavailable", "The application adoption operation could not be verified.", "Inspect the canonical selected application lifecycle, local Owner custody and current supported source before retrying."}
}
