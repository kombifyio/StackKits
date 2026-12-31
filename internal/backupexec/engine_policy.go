package backupexec

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// comingKeepLatest is the rule a later release writes, so that several backups
// on one day are kept. This release only accepts it: the one before refuses
// every other number than 0, and a home that goes back to it would make no more
// backups. The release that writes it follows once homes go back to this one.
const comingKeepLatest = 3

// ConfigureSourcePolicy applies the CUE-resolved exclusions to the exact
// snapshot source using a closed argv construction.
func (e V2Engine) ConfigureSourcePolicy(ctx context.Context, source string, excludePaths []string, password []byte) error {
	if len(e.sources) > 0 {
		return e.configureClassSources(ctx, source, excludePaths, password)
	}
	if e.retention != nil {
		if err := e.retention.Validate(); err != nil {
			return err
		}
	}
	relativeExcludes, err := e.governedRelativeExcludes(source, excludePaths)
	if err != nil {
		return err
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return err
	}
	if _, err := e.invoke(ctx, []string{"policy", "delete", source}, input); err != nil {
		clear(input)
		return fmt.Errorf("reset kopia source policy: %w", err)
	}
	clear(input)

	command := []string{
		"policy", "set",
		"--inherit=false",
		"--manual",
	}
	if e.retention != nil {
		command = append(command,
			"--keep-latest", "0", "--keep-hourly", "0",
			"--keep-daily", strconv.Itoa(e.retention.KeepDaily),
			"--keep-weekly", strconv.Itoa(e.retention.KeepWeekly),
			"--keep-monthly", strconv.Itoa(e.retention.KeepMonthly),
			"--keep-annual", strconv.Itoa(e.retention.KeepYearly),
		)
	}
	for _, relative := range relativeExcludes {
		command = append(command, "--add-ignore", relative)
	}
	command = append(command, source)
	input, err = repositoryPasswordInput(password, 1)
	if err != nil {
		return err
	}
	if _, err := e.invoke(ctx, command, input); err != nil {
		clear(input)
		return fmt.Errorf("configure kopia source policy: %w", err)
	}
	clear(input)

	policy, err := e.SourcePolicy(ctx, source, excludePaths, password)
	if err != nil {
		return err
	}
	if !policy.Exact {
		return fmt.Errorf("effective kopia source policy differs from the governed local backup policy")
	}
	return nil
}

// SourcePolicy reads back Kopia's complete effective source policy. Exact is
// true only for the governed ignores, explicit retention, and manual-only
// scheduling. Every other effective field is drift: inherited retention, dot-ignore files such as
// .kopiaignore, traversal/error filters, timers, actions, and future fields
// all fail closed instead of changing selection or autonomous behavior.
func (e V2Engine) SourcePolicy(ctx context.Context, source string, excludePaths []string, password []byte) (SourcePolicy, error) {
	if len(e.sources) > 0 {
		return e.classSourcePolicy(ctx, source, excludePaths, password)
	}
	expected, err := e.governedRelativeExcludes(source, excludePaths)
	if err != nil {
		return SourcePolicy{}, err
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return SourcePolicy{}, err
	}
	defer clear(input)
	out, err := e.invoke(ctx, []string{"policy", "show", source, "--json"}, input)
	if err != nil {
		return SourcePolicy{}, fmt.Errorf("read effective kopia source policy: %w", err)
	}
	var row map[string]json.RawMessage
	if err := decodePTYJSONObject(out, &row); err != nil {
		return SourcePolicy{}, fmt.Errorf("parse effective kopia source policy: %w", err)
	}
	var files map[string]json.RawMessage
	if err := json.Unmarshal(row["files"], &files); err != nil {
		return SourcePolicy{}, fmt.Errorf("parse effective kopia source policy: %w", err)
	}
	var ignores []string
	if raw, exists := files["ignore"]; exists {
		if err := json.Unmarshal(raw, &ignores); err != nil {
			return SourcePolicy{}, fmt.Errorf("parse effective kopia source policy ignores: %w", err)
		}
	} else if e.selection == nil || len(expected) != 0 {
		return SourcePolicy{}, fmt.Errorf("effective kopia source policy omits governed ignores")
	}
	var scheduling map[string]json.RawMessage
	if err := json.Unmarshal(row["scheduling"], &scheduling); err != nil {
		return SourcePolicy{}, fmt.Errorf("parse effective kopia source scheduling policy: %w", err)
	}
	var manual bool
	if err := json.Unmarshal(scheduling["manual"], &manual); err != nil {
		return SourcePolicy{}, fmt.Errorf("parse effective kopia source manual policy: %w", err)
	}
	effective := make([]string, 0, len(ignores))
	relative := make([]string, 0, len(ignores))
	for _, ignore := range ignores {
		if ignore == "" || strings.HasPrefix(ignore, "/") || path.Clean(ignore) != ignore ||
			ignore == ".." || strings.HasPrefix(ignore, "../") {
			return SourcePolicy{}, fmt.Errorf("effective kopia source policy contains a non-canonical ignore rule")
		}
		relative = append(relative, ignore)
		effective = append(effective, source+"/"+ignore)
	}
	slices.Sort(relative)
	slices.Sort(expected)
	exactShape := exactKopiaSourcePolicyShape(row, e.retention) &&
		(len(files) == 1 || (e.selection != nil && len(expected) == 0 && len(files) == 0)) &&
		len(scheduling) == 1 &&
		manual
	return SourcePolicy{
		Source:       source,
		ExcludePaths: effective,
		Exact:        exactShape && slices.Equal(relative, expected),
	}, nil
}

func exactKopiaSourcePolicyShape(row map[string]json.RawMessage, retention *localbackuppolicy.Retention) bool {
	emptyObjects := []string{
		"errorHandling",
		"compression",
		"metadataCompression",
		"splitter",
		"actions",
		"upload",
	}
	if len(row) != len(emptyObjects)+5 || !exactKopiaRetention(row["retention"], retention) {
		return false
	}
	for _, name := range emptyObjects {
		var value map[string]json.RawMessage
		if err := json.Unmarshal(row[name], &value); err != nil || len(value) != 0 {
			return false
		}
	}
	var osSnapshots map[string]json.RawMessage
	if err := json.Unmarshal(row["osSnapshots"], &osSnapshots); err != nil ||
		len(osSnapshots) != 1 {
		return false
	}
	var volumeShadowCopy map[string]json.RawMessage
	if err := json.Unmarshal(osSnapshots["volumeShadowCopy"], &volumeShadowCopy); err != nil ||
		len(volumeShadowCopy) != 0 {
		return false
	}
	var logging map[string]json.RawMessage
	if err := json.Unmarshal(row["logging"], &logging); err != nil ||
		len(logging) != 2 {
		return false
	}
	for _, name := range []string{"directories", "entries"} {
		var value map[string]json.RawMessage
		if err := json.Unmarshal(logging[name], &value); err != nil || len(value) != 0 {
			return false
		}
	}
	return true
}

func exactKopiaRetention(raw json.RawMessage, expected *localbackuppolicy.Retention) bool {
	var actual map[string]json.RawMessage
	if err := json.Unmarshal(raw, &actual); err != nil || actual == nil {
		return false
	}
	if expected == nil {
		return len(actual) == 0
	}
	if expected.Validate() != nil {
		return false
	}
	latest := 0
	if string(actual["keepLatest"]) == strconv.Itoa(comingKeepLatest) {
		latest = comingKeepLatest
	}
	values := map[string]int{
		"keepLatest": latest, "keepHourly": 0,
		"keepDaily": expected.KeepDaily, "keepWeekly": expected.KeepWeekly,
		"keepMonthly": expected.KeepMonthly, "keepAnnual": expected.KeepYearly,
	}
	if len(actual) != len(values) {
		return false
	}
	for name, wanted := range values {
		var value *int
		if err := json.Unmarshal(actual[name], &value); err != nil || value == nil || *value != wanted {
			return false
		}
	}
	return true
}

func (e V2Engine) governedRelativeExcludes(source string, excludePaths []string) ([]string, error) {
	if e.selection != nil {
		return selectedRelativeExcludes(*e.selection, source, excludePaths)
	}
	governed := localbackuppolicy.GovernedSource()
	if source != governed.ContainerPath {
		return nil, fmt.Errorf("snapshot source must be %q", governed.ContainerPath)
	}
	if !localbackuppolicy.IsRecognizedSnapshotSelectionForCoreModule(e.coreModuleRef, source, excludePaths) {
		return nil, fmt.Errorf("snapshot exclusions must equal the governed local backup policy")
	}
	source, err := cleanAbsoluteContainerPath(source)
	if err != nil {
		return nil, fmt.Errorf("invalid snapshot source: %w", err)
	}
	if source != DefaultVolumeSource {
		return nil, fmt.Errorf("snapshot source must be %q", DefaultVolumeSource)
	}
	if len(excludePaths) == 0 {
		return nil, fmt.Errorf("at least one snapshot exclusion is required")
	}
	relative := make([]string, 0, len(excludePaths))
	for _, excludePath := range excludePaths {
		excludePath, err = cleanAbsoluteContainerPath(excludePath)
		if err != nil {
			return nil, fmt.Errorf("invalid snapshot exclusion: %w", err)
		}
		if !strings.HasPrefix(excludePath, source+"/") {
			return nil, fmt.Errorf("snapshot exclusion %q must be below source %q", excludePath, source)
		}
		relative = append(relative, strings.TrimPrefix(excludePath, source+"/"))
	}
	return relative, nil
}

func cleanAbsoluteContainerPath(value string) (string, error) {
	if value == "" || !strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("path must be absolute")
	}
	cleaned := path.Clean(value)
	if cleaned != value {
		return "", fmt.Errorf("path must be canonical")
	}
	return cleaned, nil
}
