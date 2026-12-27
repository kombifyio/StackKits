package stackkitmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// architectureV2CommandInput intentionally excludes environment injection and
// all legacy host/topology fields. Inventory and execution-channel selection
// are separate governed inputs, never MCP convenience flags.
type architectureV2CommandInput struct {
	BaseDir        string `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath       string `json:"spec_path,omitempty" jsonschema:"canonical StackSpec v2 path"`
	CorrelationID  string `json:"correlation_id,omitempty" jsonschema:"validated caller correlation ID recorded in local evidence"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"command timeout capped at 870 seconds"`
}

type architectureV2VerifyInput struct {
	architectureV2CommandInput
	HTTP    bool `json:"http,omitempty" jsonschema:"probe verified Access routes from this verifier host"`
	Offline bool `json:"offline,omitempty" jsonschema:"verify cached release receipts and attestations without network access"`
}

type architectureV2StatusInput struct {
	architectureV2CommandInput
	HTTP bool `json:"http,omitempty" jsonschema:"probe verified Access routes from this verifier host"`
}

func (in architectureV2CommandInput) commandInput() stackkitCommandInput {
	return stackkitCommandInput{BaseDir: in.BaseDir, SpecPath: in.SpecPath, CorrelationID: in.CorrelationID, TimeoutSeconds: in.TimeoutSeconds}
}

type architectureV2InitInput struct {
	architectureV2CommandInput
	APIVersion            string                                          `json:"api_version" jsonschema:"stackkit/v2alpha2 for module-local intent; stackkit/v2alpha1 for explicit legacy compatibility"`
	KitProfile            string                                          `json:"kit_profile" jsonschema:"canonical StackKit profile"`
	Name                  string                                          `json:"name,omitempty" jsonschema:"deployment contract ID"`
	DomainBase            string                                          `json:"domain_base,omitempty" jsonschema:"CUE-governed network.domain.base override when required"`
	OperationConfirmation string                                          `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.init"`
	OwnerApproved         bool                                            `json:"owner_approved" jsonschema:"explicit local Owner approval"`
	ModuleProfiles        map[string]architecturev2.ModuleProfileOverride `json:"module_profiles,omitempty" jsonschema:"explicit profiles keyed by selected module ID"`
	UseCases              []string                                        `json:"use_cases,omitempty" jsonschema:"selected optional use-case IDs"`
	DataCapacityDemands   map[string]architecturev2.DataCapacityIntent    `json:"data_capacity,omitempty" jsonschema:"explicit new-data budget inputs per selected data binding; CUE computes the requirement"`
	PlatformServices      map[string]string                               `json:"platform_services,omitempty" jsonschema:"service to installable option ID from stackkit_platform_catalog; reach and VPN require separate activation"`
	UseCaseAlternatives   map[string]string                               `json:"use_case_alternatives,omitempty" jsonschema:"explicit alternative for every selected and required use case"`
	Platform              string                                          `json:"platform,omitempty" jsonschema:"declared workload runtime adapter"`
	OwnerEmail            string                                          `json:"owner_email,omitempty" jsonschema:"email address of the person who becomes the first owner of the homelab; required on a fresh workspace, optional only when this workspace already has an established owner"`
	OwnerUsername         string                                          `json:"owner_username,omitempty" jsonschema:"login name for that first owner; derived from the email address when omitted"`
	OwnerDisplayName      string                                          `json:"owner_display_name,omitempty" jsonschema:"display name of that first owner; optional"`
}

type architectureV2ResolveInput struct {
	architectureV2CommandInput
	InventoryPath         string `json:"inventory_path" jsonschema:"path to observed Inventory owned outside StackSpec"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.resolve"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type architectureV2ApplyInput struct {
	architectureV2CommandInput
	AutoApprove           bool   `json:"auto_approve,omitempty"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.apply"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type architectureV2MutationInput struct {
	architectureV2CommandInput
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type backupOperationInput struct {
	architectureV2MutationInput
	OperationID string `json:"operation_id,omitempty" jsonschema:"stable idempotency key for the snapshot"`
}

type setupOperationInput struct {
	architectureV2MutationInput
	WorkloadRef        string `json:"workload_ref" jsonschema:"exact applied workload ref with a Plan-declared native setup action, including photos and smart-home on standalone-compose"`
	CredentialsFile    string `json:"credentials_file,omitempty" jsonschema:"workspace-relative private credential JSON path; never pass credentials in MCP arguments"`
	OperationID        string `json:"operation_id,omitempty" jsonschema:"optional pending setup operation to resume"`
	CompleteOnboarding bool   `json:"complete_onboarding" jsonschema:"explicit approval to complete app user and administrator onboarding"`
}

type restoreOperationInput struct {
	architectureV2MutationInput
	SnapshotAnchorID string `json:"snapshot_anchor_id" jsonschema:"owner-signed snapshot anchor ID"`
	OperationID      string `json:"operation_id,omitempty" jsonschema:"stable idempotency key for the staged restore"`
}

type restoreAbandonOperationInput struct {
	architectureV2MutationInput
	OperationID string `json:"operation_id" jsonschema:"exact pending or staged restore operation ID"`
}

type upgradeOperationInput struct {
	architectureV2MutationInput
	Target string `json:"target,omitempty" jsonschema:"latest, vX.Y.Z, or channel:stable|beta|edge"`
}

type removeOperationInput struct {
	architectureV2MutationInput
	WorkloadRef     string `json:"workload_ref" jsonschema:"exact ResolvedPlan workload ref to remove"`
	DeleteData      bool   `json:"delete_data,omitempty" jsonschema:"explicitly delete the workload's owned data volumes; omitted or false retains data; requires local Owner approval"`
	DecisionReceipt string `json:"decision_receipt,omitempty" jsonschema:"compact decision receipt (JWS) that carries the Owner's confirmation of this exact removal; required with delete_data and refused without it"`
}

func (a *App) stackkitInitV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2InitInput) (*mcp.CallToolResult, any, error) {
	if in.APIVersion != stackspecmigration.APIVersionV2Alpha1 && in.APIVersion != stackspecmigration.APIVersionV2Alpha2 {
		out := errorOutput("stackkit_init", fmt.Errorf("an explicit supported api_version is required"))
		return errorJSONResult(out), out, nil
	}
	kit := strings.TrimSpace(in.KitProfile)
	if kit == "" {
		out := errorOutput("stackkit_init", fmt.Errorf("kit_profile is required for native Architecture v2 authoring"))
		return errorJSONResult(out), out, nil
	}
	// A fresh workspace has no owner to resume from. Name the missing input
	// before the command starts, using the command's own owner resolution.
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := errorOutput("stackkit_init", err)
		return errorJSONResult(out), out, nil
	}
	ownerEmail, _, _ := localevidence.ResumeOwnerIdentity(baseDir, in.OwnerEmail, in.OwnerUsername, in.OwnerDisplayName)
	if ownerEmail == "" || localevidence.IsPlaceholderOwnerEmail(ownerEmail) {
		out := errorOutput("stackkit_init", fmt.Errorf("owner_email is required: this workspace has no established owner, so give the email address of the person who becomes the first owner of the homelab; a placeholder address is refused"))
		out["missing_input"] = "owner_email"
		return errorJSONResult(out), out, nil
	}
	args := []string{"init", kit, "--api-version", in.APIVersion, "--non-interactive", "--owner-source=local"}
	args = appendOptionalValueFlag(args, "--owner-email", in.OwnerEmail)
	args = appendOptionalValueFlag(args, "--owner-username", in.OwnerUsername)
	args = appendOptionalValueFlag(args, "--owner-display-name", in.OwnerDisplayName)
	args = appendOptionalFlag(args, "--name", in.Name)
	args = appendOptionalFlag(args, "--domain", in.DomainBase)
	args = appendOptionalFlag(args, "--platform", in.Platform)
	for _, id := range in.UseCases {
		args = append(args, "--use-case", id)
	}
	for _, id := range sortedProfileKeys(in.PlatformServices) {
		args = append(args, "--platform-service", id+"="+in.PlatformServices[id])
	}
	for _, id := range sortedProfileKeys(in.UseCaseAlternatives) {
		args = append(args, "--use-case-alternative", id+"="+in.UseCaseAlternatives[id])
	}
	for _, id := range sortedProfileKeys(in.DataCapacityDemands) {
		budget, err := json.Marshal(in.DataCapacityDemands[id])
		if err != nil {
			out := errorOutput("stackkit_init", err)
			return errorJSONResult(out), out, nil
		}
		args = append(args, "--data-capacity", id+"="+string(budget))
	}
	for _, id := range sortedProfileKeys(in.ModuleProfiles) {
		profile := in.ModuleProfiles[id]
		args = appendOptionalFlag(args, "--module-compute-profile", profileFlagValue(id, profile.ComputeProfile))
		args = appendOptionalFlag(args, "--module-storage-profile", profileFlagValue(id, profile.StorageProfile))
		args = appendOptionalFlag(args, "--module-accelerator-profile", profileFlagValue(id, profile.AcceleratorProfile))
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Init, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func sortedProfileKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func profileFlagValue(moduleID, profile string) string {
	if strings.TrimSpace(profile) == "" {
		return ""
	}
	return moduleID + "=" + profile
}

func (a *App) stackkitGenerateV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Generate, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), []string{"generate"}, nil)
}

func (a *App) stackkitResolveV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2ResolveInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.InventoryPath) == "" {
		out := errorOutput("stackkit_resolve", fmt.Errorf("inventory_path is required; native resolution never invents observed host facts"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"resolve"}
	args = appendOptionalFlag(args, "--inventory", in.InventoryPath)
	args = append(args, "--output", "deploy/.stackkit/resolved-plan.json")
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Resolve, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitPlanV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Plan, in.commandInput(), nil, nil)
}

func (a *App) stackkitApplyV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2ApplyInput) (*mcp.CallToolResult, any, error) {
	args := []string{"apply", "--json"}
	if in.AutoApprove {
		args = append(args, "--auto-approve")
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Apply, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitVerifyV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2VerifyInput) (*mcp.CallToolResult, any, error) {
	args := []string{"verify", "--json"}
	if in.HTTP {
		args = append(args, "--http")
	}
	if in.Offline {
		args = append(args, "--offline")
	}
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Verify, in.commandInput(), args, nil)
}

func (a *App) stackkitValidateV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Validate, in.commandInput(), nil, nil)
}

func (a *App) stackkitStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2StatusInput) (*mcp.CallToolResult, any, error) {
	args := []string{"status", "--json"}
	if in.HTTP {
		args = append(args, "--http")
	}
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Status, in.commandInput(), args, nil)
}

func (a *App) stackkitLogsV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Logs, in.commandInput(), nil, nil)
}

func (a *App) stackkitBackupV2(ctx context.Context, req *mcp.CallToolRequest, in backupOperationInput) (*mcp.CallToolResult, any, error) {
	args := []string{"backup", "run", "--json"}
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Backup, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitBackupScheduleEnableV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.BackupScheduleEnable, in.OperationConfirmation, in.OwnerApproved,
		in.commandInput(), []string{"backup", "schedule", "enable", "--json", "--owner-approve"}, nil)
}

func (a *App) stackkitBackupScheduleDisableV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.BackupScheduleDisable, in.OperationConfirmation, in.OwnerApproved,
		in.commandInput(), []string{"backup", "schedule", "disable", "--json", "--owner-approve"}, nil)
}

func (a *App) stackkitBackupScheduleStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.BackupScheduleStatus, in.commandInput(), nil, nil)
}

func (a *App) stackkitBackupStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.BackupStatus, in.commandInput(), nil, nil)
}

func (a *App) stackkitSetupV2(ctx context.Context, _ *mcp.CallToolRequest, in setupOperationInput) (*mcp.CallToolResult, any, error) {
	workload := strings.TrimSpace(in.WorkloadRef)
	if workload == "" || strings.HasPrefix(workload, "-") {
		out := errorOutput("stackkit_setup", fmt.Errorf("an exact applied workload ref is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"setup", workload, "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--credentials-file", in.CredentialsFile)
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	if in.CompleteOnboarding {
		args = append(args, "--complete-onboarding")
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Setup, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRestoreV2(ctx context.Context, req *mcp.CallToolRequest, in restoreOperationInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SnapshotAnchorID) == "" {
		out := errorOutput("stackkit_restore", fmt.Errorf("snapshot_anchor_id is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"backup", "restore", strings.TrimSpace(in.SnapshotAnchorID), "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Restore, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRestoreAbandonV2(ctx context.Context, req *mcp.CallToolRequest, in restoreAbandonOperationInput) (*mcp.CallToolResult, any, error) {
	operationID := strings.TrimSpace(in.OperationID)
	if operationID == "" || strings.HasPrefix(operationID, "-") {
		out := errorOutput("stackkit_restore_abandon", fmt.Errorf("operation_id is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"backup", "restore", "abandon", operationID, "--json", "--owner-approve"}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.RestoreAbandon, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitUpgradeV2(ctx context.Context, req *mcp.CallToolRequest, in upgradeOperationInput) (*mcp.CallToolResult, any, error) {
	args := []string{"upgrade", "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--to", firstNonEmpty(in.Target, "latest"))
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Upgrade, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRemoveV2(ctx context.Context, req *mcp.CallToolRequest, in removeOperationInput) (*mcp.CallToolResult, any, error) {
	workloadRef := strings.TrimSpace(in.WorkloadRef)
	if workloadRef == "" {
		out := errorOutput("stackkit_remove", fmt.Errorf("workload_ref is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"remove", "--json", "--auto-approve", "--workload", workloadRef}
	if in.DeleteData {
		args = append(args, "--delete-data")
	}
	// Removing a workload with its data is a first-slice operation: the
	// command verifies and spends the receipt before the removal. A removal
	// that keeps its data is not, and refuses a receipt instead of ignoring it.
	receiptArgs, denial := a.decisionReceiptArgs(ctx, "stackkit_remove", string(standaloneoperations.Remove), in.BaseDir, in.DecisionReceipt, in.DeleteData)
	if denial != nil {
		return errorJSONResult(denial), denial, nil
	}
	args = append(args, receiptArgs...)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Remove, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitDriftV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Drift, in.commandInput(), nil, nil)
}
