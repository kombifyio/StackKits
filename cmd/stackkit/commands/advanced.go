package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedchangeset"
	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/spf13/cobra"
)

const (
	maxAdvancedTrustBundleBytes = 64 * 1024
	maxAdvancedCandidateBytes   = 4 * 1024 * 1024
)

var (
	advancedTrustBundlePath    string
	advancedTrustDigest        string
	advancedTrustOwnerOK       bool
	advancedTrustJSON          bool
	advancedCapabilityPath     string
	advancedCandidatePath      string
	advancedChangeSetJSON      bool
	advancedChangeSetID        string
	advancedChangeSetDigest    string
	advancedChangeSetApplyJSON bool
	advancedSHA256Pattern      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

var advancedCmd = &cobra.Command{
	Use:   "advanced",
	Short: "Manage offline-authorized Advanced lifecycle operations",
	Annotations: map[string]string{
		noDeployObservabilityAnnotation: "true",
	},
}

var advancedTrustCmd = &cobra.Command{
	Use:   "trust",
	Short: "Manage the local Owner-approved Advanced issuer trust",
}

var advancedTrustImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Import an exact pinned Advanced issuer trust bundle",
	Args:  cobra.NoArgs,
	RunE:  runAdvancedTrustImport,
}

var advancedTrustInspectCmd = &cobra.Command{
	Use:   "inspect",
	Short: "Inspect the verified local Advanced issuer trust",
	Args:  cobra.NoArgs,
	RunE:  runAdvancedTrustInspect,
}

var advancedChangeSetCmd = &cobra.Command{
	Use:   "change-set",
	Short: "Manage offline-authorized Terramate change sets",
}

var advancedChangeSetCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create an Owner-signed Terramate change set",
	Args:  cobra.NoArgs,
	RunE:  runAdvancedChangeSetCreate,
}

var advancedChangeSetApplyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Apply an exact Owner-approved Terramate change set",
	Args:  cobra.NoArgs,
	RunE:  runAdvancedChangeSetApply,
}

func init() {
	advancedTrustImportCmd.Flags().StringVar(
		&advancedTrustBundlePath,
		"bundle",
		"",
		"Path to a canonical stackkit.advanced-trust-bundle/v1 file",
	)
	advancedTrustImportCmd.Flags().StringVar(
		&advancedTrustDigest,
		"expect-sha256",
		"",
		"Required exact sha256:<hex> digest of the trust bundle",
	)
	advancedTrustImportCmd.Flags().BoolVar(
		&advancedTrustOwnerOK,
		"owner-approve",
		false,
		"Explicitly approve changing local Advanced issuer trust",
	)
	advancedTrustImportCmd.Flags().BoolVar(
		&advancedTrustJSON,
		"json",
		false,
		"Emit stackkit.command-result/v1 JSON",
	)
	advancedTrustInspectCmd.Flags().BoolVar(
		&advancedTrustJSON,
		"json",
		false,
		"Emit stackkit.command-result/v1 JSON",
	)
	advancedChangeSetCreateCmd.Flags().StringVar(
		&advancedCapabilityPath, "capability", "",
		"Path to a canonical stackkit.advanced-capability/v1 file",
	)
	advancedChangeSetCreateCmd.Flags().StringVar(
		&advancedCandidatePath, "candidate-spec", "",
		"Path to the candidate StackSpec v2 using generation.target=terramate",
	)
	advancedChangeSetCreateCmd.Flags().BoolVar(
		&advancedChangeSetJSON, "json", false,
		"Emit stackkit.command-result/v1 JSON",
	)
	advancedChangeSetApplyCmd.Flags().StringVar(
		&advancedCapabilityPath, "capability", "",
		"Path to the canonical stackkit.advanced-capability/v1 used to create the change set",
	)
	advancedChangeSetApplyCmd.Flags().StringVar(
		&advancedCandidatePath, "candidate-spec", "",
		"Path to the exact candidate StackSpec v2 using generation.target=terramate",
	)
	advancedChangeSetApplyCmd.Flags().StringVar(
		&advancedChangeSetID, "change-set", "",
		"Exact sha256:<hex> Owner-signed change-set content address",
	)
	advancedChangeSetApplyCmd.Flags().StringVar(
		&advancedChangeSetDigest, "expect-sha256", "",
		"Required exact sha256:<hex> digest of the canonical stored change-set bytes",
	)
	advancedChangeSetApplyCmd.Flags().BoolVar(
		&advancedChangeSetApplyJSON, "json", false,
		"Emit stackkit.command-result/v1 JSON",
	)
	addDecisionReceiptFlags(advancedChangeSetApplyCmd)
	advancedTrustCmd.AddCommand(advancedTrustImportCmd, advancedTrustInspectCmd)
	advancedChangeSetCmd.AddCommand(advancedChangeSetCreateCmd, advancedChangeSetApplyCmd)
	advancedCmd.AddCommand(advancedTrustCmd, advancedChangeSetCmd)
	rootCmd.AddCommand(advancedCmd)
}

// advancedChangeSetAdmission is one verified Advanced admission. Baseline and
// candidate resolve through one embedded authority (each in its own authority
// scope, because both carry the same Stack ID); the admission keeps the two
// sealed resolutions for rendering and only the baseline plan hash otherwise.
type advancedChangeSetAdmission struct {
	workspace        string
	service          *architecturev2.Service
	baselineCurrent  architecturev2.CurrentResolution
	candidateCurrent architecturev2.CurrentResolution
	baselinePlanHash string
	candidate        architecturev2.Result
	grant            advancedcapability.Grant
	capabilityRaw    []byte
	baselineRaw      []byte
	candidateRaw     []byte
	owner            localevidence.OwnerCustody
	trustSHA256      string
	// candidateBackup is the node's own backup target binding for the
	// candidate, set only when the candidate's requirement differs from the
	// persisted binding's. The candidate plan hash covers it.
	candidateBackup *advancedCandidateBackupBinding
	// candidateExternal are the Home and federation bindings re-issued for the
	// candidate from the Inventory, which apply persists.
	candidateExternal []resolvedplan.ReissuedExternalBinding
}

// advancedAdmissionFingerprint is the comparable identity of an admission. A
// pre-lock admission keeps only this, so its authority and resolutions are
// reclaimable before the locked revalidation resolves again.
type advancedAdmissionFingerprint struct {
	workspace         string
	baselinePlanHash  string
	candidatePlanHash string
	capabilityID      string
	keyID             string
	ownerRef          string
	ownerKeyID        string
	ownerSignature    string
	trustSHA256       string
	capabilitySHA256  [sha256.Size]byte
	candidateSHA256   [sha256.Size]byte
}

func (admission advancedChangeSetAdmission) fingerprint() advancedAdmissionFingerprint {
	return advancedAdmissionFingerprint{
		workspace:         admission.workspace,
		baselinePlanHash:  admission.baselinePlanHash,
		candidatePlanHash: admission.candidate.PlanHash,
		capabilityID:      admission.grant.CapabilityID,
		keyID:             admission.grant.KeyID,
		ownerRef:          admission.owner.OwnerRef,
		ownerKeyID:        admission.owner.KeyID,
		ownerSignature:    admission.owner.Signature,
		trustSHA256:       admission.trustSHA256,
		capabilitySHA256:  sha256.Sum256(admission.capabilityRaw),
		candidateSHA256:   sha256.Sum256(admission.candidateRaw),
	}
}

type advancedChangeSetResult struct {
	SchemaVersion string                             `json:"schemaVersion"`
	ChangeSetID   string                             `json:"changeSetId"`
	Path          string                             `json:"path"`
	PlanHash      string                             `json:"candidatePlanHash"`
	Changes       []advancedchangeset.ArtifactChange `json:"changes"`
	// AffectedStacks are the Terramate stacks the change set touches, in
	// stack graph run order; apply proves each one converged.
	AffectedStacks              []string `json:"affectedStacks"`
	TerramateHostManifestSHA256 string   `json:"terramateHostManifestSha256"`
}

type advancedChangeSetCreateDeps struct {
	admit  func(context.Context, string, string, string, time.Time) (advancedChangeSetAdmission, error)
	mutate func(string, string, func() error) error
	create func(context.Context, advancedChangeSetAdmission, time.Time) (advancedChangeSetResult, error)
	now    func() time.Time
}

var advancedChangeSetDeps = advancedChangeSetCreateDeps{
	admit:  admitAdvancedChangeSetCreate,
	mutate: withLifecycleMutation,
	create: createAdvancedChangeSet,
	now:    time.Now,
}

func runAdvancedChangeSetCreate(cmd *cobra.Command, _ []string) error {
	capabilityPath := strings.TrimSpace(advancedCapabilityPath)
	candidatePath := strings.TrimSpace(advancedCandidatePath)
	if capabilityPath == "" || candidatePath == "" {
		return errors.New("advanced change-set create requires --capability and --candidate-spec")
	}
	workspace := getWorkDir()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancelCommand, err := withAdvancedMutationCommandDeadline(ctx, time.Now())
	if err != nil {
		return err
	}
	defer cancelCommand()
	// The set compares against the home as it stands, so an interrupted change
	// is taken back before anything is read.
	if err := settleInterruptedAdvancedMutation(ctx, workspace); err != nil {
		return writeAdvancedChangeSetDenial(cmd, err)
	}
	now := advancedChangeSetDeps.now().UTC().Truncate(time.Second)
	admitted, err := admitAdvancedChangeSetFingerprint(cmd.Context(), workspace, capabilityPath, candidatePath, now)
	if err != nil {
		return writeAdvancedChangeSetDenial(cmd, err)
	}
	var result advancedChangeSetResult
	err = advancedChangeSetDeps.mutate(workspace, "advanced change-set create", func() error {
		revalidated, revalidateErr := advancedChangeSetDeps.admit(
			cmd.Context(), workspace,
			resolvePathFromWorkDir(workspace, capabilityPath),
			resolvePathFromWorkDir(workspace, candidatePath),
			now,
		)
		if revalidateErr != nil {
			return revalidateErr
		}
		if revalidated.fingerprint() != admitted {
			return errors.New("advanced change-set inputs changed after admission")
		}
		var createErr error
		result, createErr = advancedChangeSetDeps.create(cmd.Context(), revalidated, now)
		return createErr
	})
	if err != nil {
		return writeAdvancedChangeSetDenial(cmd, err)
	}
	if advancedChangeSetJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Advanced change set: %s\nPath: %s\nChanges: %d\n", result.ChangeSetID, result.Path, len(result.Changes))
	return err
}

// admitAdvancedChangeSetFingerprint runs the pre-lock admission and keeps only
// its comparable identity, so the locked revalidation never holds two
// admissions' authorities at once.
func admitAdvancedChangeSetFingerprint(
	ctx context.Context, workspace, capabilityPath, candidatePath string, now time.Time,
) (advancedAdmissionFingerprint, error) {
	admission, err := advancedChangeSetDeps.admit(
		ctx, workspace,
		resolvePathFromWorkDir(workspace, capabilityPath),
		resolvePathFromWorkDir(workspace, candidatePath),
		now,
	)
	if err != nil {
		return advancedAdmissionFingerprint{}, err
	}
	return admission.fingerprint(), nil
}

func runAdvancedTrustImport(cmd *cobra.Command, _ []string) error {
	if !advancedTrustOwnerOK {
		return errors.New("advanced trust import requires explicit --owner-approve")
	}
	expected := strings.TrimSpace(advancedTrustDigest)
	if !advancedSHA256Pattern.MatchString(expected) {
		return errors.New("advanced trust import requires --expect-sha256 sha256:<64 lowercase hex>")
	}
	bundlePath := strings.TrimSpace(advancedTrustBundlePath)
	if bundlePath == "" {
		return errors.New("advanced trust import requires --bundle")
	}
	workspace := getWorkDir()
	raw, err := readAdvancedTrustBundle(resolvePathFromWorkDir(workspace, bundlePath))
	if err != nil {
		return err
	}
	if _, err := advancedtrust.Decode(raw); err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	actual := "sha256:" + hex.EncodeToString(digest[:])
	if actual != expected {
		return errors.New("advanced trust import SHA-256 pin does not match")
	}

	var inspection advancedtrust.Inspection
	if err := withLifecycleMutation(workspace, "advanced trust import", func() error {
		if err := admitFirstAdvancedTrust(workspace); err != nil {
			return err
		}
		if _, err := advancedtrust.Import(workspace, raw, expected, time.Now().UTC()); err != nil {
			return err
		}
		var inspectErr error
		inspection, inspectErr = advancedtrust.Inspect(workspace)
		return inspectErr
	}); err != nil {
		return machineAwareCommandError(cmd, err)
	}
	return writeAdvancedTrustResult(cmd, inspection)
}

// admitFirstAdvancedTrust refuses to hand a standalone home to Homelab while
// an application still runs in place under its own setup. Every later step of
// the handover generates and applies, which that application rules out, and the
// trust alone would already leave the home without its own commands. A home that
// holds a trust record may always renew it.
func admitFirstAdvancedTrust(workspace string) error {
	managed, err := advancedtrust.Present(workspace)
	if err != nil || managed {
		return err
	}
	return (applicationlifecycle.Store{Workspace: workspace}).RequireNoAdoption()
}

func runAdvancedTrustInspect(cmd *cobra.Command, _ []string) error {
	inspection, err := advancedtrust.Inspect(getWorkDir())
	if err != nil {
		return err
	}
	return writeAdvancedTrustResult(cmd, inspection)
}

func writeAdvancedTrustResult(cmd *cobra.Command, inspection advancedtrust.Inspection) error {
	if advancedTrustJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), inspection)
	}
	if _, err := fmt.Fprintf(
		cmd.OutOrStdout(),
		"Advanced trust: %s (%d issuers/keys), Owner %s\n",
		inspection.BundleSHA256,
		len(inspection.Keys),
		inspection.OwnerRef,
	); err != nil {
		return err
	}
	for _, key := range inspection.Keys {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "- %s %s\n", key.IssuerID, key.KeyID); err != nil {
			return err
		}
	}
	return nil
}

func readAdvancedTrustBundle(name string) ([]byte, error) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return nil, fmt.Errorf("resolve Advanced trust bundle path: %w", err)
	}
	file, err := os.Open(filepath.Clean(absolute))
	if err != nil {
		return nil, fmt.Errorf("open Advanced trust bundle: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxAdvancedTrustBundleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Advanced trust bundle: %w", err)
	}
	if len(raw) > maxAdvancedTrustBundleBytes {
		return nil, errors.New("Advanced trust bundle exceeds 65536 bytes")
	}
	return raw, nil
}
