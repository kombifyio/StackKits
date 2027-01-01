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

// kopiaRun is one short-lived Kopia container. It works on a repository folder
// of this computer, wherever that folder is, and has no network unless it
// copies to an off-site store.
type kopiaRun struct {
	image      string
	passphrase []byte
	mounts     []string
	log        io.Writer
	online     bool
	// loopback reaches an off-site store through this process only.
	loopback bool
	// limited bounds the memory for a repository nobody has to trust.
	limited bool
	// secrets are further lines on standard input, which the script reads.
	secrets [][]byte
	// content follows the secrets on standard input, for a snapshot of data
	// that is in no file.
	content []byte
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
	// keysFolder is memory inside the container: Kopia keeps the connection to
	// the off-site store, with its key, in a file.
	keysFolder = "/keys"
)

var kopiaRuns atomic.Int64

// run executes a fixed script. The passphrase crosses standard input only.
func (k kopiaRun) run(ctx context.Context, script string, args ...string) ([]byte, error) {
	removeStoppedRuns(ctx)
	name := fmt.Sprintf("%s%d-%d", kopiaNamePrefix, os.Getpid(), kopiaRuns.Add(1))
	command := []string{"run", "--rm", "--interactive", "--name", name, "--label", kopiaLabel, "--cpu-shares", "128"}
	if k.online {
		// Only the off-site store is contacted. Credentials stay in memory.
		command = append(command, "--memory", "1g", "--tmpfs", keysFolder+":mode=0700")
		if k.loopback {
			command = append(command, "--network", "host")
		}
	} else {
		command = append(command, "--network", "none")
		if k.limited {
			command = append(command, "--memory", "1g")
		}
	}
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
	lines, size := append([][]byte{k.passphrase}, k.secrets...), len(k.content)
	for _, line := range lines {
		size += len(line) + 1
	}
	// One allocation, so that no copy of a secret stays behind.
	input := make([]byte, 0, size)
	defer func() { clear(input) }()
	for _, line := range lines {
		if len(line) == 0 || bytes.ContainsAny(line, "\r\n\x00") {
			return nil, errors.New("a repository key is not a single line")
		}
		input = append(append(input, line...), '\n')
	}
	input = append(input, k.content...)
	var stderr tail
	progress := &quietWriter{to: k.log, clean: func(line string) string { return withoutSecrets(line, k.passphrase, k.secrets) }}
	out := &boundedOutput{limit: outputLimit}
	process.Stdin, process.Stdout, process.Stderr = bytes.NewReader(input), out, io.MultiWriter(&stderr, progress)
	err := process.Run()
	progress.flush()
	if out.exceeded {
		clear(out.kept)
		return nil, errors.New("the copy answers with more than any home has; it is damaged")
	}
	if err != nil {
		if ctx.Err() != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = exec.CommandContext(cleanup, "docker", "rm", "--force", "--volumes", name).Run() // #nosec G204 -- the container started above.
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s: %w", withoutSecrets(stderr.lastLine(), k.passphrase, k.secrets), err)
	}
	return out.kept, nil
}

// outputLimit bounds what a repository nobody has to trust brings into memory.
const outputLimit = homeRecordLimit + 1<<20

type boundedOutput struct {
	kept     []byte
	limit    int
	exceeded bool
}

func (o *boundedOutput) Write(content []byte) (int, error) {
	if len(o.kept)+len(content) > o.limit {
		o.exceeded = true
		return 0, io.ErrShortWrite
	}
	o.kept = append(o.kept, content...)
	return len(content), nil
}

// quietWriter passes the progress on line by line without the secrets. The log
// ends up in the server's journal.
type quietWriter struct {
	to      io.Writer
	clean   func(string) string
	pending []byte
}

func (w *quietWriter) Write(content []byte) (int, error) {
	w.pending = append(w.pending, content...)
	if end := bytes.LastIndexAny(w.pending, "\r\n") + 1; end > 0 {
		line := w.clean(string(w.pending[:end]))
		w.pending = append(w.pending[:0], w.pending[end:]...)
		if _, err := io.WriteString(w.to, line); err != nil {
			return 0, err
		}
	}
	return len(content), nil
}

func (w *quietWriter) flush() {
	if len(w.pending) > 0 {
		_, _ = io.WriteString(w.to, w.clean(string(w.pending)))
		w.pending = nil
	}
}

func withoutSecrets(text string, passphrase []byte, secrets [][]byte) string {
	for _, secret := range append([][]byte{passphrase}, secrets...) {
		if len(secret) != 0 {
			text = strings.ReplaceAll(text, string(secret), "***")
		}
	}
	return text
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
