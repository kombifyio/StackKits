package commands

import (
	"errors"
	"os"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

// errBackupSourceAbsent is the one case where the applied plan holds no backup
// source policy artifact at all for this node: the kit core owns no local
// backup source. A plan with more than one, or with an incomplete artifact, is
// a plan integrity defect and stays an untyped error. Callers outside the
// status read keep this error's text unchanged.
var errBackupSourceAbsent = errors.New(
	"native v2 backup requires exactly one applied Basement core or Cloud standalone core source-policy artifact",
)

// backupSourceUnavailableError reports, on the status read, a server whose
// applied kit core owns no local backup source (the Coolify Cloud core, or a
// node of a multi-node kit that does not run the backup runtime). It is a fact
// of the kit's layout, not of configuration, so no local command can make a
// backup of this server readable; the guidance names where the backup of this
// kit is made.
type backupSourceUnavailableError struct{ cause error }

func (e *backupSourceUnavailableError) Error() string { return e.cause.Error() }

func (e *backupSourceUnavailableError) Unwrap() error { return e.cause }

func (e *backupSourceUnavailableError) Guidance() []string {
	return []string{
		"This server has no local backup source: its applied kit core owns no backup repository, so there is nothing here to check.",
		"Modern Homelab: the backup is made by the home server; run the check there.",
	}
}

// errBackupNothingToProtect refuses a backup on demand of a server whose
// source policy names no volume.
var errBackupNothingToProtect = errors.New("this server runs no application with data, so there is nothing to back up")

// backupStackNotAppliedError reports, on the status read, a workspace that
// records no completed Apply and holds no backup custody. A backup follows the
// first Apply, so there is nothing to repair; without this reason the owner
// and the Guard saw the same generic failure as for an unreadable repository.
type backupStackNotAppliedError struct{ cause error }

func (e *backupStackNotAppliedError) Error() string {
	return "no completed Apply is recorded in this workspace, so there is no backup to check: " + e.cause.Error()
}

func (e *backupStackNotAppliedError) Unwrap() error { return e.cause }

func (e *backupStackNotAppliedError) Guidance() []string {
	return []string{
		"No completed Apply is recorded in this server's StackKits workspace, so no backup exists here to check.",
		"Finish the installation with `stackkit apply` (on a server managed by kombify: deploy the stack in Homelab), then set the backup up.",
	}
}

// backupStatusBeforeFirstApply reports true only when there is positive
// evidence that the workspace has never completed an Apply (either no
// StackSpec exists yet, or a valid StackSpec exists whose plan/apply artifacts
// are purely absent) and neither Apply results nor backup custody exist.
// Malformed or unreadable StackSpecs, unsafe directories, joined errors with
// non-absence causes, and typed product failures stay untouched.
func backupStatusBeforeFirstApply(workspace, requestedSpec string, cause error) bool {
	if cause == nil {
		return false
	}
	var actionable interface {
		ActionableError() actionableerror.Contract
	}
	if errors.As(cause, &actionable) {
		return false
	}
	if reason, _ := typedProductFailureReason(cause); reason != "" {
		return false
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return false
	}
	defer func() { _ = transaction.Close() }()
	for _, directory := range []string{
		path.Join(architectureV2ApplyEvidenceRoot, "results"),
		path.Join(architectureV2ApplyEvidenceRoot, "receipts"),
		backuplifecycle.CustodyDirectory,
	} {
		if exists, _, err := transaction.Exists(directory); err != nil || exists {
			return false
		}
	}

	loader := config.NewLoader(workspace)
	specPath, _, _, resolveErr := loader.ResolveStackSpecPathForRead(requestedSpec)
	if resolveErr != nil {
		return false
	}
	rawSpec, readErr := os.ReadFile(specPath) // #nosec G304 -- Path resolved by the local CLI workspace loader.
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			return false
		}
		// No StackSpec exists yet: accept only the expected missing-closure
		// or pure-absence error, never an unrelated inspection failure.
		return isPureExpectedAbsence(cause, errNativeV2ClosureUnavailable)
	}
	doc, parseErr := stackspecmigration.Read(rawSpec)
	if parseErr != nil || !doc.Version.IsV2() || doc.V2 == nil {
		return false
	}
	// A valid v2 StackSpec exists, so only a pure missing-artifact error
	// (e.g. resolved-plan.json / manifest / receipt not yet generated) proves
	// the stack has not been applied yet.
	return isPureExpectedAbsence(cause)
}

// isPureExpectedAbsence returns true only when every branch of a possibly
// wrapped/joined error tree resolves to os.ErrNotExist or one of the expected
// absence sentinels. Single-error wrappers are unwrapped recursively before
// checking leaf sentinels so a wrapped joined error containing a non-absence
// failure (e.g. fmt.Errorf("...: %w", errors.Join(os.ErrNotExist, os.ErrPermission)))
// is never misclassified as absence.
func isPureExpectedAbsence(err error, sentinels ...error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		if len(errs) == 0 {
			return false
		}
		for _, sub := range errs {
			if !isPureExpectedAbsence(sub, sentinels...) {
				return false
			}
		}
		return true
	}
	if inner := errors.Unwrap(err); inner != nil {
		return isPureExpectedAbsence(inner, sentinels...)
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	for _, sentinel := range sentinels {
		if sentinel != nil && errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// nativeV2BackupPolicyRequirement selects the one source-policy artifact and
// its applied Core runtime from the already verified Plan-owned Apply
// requirements. It does not infer a profile from generated Compose or from a
// default compute tier.
func nativeV2BackupPolicyRequirement(
	plan generationartifact.VerifiedPlan,
	siteRef string,
	nodeRef string,
) (string, generationartifact.ApplyArtifactRequirement, error) {
	requirements := plan.ApplyRequirements()
	var (
		selected generationartifact.ApplyArtifactRequirement
		matches  int
	)
	for _, candidate := range requirements.Artifacts {
		if candidate.OwnerKind != "render-instance" ||
			candidate.UnitRef != "source-policy" ||
			candidate.Kind != "native-config" || candidate.Format != "json" ||
			candidate.Mode != "0600" ||
			candidate.ExecutionClass != generationartifact.ApplyExecutionClassArtifactOnly {
			continue
		}
		if candidate.ModuleRef != localbackuppolicy.CoreModuleRef && !localbackuppolicy.IsCloudCore(candidate.ModuleRef) {
			continue
		}
		if len(candidate.SiteRefs) != 1 || candidate.SiteRefs[0] != siteRef ||
			len(candidate.NodeRefs) != 1 || candidate.NodeRefs[0] != nodeRef {
			continue
		}
		selected = candidate
		matches++
	}
	if matches == 0 {
		return "", generationartifact.ApplyArtifactRequirement{}, errBackupSourceAbsent
	}
	if matches != 1 || selected.ID == "" || selected.InstanceRef == "" || selected.OutputRef == "" {
		return "", generationartifact.ApplyArtifactRequirement{}, errors.New(
			"native v2 backup requires exactly one applied Basement core or Cloud standalone core source-policy artifact",
		)
	}
	// The Core runtime is the compose unit, or the unit named after the
	// opentofu or terramate generation target.
	coreUnitRef, err := architectureV2CoreRuntimeUnitRef(plan)
	if err != nil {
		return "", generationartifact.ApplyArtifactRequirement{}, err
	}
	runtimeMatches := 0
	for _, runtime := range requirements.RuntimeInstances {
		if runtime.OwnerKind == "module" && runtime.ModuleRef == selected.ModuleRef &&
			runtime.UnitRef == coreUnitRef && runtime.InstanceRef != "" &&
			len(runtime.SiteRefs) == 1 && runtime.SiteRefs[0] == siteRef &&
			len(runtime.NodeRefs) == 1 && runtime.NodeRefs[0] == nodeRef {
			runtimeMatches++
		}
	}
	if runtimeMatches != 1 {
		return "", generationartifact.ApplyArtifactRequirement{}, errors.New(
			"native v2 backup requires exactly one applied Core runtime for its source-policy profile",
		)
	}
	return selected.ModuleRef, selected, nil
}

func readNativeV2BackupPolicyForArtifact(
	transaction *confinedfs.Transaction,
	manifest generationartifact.ArtifactManifest,
	artifactID string,
) ([]byte, string, localbackuppolicy.Policy, error) {
	var artifact generationartifact.RenderedArtifact
	count := 0
	for _, candidate := range manifest.Artifacts {
		if candidate.ID == artifactID {
			artifact = candidate
			count++
		}
	}
	if count != 1 || artifact.Kind != "native-config" || artifact.Format != "json" ||
		artifact.Mode != "0600" || strings.TrimSpace(artifact.Path) == "" {
		return nil, "", localbackuppolicy.Policy{}, errors.New("native v2 backup requires exactly one governed local Kopia policy artifact")
	}
	raw, info, err := transaction.ReadStable(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return nil, "", localbackuppolicy.Policy{}, errors.New("local Kopia policy artifact is not a bounded plain file")
	}
	digest, err := localbackuppolicy.Digest(raw)
	if err != nil {
		return nil, "", localbackuppolicy.Policy{}, err
	}
	if digest != artifact.SHA256 {
		return nil, "", localbackuppolicy.Policy{}, errors.New("local Kopia policy bytes differ from the verified manifest")
	}
	policy, err := localbackuppolicy.Decode(raw)
	if err != nil {
		return nil, "", localbackuppolicy.Policy{}, err
	}
	return append([]byte(nil), raw...), digest, policy, nil
}
