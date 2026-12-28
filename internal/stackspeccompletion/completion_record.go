package stackspeccompletion

import (
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

type migrationDecisionRecordInput struct {
	LegacySourceRef        string
	LegacySourceSHA256     string
	CandidateIntentSHA256  string
	TargetKitProfile       stackspecmigration.KitProfile
	ArchitectureProjection *stackspecmigration.NormalizedArchitecture
	Report                 stackspecmigration.Report
}

type migrationDecisionRecord struct {
	APIVersion             string                                     `json:"apiVersion"`
	AdapterVersion         string                                     `json:"adapterVersion"`
	Source                 migrationDecisionSource                    `json:"source"`
	TargetKitProfile       stackspecmigration.KitProfile              `json:"targetKitProfile"`
	CandidateIntentSHA256  string                                     `json:"candidateIntentSHA256"`
	ArchitectureProjection *stackspecmigration.NormalizedArchitecture `json:"architectureProjection"`
	Report                 stackspecmigration.Report                  `json:"report"`
}

type migrationDecisionSource struct {
	APIVersion string `json:"apiVersion"`
	Ref        string `json:"ref"`
	SHA256     string `json:"sha256"`
}

func canonicalMigrationDecisionRecord(input migrationDecisionRecordInput) ([]byte, string, error) {
	record := migrationDecisionRecord{
		APIVersion:     "stackkit.migration-decision/v1",
		AdapterVersion: migrationAdapterVersion,
		Source: migrationDecisionSource{
			APIVersion: stackspecmigration.APIVersionV1,
			Ref:        input.LegacySourceRef,
			SHA256:     input.LegacySourceSHA256,
		},
		TargetKitProfile:       input.TargetKitProfile,
		CandidateIntentSHA256:  input.CandidateIntentSHA256,
		ArchitectureProjection: input.ArchitectureProjection,
		Report:                 input.Report,
	}
	canonical, err := resolvedplan.CanonicalJSON(record)
	if err != nil {
		return nil, "", err
	}
	return canonical, sha256Digest(canonical), nil
}

func migratedSourceLineage(legacySourceRef, reportHash string, warnings []stackspecmigration.Warning) map[string]any {
	warningCodes := make([]string, 0, len(warnings))
	seen := make(map[string]struct{}, len(warnings))
	for _, warning := range warnings {
		code := strings.TrimSpace(warning.Code)
		if code == "" {
			continue
		}
		if _, exists := seen[code]; exists {
			continue
		}
		seen[code] = struct{}{}
		warningCodes = append(warningCodes, code)
	}
	sort.Strings(warningCodes)
	warningValues := make([]any, len(warningCodes))
	for index, code := range warningCodes {
		warningValues[index] = code
	}
	return map[string]any{
		"kind": "migrated-v1",
		"ref":  legacySourceRef,
		"migration": map[string]any{
			"fromAPIVersion": stackspecmigration.APIVersionV1,
			"adapterVersion": migrationAdapterVersion,
			"reportHash":     reportHash,
			"accepted":       true,
			"ambiguous":      false,
			"warnings":       warningValues,
			"manualActions":  []any{},
		},
	}
}

func canonicalJSON(value map[string]any) ([]byte, error) {
	return resolvedplan.CanonicalJSON(value)
}
