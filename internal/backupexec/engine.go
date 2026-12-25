// Package backupexec holds the Kopia backup engine primitives shared by the
// `stackkit backup` CLI and the node-local StackAction endpoints. The CLI
// and the server must call the same argv definitions — "CLI == Web UI ==
// server" honesty depends on there being exactly one implementation.
package backupexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// Executor runs a command inside the kopia-agent container (or a fake in
// tests). It matches the CLI's historical `backupExecutor` seam so existing
// fakes plug in unchanged.
type Executor func(ctx context.Context, command []string) (string, error)

// SecretExecutor is the native-v2 invocation seam. Sensitive input is
// delivered separately from argv so the Docker adapter can pass it only on
// stdin and redact it from every observable result.
type SecretExecutor func(ctx context.Context, command []string, sensitiveInput []byte) (string, error)

// safeDiagnosticError marks an executor failure whose observable text has
// already crossed the native-v2 password-redaction boundary. The concrete
// type stays private so callers cannot bless arbitrary engine errors as safe.
type safeDiagnosticError struct {
	message string
}

func (e *safeDiagnosticError) Error() string {
	return e.message
}

// SafeDiagnostic returns an operator-safe diagnostic only when the error
// originated behind the native-v2 redaction boundary. Wrapping context added
// by this package is retained; arbitrary executor or test-double errors are
// deliberately rejected.
func SafeDiagnostic(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var safe *safeDiagnosticError
	if !errors.As(err, &safe) {
		return "", false
	}
	diagnostic := strings.TrimSpace(err.Error())
	return diagnostic, diagnostic != ""
}

// DefaultVolumeSource is the canonical snapshot source covering the Docker
// volumes mount inside the kopia-agent container.
const (
	DefaultVolumeSource   = localbackuppolicy.SourcePath
	DefaultRepositoryPath = localbackuppolicy.RepositoryPath
	DefaultConfigFile     = localbackuppolicy.ConfigPath + "/repository.config"
	DefaultCacheDirectory = localbackuppolicy.CachePath
)

// Engine exposes granular Kopia operations. Orchestration (messages, retry,
// sequencing) stays with the caller so the CLI keeps its exact behavior.
type Engine struct {
	Exec       Executor
	SecretExec SecretExecutor
}

// V2Engine is the fail-closed native-v2 Kopia path. It deliberately does not
// reuse Engine because it owns native-v2 runtime and recovery contracts.
// Both engines share the sensitive stdin boundary for repository credentials.
type V2Engine struct {
	Exec          SecretExecutor
	retention     *localbackuppolicy.Retention
	hostname      string
	offsite       bool
	coreModuleRef string
	policy        *localbackuppolicy.Policy
	sources       []localbackuppolicy.SnapshotSource
	selection     *localbackuppolicy.SnapshotSource
}

// NewV2Engine binds native-v2 operations to explicit persistent config and
// cache locations in the local Kopia runtime.
func NewV2Engine(exec SecretExecutor) V2Engine {
	return V2Engine{Exec: exec, hostname: localbackuppolicy.Hostname}
}

// NewV2OffsiteEngineForPolicy uses a separate fixed Kopia configuration in the existing
// governed config volume. Connecting S3 never replaces the local repository.
func NewV2OffsiteEngineForPolicy(exec SecretExecutor, policy localbackuppolicy.Policy) (V2Engine, error) {
	raw, err := localbackuppolicy.ArtifactBytes(policy)
	if err != nil {
		return V2Engine{}, err
	}
	policy, err = localbackuppolicy.Decode(raw)
	if err != nil {
		return V2Engine{}, err
	}
	if !localbackuppolicy.IsCloudCore(policy.Source.CoreModuleRef) || policy.Runtime.NetworkMode != "outbound-no-peer" {
		return V2Engine{}, fmt.Errorf("offsite Kopia requires the governed Cloud outbound profile")
	}
	engine, err := newV2EngineForHeldPolicy(exec, policy)
	if err != nil {
		return V2Engine{}, err
	}
	engine.offsite = true
	return engine, nil
}

const OffsiteConfigFile = localbackuppolicy.ConfigPath + "/offsite-repository.config"

func (e V2Engine) configFile() string {
	if e.offsite {
		return OffsiteConfigFile
	}
	return DefaultConfigFile
}

// S3Repository describes an S3-compatible repository target (kombify-managed
// R2 or bring-your-own). Credentials travel by value and must never be
// logged or persisted by callers.
type S3Repository struct {
	Endpoint        string
	Bucket          string
	Region          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
}

type Snapshot struct {
	ID          string           `json:"id"`
	SourcePath  string           `json:"sourcePath"`
	SourceHost  string           `json:"sourceHost"`
	Description string           `json:"description,omitempty"`
	OperationID string           `json:"operationId,omitempty"`
	Pins        []string         `json:"pins,omitempty"`
	StartTime   time.Time        `json:"startTime"`
	EndTime     time.Time        `json:"endTime"`
	TotalSize   int64            `json:"totalSize"`
	Members     []SnapshotMember `json:"members,omitempty"`
	// Restored is what a restore of this snapshot writes; nil when the manifest
	// does not say. It is no part of the encoded snapshot, whose digest signed
	// receipts already carry.
	Restored *RestoredSize `json:"-"`
}

// RestoredSize is the data a restore writes: the bytes of all files, and how
// many files and directories they are in.
type RestoredSize struct {
	Bytes   int64
	Entries int64
}

// SnapshotRequest is the closed native-v2 snapshot input. OperationID is
// materialized as a Kopia tag so lifecycle evidence can bind the result
// without accepting arbitrary caller-supplied argv.
type SnapshotRequest struct {
	Source      string
	Description string
	OperationID string
	// Recovery protection is set before Kopia assigns the manifest ID. Pinning
	// an existing manifest would replace that ID and invalidate signed anchors.
	ProtectRecovery bool
	Sources         []localbackuppolicy.SnapshotSource
}

// RestoreRequest is the closed native-v2 staged-restore input. StagingPath
// must be derived from OperationID below the governed isolated volume.
type RestoreRequest struct {
	SnapshotID  string
	OperationID string
	StagingPath string
	Snapshot    *Snapshot
}

type RestoreResult struct {
	SnapshotID                string `json:"snapshotId"`
	OperationID               string `json:"operationId"`
	StagingPath               string `json:"stagingPath"`
	RepositoryContentVerified bool   `json:"repositoryContentVerified"`
}

// RepositoryStatus is the structured native-v2 projection of Kopia
// repository status. Raw Kopia output never crosses the V2Engine boundary.
type RepositoryStatus struct {
	Configured  bool   `json:"configured"`
	ConfigFile  string `json:"configFile"`
	Storage     string `json:"storage"`
	StoragePath string `json:"storagePath"`
	S3Endpoint  string `json:"s3Endpoint,omitempty"`
	S3Bucket    string `json:"s3Bucket,omitempty"`
	S3Prefix    string `json:"s3Prefix,omitempty"`
	S3Region    string `json:"s3Region,omitempty"`
	InsecureTLS bool   `json:"insecureTLS,omitempty"`
}

// SourcePolicy is the typed effective-policy verdict for the governed source.
// Exact is true only for the CUE-owned ignore set and manual-only behavior.
type SourcePolicy struct {
	Source       string         `json:"source"`
	ExcludePaths []string       `json:"excludePaths"`
	Exact        bool           `json:"exact"`
	Sources      []SourcePolicy `json:"sources,omitempty"`
}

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

func parseRepositoryStatusJSON(out string) (RepositoryStatus, error) {
	var row struct {
		Configured bool            `json:"configured"`
		ConfigFile string          `json:"configFile"`
		Storage    json.RawMessage `json:"storage"`
	}
	if err := decodePTYJSONObject(out, &row); err != nil {
		return RepositoryStatus{}, fmt.Errorf("parse kopia repository status: %w", err)
	}
	status := RepositoryStatus{
		Configured: row.Configured,
		ConfigFile: row.ConfigFile,
	}
	if len(row.Storage) > 0 {
		var storage struct {
			Type   string `json:"type"`
			Config struct {
				Path           string `json:"path"`
				Endpoint       string `json:"endpoint"`
				Bucket         string `json:"bucket"`
				Prefix         string `json:"prefix"`
				Region         string `json:"region"`
				DoNotUseTLS    bool   `json:"doNotUseTLS"`
				DoNotVerifyTLS bool   `json:"doNotVerifyTLS"`
			} `json:"config"`
		}
		if err := json.Unmarshal(row.Storage, &storage); err != nil {
			return RepositoryStatus{}, fmt.Errorf("parse kopia repository storage: %w", err)
		}
		status.Storage = storage.Type
		status.StoragePath = storage.Config.Path
		status.S3Endpoint, status.S3Bucket = storage.Config.Endpoint, storage.Config.Bucket
		status.S3Prefix, status.S3Region = storage.Config.Prefix, storage.Config.Region
		status.InsecureTLS = storage.Config.DoNotUseTLS || storage.Config.DoNotVerifyTLS
	}
	status.Configured = status.Configured || strings.TrimSpace(status.ConfigFile) != ""
	return status, nil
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
	values := map[string]int{
		"keepLatest": 0, "keepHourly": 0,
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

func repositoryPasswordInput(password []byte, repetitions int) ([]byte, error) {
	if len(password) == 0 {
		return nil, fmt.Errorf("repository password is required")
	}
	if bytes.IndexAny(password, "\x00\r\n") >= 0 {
		return nil, fmt.Errorf("repository password must be a non-NUL single line")
	}
	input := make([]byte, 0, repetitions*(len(password)+1))
	for range repetitions {
		input = append(input, password...)
		input = append(input, '\n')
	}
	return input, nil
}

func validOperationID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			(index > 0 && (char == '.' || char == '_' || char == '-')) {
			continue
		}
		return false
	}
	return true
}

// CreateSnapshot creates one native-v2 snapshot and parses Kopia's JSON result
// into the stable StackKits snapshot shape. Missing or malformed identity is
// rejected rather than being reported as a successful snapshot.
func (e V2Engine) CreateSnapshot(ctx context.Context, request SnapshotRequest, password []byte) (Snapshot, error) {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, true); err != nil {
		return Snapshot{}, err
	}
	if len(request.Sources) > 0 {
		return e.createClassSnapshots(ctx, request, password)
	}
	existing, found, err := e.FindSnapshot(ctx, request, password)
	if err != nil {
		return Snapshot{}, err
	}
	if found {
		return existing, nil
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return Snapshot{}, err
	}
	defer clear(input)
	command := []string{
		"snapshot", "create", request.Source,
		"--description", request.Description,
		"--tags", "stackkit.operation:" + request.OperationID,
		"--json",
	}
	if request.ProtectRecovery {
		command = append(command, "--pin", snapshotRecoveryPin(request.OperationID))
	}
	out, err := e.invoke(ctx, command, input)
	if err != nil {
		return Snapshot{}, fmt.Errorf("create kopia snapshot: %w", err)
	}
	snapshot, err := ParseSnapshotCreate(out)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse kopia snapshot create result: %w", err)
	}
	if snapshot.SourcePath != request.Source {
		return Snapshot{}, fmt.Errorf("kopia snapshot source %q does not match requested source %q", snapshot.SourcePath, request.Source)
	}
	if snapshot.SourceHost != e.hostname {
		return Snapshot{}, fmt.Errorf("kopia snapshot host does not match the governed local backup runtime")
	}
	if snapshot.Description != request.Description {
		return Snapshot{}, fmt.Errorf("kopia snapshot description does not match request")
	}
	if snapshot.OperationID != request.OperationID {
		return Snapshot{}, fmt.Errorf("kopia snapshot operation tag does not match request")
	}
	if !snapshotProtectionMatches(snapshot, request) {
		return Snapshot{}, fmt.Errorf("kopia snapshot recovery protection differs from the exact request")
	}
	return snapshot, nil
}

// FindSnapshot returns the exact typed receipt for a prior operation without
// creating a snapshot. Pending lifecycle recovery uses this read-only seam
// before deciding whether a create side effect is still required.
func (e V2Engine) FindSnapshot(ctx context.Context, request SnapshotRequest, password []byte) (Snapshot, bool, error) {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, false); err != nil {
		return Snapshot{}, false, err
	}
	if len(request.Sources) > 0 {
		return e.findClassSnapshots(ctx, request, password)
	}
	matched, err := e.operationSnapshots(ctx, request, password)
	if err != nil {
		return Snapshot{}, false, err
	}
	if len(matched) == 0 {
		return Snapshot{}, false, nil
	}
	if len(matched) != 1 {
		return Snapshot{}, false, fmt.Errorf("snapshot operation %q has %d receipts", request.OperationID, len(matched))
	}
	snapshot := matched[0]
	if !snapshotProtectionMatches(snapshot, request) {
		return Snapshot{}, false, fmt.Errorf("kopia snapshot recovery protection differs from the exact request")
	}
	if snapshot.SourcePath != request.Source ||
		snapshot.SourceHost != e.hostname ||
		snapshot.Description != request.Description {
		return Snapshot{}, false, fmt.Errorf("snapshot operation %q conflicts with requested source or description", request.OperationID)
	}
	return snapshot, true, nil
}

// operationSnapshots lists the finished snapshots one operation took of one source.
func (e V2Engine) operationSnapshots(ctx context.Context, request SnapshotRequest, password []byte) ([]Snapshot, error) {
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return nil, err
	}
	defer clear(input)
	out, err := e.invoke(ctx, []string{
		"snapshot", "list", request.Source,
		"--tags", "stackkit.operation:" + request.OperationID,
		"--json",
	}, input)
	if err != nil {
		return nil, fmt.Errorf("lookup kopia snapshot operation: %w", err)
	}
	snapshots, err := parseSnapshotListPTY(out)
	if err != nil {
		return nil, fmt.Errorf("parse kopia snapshot lookup: %w", err)
	}
	return slices.DeleteFunc(snapshots, func(snapshot Snapshot) bool {
		return snapshot.OperationID != request.OperationID
	}), nil
}

// DiscardSnapshots removes what an unfinished operation left in the repository,
// so that the operation can take its whole set anew: one volume of several, or a
// copy that ran beside a running application. Only an operation without a signed
// anchor may ask for it; its copies never counted as a backup.
func (e V2Engine) DiscardSnapshots(ctx context.Context, request SnapshotRequest, password []byte) error {
	request.Sources = localbackuppolicy.CloneSnapshotSources(request.Sources)
	if err := e.validateSnapshotSelection(request, false); err != nil {
		return err
	}
	type part struct {
		engine  V2Engine
		request SnapshotRequest
	}
	parts := []part{{engine: e, request: request}}
	if len(request.Sources) > 0 {
		parts = nil
		for _, source := range request.Sources {
			engine, err := e.withSnapshotSource(source)
			if err != nil {
				return err
			}
			parts = append(parts, part{engine: engine, request: memberSnapshotRequest(request, source)})
		}
	}
	for _, part := range parts {
		left, err := part.engine.operationSnapshots(ctx, part.request, password)
		if err != nil {
			return err
		}
		for _, snapshot := range left {
			if !validPortableID(snapshot.ID) || snapshot.SourcePath != part.request.Source || snapshot.SourceHost != part.engine.hostname {
				return errors.New("unfinished snapshot differs from its exact source and operation")
			}
			input, err := repositoryPasswordInput(password, 1)
			if err != nil {
				return err
			}
			_, err = part.engine.invoke(ctx, []string{"snapshot", "delete", snapshot.ID, "--delete"}, input)
			clear(input)
			if err != nil {
				return fmt.Errorf("remove unfinished snapshot: %w", err)
			}
		}
	}
	return nil
}

// RestoreSnapshot performs a full repository-content verification before and
// after an atomic restore into the fixed isolated staging volume. It never
// receives or writes the live Docker volume root.
func (e V2Engine) RestoreSnapshot(
	ctx context.Context,
	request RestoreRequest,
	password []byte,
) (RestoreResult, error) {
	if err := validateRestoreRequest(request); err != nil {
		return RestoreResult{}, err
	}
	if request.Snapshot != nil && len(request.Snapshot.Members) > 0 {
		return e.restoreClassSnapshots(ctx, request, password)
	}
	if strings.HasPrefix(request.SnapshotID, "stackkit-set.") {
		return RestoreResult{}, fmt.Errorf("class snapshot set requires its exact observed members")
	}
	if err := e.verifySnapshotContent(ctx, request.SnapshotID, password); err != nil {
		return RestoreResult{}, fmt.Errorf("verify Kopia snapshot before restore: %w", err)
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return RestoreResult{}, err
	}
	_, restoreErr := e.invoke(ctx, []string{
		"snapshot", "restore", request.SnapshotID, request.StagingPath,
		"--no-overwrite-symlinks",
		"--write-files-atomically",
		"--no-ignore-permission-errors",
		"--no-ignore-errors",
		"--no-skip-owners",
	}, input)
	clear(input)
	if restoreErr != nil {
		return RestoreResult{}, fmt.Errorf("restore Kopia snapshot to isolated staging: %w", restoreErr)
	}
	if err := e.verifySnapshotContent(ctx, request.SnapshotID, password); err != nil {
		return RestoreResult{}, fmt.Errorf("verify Kopia snapshot after restore: %w", err)
	}
	return RestoreResult{
		SnapshotID:                request.SnapshotID,
		OperationID:               request.OperationID,
		StagingPath:               request.StagingPath,
		RepositoryContentVerified: true,
	}, nil
}

func (e V2Engine) verifySnapshotContent(ctx context.Context, snapshotID string, password []byte) error {
	if !validPortableID(snapshotID) {
		return fmt.Errorf("snapshot id is invalid")
	}
	input, err := repositoryPasswordInput(password, 1)
	if err != nil {
		return err
	}
	defer clear(input)
	if _, err := e.invoke(ctx, []string{
		"snapshot", "verify", snapshotID,
		"--verify-files-percent=100",
		"--max-errors=1",
		// Bounded parallelism keeps the full-content verification inside the
		// kopia-agent memory limit on small hosts; correctness is unchanged.
		"--parallel=4",
		"--file-parallelism=2",
	}, input); err != nil {
		return err
	}
	return nil
}

func validateSnapshotRequest(request SnapshotRequest) error {
	source, err := cleanAbsoluteContainerPath(request.Source)
	if err != nil {
		return fmt.Errorf("invalid snapshot source: %w", err)
	}
	if source != DefaultVolumeSource {
		return fmt.Errorf("snapshot source must be %q", DefaultVolumeSource)
	}
	if strings.TrimSpace(request.Description) == "" {
		return fmt.Errorf("snapshot description is required")
	}
	if !validOperationID(request.OperationID) {
		return fmt.Errorf("snapshot operation id is invalid")
	}
	return nil
}

func snapshotRecoveryPin(operationID string) string { return "stackkit.recovery:" + operationID }

func snapshotProtectionMatches(snapshot Snapshot, request SnapshotRequest) bool {
	if request.ProtectRecovery {
		return len(snapshot.Pins) == 1 && snapshot.Pins[0] == snapshotRecoveryPin(request.OperationID)
	}
	return len(snapshot.Pins) == 0
}

func validateRestoreRequest(request RestoreRequest) error {
	if !validPortableID(request.SnapshotID) {
		return fmt.Errorf("restore snapshot id is invalid")
	}
	if !validOperationID(request.OperationID) {
		return fmt.Errorf("restore operation id is invalid")
	}
	if request.StagingPath != localbackuppolicy.RestorePathForOperation(request.OperationID) {
		return fmt.Errorf("restore staging path differs from the governed operation target")
	}
	return nil
}

func validPortableID(value string) bool {
	return validOperationID(value)
}

func (e V2Engine) invoke(ctx context.Context, command []string, sensitiveInput []byte) (string, error) {
	if e.Exec == nil {
		return "", fmt.Errorf("native-v2 kopia executor is required")
	}
	argv := append([]string{
		"kopia",
		"--config-file", e.configFile(),
	}, command...)
	out, err := e.Exec(ctx, argv, sensitiveInput)
	if err == nil {
		return redactSensitiveValue(out, sensitiveInput), nil
	}
	return redactSensitiveValue(out, sensitiveInput), &safeDiagnosticError{
		message: redactSensitiveValue(err.Error(), sensitiveInput),
	}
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

// ParseSnapshots decodes Kopia's `snapshot list --json` output into the
// engine's snapshot shape. Unknown fields are ignored so Kopia schema drift
// degrades gracefully.
func ParseSnapshots(raw string) ([]Snapshot, error) {
	var rows []snapshotJSONRow
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil, err
	}
	snapshots := make([]Snapshot, 0, len(rows))
	for _, row := range rows {
		snapshot, err := row.snapshot()
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

// ParseSnapshotCreate decodes the single object emitted by
// `kopia snapshot create --json`.
func ParseSnapshotCreate(raw string) (Snapshot, error) {
	var row snapshotJSONRow
	if err := decodePTYJSONObject(raw, &row); err != nil {
		return Snapshot{}, err
	}
	return row.snapshot()
}

type snapshotJSONRow struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Pins        []string `json:"pins"`
	Source      struct {
		Path string `json:"path"`
		Host string `json:"host"`
	} `json:"source"`
	Tags      map[string]string `json:"tags"`
	StartTime time.Time         `json:"startTime"`
	EndTime   time.Time         `json:"endTime"`
	Stats     struct {
		TotalSize int64 `json:"totalSize"`
	} `json:"stats"`
	RootEntry struct {
		Summary *struct {
			Size  int64 `json:"size"`
			Files int64 `json:"files"`
			Dirs  int64 `json:"dirs"`
		} `json:"summ"`
	} `json:"rootEntry"`
	// Incomplete is Kopia's reason why a snapshot does not hold its whole source.
	Incomplete string `json:"incomplete"`
}

func (row snapshotJSONRow) snapshot() (Snapshot, error) {
	if strings.TrimSpace(row.ID) == "" {
		return Snapshot{}, fmt.Errorf("snapshot create result has no id")
	}
	if row.Incomplete != "" {
		return Snapshot{}, fmt.Errorf("snapshot is incomplete")
	}
	totalSize := row.Stats.TotalSize
	var restored *RestoredSize
	if summary := row.RootEntry.Summary; summary != nil {
		if totalSize == 0 {
			totalSize = summary.Size
		}
		if summary.Size >= 0 && summary.Files >= 0 && summary.Dirs >= 0 {
			restored = &RestoredSize{Bytes: summary.Size, Entries: summary.Files + summary.Dirs}
		}
	}
	return Snapshot{
		ID:          row.ID,
		SourcePath:  row.Source.Path,
		SourceHost:  row.Source.Host,
		Description: row.Description,
		OperationID: row.Tags["tag:stackkit.operation"],
		Pins:        slices.Clone(row.Pins),
		StartTime:   row.StartTime,
		EndTime:     row.EndTime,
		TotalSize:   totalSize,
		Restored:    restored,
	}, nil
}

func parseSnapshotListPTY(raw string) ([]Snapshot, error) {
	var rows []snapshotJSONRow
	if err := decodePTYJSONValue(raw, '[', &rows); err != nil {
		return nil, err
	}
	snapshots := make([]Snapshot, 0, len(rows))
	for _, row := range rows {
		if row.Incomplete != "" {
			continue
		}
		snapshot, err := row.snapshot()
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

func decodePTYJSONObject(raw string, destination any) error {
	return decodePTYJSONValue(raw, '{', destination)
}

var ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func decodePTYJSONValue(raw string, opening byte, destination any) error {
	raw = ansiEscapePattern.ReplaceAllString(raw, "")
	offset := strings.IndexByte(raw, opening)
	if offset < 0 {
		return fmt.Errorf("kopia PTY output has no JSON value")
	}
	if err := validatePTYPrefix(raw[:offset]); err != nil {
		return err
	}

	decoder := json.NewDecoder(strings.NewReader(raw[offset:]))
	var payload json.RawMessage
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("decode kopia PTY JSON: %w", err)
	}
	if len(payload) == 0 || payload[0] != opening {
		return fmt.Errorf("kopia PTY JSON has unexpected shape")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("kopia PTY output contains trailing data")
	}
	if err := json.Unmarshal(payload, destination); err != nil {
		return fmt.Errorf("decode kopia PTY JSON shape: %w", err)
	}
	return nil
}

func validatePTYPrefix(prefix string) error {
	prefix = strings.ReplaceAll(prefix, "\r", "\n")
	for _, line := range strings.Split(prefix, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "Enter password to open repository:"):
		case strings.HasPrefix(line, "Snapshotting "):
		case strings.Contains(line, " hashing,") && strings.Contains(line, " uploaded "):
		default:
			return fmt.Errorf("kopia PTY output contains unexpected prefix")
		}
	}
	return nil
}

func redactSensitiveValue(value string, sensitiveInput []byte) string {
	whole := bytes.TrimRight(sensitiveInput, "\r\n")
	if len(whole) == 0 {
		return value
	}
	redacted := bytes.ReplaceAll([]byte(value), whole, []byte("[REDACTED]"))
	for _, secret := range bytes.FieldsFunc(whole, func(char rune) bool {
		return char == '\r' || char == '\n'
	}) {
		if len(secret) > 0 {
			redacted = bytes.ReplaceAll(redacted, secret, []byte("[REDACTED]"))
		}
	}
	return string(redacted)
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
