package restoreactivation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
)

func (runtime *dockerRuntime) CleanupRollback(
	ctx context.Context,
	authority Authority,
	volume Volume,
) error {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return err
	}
	if err := runtime.inspectRollback(ctx, authority, volume); err != nil {
		if runtime.volumeGone(ctx, volume.RollbackName) {
			return nil
		}
		return err
	}
	_, err := runtime.docker(ctx, "volume", "rm", volume.RollbackName)
	if err != nil && runtime.volumeGone(ctx, volume.RollbackName) {
		return nil
	}
	return wrapDocker("remove rollback volume", err)
}

// Docker volume create reuses an existing name without updating its labels.
// Verify custody before either copying rollback data or removing the volume.
func (runtime *dockerRuntime) inspectRollback(ctx context.Context, authority Authority, volume Volume) error {
	output, err := runtime.docker(ctx, "volume", "inspect", volume.RollbackName)
	if err != nil {
		return wrapDocker("inspect rollback volume", err)
	}
	var inspected []struct {
		Name   string            `json:"Name"`
		Driver string            `json:"Driver"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(output, &inspected); err != nil || len(inspected) != 1 {
		return errors.New("restoreactivation: rollback volume inspection is invalid")
	}
	actual := inspected[0]
	if actual.Name != volume.RollbackName || actual.Driver != "local" ||
		actual.Labels["io.stackkit.restore.operation"] != authority.OperationID ||
		actual.Labels["io.stackkit.restore.source"] != volume.LiveName ||
		actual.Labels["io.stackkit.restore.role"] != "rollback" {
		return errors.New("restoreactivation: rollback volume differs from the verified operation")
	}
	return nil
}

func (runtime *dockerRuntime) volumeGone(ctx context.Context, name string) bool {
	// A failed inspect or removal is not proof of absence: require a successful
	// daemon listing and compare exact names, including after a partial cleanup.
	output, err := runtime.docker(ctx, "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return false
	}
	for _, actual := range strings.Fields(string(output)) {
		if actual == name {
			return false
		}
	}
	return true
}

func (runtime *dockerRuntime) DigestVolume(
	ctx context.Context,
	authority Authority,
	volume Volume,
	staged bool,
) (backuplifecycle.VolumeReadback, error) {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	source, root := volume.LiveName, "/source"
	if staged {
		relative, err := stagingVolumeRelativePath(authority, volume)
		if err != nil {
			return backuplifecycle.VolumeReadback{}, err
		}
		source, root = authority.StagingVolume, "/source/"+relative
	}
	script := digestScript
	if strings.HasPrefix(authority.OperationID, "transfer-import.") {
		script = transferDigestScript
	} else if strings.HasPrefix(authority.OperationID, OwnCheckpointOperationPrefix) {
		script = treeDigestScript
	}
	output, err := runtime.docker(ctx,
		"run", "--name", helperName(authority, "digest-"+volume.LiveName),
		"--label", "io.stackkit.restore.operation="+authority.OperationID,
		"--label", "io.stackkit.restore.plan="+authority.PlanHash,
		"--rm", "--network", "none", "--read-only",
		"--user", "0:0",
		"--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src="+source+",dst=/source,readonly",
		"--entrypoint", "/bin/sh",
		authority.KopiaHelperImage,
		"-ceu", script, "--", root,
	)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, wrapDocker("read back governed volume", err)
	}
	if strings.HasPrefix(authority.OperationID, "transfer-import.") {
		fields := strings.Fields(string(output))
		if len(fields) != 4 || len(fields[3]) != 64 {
			return backuplifecycle.VolumeReadback{}, errors.New("transfer metadata digest output invalid")
		}
		if _, err := hex.DecodeString(fields[3]); err != nil {
			return backuplifecycle.VolumeReadback{}, err
		}
		result, err := parseVolumeDigest([]byte(strings.Join(fields[:3], " ")))
		result.MetadataDigest = fields[3]
		return result, err
	}
	return parseVolumeDigest(output)
}

func parseVolumeDigest(output []byte) (backuplifecycle.VolumeReadback, error) {
	fields := strings.Fields(string(output))
	if len(fields) != 3 || len(fields[2]) != 64 {
		return backuplifecycle.VolumeReadback{}, errors.New("restoreactivation: volume digest output is malformed")
	}
	files, filesErr := strconv.ParseInt(fields[0], 10, 64)
	size, sizeErr := strconv.ParseInt(fields[1], 10, 64)
	if filesErr != nil || sizeErr != nil || files < 0 || size < 0 {
		return backuplifecycle.VolumeReadback{}, errors.New("restoreactivation: volume digest counts are malformed")
	}
	return backuplifecycle.VolumeReadback{Files: files, Bytes: size, Digest: fields[2]}, nil
}

func (runtime *dockerRuntime) copyVolume(
	ctx context.Context,
	authority Authority,
	volume Volume,
	source, sourcePath, destination string,
) error {
	args := []string{
		"run", "--name", helperName(authority, volume.LiveName),
		"--label", "io.stackkit.restore.operation=" + authority.OperationID,
		"--label", "io.stackkit.restore.plan=" + authority.PlanHash,
		"--rm", "--network", "none", "--read-only",
		"--user", "0:0",
		"--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "FOWNER",
		"--cap-add", "DAC_OVERRIDE",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src=" + source + ",dst=/source,readonly",
		"--mount", "type=volume,src=" + destination + ",dst=/target",
		"--entrypoint", "/bin/sh",
		authority.KopiaHelperImage,
		"-ceu", copyScript, "--", "/source" + sourcePath, "/target",
	}
	if _, err := runtime.docker(ctx, args...); err != nil {
		return wrapDocker("copy governed volume", err)
	}
	return nil
}

func requireAuthorityVolume(authority Authority, volume Volume) error {
	for _, expected := range authority.VolumeDetails {
		if expected == volume {
			return nil
		}
	}
	return errors.New("restoreactivation: foreign volume is outside the activation authority")
}

func helperName(authority Authority, purpose string) string {
	sum := sha256.Sum256([]byte(authority.OperationID + "\x00" + purpose))
	return "stackkit-restore-" + hex.EncodeToString(sum[:8])
}
