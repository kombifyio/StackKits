// Package stackspeccompletion binds a losslessly read v1 StackSpec to one
// complete, explicit v2 candidate and resolves it through the governed
// Architecture v2 service. It deliberately sits above stackspecmigration:
// the migration projection remains architecture-only and cannot compile.
package stackspeccompletion

import (
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

const migrationAdapterVersion = "0.6.0"

// Resolver is the exact architecture resolution boundary used by the CLI.
// Production callers pass *architecturev2.Service; the interface only keeps
// reconciliation tests independent from the embedded bundle generator.
type Resolver interface {
	Resolve(architecturev2.ResolveInput) (architecturev2.Result, error)
}

// Input contains the losslessly classified legacy document and a complete v2
// candidate supplied by the operator. TargetKitProfile is always explicit;
// context remains locality/hardware migration input only. Inventory is the
// optional observed Inventory the candidate resolves against; a Kit that binds
// node facts cannot resolve without it, and completion never substitutes any.
type Input struct {
	Legacy           stackspecmigration.Document
	LegacySourceRef  string
	Candidate        []byte
	Inventory        []byte
	TargetKitProfile stackspecmigration.KitProfile
}

// Result is produced only after reconciliation and governed CUE resolution.
// CanonicalStackSpec is deterministic JSON for the explicit candidate. It is
// CUE-valid but is intentionally not described as CUE-default-expanded.
type Result struct {
	Status                   stackspecmigration.MigrationStatus
	LegacySourceSHA256       string
	CandidateSourceSHA256    string
	CandidateIntentSHA256    string
	MigrationReportSHA256    string
	MigrationDecisionRecord  []byte
	CanonicalStackSpec       map[string]any
	CanonicalStackSpecBytes  []byte
	CanonicalStackSpecSHA256 string
	PlanHash                 string
	GeneratorEligible        bool
	Report                   stackspecmigration.Report
	ArchitectureProjection   *stackspecmigration.NormalizedArchitecture
}

// Error carries the same structured blocker that was appended to Result.Report.
type Error struct {
	Blocker stackspecmigration.Blocker
	Cause   error
}

func (e *Error) Error() string {
	if e == nil {
		return "StackSpec completion is blocked"
	}
	if e.Cause != nil {
		return fmt.Sprintf("StackSpec completion is blocked: %s: %v", e.Blocker.Message, e.Cause)
	}
	return "StackSpec completion is blocked: " + e.Blocker.Message
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Complete accepts no partial overlays. Candidate must be a complete explicit
// StackSpec v2, must preserve every deterministic v1 projection binding, and
// must pass the same Service.Resolve path used by the resolve CLI/API.
func Complete(resolver Resolver, input Input) (Result, error) {
	result := Result{}
	if input.Legacy.Version != stackspecmigration.SourceVersionV1 || input.Legacy.Legacy == nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.legacy-not-v1",
			Field:          "legacy.apiVersion",
			Message:        "completion requires a losslessly read v1 StackSpec; an arbitrary or already-v2 document cannot enter the legacy completion stage",
			RequiredInputs: []string{"SourceVersionV1", "losslessly read v1 StackSpec"},
		}, nil)
	}
	target := stackspecmigration.KitProfile(strings.TrimSpace(string(input.TargetKitProfile)))
	if !isCanonicalTarget(target) {
		return block(result, stackspecmigration.Blocker{
			Code:                 "completion.target-kit-required",
			Field:                "options.targetKitProfile",
			Message:              "completion requires an explicit canonical target KitProfile; context never selects it",
			RequiredInputs:       []string{"targetKitProfile"},
			SuggestedKitProfiles: canonicalTargets(),
		}, nil)
	}
	if resolver == nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.resolver-unavailable",
			Field:          "completion",
			Message:        "the embedded Architecture v2 resolver is unavailable",
			RequiredInputs: []string{"embedded Architecture v2 authority"},
		}, nil)
	}
	legacySourceRef := strings.TrimSpace(input.LegacySourceRef)
	if blocker := validateLegacySourceRef(input.LegacySourceRef); blocker != nil {
		return block(result, *blocker, nil)
	}
	if len(input.Legacy.Raw) == 0 {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.legacy-source-bytes-required",
			Field:          "legacy.raw",
			Message:        "completion requires the exact losslessly read v1 source bytes for migration lineage",
			RequiredInputs: []string{"exact v1 StackSpec source bytes"},
		}, nil)
	}

	projection, report, migrationErr := stackspecmigration.MigrateDocument(input.Legacy, stackspecmigration.Options{TargetKitProfile: target})
	result.Report = report
	if migrationErr == nil {
		result.ArchitectureProjection = &projection
	} else if !completionCanResolve(report.Blockers, target) {
		return result, migrationErr
	}

	candidateDocument, err := stackspecmigration.Read(input.Candidate)
	if err != nil {
		return block(result, readBlocker(err), err)
	}
	if candidateDocument.Version != stackspecmigration.SourceVersionV2Alpha1 || candidateDocument.V2 == nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.candidate-not-v2",
			Field:          "completion.apiVersion",
			Message:        "completion input must be a complete apiVersion stackkit/v2alpha1 StackSpec",
			RequiredInputs: []string{"apiVersion", "kind", "kit.slug"},
		}, nil)
	}
	if candidateDocument.V2.KitProfile != target {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.target-kit-mismatch",
			Field:          "completion.kit.slug",
			Message:        fmt.Sprintf("completion kit.slug %q does not match explicit target KitProfile %q", candidateDocument.V2.KitProfile, target),
			RequiredInputs: []string{"kit.slug", "targetKitProfile"},
		}, nil)
	}

	candidate, _, err := decodeCanonicalCandidate(input.Candidate)
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.candidate-invalid",
			Field:          "completion",
			Message:        "completion input is not a canonical explicit YAML/JSON object",
			RequiredInputs: []string{"one explicit StackSpec v2 document without aliases or duplicate fields"},
		}, err)
	}
	if blocker := validateCandidateSource(candidate); blocker != nil {
		return block(result, *blocker, nil)
	}
	delete(candidate, "source")
	if blocker := validateExplicitCompletion(candidate, target, input.Legacy.Legacy); blocker != nil {
		return block(result, *blocker, nil)
	}
	if result.ArchitectureProjection != nil {
		if blocker := validateProjectionBindings(candidate, *result.ArchitectureProjection); blocker != nil {
			return block(result, *blocker, nil)
		}
	} else if blocker := validateAmbiguousBindings(candidate, target, input.Legacy.Legacy); blocker != nil {
		return block(result, *blocker, nil)
	}

	acceptedReport, unresolved := reconcileCompletionReport(result.Report)
	result.Report = acceptedReport
	if unresolved != nil {
		result.Status = stackspecmigration.MigrationStatusBlocked
		return block(result, *unresolved, nil)
	}

	result.LegacySourceSHA256 = sha256Digest(input.Legacy.Raw)
	result.CandidateSourceSHA256 = sha256Digest(input.Candidate)
	candidateIntent, err := resolvedplan.CanonicalJSON(candidate)
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.candidate-intent-canonicalization-failed",
			Field:          "completion",
			Message:        "the operator candidate intent could not be canonicalized without its system-owned source lineage",
			RequiredInputs: []string{"canonical native-v2 draft intent"},
		}, err)
	}
	result.CandidateIntentSHA256 = sha256Digest(candidateIntent)
	decisionRecord, reportHash, err := canonicalMigrationDecisionRecord(migrationDecisionRecordInput{
		LegacySourceRef:        legacySourceRef,
		LegacySourceSHA256:     result.LegacySourceSHA256,
		CandidateIntentSHA256:  result.CandidateIntentSHA256,
		TargetKitProfile:       target,
		ArchitectureProjection: result.ArchitectureProjection,
		Report:                 acceptedReport,
	})
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.migration-record-failed",
			Field:          "completion.source.migration.reportHash",
			Message:        "the canonical non-circular migration decision record could not be encoded",
			RequiredInputs: []string{"canonical migration decision record"},
		}, err)
	}
	result.MigrationDecisionRecord = decisionRecord
	result.MigrationReportSHA256 = reportHash
	candidate["source"] = migratedSourceLineage(legacySourceRef, reportHash, acceptedReport.Warnings)
	canonical, err := canonicalJSON(candidate)
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.canonical-final-spec-failed",
			Field:          "completion",
			Message:        "the synthesized migrated-v1 StackSpec could not be encoded canonically",
			RequiredInputs: []string{"canonical final StackSpec v2"},
		}, err)
	}
	canonicalSpec, err := resolvedplan.DecodeDocument[map[string]any](canonical)
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.canonical-final-spec-decode-failed",
			Field:          "completion",
			Message:        "the canonical synthesized StackSpec could not be decoded for the completion result",
			RequiredInputs: []string{"canonical final StackSpec v2"},
		}, err)
	}

	resolved, err := resolver.Resolve(architecturev2.ResolveInput{
		StackSpec:        canonical,
		Inventory:        input.Inventory,
		TargetKitProfile: target,
	})
	if err != nil {
		return block(result, stackspecmigration.Blocker{
			Code:           "completion.cue-resolution-failed",
			Field:          "completion",
			Message:        "explicit completion candidate was rejected by the governed Architecture v2 CUE resolver",
			RequiredInputs: []string{"CUE-valid StackSpec v2 matching the embedded authority"},
		}, err)
	}

	result.Status = stackspecmigration.MigrationStatusCompleted
	result.CanonicalStackSpec = canonicalSpec
	result.CanonicalStackSpecBytes = canonical
	result.CanonicalStackSpecSHA256 = sha256Digest(canonical)
	result.PlanHash = resolved.PlanHash
	result.GeneratorEligible = generationReady(resolved.Plan)
	result.Report = bindCompletedReport(
		acceptedReport,
		result.CandidateSourceSHA256,
		result.CandidateIntentSHA256,
		result.MigrationReportSHA256,
		result.CanonicalStackSpecSHA256,
		resolved.PlanHash,
	)
	return result, nil
}

func reconcileCompletionReport(report stackspecmigration.Report) (stackspecmigration.Report, *stackspecmigration.Blocker) {
	for _, blocker := range report.Blockers {
		report.Decisions = append(report.Decisions, stackspecmigration.Decision{
			Code:   "completion.explicit-intent-satisfied",
			Field:  blocker.Field,
			From:   blocker.Code,
			To:     "explicit-v2",
			Reason: "the complete candidate supplied and reconciled the previously non-derivable intent; governed resolution is bound separately after it succeeds",
		})
	}
	manual := make([]stackspecmigration.ManualAction, 0, len(report.ManualActions))
	for _, action := range report.ManualActions {
		if completionActionSatisfied(action.Code) {
			report.Decisions = append(report.Decisions, stackspecmigration.Decision{
				Code:   "completion.manual-action-satisfied",
				Field:  strings.Join(action.Fields, ","),
				From:   action.Code,
				To:     "explicit-v2",
				Reason: "the complete candidate supplied and reconciled this intent; governed resolution is bound separately after it succeeds",
			})
			continue
		}
		manual = append(manual, action)
	}
	report.ManualActions = manual
	report.Blockers = []stackspecmigration.Blocker{}
	for index := range report.Warnings {
		if report.Warnings[index].RequiredAction == "" {
			continue
		}
		if !completionWarningActionSatisfied(report.Warnings[index].Code) {
			report.Status = stackspecmigration.MigrationStatusBlocked
			report.RequiresExplicitAcceptance = true
			return report, &stackspecmigration.Blocker{
				Code:           "completion.warning-action-unresolved",
				Field:          report.Warnings[index].Field,
				Message:        "completion cannot claim success while an independent warning action remains unresolved",
				RequiredInputs: []string{report.Warnings[index].RequiredAction},
			}
		}
		report.Decisions = append(report.Decisions, stackspecmigration.Decision{
			Code:   "completion.warning-action-satisfied",
			Field:  report.Warnings[index].Field,
			From:   report.Warnings[index].RequiredAction,
			To:     "explicit-v2",
			Reason: "the operator supplied and reconciled a complete explicit v2 candidate; governed resolution is bound separately after it succeeds",
		})
		report.Warnings[index].RequiredAction = ""
	}
	for _, action := range report.ManualActions {
		report.Status = stackspecmigration.MigrationStatusBlocked
		report.RequiresExplicitAcceptance = true
		return report, &stackspecmigration.Blocker{
			Code:           "completion.manual-action-unresolved",
			Field:          "report.manualActions",
			Message:        "completion cannot claim success while an independent manual action remains unresolved",
			RequiredInputs: append([]string(nil), action.Fields...),
		}
	}
	report.Status = stackspecmigration.MigrationStatusCompleted
	report.RequiresExplicitAcceptance = false
	return report, nil
}

func bindCompletedReport(report stackspecmigration.Report, candidateSourceSHA, candidateIntentSHA, reportHash, canonicalSHA, planHash string) stackspecmigration.Report {
	report.Decisions = append(report.Decisions,
		stackspecmigration.Decision{
			Code:   "completion.candidate-source-bound",
			Field:  "completion.candidateSourceSHA256",
			To:     candidateSourceSHA,
			Reason: "the exact operator-supplied native-v2 draft is bound to this completed migration",
		},
		stackspecmigration.Decision{
			Code:   "completion.candidate-intent-bound",
			Field:  "completion.candidateIntentSHA256",
			From:   candidateSourceSHA,
			To:     candidateIntentSHA,
			Reason: "canonical operator intent excludes system-owned source lineage and normalizes semantic sets before migration",
		},
		stackspecmigration.Decision{
			Code:   "completion.migration-report-bound",
			Field:  "completion.source.migration.reportHash",
			From:   candidateIntentSHA,
			To:     reportHash,
			Reason: "the synthesized source lineage binds the canonical non-circular migration decision record",
		},
		stackspecmigration.Decision{
			Code:   "completion.canonical-spec-bound",
			Field:  "completion.canonicalStackSpecSHA256",
			From:   reportHash,
			To:     canonicalSHA,
			Reason: "deterministic JSON represents the final synthesized migrated-v1 StackSpec without claiming CUE default expansion",
		},
		stackspecmigration.Decision{
			Code:   "completion.cue-resolved",
			Field:  "resolvedPlan.planHash",
			From:   canonicalSHA,
			To:     planHash,
			Reason: "the final synthesized StackSpec resolved through the governed embedded Architecture v2 authority",
		},
	)
	return report
}
