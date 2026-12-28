package restoreactivation

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
)

func stageIsolatedCloneVolumes(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
) ([]IsolatedVolumeVerification, error) {
	stagingRoot := "/" + strings.TrimPrefix(path.Clean(req.StagingPath), "/")
	if stagingRoot == "/" {
		return nil, &IsolatedRecoveryError{
			Code:  "missing_staged_data",
			Cause: errors.New("staged restore path must stay isolated inside staging volume"),
		}
	}
	var verified []IsolatedVolumeVerification
	for _, vol := range req.Volumes {
		createArgs := []string{
			"volume", "create",
			"--label", "com.docker.compose.project=" + req.CloneProject,
			"--label", "com.docker.compose.volume=" + vol.LogicalName,
			"--label", "io.stackkit.restore-drill.operation=" + req.DrillID,
			"--label", "io.stackkit.restore-drill.role=isolated-clone",
			"--label", "io.stackkit.restore-drill.workload=" + req.WorkloadRef,
			"--label", "io.stackkit.restore-drill.live-volume=" + vol.LiveName,
			vol.CloneName,
		}
		if _, err := rt.docker(ctx, createArgs...); err != nil {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_staged_data",
				Cause: fmt.Errorf("create clone volume %q: %w", vol.CloneName, err),
			}
		}
		if !vol.Backup {
			continue
		}

		stagedLeaf := path.Join(stagingRoot, vol.LiveName, "_data")
		stagedReadback, err := digestStagingPath(ctx, rt, req, stagedLeaf)
		if err != nil {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_staged_data",
				Cause: fmt.Errorf("staged backup data for volume %q is missing or unreadable: %w", vol.LiveName, err),
			}
		}
		if err := copyStagedToCloneVolume(ctx, rt, req, stagedLeaf, vol); err != nil {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_staged_data",
				Cause: fmt.Errorf("copy staged data into clone volume %q: %w", vol.CloneName, err),
			}
		}
		cloneReadback, err := digestCloneVolume(ctx, rt, req, vol)
		if err != nil {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_staged_data",
				Cause: fmt.Errorf("read back clone volume %q: %w", vol.CloneName, err),
			}
		}
		if stagedReadback.Files != cloneReadback.Files || stagedReadback.Bytes != cloneReadback.Bytes || stagedReadback.Digest != cloneReadback.Digest || stagedReadback.sample != cloneReadback.sample {
			return nil, &IsolatedRecoveryError{
				Code:  "missing_staged_data",
				Cause: fmt.Errorf("clone volume %q readback mismatch: staged (%d files, %s) != clone (%d files, %s)", vol.CloneName, stagedReadback.Files, stagedReadback.Digest, cloneReadback.Files, cloneReadback.Digest),
			}
		}
		verified = append(verified, IsolatedVolumeVerification{
			LiveName:          vol.LiveName,
			CloneName:         vol.CloneName,
			Files:             cloneReadback.Files,
			Bytes:             cloneReadback.Bytes,
			Digest:            cloneReadback.Digest,
			MatchesStaged:     true,
			PhotoSampleDigest: cloneReadback.sample,
		})
	}
	return verified, nil
}

// Bind one non-empty original's relative name and content hash without
// emitting its name. Both read-only mounts independently select the sample.
// Never select generated thumbnails or a link into a different volume.
const isolatedDigestScript = `root=$1
test -d "$root"
cd "$root"
# Check find and its hash workers directly. A successful sort must never
# mask a partial read. Keep file names inside the isolated helper.
hashes=$(find . -type f -exec sha256sum {} +)
list=$(printf '%s\n' "$hashes" | LC_ALL=C sort -k 2)
unset hashes
sizes=$(find . -type f -exec stat -c %s {} +)
printf '%s\n' "$sizes" | awk 'NF {n++; s+=$1} END {printf "%d %.0f ", n, s}'
digest=$(printf '%s\n' "$list" | sha256sum)
echo "${digest%% *}"
sample=$(printf '%s\n' "$list" | LC_ALL=C awk 'length($1)==64 && $1!="e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" && tolower($0) ~ /  [.]\/(library|upload)\/.*[.](jpe?g|heic|png|webp|avif)$/ {print; exit}')
if test -n "$sample"; then
  sum=$(printf '%s' "$sample" | sha256sum)
  echo "${sum%% *}"
else
  echo -
fi`

type isolatedReadback struct {
	backuplifecycle.VolumeReadback
	sample string
}

func parseIsolatedReadback(raw []byte) (isolatedReadback, error) {
	tree, sample, found := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	if !found {
		return isolatedReadback{}, errors.New("missing isolated sample observation")
	}
	volume, err := parseVolumeDigest([]byte(tree))
	if err != nil {
		return isolatedReadback{}, err
	}
	if sample == "-" {
		sample = ""
	} else if _, err := hex.DecodeString(sample); err != nil || len(sample) != 64 {
		return isolatedReadback{}, errors.New("invalid isolated sample digest")
	}
	return isolatedReadback{volume, sample}, nil
}

func digestStagingPath(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
	stagedLeaf string,
) (isolatedReadback, error) {
	args := []string{
		"run", "--rm", "--network", "none", "--read-only",
		"--label", "io.stackkit.restore-drill.operation=" + req.DrillID,
		"--user", "0:0",
		"--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src=" + req.StagingVolume + ",dst=/source,readonly",
		"--entrypoint", "/bin/sh",
		req.KopiaHelperImage,
		"-ceu", isolatedDigestScript, "--", "/source" + stagedLeaf,
	}
	raw, err := rt.docker(ctx, args...)
	if err != nil {
		return isolatedReadback{}, err
	}
	return parseIsolatedReadback(raw)
}

func copyStagedToCloneVolume(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
	stagedLeaf string,
	vol IsolatedVolumeInput,
) error {
	args := []string{
		"run", "--rm", "--network", "none", "--read-only",
		"--label", "io.stackkit.restore-drill.operation=" + req.DrillID,
		"--user", "0:0",
		"--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "FOWNER", "--cap-add", "DAC_OVERRIDE",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src=" + req.StagingVolume + ",dst=/source,readonly",
		"--mount", "type=volume,src=" + vol.CloneName + ",dst=/target",
		"--entrypoint", "/bin/sh",
		req.KopiaHelperImage,
		"-ceu", copyScript, "--", "/source" + stagedLeaf, "/target",
	}
	_, err := rt.docker(ctx, args...)
	return err
}

func digestCloneVolume(
	ctx context.Context,
	rt *dockerRuntime,
	req IsolatedApplicationRecoveryRequest,
	vol IsolatedVolumeInput,
) (isolatedReadback, error) {
	args := []string{
		"run", "--rm", "--network", "none", "--read-only",
		"--label", "io.stackkit.restore-drill.operation=" + req.DrillID,
		"--user", "0:0",
		"--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src=" + vol.CloneName + ",dst=/source,readonly",
		"--entrypoint", "/bin/sh",
		req.KopiaHelperImage,
		"-ceu", isolatedDigestScript, "--", "/source",
	}
	raw, err := rt.docker(ctx, args...)
	if err != nil {
		return isolatedReadback{}, err
	}
	return parseIsolatedReadback(raw)
}
