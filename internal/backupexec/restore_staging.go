package backupexec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// A killed CLI or an expired deadline ends only the `docker exec` client. The
// Kopia process inside the container keeps writing the staged copy, so it is
// ended first; only then does removing the copy leave nothing behind. Every
// path is passed as an argument, rm never follows links within the tree, and
// a substituted root or leaf is refused.
const stagedRestoreWriters = `target=$1
test -d /restore-staging && test ! -L /restore-staging
test ! -L "$target"
writers() {
  for process in /proc/[0-9]*; do
    name=$(cat "$process/comm" 2>/dev/null) || continue
    test "$name" = kopia || continue
    arguments=$(tr '\000' ' ' < "$process/cmdline" 2>/dev/null) || continue
    case "$arguments" in *"$target"*) printf '%s ' "${process#/proc/}" ;; esac
  done
}
`

const discardStagedRestoreScript = stagedRestoreWriters + `signal=TERM
for attempt in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
  pids=$(writers)
  test -n "$pids" || break
  test "$attempt" -lt 10 || signal=KILL
  kill -s "$signal" $pids 2>/dev/null || true
  sleep 0.5
done
test -z "$(writers)"
rm -rf -- "$target"
test ! -e "$target" && test ! -L "$target"`

// rmdir removes an empty folder and refuses one that holds anything.
const freshStagedRestoreScript = stagedRestoreWriters + `test -z "$(writers)"
test ! -e "$target" || rmdir -- "$target"`

// RequireFreshStaging refuses to stage a restore where an earlier one left
// files, or still writes: Kopia keeps what is already there, and the copy would
// be a mixture of both.
func RequireFreshStaging(ctx context.Context, policy localbackuppolicy.Policy, operationID string) error {
	if !validOperationID(operationID) {
		return errors.New("staging a restore requires its operation ID")
	}
	client, container, err := inspectDockerV2SourceRuntime(ctx, newLocalDockerV2Client, policy.SourceProjection())
	if err != nil {
		return err
	}
	if _, err := client.ExecWithStdin(ctx, container.ID, []string{
		"/bin/sh", "-ceu", freshStagedRestoreScript, "--", localbackuppolicy.RestorePathForOperation(operationID),
	}, nil); err != nil {
		return errors.New("the folder of this restore is not fresh or could not be checked; start the restore anew with a new operation ID")
	}
	return nil
}

// DiscardStagedRestore ends the Kopia process that still writes the staged
// copy of exactly this restore operation and removes that copy. It is safe to
// repeat and does nothing when the operation left nothing.
func DiscardStagedRestore(ctx context.Context, policy localbackuppolicy.Policy, operationID string) error {
	if !validOperationID(operationID) {
		return errors.New("discarding a staged restore requires its operation ID")
	}
	client, container, err := inspectDockerV2SourceRuntime(ctx, newLocalDockerV2Client, policy.SourceProjection())
	if err != nil {
		return err
	}
	if _, err := client.ExecWithStdin(ctx, container.ID, []string{
		"/bin/sh", "-ceu", discardStagedRestoreScript, "--", localbackuppolicy.RestorePathForOperation(operationID),
	}, nil); err != nil {
		return errors.New("the staged restore could not be removed completely")
	}
	return nil
}

// RestoreStagingFreeBytes measures the space the staging volume can still take.
func RestoreStagingFreeBytes(ctx context.Context, policy localbackuppolicy.Policy) (int64, error) {
	client, container, err := inspectDockerV2SourceRuntime(ctx, newLocalDockerV2Client, policy.SourceProjection())
	if err != nil {
		return 0, err
	}
	out, err := client.ExecWithStdin(ctx, container.ID, []string{"df", "-Pk", localbackuppolicy.RestoreStagingPath}, nil)
	if err != nil {
		return 0, errors.New("the free space of the restore staging volume could not be read")
	}
	return parsePOSIXFreeBytes(out)
}

func newLocalDockerV2Client(timeout time.Duration) dockerV2Client {
	return docker.NewLocalClient(docker.WithTimeout(timeout))
}

// parsePOSIXFreeBytes reads the available kibibytes of `df -Pk <one path>`.
func parsePOSIXFreeBytes(out string) (int64, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		return 0, errors.New("the free space report has an unexpected form")
	}
	fields := strings.Fields(lines[1])
	if len(fields) < 6 {
		return 0, errors.New("the free space report has an unexpected form")
	}
	kibibytes, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || kibibytes < 0 || kibibytes > (1<<63-1)/1024 {
		return 0, fmt.Errorf("the free space report has no valid size")
	}
	return kibibytes * 1024, nil
}
