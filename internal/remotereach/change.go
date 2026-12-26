package remotereach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

// One lock serializes every change of a homelab's way in from outside, and
// closing it always wins: whoever closes it first writes that down (closing),
// which ends a switch-on that is running, and only then waits for the lock.

const (
	changeLockRoot  = "remote-reach"
	changeLockPoll  = 250 * time.Millisecond
	changeLockLimit = 5 * time.Minute
	// closeLockLimit is how long closing waits for a switch-on that does not
	// end. It goes on without the lock then.
	closeLockLimit = time.Minute
	// closeSettle is when closing looks a second time after it ended a
	// switch-on: the engine may still finish a container that was asked for.
	closeSettle = 2 * time.Second
	closeLimit  = 3 * time.Minute
)

// ErrSwitchedOffMeanwhile ends a switch-on that somebody overtook by closing
// the way in.
var ErrSwitchedOffMeanwhile = errors.New("remotereach: the way in from outside was switched off while this was switching it on, so it stays off")

// closing is written before anything of a way in is taken away. It stays when
// the Owner switched it off, or until everything is gone.
type closing struct {
	APIVersion string `json:"apiVersion"`
	At         string `json:"at"`
	// SwitchedOff is the Owner's decision, not a change of the address.
	SwitchedOff bool `json:"switchedOff,omitempty"`
	// Closed says that no connector was left.
	Closed bool `json:"closed,omitempty"`
}

func (h Host) closingFile() string { return h.dir("closing.json") }

// loadClosing reads the record; one that cannot be read counts as a way in the
// Owner switched off and that is not known to be closed.
func (h Host) loadClosing() (closing, bool) {
	raw, err := os.ReadFile(h.closingFile())
	if errors.Is(err, os.ErrNotExist) {
		return closing{}, false
	}
	if errors.Is(err, os.ErrPermission) {
		return closing{}, false // Another account asks; every other record says the same to it.
	}
	var record closing
	if err != nil || json.Unmarshal(raw, &record) != nil || record.APIVersion != stateAPIVersion {
		return closing{At: "unreadable", SwitchedOff: true}, true
	}
	if state, err := h.Load(); err == nil && record.Closed {
		// An earlier release does not know the record and switches on past it.
		// Only one that is through can be past: no time overrules an open one.
		enabled, enabledErr := time.Parse(time.RFC3339, state.EnabledAt)
		if closed, err := time.Parse(time.RFC3339Nano, record.At); err == nil && enabledErr == nil && enabled.After(closed) {
			return closing{}, false
		}
	}
	return record, true
}

func (h Host) saveClosing(record closing) error {
	record.APIVersion = stateAPIVersion
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.dir(), 0o700); err != nil {
		return err
	}
	return h.writeFile(h.closingFile(), raw, 0o600, -1, -1)
}

// SwitchedOff reports whether the Owner closed this homelab's way in from
// outside, or refused one. It is the decision; Left says whether anything is
// still there. An earlier release left the token's empty directory behind as
// that record; an enable that did not finish has a token in it or a project.
func (h Host) SwitchedOff() (bool, error) {
	if record, ok := h.loadClosing(); ok && record.SwitchedOff {
		return true, nil
	}
	for _, path := range []string{h.stateFile(), h.composeFile()} {
		if _, err := os.Lstat(path); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	entries, err := os.ReadDir(h.dir("connector"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && len(entries) == 0, err
}

// LeftOnDisk names what of a way in is still in custody, in plain words,
// without asking the engine: a token, a project, or the record of a connector
// that did not stop.
func (h Host) LeftOnDisk() []string {
	var left []string
	for _, item := range []struct{ path, says string }{
		{h.tokenFile(), "the token of the tunnel"}, {h.composeFile(), "the connector's project file"}, {h.stateFile(), "the connector's record"},
		{h.signInTokenFile(), "the token of the sign-in tunnel"}, {h.signInComposeFile(), "the sign-in connector's project file"},
	} {
		if _, err := os.Lstat(item.path); !errors.Is(err, os.ErrNotExist) {
			left = append(left, item.says)
		}
	}
	if record, ok := h.loadClosing(); ok && !record.Closed {
		left = append(left, "a connector nobody saw stop")
	}
	return left
}

// Left names everything of a way in that is still there, containers included.
// A homelab that never had one is not asked for containers.
func (h Host) Left(ctx context.Context) []string {
	if _, err := os.Lstat(h.dir()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	left := h.LeftOnDisk()
	for _, container := range connectorContainers {
		if state, err := h.container(ctx, container); err != nil {
			return append(left, "maybe a connector: Docker does not answer")
		} else if state != "" {
			left = append(left, "the container "+container+" ("+state+")")
		}
	}
	return left
}

var connectorContainers = []string{ConnectorContainer, SignInConnectorContainer, SignInDoorContainer}

// Begun reports traces of a connector that has no record: a switch-on that was
// cut off, or a removal that could not note its tunnel.
func (h Host) Begun() bool {
	for _, path := range []string{h.tokenFile(), h.composeFile()} {
		if _, err := os.Lstat(path); err == nil {
			return true
		}
	}
	return false
}

// lock takes the lock over every change of the way in. waited says that
// somebody else held it.
func (h Host) lock(ctx context.Context, limit time.Duration) (release func(), waited bool, err error) {
	root, err := confinedfs.Open(h.Workspace)
	if err != nil {
		return nil, false, err
	}
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, false, errors.Join(err, root.Close())
	}
	abandon := func(err error) (func(), bool, error) {
		return nil, waited, errors.Join(err, transaction.Close(), root.Close())
	}
	for end := time.Now().Add(limit); ; {
		held, err := transaction.TryAcquireOutputLock(changeLockRoot)
		if err == nil {
			return func() { _, _, _ = held.Close(), transaction.Close(), root.Close() }, waited, nil
		}
		if !errors.Is(err, confinedfs.ErrOutputLockBusy) {
			return abandon(err)
		}
		waited = true
		if time.Now().After(end) {
			return abandon(errors.New("remotereach: another change of the way in from outside is still running; try again when it is done"))
		}
		select {
		case <-ctx.Done():
			return abandon(ctx.Err())
		case <-time.After(changeLockPoll):
		}
	}
}

// Attempt is one run that switches the way in on. It may have parts under the
// lock and parts without it; closing the way in ends both.
type Attempt struct {
	host Host
	seen string // the closing record from before the attempt
}

// Attempt starts a switch-on. What was closed before it does not end it.
func (h Host) Attempt() *Attempt {
	record, _ := h.loadClosing()
	return &Attempt{host: h, seen: record.At}
}

func (a *Attempt) overtaken() bool {
	record, ok := a.host.loadClosing()
	return ok && record.At != a.seen
}

// Unlocked runs a part that changes nothing on this server and may take long,
// such as waiting for a mail to be confirmed.
func (a *Attempt) Unlocked(ctx context.Context, execute func(context.Context) error) error {
	if a.overtaken() {
		return ErrSwitchedOffMeanwhile
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(changeLockPoll):
				if a.overtaken() {
					cancel()
					return
				}
			}
		}
	}()
	err := execute(ctx)
	if a.overtaken() {
		return ErrSwitchedOffMeanwhile
	}
	return err
}

// Locked runs a part that changes the way in.
func (a *Attempt) Locked(ctx context.Context, execute func(context.Context) error) error {
	return a.Unlocked(ctx, func(ctx context.Context) error {
		release, _, err := a.host.lock(ctx, changeLockLimit)
		if err != nil {
			return err
		}
		defer release()
		if a.overtaken() {
			return ErrSwitchedOffMeanwhile
		}
		return execute(ctx)
	})
}

// Undecided forgets that the way in was switched off, because somebody opens
// it through kombify Me now: an attempt that fails counts as undecided, and the
// installer repeats it. The caller is in a Locked part.
func (a *Attempt) Undecided() {
	if record, ok := a.host.loadClosing(); ok && record.At == a.seen {
		if record.SwitchedOff = false; record.Closed {
			_ = os.Remove(a.host.closingFile())
		} else {
			_ = a.host.saveClosing(record)
		}
	}
	_ = os.Remove(a.host.dir("connector")) // only when it is empty
}

// Reconsider forgets an earlier decision against a way in, because the homelab
// got an address that opens one next.
func (h Host) Reconsider(ctx context.Context) error {
	attempt := h.Attempt()
	return attempt.Locked(ctx, func(context.Context) error {
		attempt.Undecided()
		return nil
	})
}

// Opened ends the closing record from before the attempt, once it is through.
func (a *Attempt) Opened() {
	if record, ok := a.host.loadClosing(); ok && record.At == a.seen {
		_ = os.Remove(a.host.closingFile())
	}
}

// Close stops every connector and deletes the tokens, whatever state the
// records are in. switchedOff says that the Owner wants no way in; otherwise
// only the address changes and an earlier decision stays. note, which may be nil,
// records under the lock what the removal would forget. then runs under the
// same lock, also when something did not stop: with kombify Me's tunnel gone
// nothing leads here either. Without the lock it does the same work, but calls
// nothing closed: whoever holds the lock can still start a connector.
func (h Host) Close(ctx context.Context, switchedOff bool, note func() error, then func(context.Context) error) error {
	before, _ := h.SwitchedOff()
	record := closing{SwitchedOff: switchedOff || before}
	_, missing := os.Lstat(h.dir())
	never := errors.Is(missing, os.ErrNotExist) && !switchedOff
	write := func() error {
		if never {
			return nil // A homelab that never had one keeps no record of that.
		}
		record.At = h.now().UTC().Format(time.RFC3339Nano)
		return h.saveClosing(record)
	}
	recordErr := write()
	release, waited, lockErr := h.lock(ctx, closeLockLimit)
	if lockErr == nil {
		defer release()
		recordErr = write() // The switch-on that held the lock may have ended the first one.
	} else if ctx.Err() != nil {
		return ctx.Err()
	} else {
		never = false
	}
	bounded, cancel := context.WithTimeout(ctx, closeLimit)
	defer cancel()
	err := h.remove(bounded, note)
	if waited {
		select {
		case <-bounded.Done():
		case <-time.After(closeSettle):
		}
		err = h.remove(bounded, note)
	}
	if lockErr != nil {
		recordErr = write()
		err = errors.Join(err, fmt.Errorf("remotereach: the connectors were stopped, but another command that changes the way in from outside is still running and could start one again; end it, then switch the way in off once more: %w", lockErr))
	} else if err == nil {
		if record.Closed = true; record.SwitchedOff {
			recordErr = write()
			// The record an earlier release reads.
			recordErr = errors.Join(recordErr, os.MkdirAll(h.dir("connector"), 0o700))
		} else {
			if recordErr = os.Remove(h.closingFile()); errors.Is(recordErr, os.ErrNotExist) {
				recordErr = nil
			}
			_ = os.Remove(h.dir("connector"))
		}
	}
	if then != nil {
		err = errors.Join(err, then(ctx))
	}
	return errors.Join(err, recordErr)
}

// remove deletes the tokens first, so nothing can start again with one, then
// stops the connectors and deletes the rest. Whatever fails, it goes on. A
// tunnel kombify Me may hold is recorded before the last trace of it goes; when
// that fails, the traces that are no secret stay for the next call.
func (h Host) remove(ctx context.Context, note func() error) error {
	var errs []error
	var noteErr error
	if state, err := h.Load(); err == nil && state.Mode == ModeKombifyMe && !state.TunnelGone {
		noteErr = h.NoteTunnel(state.Base, "")
	}
	if note != nil {
		noteErr = errors.Join(noteErr, note())
	}
	noteErr = errors.Join(noteErr, h.keepTunnelNote())
	errs = append(errs, noteErr)
	for _, path := range []string{h.tokenFile(), h.signInTokenFile()} {
		errs = append(errs, removeFile(path))
	}
	// Compose stops them in order. What it does not manage, the engine does
	// below, and that alone decides whether they are gone.
	for _, project := range []struct {
		file string
		args []string
	}{{h.composeFile(), []string{"down", "--remove-orphans"}}, {h.signInComposeFile(), []string{"down"}}} {
		if _, err := os.Lstat(project.file); err == nil {
			_, _ = h.Run(ctx, "docker", append([]string{"compose", "-p", ComposeProject, "-f", project.file}, project.args...)...)
		}
	}
	_, missing := os.Lstat(h.dir())
	never := errors.Is(missing, os.ErrNotExist)
	running := false
	for _, container := range connectorContainers {
		state, err := h.container(ctx, container)
		if err == nil && state == "" || err != nil && never {
			continue
		}
		if err == nil {
			if _, err = h.Run(ctx, "docker", "rm", "-f", container); err == nil {
				continue
			}
		}
		running = true
		errs = append(errs, fmt.Errorf("remotereach: the container %s did not stop: %w", container, err))
	}
	var files []string
	if noteErr == nil {
		files = append(files, h.stateFile())
	}
	if !running {
		errs = append(errs, h.removeSignInNetwork(ctx))
		if noteErr == nil {
			files = append(files, h.composeFile(), h.signInComposeFile(), h.signInDoorFile())
		}
	}
	for _, path := range files {
		errs = append(errs, removeFile(path))
	}
	return errors.Join(errs...)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (h Host) isolate(ctx context.Context, on bool) (bool, error) {
	if h.Isolate != nil {
		return h.Isolate(ctx, on)
	}
	return hostsecurity.Engine{Host: hostsecurity.LocalHost{}}.SetSignInConnectorIsolation(ctx, on)
}
