package hostdrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// kopiaRun is one short-lived Kopia container without network. It works on a
// repository folder of this computer, wherever that folder is.
type kopiaRun struct {
	image      string
	passphrase []byte
	mounts     []string
	log        io.Writer
}

func bindMount(source, target string, readOnly bool) (string, error) {
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", err
	}
	if resolved != filepath.Clean(source) {
		return "", fmt.Errorf("%s is not a plain folder", source)
	}
	if strings.ContainsRune(source, ',') {
		return "", errors.New("folder names with a comma are not supported here")
	}
	mount := "type=bind,source=" + source + ",target=" + target
	if readOnly {
		mount += ",readonly"
	}
	return mount, nil
}

// kopiaLabel marks the containers started here.
const (
	kopiaLabel      = "io.kombify.stackkit.task=backup-copy"
	kopiaNamePrefix = "stackkit-backup-copy-"
)

var kopiaRuns atomic.Int64

// run executes a fixed script. The passphrase crosses standard input only.
func (k kopiaRun) run(ctx context.Context, script string, args ...string) ([]byte, error) {
	removeStoppedRuns(ctx)
	name := fmt.Sprintf("%s%d-%d", kopiaNamePrefix, os.Getpid(), kopiaRuns.Add(1))
	command := []string{"run", "--rm", "--interactive", "--name", name, "--label", kopiaLabel, "--network", "none", "--cpu-shares", "128"}
	for _, mount := range k.mounts {
		command = append(command, "--mount", mount)
	}
	command = append(command,
		"--mount", "type=volume,target=/work",
		"--env", "HOME=/work", "--env", "KOPIA_CONFIG_PATH=/work/repository.config",
		"--env", "KOPIA_CACHE_DIRECTORY=/work/cache", "--env", "KOPIA_LOG_DIR=/work/logs",
		"--env", "KOPIA_CHECK_FOR_UPDATES=false",
		"--entrypoint", "/bin/sh", k.image, "-ceu",
		"IFS= read -r KOPIA_PASSWORD; export KOPIA_PASSWORD\n"+script, "--")
	process := exec.CommandContext(ctx, "docker", append(command, args...)...) // #nosec G204 -- fixed argv with the pinned image and validated paths; the passphrase crosses stdin only.
	// Docker passes the signal on, so a stopped copy also stops its container.
	process.Cancel = func() error { return process.Process.Signal(syscall.SIGTERM) }
	process.WaitDelay = 30 * time.Second
	input := append(slices.Clone(k.passphrase), '\n')
	defer clear(input)
	var stderr tail
	process.Stdin, process.Stderr = bytes.NewReader(input), io.MultiWriter(&stderr, k.log)
	out, err := process.Output()
	if err != nil {
		if ctx.Err() != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = exec.CommandContext(cleanup, "docker", "rm", "--force", "--volumes", name).Run() // #nosec G204 -- the container started above.
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s: %w", stderr.lastLine(), err)
	}
	return out, nil
}

// removeStoppedRuns clears what an interruption left behind. A run stopped
// while Docker still created its container leaves one that never started, with
// a volume of its own. Containers of another command that still runs stay.
func removeStoppedRuns(ctx context.Context) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "--all", "--format", "{{.Names}}", "--filter", "label="+kopiaLabel,
		"--filter", "status=exited", "--filter", "status=dead", "--filter", "status=created").Output() // #nosec G204 -- fixed argv.
	if err != nil {
		return
	}
	for _, name := range strings.Fields(string(out)) {
		pid, _, _ := strings.Cut(strings.TrimPrefix(name, kopiaNamePrefix), "-")
		if _, err := os.Stat(filepath.Join("/proc", pid)); err == nil && pid != strconv.Itoa(os.Getpid()) {
			continue
		}
		_ = exec.CommandContext(ctx, "docker", "rm", "--volumes", name).Run() // #nosec G204 -- a name Docker just printed.
	}
}

var terminalColor = regexp.MustCompile("\x1b\\[[0-9;]*m")

// tail keeps the end of a long progress log.
type tail struct{ kept []byte }

func (t *tail) Write(content []byte) (int, error) {
	t.kept = append(t.kept, content...)
	if limit := 8 << 10; len(t.kept) > 2*limit {
		t.kept = slices.Clone(t.kept[len(t.kept)-limit:])
	}
	return len(content), nil
}

func (t *tail) lastLine() string {
	lines := strings.FieldsFunc(string(t.kept), func(r rune) bool { return r == '\n' || r == '\r' })
	for _, line := range slices.Backward(lines) {
		// Docker ends its own errors with a hint that explains nothing.
		if line = strings.TrimSpace(terminalColor.ReplaceAllString(line, "")); line != "" && !strings.HasPrefix(line, "Run 'docker ") {
			return line
		}
	}
	return "Kopia failed"
}
