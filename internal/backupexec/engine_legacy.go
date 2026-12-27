package backupexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (e Engine) RepositoryStatusJSON(ctx context.Context) (string, error) {
	return e.Exec(ctx, []string{"kopia", "repository", "status", "--json"})
}

func (e Engine) Mkdir(ctx context.Context, path string) (string, error) {
	return e.Exec(ctx, []string{"mkdir", "-p", path})
}

func (e Engine) CreateFilesystemRepository(ctx context.Context, path string) (string, error) {
	return e.Exec(ctx, []string{"kopia", "repository", "create", "filesystem", "--path", path})
}

func (e Engine) ConnectFilesystemRepository(ctx context.Context, path string) (string, error) {
	return e.Exec(ctx, []string{"kopia", "repository", "connect", "filesystem", "--path", path})
}

func (e Engine) CreateS3Repository(ctx context.Context, repo S3Repository, password string) (string, error) {
	return e.attachLegacyS3Repository(ctx, "create", repo, password)
}

func (e Engine) ConnectS3Repository(ctx context.Context, repo S3Repository, password string) (string, error) {
	return e.attachLegacyS3Repository(ctx, "connect", repo, password)
}

// EnsureFilesystemRepository connects to (or first creates) a local
// filesystem repository: status pre-check, mkdir, create, and connect when
// the repository already exists. CLI configure and the backup_run local
// branch share this single sequence.
func (e Engine) EnsureFilesystemRepository(ctx context.Context, path string) (string, error) {
	if path == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\x00\r\n") {
		return "", errors.New("filesystem repository target must be an absolute container path")
	}
	exact := func(out string) bool {
		status, err := parseRepositoryStatusJSON(out)
		return err == nil && status.Configured && status.Storage == "filesystem" && status.StoragePath == path
	}
	out, err := e.RepositoryStatusJSON(ctx)
	if err == nil {
		status, parseErr := parseRepositoryStatusJSON(out)
		if parseErr != nil {
			return "", errors.New("cannot verify the configured filesystem repository identity")
		}
		if status.Configured && !exact(out) {
			return "", errors.New("configured Kopia repository identity is missing or differs from the requested filesystem target")
		}
		if status.Configured {
			return out, nil
		}
	}
	if err != nil && !OutputLooksNotConfigured(out, err) {
		return out, fmt.Errorf("check kopia repository status: %w", err)
	}
	if _, err := e.Mkdir(ctx, path); err != nil {
		return "", fmt.Errorf("prepare repository path %s: %w", path, err)
	}
	out, err = e.CreateFilesystemRepository(ctx, path)
	if err != nil {
		if !OutputLooksRepoExists(out, err) {
			return out, fmt.Errorf("create kopia repository %s: %w", path, err)
		}
		out, err = e.ConnectFilesystemRepository(ctx, path)
		if err != nil {
			return out, fmt.Errorf("connect existing kopia repository %s: %w", path, err)
		}
	}
	out, err = e.RepositoryStatusJSON(ctx)
	if err != nil || !exact(out) {
		return "", errors.New("connected Kopia repository does not match the requested filesystem target")
	}
	return out, nil
}

// EnsureS3Repository connects to (or first creates) the S3-compatible
// repository. An already connected repository must prove the requested target
// before reuse; checking identity never disconnects or switches repositories.
func (e Engine) EnsureS3Repository(ctx context.Context, repo S3Repository, password string) (string, error) {
	canonical, err := CanonicalS3Repository(repo, []byte(password))
	if err != nil {
		return "", err
	}
	repo = canonical
	out, err := e.RepositoryStatusJSON(ctx)
	if err == nil {
		status, parseErr := parseRepositoryStatusJSON(out)
		if parseErr != nil {
			return "", errors.New("cannot verify the configured Kopia repository identity; inspect repository status and explicitly configure the intended S3 target before retrying")
		}
		if !status.Configured || status.Storage != "s3" || status.InsecureTLS ||
			status.S3Endpoint == "" || status.S3Bucket == "" ||
			status.S3Endpoint != repo.Endpoint || status.S3Bucket != repo.Bucket || status.S3Prefix != repo.Prefix ||
			(repo.Region != "" && status.S3Region != repo.Region) {
			return "", errors.New("configured Kopia repository identity is missing or differs from the requested S3 target; inspect repository status and explicitly configure the intended target before retrying")
		}
		return out, nil
	}
	if err != nil && !OutputLooksNotConfigured(out, err) {
		return out, fmt.Errorf("check kopia repository status: %w", err)
	}
	out, err = e.CreateS3Repository(ctx, repo, password)
	if err != nil {
		if !OutputLooksRepoExists(out, err) {
			return out, fmt.Errorf("create kopia s3 repository %s/%s: %w", repo.Endpoint, repo.Bucket, err)
		}
		out, err = e.ConnectS3Repository(ctx, repo, password)
		if err != nil {
			return out, fmt.Errorf("connect existing kopia s3 repository %s/%s: %w", repo.Endpoint, repo.Bucket, err)
		}
	}
	out, err = e.RepositoryStatusJSON(ctx)
	if err != nil {
		return "", errors.New("connected Kopia repository identity could not be verified")
	}
	status, parseErr := parseRepositoryStatusJSON(out)
	if parseErr != nil || !status.Configured || status.Storage != "s3" || status.InsecureTLS ||
		status.S3Endpoint != repo.Endpoint || status.S3Bucket != repo.Bucket || status.S3Prefix != repo.Prefix ||
		(repo.Region != "" && status.S3Region != repo.Region) {
		return "", errors.New("connected Kopia repository does not match the requested S3 target")
	}
	return out, nil
}

func (e Engine) Snapshot(ctx context.Context, source, description string) (string, error) {
	return e.Exec(ctx, []string{
		"kopia", "snapshot", "create", source,
		"--description", description,
	})
}

// SnapshotForOperation binds a legacy run to the same operation tag used by
// native-v2 recovery. A wall-clock window never identifies a backup run.
func (e Engine) SnapshotForOperation(ctx context.Context, source, description, operationID string) (Snapshot, error) {
	if !validOperationID(operationID) {
		return Snapshot{}, errors.New("snapshot operation id is invalid")
	}
	out, err := e.Exec(ctx, []string{"kopia", "snapshot", "create", source,
		"--description", description, "--tags", "stackkit.operation:" + operationID, "--json"})
	if err != nil {
		return Snapshot{}, err
	}
	snapshot, err := ParseSnapshotCreate(out)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse snapshot operation receipt: %w", err)
	}
	if snapshot.SourcePath != source || snapshot.OperationID != operationID || snapshot.Description != description {
		return Snapshot{}, errors.New("snapshot receipt does not match the requested operation and source")
	}
	return snapshot, nil
}

func (e Engine) ListSnapshotsJSON(ctx context.Context) (string, error) {
	return e.Exec(ctx, []string{"kopia", "snapshot", "list", "--json"})
}

func (e Engine) Restore(ctx context.Context, snapshotID, target string) (string, error) {
	return e.Exec(ctx, []string{"kopia", "snapshot", "restore", snapshotID, target})
}

// DeleteSnapshots removes the given snapshot manifests. Kopia requires the
// --delete flag to confirm destructive intent (kopia.io command-line
// reference, snapshot-delete).
func (e Engine) DeleteSnapshots(ctx context.Context, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", nil
	}
	args := append([]string{"kopia", "snapshot", "delete", "--delete"}, ids...)
	return e.Exec(ctx, args)
}

// MaintenanceRunFull compacts and garbage-collects the repository after bulk
// snapshot deletion so wiped data actually leaves the store.
func (e Engine) MaintenanceRunFull(ctx context.Context) (string, error) {
	return e.Exec(ctx, []string{"kopia", "maintenance", "run", "--full"})
}

// Disconnect detaches the agent from the repository without deleting remote
// data. backup_wipe calls it last so a wiped node no longer holds
// repository credentials in its Kopia config.
func (e Engine) Disconnect(ctx context.Context) (string, error) {
	return e.Exec(ctx, []string{"kopia", "repository", "disconnect"})
}

func (e Engine) attachLegacyS3Repository(ctx context.Context, verb string, repo S3Repository, password string) (string, error) {
	if e.SecretExec == nil {
		return "", errors.New("S3 repository requires the sensitive stdin executor")
	}
	endpoint, input, err := prepareS3Repository(repo, []byte(password))
	if err != nil {
		return "", err
	}
	defer clear(input)
	command := []string{"kopia", "repository", verb, "s3",
		"--bucket", repo.Bucket, "--endpoint", endpoint}
	if repo.Region != "" {
		command = append(command, "--region", repo.Region)
	}
	if repo.Prefix != "" {
		command = append(command, "--prefix", repo.Prefix)
	}
	out, err := e.SecretExec(ctx, command, input)
	if err != nil {
		return redactSensitiveValue(out, input), &safeDiagnosticError{message: redactSensitiveValue(err.Error(), input)}
	}
	return redactSensitiveValue(out, input), nil
}
