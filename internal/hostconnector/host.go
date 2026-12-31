package hostconnector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/guardenrollment"
)

const (
	systemdDir = "/etc/systemd/system"
	// ownProgramMode says to the connector that a service runs it: it stays in
	// the foreground and writes no unit of its own.
	ownProgramMode = "KOMBIFY_CONNECT_SERVICE=1"
	stateDirEnv    = "KOMBIFY_CONNECT_STATE_DIR"
)

// Health of the connector on this server.
const (
	// HealthUnavailable: the runtime tree of this server carries no connector.
	HealthUnavailable = "unavailable"
	// HealthOff: the owner has not switched it on, or switched it off.
	HealthOff = "off"
	// HealthRunning: the service runs. It says nothing about its connection.
	HealthRunning = "running"
	// HealthStopped: it is switched on and does not run.
	HealthStopped = "stopped"
	// HealthUnpaired: kombify ended the pairing; the owner has to pair again.
	HealthUnpaired = "unpaired"
	// HealthSelfInstalled: an earlier pairing command made the connector install
	// a service of its own, which StackKits does not manage.
	HealthSelfInstalled = "self-installed"
)

// Status is presence, version, pairing and health only: no account, instance or token.
type Status struct {
	Present bool   `json:"present"`
	Version string `json:"version,omitempty"`
	// Verified: the installed program has the digest its signed record names.
	Verified bool `json:"verified"`
	// Paired: this server keeps a pairing, whether or not the service runs. An
	// ended one stays until the owner removes it.
	Paired  bool   `json:"paired"`
	Enabled bool   `json:"enabled"`
	Health  string `json:"health"`
}

// Host acts on one server.
type Host struct {
	// Root is put before every path; empty on a real server.
	Root string
	// Run executes a host command without a shell.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// PairWindow bounds the exchange of the one-time token, Settle the time a
	// started service must keep running.
	PairWindow, Settle time.Duration
}

func (host Host) path(name string) string { return filepath.Join(host.Root, name) }

// SupportsKit reports whether the connector is offered on this kit.
func SupportsKit(kit string) (bool, error) {
	declared, err := loadContract()
	return slices.Contains(declared.Kits, kit), err
}

// Status observes the connector and changes nothing.
func (host Host) Status(ctx context.Context) (Status, error) {
	declared, err := loadContract()
	if err != nil {
		return Status{}, err
	}
	status := Status{Health: HealthOff}
	if _, err := os.Stat(host.path(declared.Program.Path)); err == nil {
		status.Present = true
		status.Version, err = host.verifyProgram(declared)
		status.Verified = err == nil
	} else {
		status.Health = HealthUnavailable
	}
	managed, err := host.exists(host.unitPath(declared))
	if err != nil {
		return Status{}, err
	}
	if status.Paired, err = host.exists(host.path(declared.State.Directory)); err != nil {
		return Status{}, err
	}
	if !managed {
		own, err := host.selfInstalled(declared)
		if err == nil && len(own) > 0 {
			status.Health = HealthSelfInstalled
		}
		return status, err
	}
	properties, err := host.unitProperties(ctx, declared)
	if err != nil {
		return Status{}, err
	}
	status.Enabled = properties["UnitFileState"] == "enabled"
	switch {
	case properties["ActiveState"] == "active":
		status.Health = HealthRunning
	case !status.Enabled:
		status.Health = HealthOff
	case properties["ExecMainStatus"] == fmt.Sprint(declared.Service.UnpairedStatus):
		status.Health = HealthUnpaired
	default:
		status.Health = HealthStopped
	}
	return status, nil
}

// ReadyToPair says before the person pastes a pairing whether it could be used.
func (host Host) ReadyToPair() error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	if _, err := host.verifyProgram(declared); err != nil {
		return err
	}
	if err := host.refuseSelfInstalled(declared); err != nil {
		return err
	}
	kept, err := host.exists(host.path(declared.State.Directory))
	if err == nil && kept {
		return errAlreadyPaired
	}
	return err
}

var errAlreadyPaired = errors.New("this server already has a pairing; switch it on with `sudo stackkit connector enable`, or delete it first with `sudo stackkit connector remove`")

// Pair exchanges the one-time token of the pasted pairing for the connector's
// own credential and switches the service on. The token reaches the connector
// in its environment and is stored nowhere. A failed exchange leaves nothing.
func (host Host) Pair(ctx context.Context, pasted string) error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	if err := host.ReadyToPair(); err != nil {
		return err
	}
	given, err := declared.parsePairing(pasted)
	if err != nil {
		return err
	}
	// On a server with a Guard the pairing must be the one made for it.
	switch enrolled, err := guardenrollment.Read(); {
	case errors.Is(err, guardenrollment.ErrAbsent):
	case err != nil:
		return err
	case enrolled.ServerID != given.serverID:
		return errors.New("this pairing was made for another server; create one for this server in kombify")
	}
	directory := host.path(declared.State.Directory)
	if err := os.MkdirAll(filepath.Dir(directory), 0o750); err != nil {
		return fmt.Errorf("create the connector's state: %w", err)
	}
	// Creating the directory is also the lock against a second pairing.
	if err := os.Mkdir(directory, 0o700); errors.Is(err, os.ErrExist) {
		return errAlreadyPaired
	} else if err != nil {
		return fmt.Errorf("create the connector's state: %w", err)
	}
	if err := host.exchange(ctx, declared, given); err != nil {
		return errors.Join(err, os.RemoveAll(directory))
	}
	// The server's own request is over with this pairing.
	if err := host.dropRequest(declared); err != nil {
		return err
	}
	return host.Enable(ctx)
}

func (host Host) exchange(ctx context.Context, declared contract, given pairing) error {
	state := host.path(declared.State.Connector)
	if err := os.Mkdir(state, 0o700); err != nil {
		return fmt.Errorf("create the connector's state: %w", err)
	}
	var settings bytes.Buffer
	environment := []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", ownProgramMode, stateDirEnv + "=" + state}
	for name, value := range given.settings {
		// The accepted patterns hold no quote, backslash, dollar or line break.
		fmt.Fprintf(&settings, "%s=\"%s\"\n", name, value)
		environment = append(environment, name+"="+value)
	}
	if err := os.WriteFile(host.path(declared.State.SettingsFile), settings.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write the connector's settings: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, host.PairWindow)
	defer cancel()
	var output tail
	command := exec.CommandContext(ctx, host.path(declared.Program.Path), "bootstrap") // #nosec G204 -- The declared program, verified against its signed record.
	command.Env = append(environment, declared.Pairing.Secret.Env+"="+given.token)
	command.Dir = "/"
	command.Stdout, command.Stderr = &output, &output
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 10 * time.Second
	if err := command.Start(); err != nil {
		return fmt.Errorf("start the connector: %w", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- command.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ended:
			if host.paired(declared) {
				return nil
			}
			if ctx.Err() != nil {
				return errors.New("kombify did not answer the pairing in time; check this server's internet connection and create a new pairing")
			}
			return fmt.Errorf("kombify did not accept the pairing%s; create a new one, each works once", output.reason(given.token))
		case <-ticker.C:
			// The connector keeps the pairing before it connects. The service
			// takes the connection over.
			if host.paired(declared) {
				cancel()
				<-ended
				return nil
			}
		}
	}
}

// Enable starts the service of a paired server, now and after every start.
func (host Host) Enable(ctx context.Context) error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	if _, err := host.verifyProgram(declared); err != nil {
		return err
	}
	if err := host.refuseSelfInstalled(declared); err != nil {
		return err
	}
	if !host.paired(declared) {
		return errors.New("this server is not paired; run `sudo stackkit connector pair`")
	}
	if _, err := host.writeUnit(declared); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", declared.Service.Name}, {"restart", declared.Service.Name}} {
		if _, err := host.Run(ctx, "systemctl", args...); err != nil {
			return fmt.Errorf("start the connector: %w", err)
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(host.Settle):
	}
	status, err := host.Status(ctx)
	switch {
	case err != nil:
		return err
	case status.Health == HealthUnpaired:
		return errors.New("kombify ended this pairing; run `sudo stackkit connector remove` and pair the server again")
	case status.Health != HealthRunning:
		return fmt.Errorf("the connector is paired but does not keep running; `journalctl -u %s` says why", declared.Service.Name)
	}
	return nil
}

// Disable stops the service and keeps the pairing.
func (host Host) Disable(ctx context.Context) error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	managed, err := host.exists(host.unitPath(declared))
	if err != nil || !managed {
		return err
	}
	if _, err := host.Run(ctx, "systemctl", "disable", "--now", declared.Service.Name); err != nil {
		return fmt.Errorf("stop the connector: %w", err)
	}
	return nil
}

// RemoveService stops the service and deletes its unit. The pairing stays, as
// the data of a removed homelab does; kept says that there is one.
func (host Host) RemoveService(ctx context.Context) (kept bool, err error) {
	declared, err := loadContract()
	if err != nil {
		return false, err
	}
	return host.paired(declared), host.removeUnit(ctx, host.unitPath(declared))
}

// Remove deletes the service, the pairing and its credential, and the services
// that earlier pairing commands installed. It returns the state directories of
// the latter: they hold a pairing StackKits did not make, so they stay.
func (host Host) Remove(ctx context.Context) (left []string, err error) {
	declared, err := loadContract()
	if err != nil {
		return nil, err
	}
	if _, err := host.RemoveService(ctx); err != nil {
		return nil, err
	}
	if err := errors.Join(os.RemoveAll(host.path(declared.State.Directory)), os.RemoveAll(host.requestPath(declared))); err != nil {
		return nil, fmt.Errorf("delete the pairing: %w", err)
	}
	own, err := host.selfInstalled(declared)
	if err != nil {
		return nil, err
	}
	for _, unit := range own {
		directory := selfInstalledState(unit)
		if err := host.removeUnit(ctx, unit); err != nil {
			return left, err
		}
		if directory != "" && !slices.Contains(left, directory) {
			left = append(left, directory)
		}
	}
	return left, nil
}

// Converge brings an installed service to this release's contract. A server
// without the service stays without it, and one that is switched off stays off.
func (host Host) Converge(ctx context.Context) error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	managed, err := host.exists(host.unitPath(declared))
	if err != nil || !managed {
		return err
	}
	changed, err := host.writeUnit(declared)
	if err != nil || !changed {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"try-restart", declared.Service.Name}} {
		if _, err := host.Run(ctx, "systemctl", args...); err != nil {
			return fmt.Errorf("update the connector's service: %w", err)
		}
	}
	return nil
}

// CheckRemoveAccess fails when this process may not remove an installed service.
func (host Host) CheckRemoveAccess() error {
	declared, err := loadContract()
	if err != nil {
		return err
	}
	managed, err := host.exists(host.unitPath(declared))
	if err == nil && managed && host.Root == "" && os.Geteuid() != 0 {
		return errors.New("the connector is a system service; rerun with sudo")
	}
	return err
}

// verifyProgram compares the installed program with the digest in its record.
// Both come in the signed runtime tree; a record without one is refused.
func (host Host) verifyProgram(declared contract) (version string, err error) {
	raw, err := os.ReadFile(host.path(declared.Program.Record))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("this server carries no kombify connector; it comes with the Homelab Guard of a server that kombify Homelab manages")
	}
	var record struct {
		Version string            `json:"version"`
		SHA256  map[string]string `json:"sha256"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &record)
	}
	if err != nil {
		return "", fmt.Errorf("read the connector's release record: %w", err)
	}
	want := record.SHA256[runtime.GOARCH]
	if len(want) != sha256.Size*2 {
		return record.Version, errors.New("the installed Homelab Guard names no digest for the connector; update it first")
	}
	program, err := os.Open(host.path(declared.Program.Path))
	if err != nil {
		return record.Version, fmt.Errorf("read the connector: %w", err)
	}
	defer func() { _ = program.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, program); err != nil {
		return record.Version, fmt.Errorf("read the connector: %w", err)
	}
	if hex.EncodeToString(digest.Sum(nil)) != want {
		return record.Version, errors.New("the installed connector differs from its signed record; it is not started")
	}
	return record.Version, nil
}

func (host Host) paired(declared contract) bool {
	found, err := filepath.Glob(filepath.Join(host.path(declared.State.Connector), "pairing-*.json"))
	return err == nil && len(found) > 0
}

func (host Host) unitPath(declared contract) string {
	return host.path(filepath.Join(systemdDir, declared.Service.Name))
}

func (host Host) exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (host Host) unitProperties(ctx context.Context, declared contract) (map[string]string, error) {
	out, err := host.Run(ctx, "systemctl", "show", "--property=ActiveState,UnitFileState,ExecMainStatus", declared.Service.Name)
	if err != nil {
		return nil, fmt.Errorf("read the connector's service: %w", err)
	}
	properties := map[string]string{}
	for line := range strings.Lines(string(out)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		properties[name] = value
	}
	return properties, nil
}

func (host Host) writeUnit(declared contract) (changed bool, err error) {
	path := host.unitPath(declared)
	// #nosec G304 -- The declared unit below the systemd directory.
	if current, err := os.ReadFile(path); err == nil && string(current) == declared.Service.Unit {
		return false, nil
	}
	file, err := os.CreateTemp(filepath.Dir(path), "."+declared.Service.Name+"-*")
	if err != nil {
		return false, fmt.Errorf("write the connector's service: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.WriteString(declared.Service.Unit)
	if err := errors.Join(err, file.Chmod(0o644), file.Sync(), file.Close()); err != nil {
		return false, fmt.Errorf("write the connector's service: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return false, fmt.Errorf("write the connector's service: %w", err)
	}
	return true, nil
}

func (host Host) removeUnit(ctx context.Context, path string) error {
	installed, err := host.exists(path)
	if err != nil || !installed {
		return err
	}
	name := filepath.Base(path)
	if _, err := host.Run(ctx, "systemctl", "disable", "--now", name); err != nil {
		return fmt.Errorf("stop %s: %w", name, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	if _, err := host.Run(ctx, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd: %w", err)
	}
	return nil
}

// selfInstalled lists the units the connector wrote itself, by their first line.
func (host Host) selfInstalled(declared contract) ([]string, error) {
	found, err := filepath.Glob(host.path(declared.SelfInstalled.Glob))
	if err != nil {
		return nil, err
	}
	var own []string
	for _, path := range found {
		content, err := os.ReadFile(path) // #nosec G304 -- The declared unit pattern below the systemd directory.
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
		}
		if strings.HasPrefix(string(content), declared.SelfInstalled.Marker) {
			own = append(own, path)
		}
	}
	return own, nil
}

func (host Host) refuseSelfInstalled(declared contract) error {
	own, err := host.selfInstalled(declared)
	if err == nil && len(own) > 0 {
		return errors.New("an earlier pairing installed a connector service of its own on this server; delete it with `sudo stackkit connector remove`, then pair the server again")
	}
	return err
}

func selfInstalledState(unit string) string {
	content, err := os.ReadFile(unit) // #nosec G304 -- A unit selfInstalled just listed.
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(content)) {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), `Environment="`+stateDirEnv+"="); found {
			return strings.TrimSuffix(value, `"`)
		}
	}
	return ""
}

// tail keeps the end of the connector's output for one error message.
type tail struct{ kept []byte }

func (output *tail) Write(part []byte) (int, error) {
	const limit = 8 << 10
	output.kept = append(output.kept, part...)
	if extra := len(output.kept) - limit; extra > 0 {
		output.kept = slices.Clone(output.kept[extra:])
	}
	return len(part), nil
}

// reason is the connector's last line, or nothing when it could hold the token.
func (output *tail) reason(token string) string {
	if strings.Contains(string(output.kept), token) {
		return ""
	}
	return output.lastLine()
}

func (output *tail) lastLine() string {
	lines := strings.Split(strings.TrimSpace(string(output.kept)), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" || len(last) > 300 {
		return ""
	}
	return " (" + last + ")"
}
