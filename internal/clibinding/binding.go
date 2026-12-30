// Package clibinding binds local process dispatch to an explicit StackKit CLI
// from one build. It is shared by MCP and local lifecycle triggers.
package clibinding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Identity is the secret-free identity of an explicitly selected CLI file.
type Identity struct {
	Path      string `json:"path"`
	Version   string `json:"version"`
	GitCommit string `json:"gitCommit"`
	Digest    string `json:"digest"`
}

type Binding struct{ identity Identity }

func (binding *Binding) Path() string       { return binding.identity.Path }
func (binding *Binding) Identity() Identity { return binding.identity }

// Sibling returns the packaged CLI beside the current CLI, server or MCP
// executable. It never searches PATH.
func Sibling() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	return explicitPath(filepath.Join(filepath.Dir(executable), commandName()))
}

func commandName() string {
	if runtime.GOOS == "windows" {
		return "stackkit.exe"
	}
	return "stackkit"
}

// UpgradeCopyPrefix starts the name of the folder an update runs the target
// release from. The folder is gone once the update ends.
const UpgradeCopyPrefix = "stackkit-upgrade-target-"

// Installed returns the stackkit command that stays on this server. Whatever
// outlives this process, such as a systemd unit, must name it. That is the
// running command, except for the last steps of an update: those run from a copy
// of the target release, started by the installed command. Homelab or the person
// replaces the file at that path afterwards.
func Installed() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
		executable = resolved
	}
	if !upgradeCopy(executable) {
		return executable, nil
	}
	for process := os.Getppid(); process > 1; process = parentOf(process) {
		path, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", process))
		path = strings.TrimSuffix(path, " (deleted)")
		if err == nil && filepath.Base(path) == commandName() && !upgradeCopy(path) {
			return explicitPath(path)
		}
	}
	return "", fmt.Errorf("the installed stackkit command that runs this update was not found")
}

func upgradeCopy(path string) bool {
	return strings.HasPrefix(filepath.Base(filepath.Dir(path)), UpgradeCopyPrefix)
}

// parentOf reads the parent of a process, 0 when it is gone.
func parentOf(process int) int {
	status, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", process)) // #nosec G304 -- the process list of this host.
	for line := range strings.Lines(string(status)) {
		if parent, ok := strings.CutPrefix(line, "PPid:"); ok {
			number, _ := strconv.Atoi(strings.TrimSpace(parent))
			return number
		}
	}
	return 0
}

// BindInstalled binds the command [Installed] names. The running command is
// bound to its own version and commit. From the copy of an update the installed
// file is bound to what it says about itself, because it is still the release
// before.
func BindInstalled(ctx context.Context, version, commit string) (*Binding, error) {
	path, err := Installed()
	if err != nil {
		return nil, err
	}
	if filepath.Base(path) != commandName() {
		return nil, fmt.Errorf("only the packaged stackkit CLI can be bound, not %s", filepath.Base(path))
	}
	if running, err := os.Executable(); err != nil || upgradeCopy(running) {
		if version, commit, err = readIdentity(ctx, path); err != nil {
			return nil, err
		}
	}
	return Bind(ctx, path, version, commit)
}

func readIdentity(parent context.Context, path string) (version, commit string, err error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, "version").CombinedOutput() // #nosec G204 -- explicit packaged CLI; no PATH lookup or shell.
	if err != nil {
		return "", "", fmt.Errorf("read bound stackkit CLI identity: %w", err)
	}
	version, commit = parseIdentity(string(output))
	return version, commit, nil
}

func Bind(parent context.Context, path, version, commit string) (*Binding, error) {
	if version == "" || version == "dev" || commit == "" || commit == "unknown" {
		return nil, fmt.Errorf("local CLI binding requires an exact version and git commit")
	}
	path, err := explicitPath(path)
	if err != nil {
		return nil, err
	}
	digest, err := hash(path)
	if err != nil {
		return nil, err
	}
	actualVersion, actualCommit, err := readIdentity(parent, path)
	if err != nil {
		return nil, err
	}
	if actualVersion != version || actualCommit != commit {
		return nil, fmt.Errorf("stackkit CLI identity mismatch: got version=%q commit=%q, want version=%q commit=%q", actualVersion, actualCommit, version, commit)
	}
	binding := &Binding{identity: Identity{Path: path, Version: version, GitCommit: commit, Digest: digest}}
	if err := binding.Verify(); err != nil {
		return nil, err
	}
	return binding, nil
}

// VerifyIdentity checks the current file against a previously authenticated
// identity. Callers must authenticate persisted identities before using them.
func VerifyIdentity(identity Identity) error {
	if identity.Version == "" || identity.Version == "dev" || identity.GitCommit == "" || identity.GitCommit == "unknown" ||
		len(identity.Digest) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(identity.Digest, "sha256:") {
		return fmt.Errorf("bound stackkit CLI identity is incomplete")
	}
	if !filepath.IsAbs(identity.Path) {
		return fmt.Errorf("bound stackkit CLI path must be absolute")
	}
	path, err := explicitPath(identity.Path)
	if err != nil {
		return err
	}
	if path != identity.Path {
		return fmt.Errorf("bound stackkit CLI path is not canonical")
	}
	digest, err := hash(path)
	if err != nil {
		return err
	}
	if digest != identity.Digest {
		return fmt.Errorf("bound stackkit CLI changed; rebind the same-build packaged CLI")
	}
	return nil
}

func (binding *Binding) Verify() error {
	if binding == nil {
		return fmt.Errorf("local CLI is not bound")
	}
	return VerifyIdentity(binding.identity)
}

func explicitPath(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("local process dispatch requires an explicit packaged stackkit CLI path")
	}
	path, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve stackkit CLI path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat stackkit CLI: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("stackkit CLI path is not a regular file")
	}
	return filepath.Clean(path), nil
}

func parseIdentity(output string) (version, commit string) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "stackkit version ") {
			version = strings.TrimSpace(strings.TrimPrefix(line, "stackkit version "))
		}
		if strings.HasPrefix(line, "Git commit: ") {
			commit = strings.TrimSpace(strings.TrimPrefix(line, "Git commit: "))
		}
	}
	return version, commit
}

func hash(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- explicit regular CLI file.
	if err != nil {
		return "", fmt.Errorf("open stackkit CLI: %w", err)
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", fmt.Errorf("hash stackkit CLI: %w", err)
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}
