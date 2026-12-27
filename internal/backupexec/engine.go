// Package backupexec holds the Kopia backup engine primitives shared by the
// `stackkit backup` CLI and the node-local StackAction endpoints. The CLI
// and the server must call the same argv definitions — "CLI == Web UI ==
// server" honesty depends on there being exactly one implementation.
package backupexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
