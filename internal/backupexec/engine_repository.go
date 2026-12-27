package backupexec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// CreateFilesystemRepository initializes a native-v2 local repository. The
// repository password is supplied only to the fixed per-process password
// adapter over sensitive stdin; it is never part of Docker argv or persistent
// container configuration.
func (e V2Engine) CreateFilesystemRepository(ctx context.Context, repositoryPath string, password []byte) error {
	_, err := e.createFilesystemRepository(ctx, repositoryPath, password)
	return err
}

func (e V2Engine) createFilesystemRepository(ctx context.Context, repositoryPath string, password []byte) (string, error) {
	if e.offsite {
		return "", fmt.Errorf("offsite engine cannot create a filesystem repository")
	}
	if repositoryPath != DefaultRepositoryPath {
		return "", fmt.Errorf("repository path must be %q", DefaultRepositoryPath)
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return "", err
	}
	defer clear(input)
	return e.invoke(ctx, []string{
		"repository", "create", "filesystem",
		"--path", repositoryPath,
		"--cache-directory", DefaultCacheDirectory,
	}, input)
}

// ConnectFilesystemRepository connects the native-v2 runtime to an existing
// local repository without placing its password in argv or environment.
func (e V2Engine) ConnectFilesystemRepository(ctx context.Context, repositoryPath string, password []byte) error {
	_, err := e.connectFilesystemRepository(ctx, repositoryPath, password)
	return err
}

func (e V2Engine) connectFilesystemRepository(ctx context.Context, repositoryPath string, password []byte) (string, error) {
	if e.offsite {
		return "", fmt.Errorf("offsite engine cannot connect a filesystem repository")
	}
	if repositoryPath != DefaultRepositoryPath {
		return "", fmt.Errorf("repository path must be %q", DefaultRepositoryPath)
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return "", err
	}
	defer clear(input)
	return e.invoke(ctx, []string{
		"repository", "connect", "filesystem",
		"--path", repositoryPath,
		"--cache-directory", DefaultCacheDirectory,
	}, input)
}

// RepositoryStatus returns typed status. A clean first-run "not configured"
// answer is represented as Configured=false rather than an operation error.
func (e V2Engine) RepositoryStatus(ctx context.Context, password []byte) (RepositoryStatus, error) {
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return RepositoryStatus{}, err
	}
	defer clear(input)
	out, err := e.invoke(ctx, []string{"repository", "status", "--json"}, input)
	if err != nil {
		if OutputLooksNotConfigured(out, err) {
			return RepositoryStatus{}, nil
		}
		return RepositoryStatus{}, fmt.Errorf("read kopia repository status: %w", err)
	}
	return parseRepositoryStatusJSON(out)
}

// EnsureFilesystemRepository idempotently creates or connects a local
// repository and returns only its structured final status.
func (e V2Engine) EnsureFilesystemRepository(ctx context.Context, repositoryPath string, password []byte) (RepositoryStatus, error) {
	if repositoryPath != DefaultRepositoryPath {
		return RepositoryStatus{}, fmt.Errorf("repository path must be %q", DefaultRepositoryPath)
	}
	status, err := e.RepositoryStatus(ctx, password)
	if err != nil {
		return RepositoryStatus{}, err
	}
	if status.Configured {
		if !exactFilesystemRepository(status) {
			return RepositoryStatus{}, fmt.Errorf("configured kopia repository differs from the governed local filesystem repository")
		}
		return status, nil
	}

	out, err := e.createFilesystemRepository(ctx, repositoryPath, password)
	if err != nil {
		if !OutputLooksRepoExists(out, err) {
			return RepositoryStatus{}, fmt.Errorf("create kopia repository: %w", err)
		}
		if _, err := e.connectFilesystemRepository(ctx, repositoryPath, password); err != nil {
			return RepositoryStatus{}, fmt.Errorf("connect kopia repository: %w", err)
		}
	}

	status, err = e.RepositoryStatus(ctx, password)
	if err != nil {
		return RepositoryStatus{}, err
	}
	if !status.Configured {
		return RepositoryStatus{}, fmt.Errorf("kopia repository did not report configured after initialization")
	}
	if !exactFilesystemRepository(status) {
		return RepositoryStatus{}, fmt.Errorf("configured kopia repository differs from the governed local filesystem repository")
	}
	return status, nil
}

func exactFilesystemRepository(status RepositoryStatus) bool {
	return status.Configured &&
		status.ConfigFile == DefaultConfigFile &&
		status.Storage == "filesystem" &&
		status.StoragePath == DefaultRepositoryPath
}

// MaintenanceRunQuick performs index compaction without full garbage
// collection. It is the cheap, frequent half of Kopia's maintenance pair.
//
// Retention is a policy, not a deletion: keepDaily and its siblings decide
// which snapshots stay referenced, and only maintenance frees the blobs the
// dropped ones held. A repository that snapshots on a schedule but never runs
// maintenance grows without bound no matter what the retention policy says.
//
// Deletion must happen here and nowhere else. An object-store expiry or
// lifecycle rule over a Kopia bucket removes pack blobs the index still
// references, which corrupts the repository silently: nothing fails until a
// restore needs one of the removed blobs.
func (e V2Engine) MaintenanceRunQuick(ctx context.Context, password []byte) (string, error) {
	return e.maintenanceRun(ctx, password, false)
}

// MaintenanceRunFull compacts and garbage-collects the repository, releasing
// the storage held by snapshots that retention has dropped. See
// MaintenanceRunQuick for why this is the only admissible deletion path.
func (e V2Engine) MaintenanceRunFull(ctx context.Context, password []byte) (string, error) {
	return e.maintenanceRun(ctx, password, true)
}

func (e V2Engine) maintenanceRun(ctx context.Context, password []byte, full bool) (string, error) {
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return "", err
	}
	defer clear(input)
	command := []string{"maintenance", "run"}
	if full {
		command = append(command, "--full")
	}
	out, err := e.invoke(ctx, command, input)
	if err != nil {
		return out, fmt.Errorf("run kopia maintenance: %w", err)
	}
	return out, nil
}

// StatusConfigured reports whether `kopia repository status --json` output
// describes a connected repository. Semantics are ported verbatim from the
// CLI (`backupStatusConfigured`).
func StatusConfigured(out string) bool {
	if strings.TrimSpace(out) == "" {
		return false
	}
	var status struct {
		Configured bool   `json:"configured"`
		ConfigFile string `json:"configFile"`
	}
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		return false
	}
	return status.Configured || status.ConfigFile != ""
}

// OutputLooksNotConfigured classifies "repository not connected/initialized"
// answers so callers can distinguish first-run from real failures. Ported
// verbatim from the CLI (`backupOutputLooksNotConfigured`).
func OutputLooksNotConfigured(out string, err error) bool {
	lower := strings.ToLower(out)
	if err != nil {
		lower += "\n" + strings.ToLower(err.Error())
	}
	return strings.Contains(lower, "not connected") ||
		strings.Contains(lower, "not configured") ||
		strings.Contains(lower, "repository is not initialized")
}

// OutputLooksRepoExists classifies "repository already exists" answers from
// `kopia repository create` so callers can connect instead. Ported verbatim
// from the CLI (`backupOutputLooksRepoExists`).
func OutputLooksRepoExists(out string, err error) bool {
	lower := strings.ToLower(out)
	if err != nil {
		lower += "\n" + strings.ToLower(err.Error())
	}
	return strings.Contains(lower, "already exists") ||
		strings.Contains(lower, "already initialized") ||
		strings.Contains(lower, "repository exists")
}
