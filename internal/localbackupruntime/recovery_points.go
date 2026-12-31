package localbackupruntime

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// RetainedPoints counts the recovery points a repository really holds. One point
// can count in several columns, as Kopia keeps it for several reasons.
type RetainedPoints struct {
	Total   int `json:"total"`
	Daily   int `json:"daily"`
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
	Yearly  int `json:"yearly"`
}

// retainedSnapshots maps the operation tag of each finished snapshot to the
// reasons for which the repository keeps it.
type retainedSnapshots map[string][]string

var (
	errPointsUnreadable = errors.New("the recovery points of the repository cannot be read")
	terminalEscape      = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
)

// listRetained reads every snapshot in one call. The engine output may contain
// repository internals, so a failure carries one closed message only.
func (r *Runtime) listRetained(ctx context.Context, scope RecoveryScope) (retainedSnapshots, error) {
	var kopia backupexec.V2Engine
	switch engine := r.newEngine().(type) {
	case backupexec.V2Engine:
		kopia = engine
	case *backupexec.V2Engine:
		kopia = *engine
	default:
		return nil, errPointsUnreadable
	}
	if kopia.Exec == nil {
		return nil, errPointsUnreadable
	}
	secret, err := r.loadAuthorizedSecret(scope.OwnerRef, scope.AuthorityRef, scope.Lineage)
	if err != nil || len(secret) == 0 {
		return nil, errPointsUnreadable
	}
	input := append(append(make([]byte, 0, len(secret)+1), secret...), '\n')
	backupcustody.Clear(secret)
	defer clear(input)
	out, err := kopia.Exec(ctx, []string{"kopia", "--config-file", backupexec.DefaultConfigFile, "snapshot", "list", "--all", "--json"}, input)
	if err != nil {
		return nil, errPointsUnreadable
	}
	return parseRetained(out)
}

func parseRetained(out string) (retainedSnapshots, error) {
	type row struct {
		Tags            map[string]string `json:"tags"`
		Incomplete      string            `json:"incomplete"`
		RetentionReason []string          `json:"retentionReason"`
	}
	out = terminalEscape.ReplaceAllString(out, "")
	for start := strings.IndexByte(out, '['); start >= 0; {
		var rows []row
		if json.NewDecoder(strings.NewReader(out[start:])).Decode(&rows) == nil {
			result := make(retainedSnapshots, len(rows))
			for _, item := range rows {
				if operation := item.Tags["tag:stackkit.operation"]; operation != "" && item.Incomplete == "" {
					result[operation] = item.RetentionReason
				}
			}
			return result, nil
		}
		next := strings.IndexByte(out[start+1:], '[')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return nil, errPointsUnreadable
}

// recordedRun is one finished backup of the whole server with the volumes it holds.
type recordedRun struct {
	anchor  backuplifecycle.SnapshotAnchor
	volumes map[string]localbackuppolicy.SnapshotSource
	tags    map[string]string // volume to operation tag
}

// holds reports whether the repository still has the snapshot of this volume. An
// unreadable repository proves nothing either way, so the receipt then counts.
func (run recordedRun) holds(volume string, retained retainedSnapshots) bool {
	tag, recorded := run.tags[volume]
	if !recorded || retained == nil {
		return recorded
	}
	_, exists := retained[tag]
	return exists
}

// countPoints counts the runs that still hold every one of the volumes: a class
// is only restorable from a point that has all of it.
func countPoints(runs []recordedRun, volumes []string, retained retainedSnapshots) RetainedPoints {
	var points RetainedPoints
	for _, run := range runs {
		if slices.ContainsFunc(volumes, func(volume string) bool { return !run.holds(volume, retained) }) {
			continue
		}
		points.Total++
		for reason, count := range map[string]*int{"daily-": &points.Daily, "weekly-": &points.Weekly, "monthly-": &points.Monthly, "annual-": &points.Yearly} {
			if !slices.ContainsFunc(volumes, func(volume string) bool {
				return !slices.ContainsFunc(retained[run.tags[volume]], func(kept string) bool { return strings.HasPrefix(kept, reason) })
			}) {
				*count++
			}
		}
	}
	return points
}
