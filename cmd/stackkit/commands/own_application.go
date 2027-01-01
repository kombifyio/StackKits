package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	agentdocs "github.com/kombifyio/stackkits/docs/agent"
	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/crypto/decisionreceipt"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

func init() {
	appCmd.AddCommand(newOwnApplicationCommand())
	raw, _ := agentdocs.FS.ReadFile("homelab-agent.md")
	agentPromptBodies["homelab-agent"] = string(raw)
}
func newOwnApplicationCommand() *cobra.Command {
	var action, name, document, installationFile, operation, review, resolvedImage, resolvedImagesFile, secretsFile, imageTag, service, capabilityFile, checkpoint, imageIdentityFile, imageAdmissionFile, canaryOutcomeFile, restoreResult string
	var dry, approved, deleteData, keepSecrets, outputJSON, allowMajor bool
	var adoption ownApplicationAdoptionFlags
	c := &cobra.Command{Use: "own", Short: "Render or operate one Homelab-owned container or Compose project on this node, or adopt an existing container (--from-container)", Annotations: map[string]string{noDeployObservabilityAnnotation: "true"}, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		reverseRequested := imageAdmissionFile != "" || canaryOutcomeFile != ""
		if reverseRequested {
			failReverse := func(code string, err error) error {
				return writeOwnApplicationReverseFailure(cmd, name, operation, code, err)
			}
			if imageAdmissionFile == "" || canaryOutcomeFile == "" {
				return failReverse(ownAppReasonInvalidRequest, errors.New("--image-admission-file and --canary-outcome-file must be supplied together"))
			}
			if action != "rollback" || adoption.container != "" || adoption.release || adoption.restore || document != "" || secretsFile != "" || resolvedImage != "" || resolvedImagesFile != "" || imageTag != "" || checkpoint != "" || imageIdentityFile != "" || decisionReceiptPresented() {
				return failReverse(ownAppReasonInvalidRequest, errors.New("--image-admission-file and --canary-outcome-file reverse an unhealthy stateless image update under --action rollback without document, secrets, tag, checkpoint, adoption or decision-receipt flags"))
			}
		}
		if imageIdentityFile != "" && (action != "update" || adoption.container != "" || adoption.release || adoption.restore) {
			return writeOwnApplicationFailure(cmd, action, name, imageTag != "", ownAppReasonInvalidRequest, errors.New("--image-identity-file belongs to an image update"))
		}
		if adoption.container != "" || adoption.release || adoption.restore || adoption.into != "" {
			if cmd.Flags().Changed("action") || document != "" || secretsFile != "" || resolvedImage != "" || resolvedImagesFile != "" || review != "" || dry || deleteData || keepSecrets || decisionReceiptPresented() {
				return errors.New("--from-container takes --phase, --name, --plan-digest, --operation-id and --owner-approve; it renders its own document")
			}
			return runOwnApplicationAdoption(cmd, adoption, name, installationFile, operation, approved)
		}
		// Every refusal below writes one result with a stable reasonCode.
		fail := func(code string, err error) error {
			if reverseRequested {
				return writeOwnApplicationReverseFailure(cmd, name, operation, code, err)
			}
			return writeOwnApplicationFailure(cmd, action, name, imageTag != "" || checkpoint != "" || action == ownApplicationRestoreData, code, err)
		}
		if action == "trial" {
			return runOwnApplicationTrial(cmd, name, document, fail)
		}
		if adoption.phase != "" || adoption.planDigest != "" || adoption.adoptComposeProject || adoption.httpService != "" {
			return fail(ownAppReasonInvalidRequest, errors.New("--phase, --plan-digest, --adopt-compose-project and --http-service belong to --from-container"))
		}
		integrationChanged := cmd.Flags().Changed("enable-security-observability") || cmd.Flags().Changed("enable-monitoring-integration")
		if integrationChanged && action != "update" {
			return fail(ownAppReasonInvalidRequest, errors.New("--enable-security-observability and --enable-monitoring-integration belong to --from-container or --action update"))
		}
		if imageTag != "" && (action != "update" || document != "" || secretsFile != "" || resolvedImagesFile != "" || installationFile != "") {
			return fail(ownAppReasonInvalidRequest, errors.New("--image-tag is a tag update of the application's own image: --action update without --document, --secrets-file, --resolved-images-file or --installation-file"))
		}
		if (allowMajor || service != "") && imageTag == "" {
			return fail(ownAppReasonInvalidRequest, errors.New("--allow-major and --service belong to --image-tag"))
		}
		if action == "discard-checkpoint" && checkpoint == "" {
			return fail(ownAppReasonInvalidRequest, errors.New("--action discard-checkpoint names the checkpoint with --checkpoint"))
		}
		if checkpoint != "" && (action != "rollback" && action != "discard-checkpoint" || document != "" || secretsFile != "" || resolvedImage != "" || resolvedImagesFile != "" || installationFile != "") {
			return fail(ownAppReasonInvalidRequest, errors.New("--checkpoint names a tag update's data checkpoint: --action rollback or discard-checkpoint without a document, secrets, resolved images or installation file"))
		}
		if (action == ownApplicationRestoreData) != (restoreResult != "") || restoreResult != "" && (document != "" || secretsFile != "" || resolvedImage != "" || resolvedImagesFile != "" || installationFile != "" || deleteData || keepSecrets) {
			return fail(ownAppReasonInvalidRequest, errors.New("--action restore-data takes the staged backup as --restore-result, without a document, secrets, resolved images, installation file or removal flags"))
		}
		receipted := false
		if decisionReceiptPresented() {
			if action != "remove" || !deleteData || dry {
				return fail(ownAppReasonDecisionReceipt, refuseDecisionReceipt("a decision receipt covers only removing an own application with --delete-data, and never a dry run"))
			}
			var err error
			receipted, err = admitDecisionReceipt(func() (decisionreceipt.Request, error) {
				return ownApplicationDecisionRequest(getWorkDir(), name, operation, review, keepSecrets)
			})
			if err != nil {
				return fail(ownAppReasonDecisionReceipt, err)
			}
		}
		req := ownapplication.Request{Action: action, Name: name, OperationID: operation, ReviewDigest: review, DryRun: dry, OwnerApproved: approved || receipted, DeleteData: deleteData, KeepSecrets: keepSecrets, ResolvedImage: resolvedImage, Checkpoint: checkpoint}
		if imageIdentityFile != "" {
			raw, err := readAdvancedRegular(resolvePathFromWorkDir(getWorkDir(), imageIdentityFile), 2<<20, "image identity bundle")
			if err != nil {
				return fail(ownapplication.ReasonIdentityRefused, err)
			}
			req.ImageIdentity = &ownapplication.ImageIdentityEvidence{Bundle: raw}
			if err := req.ImageIdentity.Validate(); err != nil {
				return fail(ownapplication.ReasonIdentityRefused, err)
			}
		}
		if document != "" {
			raw, err := readOwnApplicationDocument(document)
			if err != nil {
				return fail(ownAppReasonDocumentInvalid, err)
			}
			a, err := contract.Parse(raw)
			if err != nil {
				return fail(ownAppReasonDocumentInvalid, err)
			}
			// Only the reviewed adoption creates a v4 application: its
			// adoptedFrom and published ports come from the observed container,
			// never from a hand-written document. Update keeps both immutable.
			if a.IsAdopted() && action == "create" {
				return fail(ownAppReasonDocumentInvalid, errors.New("a homelab.own-application/v4 application is created only by --from-container adoption"))
			}
			if integrationChanged {
				applyOwnApplicationIntegrationFlags(cmd, &a, adoption)
			}
			req.Application = &a
		} else if integrationChanged && action == "update" && imageTag == "" {
			state, e := ownapplication.Load(getWorkDir())
			if e != nil {
				return fail(ownAppReasonCustody, e)
			}
			record, exists := state.Applications[name]
			if !exists || record.State == "removed" {
				return fail(ownAppReasonActionRefused, errors.New("own application is absent"))
			}
			updated := record.Bundle.Application
			applyOwnApplicationIntegrationFlags(cmd, &updated, adoption)
			req.Application = &updated
		}
		if resolvedImagesFile != "" {
			raw, e := readOwnApplicationDocument(resolvedImagesFile)
			if e != nil {
				return fail(ownAppReasonResolvedImages, errors.New("resolved own-application images unavailable"))
			}
			if contract.Decode(raw, &req.ResolvedImages) != nil {
				return fail(ownAppReasonResolvedImages, errors.New("resolved own-application images must be a JSON object of service names and digests"))
			}
			clear(raw)
		}
		if secretsFile != "" {
			info, e := os.Lstat(secretsFile)
			if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return fail(ownAppReasonSecretInput, errors.New("secrets-file must be a private regular file (0600 or stricter)"))
			}
			raw, e := readOwnApplicationDocument(secretsFile)
			if e != nil {
				return fail(ownAppReasonSecretInput, errors.New("private own-application secret input unavailable"))
			}
			if contract.Decode(raw, &req.SecretMaterial) != nil {
				return fail(ownAppReasonSecretInput, errors.New("private secret input must be a JSON object of environment keys and values"))
			}
			clear(raw)
		}
		var i contract.Installation
		var helperImage, planHash string
		if installationFile != "" {
			if !dry {
				return fail(ownAppReasonInvalidRequest, errors.New("--installation-file is inspection-only and requires --dry-run"))
			}
			raw, err := readOwnApplicationDocument(installationFile)
			if err != nil {
				return fail(ownAppReasonInstallation, err)
			}
			if err = contract.Decode(raw, &i); err != nil {
				return fail(ownAppReasonInstallation, err)
			}
		} else {
			authority, err := inspectNativeV2AppliedAuthority(commandContext(cmd), getWorkDir(), specFile)
			if err != nil {
				return fail(ownAppReasonInstallation, fmt.Errorf("own application requires an installed and verified Direct Compose node: %w", err))
			}
			if err = checkOwnApplicationCollisions(authority, name, req.Application); err != nil {
				return fail(ownAppReasonNameCollision, err)
			}
			if !dry && ownApplicationLifecycleAction(action) {
				if err = admitOwnApplicationLifecycle(authority, capabilityFile, name, action, operation, review); err != nil {
					return fail(ownAppReasonCapability, err)
				}
			} else if capabilityFile != "" {
				return fail(ownAppReasonInvalidRequest, errors.New("--capability admits an executed start, stop, restart, update, rollback, restore-data or discard-checkpoint on a managed node only"))
			}
			if i, err = ownApplicationInstallation(authority); err != nil {
				return fail(ownAppReasonInstallation, err)
			}
			if action == ownApplicationRestoreData {
				return runOwnApplicationDataRestore(cmd, authority, i, ownapplication.DataRestoreRequest{Name: name, RestoreResultID: strings.TrimSpace(restoreResult), DryRun: dry, OperationID: operation, ReviewDigest: review, OwnerApproved: approved}, fail)
			}
			if action == "create" || action == "update" || action == "rollback" {
				state, e := ownapplication.Load(getWorkDir())
				if e != nil {
					return fail(ownAppReasonCustody, e)
				}
				hasVolume := req.Application != nil && req.Application.HasVolume() || state.Applications[name].Bundle.Application.HasVolume()
				if hasVolume {
					if e = requireOwnApplicationBackupCoverage(authority); e != nil {
						return fail(ownAppReasonBackupCoverage, e)
					}
					// A tag update checkpoints the data with the installed backup
					// helper; without it the update fails closed before stopping.
					if imageTag != "" && !dry {
						if helperImage, e = ownAdoptionHelperImage(authority); e != nil {
							return fail(ownapplication.ReasonCheckpoint, e)
						}
						planHash = authority.Plan.Binding().PlanHash
					}
				}
			}
		}
		if imageTag != "" {
			return runOwnApplicationImageUpdate(cmd, i, ownapplication.ImageUpdateRequest{Name: name, Service: service, Tag: imageTag, AllowMajor: allowMajor, DryRun: dry, ResolvedImage: resolvedImage, OperationID: operation, ReviewDigest: review, OwnerApproved: approved, HelperImage: helperImage, PlanHash: planHash, ImageIdentity: req.ImageIdentity})
		}
		if action == "discard-checkpoint" {
			return writeOwnApplicationUpdateResult(cmd, func() (ownapplication.ImageUpdateResult, error) {
				return ownapplication.DiscardCheckpoint(commandContext(cmd), getWorkDir(), req)
			})
		}
		if checkpoint != "" {
			return runOwnApplicationCheckpointRollback(cmd, i, req)
		}
		if reverseRequested {
			admissionRaw, err := readAdvancedRegular(resolvePathFromWorkDir(getWorkDir(), imageAdmissionFile), 1<<20, "image admission receipt")
			if err != nil {
				return fail(ownapplication.ReasonAdmissionInvalid, err)
			}
			var admission ownapplication.ImageAdmission
			if err := decodeStrictSingleJSON(admissionRaw, &admission); err != nil {
				return fail(ownapplication.ReasonAdmissionInvalid, fmt.Errorf("invalid image admission receipt: %w", err))
			}
			canaryRaw, err := readAdvancedRegular(resolvePathFromWorkDir(getWorkDir(), canaryOutcomeFile), 1<<20, "canary outcome")
			if err != nil {
				return fail(ownapplication.ReasonCanaryRefused, err)
			}
			var canary ownapplication.CanaryOutcome
			if err := decodeStrictSingleJSON(canaryRaw, &canary); err != nil {
				return fail(ownapplication.ReasonCanaryRefused, fmt.Errorf("invalid canary outcome: %w", err))
			}
			return runOwnApplicationImageReverse(cmd, i, ownapplication.ReverseRequest{
				Name:          name,
				Admission:     &admission,
				Canary:        canary,
				OperationID:   operation,
				ReviewDigest:  review,
				OwnerApproved: approved,
				DryRun:        dry,
			})
		}
		result, err := ownapplication.Execute(commandContext(cmd), getWorkDir(), i, req)
		if err != nil {
			return fail("", err)
		}
		// The public operation always returns its versioned result, including the
		// review digest and signed custody operation; --json is accepted explicitly.
		_ = outputJSON
		if ownapplication.Mutating(action) && !dry {
			runAutomaticBackupBaseline(commandContext(cmd), getWorkDir())
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	c.Flags().StringVar(&action, "action", "render", "create, update, rollback, start, stop, restart, remove, status, logs, render, restore-data (put its data back from a staged backup), discard-checkpoint or trial (start a document in isolation, report whether it works and remove everything again)")
	c.Flags().StringVar(&name, "name", "", "Application DNS name, without the reserved own- prefix")
	c.Flags().StringVar(&document, "document", "", "Homelab own-application/v5 JSON document (1 to 8 services, start commands, several volumes, configuration files and web addresses), or the earlier v1, v2 or v3 (outbound Internet requires the managed host firewall)")
	c.Flags().StringVar(&installationFile, "installation-file", "", "Offline installation context; dry-run only")
	c.Flags().StringVar(&resolvedImage, "resolved-image", "", "Exact digest from dry review; required for executing a tagged image")
	c.Flags().StringVar(&resolvedImagesFile, "resolved-images-file", "", "JSON object of service and digest pairs from dry review; required for executing a tagged image of a project or an own-application/v5 document")
	c.Flags().StringVar(&secretsFile, "secrets-file", "", "Private JSON environment-key/value input for application-scoped custody (a project and an own-application/v5 document use <service>.<KEY> slots); never the values a v5 document lets the node make")
	c.Flags().BoolVar(&keepSecrets, "keep-secrets", false, "On remove only: retain secrets with the retained named volumes")
	c.Flags().StringVar(&operation, "operation-id", "", "Stable identity of this exact reviewed mutation")
	c.Flags().StringVar(&review, "review-digest", "", "Exact review digest returned by dry-run of this action")
	c.Flags().BoolVar(&dry, "dry-run", false, "Review inputs and render only; no Docker or custody writes")
	c.Flags().BoolVar(&approved, "owner-approve", false, "Approve this exact local operation")
	c.Flags().BoolVar(&deleteData, "delete-data", false, "Delete every named volume of the application on remove; default retains them in backup")
	c.Flags().BoolVar(&outputJSON, "json", false, "Return the versioned result as JSON")
	c.Flags().StringVar(&imageIdentityFile, "image-identity-file", "", "Sigstore bundle for a stateless one-container image change; required with installed node image trust or retained image admission")
	c.Flags().StringVar(&imageAdmissionFile, "image-admission-file", "", "Rollback reversal: ImageAdmission JSON receipt from the stateless image update to reverse (requires --action rollback and --canary-outcome-file)")
	c.Flags().StringVar(&canaryOutcomeFile, "canary-outcome-file", "", "Rollback reversal: authorized failed CanaryOutcome JSON evidence for reversing an unhealthy stateless image update (requires --action rollback and --image-admission-file)")
	c.Flags().StringVar(&imageTag, "image-tag", "", "Update only: move a one-container application, or one service of a homelab.own-application/v5 application (--service), to this newer version tag of its own image (re-resolved before stopping, data checkpoint, verify, automatic rollback of image and data)")
	c.Flags().StringVar(&service, "service", "", "With --image-tag: the service of a homelab.own-application/v5 application to update; required when it has several. Every other service keeps its exact image")
	c.Flags().BoolVar(&allowMajor, "allow-major", false, "With --image-tag: admit a different major version, or a running image that names no version; never a downgrade or another variant")
	c.Flags().StringVar(&checkpoint, "checkpoint", "", "Rollback: restore the data checkpoint this tag update operation took, then return to its prior image; discard-checkpoint: remove its retained copy")
	c.Flags().StringVar(&restoreResult, "restore-result", "", "restore-data: ID (sha256:…) of the staged result stackkit backup restore returned; only this application's data goes back, with a data checkpoint, verification and automatic return")
	c.Flags().StringVar(&capabilityFile, "capability", "", "Managed node: Homelab capability (own-application.lifecycle) for an executed start, stop, restart, update, rollback, restore-data or discard-checkpoint")
	c.Flags().StringVar(&adoption.container, "from-container", "", "Stack it: adopt this existing container (ID or name) StackKits did not install, rebuilt as an own application")
	c.Flags().StringVar(&adoption.into, "into", "", "With --from-container: copy the data of this Vaultwarden container into the installed, still empty vault instead of rebuilding the container. The only value is vault; takes --phase plan, adopt or verify and no --name or rebuild option")
	c.Flags().StringVar(&adoption.phase, "phase", "", "Adoption phase: inspect, plan, adopt or verify")
	c.Flags().StringVar(&adoption.planDigest, "plan-digest", "", "Exact adoption plan digest returned by --phase plan; required for --phase adopt")
	c.Flags().BoolVar(&adoption.release, "release-original", false, "Remove the stopped original of an adopted container (requires --owner-approve); never automatic")
	c.Flags().BoolVar(&adoption.restore, "restore-original", false, "Within 7 days of adoption: remove the rebuilt application and start the original again (requires --owner-approve)")
	c.Flags().StringArrayVar(&adoption.secretEnv, "secret-env", nil, "Adoption: also classify this environment variable as a credential (repeatable); every value is hidden anyway")
	c.Flags().BoolVar(&adoption.noOutbound, "no-outbound", false, "Adopt without outbound Internet; published host ports stay and only answer connections made to them")
	c.Flags().IntVar(&adoption.httpPort, "http-port", 0, "Adoption: the container's web port when it exposes several")
	c.Flags().BoolVar(&adoption.adoptComposeProject, "adopt-compose-project", false, "Adoption: adopt all services (2..8) of the container's Compose project as a homelab.own-application/v3 project, or as v5 when a service keeps several data mounts")
	c.Flags().StringVar(&adoption.httpService, "http-service", "", "Adoption (--adopt-compose-project): the Compose service that serves the routed HTTP port when multiple candidates exist")
	c.Flags().IntVar(&adoption.memoryMiB, "memory-mib", 0, "Adoption: memory limit (64..8192 MiB; default the original's limit or 2048)")
	c.Flags().Float64Var(&adoption.cpus, "cpus", 0, "Adoption: CPU limit (0.1..4; default the original's limit or 2)")
	c.Flags().BoolVar(&adoption.securityObservability, "enable-security-observability", false, "Opt into Guard update & CVE observability and vulnerability notifications for this stacked application (default false)")
	c.Flags().BoolVar(&adoption.monitoringIntegration, "enable-monitoring-integration", false, "Opt into native integration with the active monitoring stack (Uptime Kuma / OTel hooks, default false)")
	addDecisionReceiptFlags(c)
	c.AddCommand(newOwnApplicationImageTrustCommand())
	return c
}

// ownApplicationDecisionRequest is the first-slice request removing one own
// application with its data presents to a decision receipt
// (docs/DECISION-RECEIPTS.md, "Binding definition"). The review digest of the
// dry run is the plan digest: the removal itself refuses a review digest that
// differs from the exact action, document, installation and current revision,
// so the receipt binds the reviewed removal that runs.
func ownApplicationDecisionRequest(workspace, name, operationID, reviewDigest string, keepSecrets bool) (decisionreceipt.Request, error) {
	plan, err := decisionPlanDigest("--review-digest", reviewDigest)
	if err != nil {
		return decisionreceipt.Request{}, err
	}
	revision, err := decisionReceiptRevision(workspace)
	if err != nil {
		return decisionreceipt.Request{}, err
	}
	name = strings.TrimSpace(name)
	return decisionreceipt.Request{
		Operation:  decisionreceipt.OperationApplicationRemove,
		Target:     decisionreceipt.Target{Kind: decisionreceipt.TargetOwnApplication, Ref: name},
		Arguments:  decisionreceipt.OwnApplicationRemoveArguments(name, true, keepSecrets, strings.TrimSpace(operationID)),
		PlanSHA256: plan,
		Revision:   revision,
	}, nil
}

type ownApplicationAdoptionFlags struct {
	container, into, phase, planDigest, httpService   string
	release, restore, noOutbound, adoptComposeProject bool
	securityObservability, monitoringIntegration      bool
	secretEnv                                         []string
	httpPort, memoryMiB                               int
	cpus                                              float64
}

func applyOwnApplicationIntegrationFlags(cmd *cobra.Command, app *contract.Application, f ownApplicationAdoptionFlags) {
	var opts contract.IntegrationOptions
	if app.IntegrationOptions != nil {
		opts = *app.IntegrationOptions
	}
	if cmd.Flags().Changed("enable-security-observability") {
		opts.SecurityObservability = f.securityObservability
	}
	if cmd.Flags().Changed("enable-monitoring-integration") {
		opts.MonitoringIntegration = f.monitoringIntegration
	}
	if opts.SecurityObservability || opts.MonitoringIntegration {
		app.IntegrationOptions = &opts
	} else {
		app.IntegrationOptions = nil
	}
}

// runOwnApplicationAdoption runs one phase of "Stack it": an existing
// container rebuilt as an own application under the node's own custody.
func runOwnApplicationAdoption(cmd *cobra.Command, f ownApplicationAdoptionFlags, name, installationFile, operation string, approved bool) error {
	phase := f.phase
	if f.release || f.restore {
		if phase != "" || (f.release && f.restore) {
			return errors.New("--release-original and --restore-original are phases of their own")
		}
		phase = "release-original"
		if f.restore {
			phase = "restore-original"
		}
	}
	if f.into != "" {
		if f.into != applicationimport.VaultWorkload {
			return errors.New("--into accepts only vault")
		}
		for _, flag := range []string{"name", "installation-file", "http-port", "http-service", "adopt-compose-project", "no-outbound", "memory-mib", "cpus", "secret-env", "enable-security-observability", "enable-monitoring-integration"} {
			if cmd.Flags().Changed(flag) {
				return errors.New("--" + flag + " rebuilds a container; --into vault only copies its data")
			}
		}
		if f.planDigest != "" && phase != "adopt" {
			return errors.New("--plan-digest belongs to --phase adopt")
		}
		if f.container == "" {
			return errors.New("--from-container is required")
		}
		return runVaultImport(cmd, phase, ownapplication.AdoptionRequest{Phase: phase, Container: f.container, PlanDigest: f.planDigest, OperationID: operation, OwnerApproved: approved})
	}
	if phase == "" {
		phase = "inspect"
	}
	req := ownapplication.AdoptionRequest{Phase: phase, Container: f.container, Name: name, HTTPPort: f.httpPort, HTTPService: f.httpService, AdoptComposeProject: f.adoptComposeProject, NoOutbound: f.noOutbound, MemoryMiB: f.memoryMiB, CPUs: f.cpus, SecurityObservability: f.securityObservability, MonitoringIntegration: f.monitoringIntegration, PlanDigest: f.planDigest, OperationID: operation, OwnerApproved: approved, SecretEnv: f.secretEnv}
	if f.container == "" {
		return errors.New("--from-container is required")
	}
	if f.planDigest != "" && phase != "adopt" {
		return errors.New("--plan-digest belongs to --phase adopt")
	}
	hooks := ownapplication.AdoptionHooks{}
	switch {
	case phase == "inspect":
		if installationFile != "" {
			return errors.New("--phase inspect needs no installation")
		}
	case installationFile != "":
		if phase != "plan" {
			return errors.New("--installation-file allows only an offline --phase plan")
		}
		raw, err := readOwnApplicationDocument(installationFile)
		if err != nil {
			return err
		}
		if err = contract.Decode(raw, &req.Installation); err != nil {
			return err
		}
		req.Offline = true
	default:
		authority, err := inspectNativeV2AppliedAuthority(commandContext(cmd), getWorkDir(), specFile)
		if err != nil {
			return fmt.Errorf("adoption requires an installed and verified Direct Compose node: %w", err)
		}
		if phase == "plan" || phase == "adopt" {
			if name != "" {
				if err = checkOwnApplicationCollisions(authority, name, nil); err != nil {
					return err
				}
			}
			if req.HelperImage, err = ownAdoptionHelperImage(authority); err != nil {
				return err
			}
		}
		if req.Installation, err = ownApplicationInstallation(authority); err != nil {
			return err
		}
		hooks.BeforeCreate = func(a contract.Application) error {
			if err := checkOwnApplicationCollisions(authority, a.Name, &a); err != nil {
				return err
			}
			if a.HasVolume() {
				return requireOwnApplicationBackupCoverage(authority)
			}
			return nil
		}
		hooks.AfterMutation = func() { runAutomaticBackupBaseline(commandContext(cmd), getWorkDir()) }
	}
	result, err := ownapplication.Adopt(commandContext(cmd), getWorkDir(), req, hooks)
	if err != nil {
		if result.APIVersion != "" {
			_ = json.NewEncoder(cmd.OutOrStdout()).Encode(result)
		}
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
}

// ownAdoptionHelperImage returns the installed, digest-pinned backup helper
// (the kit core's kopia-agent image) that measures, copies and checksums
// adoption data. Adoption never pulls a helper image.
func ownAdoptionHelperImage(a nativeV2AppliedAuthority) (string, error) {
	var plan any
	if err := json.Unmarshal(a.Plan.Canonical(), &plan); err != nil {
		return "", err
	}
	images := map[string]bool{}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if v["id"] == "kopia-agent" {
				if image, ok := v["image"].(map[string]any); ok {
					ref, _ := image["ref"].(string)
					digest, _ := image["digest"].(string)
					if ref != "" && strings.HasPrefix(digest, "sha256:") {
						images[ref+"@"+digest] = true
					}
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(plan)
	if len(images) != 1 {
		return "", errors.New("adoption copies data with the installed backup helper (kopia-agent); the applied plan names none or several")
	}
	for image := range images {
		return image, nil
	}
	return "", nil
}
func readOwnApplicationDocument(name string) ([]byte, error) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(filepath.Dir(absolute))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer transaction.Close()
	raw, _, err := transaction.ReadStableBounded(filepath.Base(absolute), 64<<10)
	return raw, err
}
func ownApplicationInstallation(a nativeV2AppliedAuthority) (contract.Installation, error) {
	installation, err := appliedOwnApplicationInstallation(a)
	if err != nil {
		return contract.Installation{}, err
	}
	if installation.CoreModuleRef == contract.CloudCoreModuleRef {
		if err := nativehost.RequirePrivateCloudRouterAPI(a.WorkspaceRoot); err != nil {
			return contract.Installation{}, err
		}
	}
	return installation, nil
}

func appliedOwnApplicationInstallation(a nativeV2AppliedAuthority) (contract.Installation, error) {
	var p struct {
		Network struct {
			Configuration struct {
				Domain struct {
					Base            string `json:"base"`
					SubdomainPrefix string `json:"subdomainPrefix"`
				} `json:"domain"`
				TLS struct {
					DefaultMode string `json:"defaultMode"`
				} `json:"tls"`
			} `json:"configuration"`
			Routes []json.RawMessage `json:"routes"`
		} `json:"network"`
		Modules []struct {
			ID       string   `json:"id"`
			NodeRefs []string `json:"nodeRefs"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(a.Plan.Canonical(), &p); err != nil {
		return contract.Installation{}, err
	}
	if p.Network.Configuration.Domain.SubdomainPrefix != "" {
		// own-<name>.<domain> would be a name of the shared parent domain.
		return contract.Installation{}, fmt.Errorf("own applications need a domain of this installation alone; its addresses are single names below %s", p.Network.Configuration.Domain.Base)
	}
	home := ""
	exposure := func(core string) string {
		// The only listener of a Cloud Kit server is public, behind the remote
		// Access Gate.
		if core == contract.CloudCoreModuleRef {
			return "remote-private"
		}
		if home == "" {
			home = ownApplicationExposure(a)
		}
		return home
	}
	// The route and its issuer come from the signed applied bundle, with no
	// caller-selected TLS, exposure or daemon endpoint.
	for _, w := range a.AppliedWorkloads {
		deployment, err := nativeAppliedWorkloadDeploymentForBackup(a, w.WorkloadRef)
		if err != nil {
			continue
		}
		route := deployment.Route
		if route.Host == "" || !route.TLSRequired || route.TLSIssuerRef == "" {
			continue
		}
		if deployment.RuntimeAdapter.ID != "standalone-compose" || deployment.NodeRef != a.Owner.Binding.NodeRef || deployment.SiteRef != a.Owner.Binding.SiteRef {
			continue
		}
		domain := p.Network.Configuration.Domain.Base
		if domain == "" {
			continue
		}
		if !strings.HasSuffix(route.Host, "."+domain) {
			continue
		}
		return contract.Installation{Domain: domain, SiteRef: a.Owner.Binding.SiteRef, NodeRef: a.Owner.Binding.NodeRef, CoreModuleRef: route.CoreModuleRef, TLSIssuerRef: route.TLSIssuerRef, TLSProfileRef: route.TLSProfileRef, Exposure: exposure(route.CoreModuleRef)}, nil
	}
	// An application that is planned but not applied still has exact
	// renderer-owned route inputs.
	for _, raw := range p.Network.Routes {
		var route struct {
			Host, ModuleRef, CoreModuleRef string
			TLS                            struct {
				Required              bool
				IssuerRef, ProfileRef string
			}
		}
		if json.Unmarshal(raw, &route) != nil || !route.TLS.Required || route.TLS.IssuerRef == "" {
			continue
		}
		if route.CoreModuleRef == "" {
			route.CoreModuleRef = route.ModuleRef
		}
		if route.CoreModuleRef != contract.HomeCoreModuleRef && route.CoreModuleRef != contract.CloudCoreModuleRef {
			continue
		}
		return contract.Installation{Domain: p.Network.Configuration.Domain.Base, SiteRef: a.Owner.Binding.SiteRef, NodeRef: a.Owner.Binding.NodeRef, CoreModuleRef: route.CoreModuleRef, TLSIssuerRef: route.TLS.IssuerRef, TLSProfileRef: route.TLS.ProfileRef, Exposure: exposure(route.CoreModuleRef)}, nil
	}
	// A home without any catalog application has no route in its plan. The core
	// already serves its own addresses there with the node's certificate
	// authority, which is also what every later route of this home binds, so the
	// installation does not change when the first catalog application arrives.
	domain := p.Network.Configuration.Domain.Base
	for _, module := range p.Modules {
		if domain != "" && p.Network.Configuration.TLS.DefaultMode == "internal" && module.ID == localbackuppolicy.CoreModuleRef && slices.Contains(module.NodeRefs, a.Owner.Binding.NodeRef) {
			return contract.Installation{Domain: domain, SiteRef: a.Owner.Binding.SiteRef, NodeRef: a.Owner.Binding.NodeRef, CoreModuleRef: module.ID, TLSIssuerRef: architecturev2renderer.InternalPKIIssuerRef, TLSProfileRef: architecturev2renderer.InternalPKIProfileRef, Exposure: exposure(module.ID)}, nil
		}
	}
	return contract.Installation{}, errors.New("own application requires an applied Direct Compose Home core or Cloud Kit core with an address and certificates of its own")
}

// ownApplicationExposure is the reach of the home itself: an own application
// answers away from home when the applied homelab has the remote reach and a
// path that serves it. No other application decides about it.
func ownApplicationExposure(a nativeV2AppliedAuthority) string {
	if planServesAwayFromHome(a.Plan.Canonical()) {
		if reach, err := nativehost.NewOSHomePrivateRemoteAccessOperations(a.WorkspaceRoot).RequireReachPath(context.Background()); err == nil && reach.Serves() {
			return "remote-private"
		}
	}
	return "local-only"
}

// checkOwnApplicationCollisions refuses a name or, with the document at hand, any
// of its web addresses that the installation already uses.
func checkOwnApplicationCollisions(a nativeV2AppliedAuthority, name string, application *contract.Application) error {
	var p struct {
		Network struct {
			Routes []struct {
				ID   string `json:"id"`
				Host string `json:"host"`
			} `json:"routes"`
			Configuration struct {
				Domain struct {
					Base string `json:"base"`
				} `json:"domain"`
			} `json:"configuration"`
		} `json:"network"`
	}
	if err := json.Unmarshal(a.Plan.Canonical(), &p); err != nil {
		return err
	}
	ref := "own-" + name
	for _, workload := range a.AppliedWorkloads {
		if workload.WorkloadRef == ref {
			return errors.New("own application name collides with a catalog workload")
		}
	}
	hosts := []string{ref + "." + p.Network.Configuration.Domain.Base}
	if application != nil {
		for _, route := range application.RouteList() {
			hosts = append(hosts, route.Hostname)
		}
	}
	for _, route := range p.Network.Routes {
		if route.ID == ref || slices.Contains(hosts, route.Host) {
			return errors.New("own application hostname collides with an installation route")
		}
	}
	return nil
}

func requireOwnApplicationBackupCoverage(a nativeV2AppliedAuthority) error {
	policy, err := ownApplicationBackupPolicy(a)
	if err != nil {
		return err
	}
	return ownapplication.RequireBackupCoverage(policy)
}

// ownApplicationBackupPolicy reads the applied backup policy of this node.
func ownApplicationBackupPolicy(a nativeV2AppliedAuthority) (localbackuppolicy.Policy, error) {
	_, requirement, err := nativeV2BackupPolicyRequirement(a.Plan, a.Owner.Binding.SiteRef, a.Owner.Binding.NodeRef)
	if err != nil {
		return localbackuppolicy.Policy{}, err
	}
	root, err := confinedfs.Open(a.WorkspaceRoot)
	if err != nil {
		return localbackuppolicy.Policy{}, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return localbackuppolicy.Policy{}, err
	}
	defer transaction.Close()
	_, _, policy, err := readNativeV2BackupPolicyForArtifact(transaction, a.Manifest, requirement.ID)
	return policy, err
}
