package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

// lanResolverUntouched marks a fault before the resolver was restarted.
type lanResolverUntouched struct{ error }

func (e lanResolverUntouched) Unwrap() error { return e.error }

// refreshLANResolver makes sure that the running resolver of this homelab
// answers each name with this server's address, ahead of the Compose `up`.
//
// It restarts the very container that runs and never replaces it, so an image
// that is missing or a definition that does not work cannot leave the home
// without a name service. Whatever else the new definition changes about it is
// the business of the `up`, which starts the resolver before the router; so is
// a resolver that is missing or stopped, or that does not read this zone file.
//
// A resolver that started after its zone file was last written is only asked. It
// is restarted when it answers wrongly, not when it could not be asked.
func refreshLANResolver(ctx context.Context, workspaceRoot string, changed bool, names []string, address netip.Addr) error {
	resolver, err := observeLANResolver(ctx)
	if err != nil {
		return lanResolverUntouched{err}
	}
	zonePath := filepath.Join(workspaceRoot, ".stackkit", "custody", "basement-runtime", "lan-dns", "a-records.conf")
	if resolver.ID == "" || !resolver.reads(zonePath) {
		return nil
	}
	if !resolver.State.Running {
		profile, err := runtimeprofile.FromBootEnv()
		if err != nil {
			return lanResolverUntouched{err}
		}
		// Full Local starts a stopped container only behind its own admission.
		if !changed || profile.FullLocal() {
			return nil
		}
	} else if !changed {
		zone, err := os.Stat(zonePath)
		if err != nil {
			return lanResolverUntouched{err}
		}
		if resolver.State.StartedAt.After(zone.ModTime()) {
			if err := awaitLANResolverAnswers(ctx, resolver.ID, names, address, 10*time.Second); !errors.Is(err, errLANResolverAnswer) {
				if err != nil {
					err = lanResolverUntouched{err}
				}
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return lanResolverUntouched{err}
	}
	if _, err := fullLocalDockerQuery(ctx, "container", "restart", "--time", "10", resolver.ID); err != nil {
		return err
	}
	return awaitLANResolverAnswers(ctx, resolver.ID, names, address, lanResolverStart)
}

// lanResolverStart is how long a restarted resolver may take to answer.
const lanResolverStart = 45 * time.Second

// putLANResolverBack ends a failed or stopped refresh with the resolver as it
// was: the zone file it had, started from it and asked. It works on for a caller
// that was cancelled, until tidy ends.
func (o *osBasementCoreOperations) putLANResolverBack(tidy context.Context, zoneBack func() (bool, error), cause error) error {
	failed := func(err error) error { return fmt.Errorf("it is not back as it was: %w", err) }
	if _, err := zoneBack(); err != nil {
		return failed(err)
	}
	if err := handCoreCustodyToWorkspaceOwner(o.workspaceRoot); err != nil {
		return failed(err)
	}
	if untouched := (lanResolverUntouched{}); errors.As(cause, &untouched) {
		return nil
	}
	domain, address, err := localevidence.BasementLANDNSSite(o.workspaceRoot)
	if err != nil {
		return failed(err)
	}
	resolver, err := observeLANResolver(tidy)
	if err != nil {
		return failed(err)
	}
	if resolver.ID == "" {
		return failed(errors.New("its container is gone"))
	}
	// Docker finishes a restart whose command ran out of time on a busy server, and
	// a refused one leaves the resolver running: only its answer counts.
	_, restartErr := fullLocalDockerQuery(tidy, "container", "restart", "--time", "10", resolver.ID)
	if err := awaitLANResolverAnswers(tidy, resolver.ID, []string{domain}, address, lanResolverStart); err != nil {
		return failed(errors.Join(restartErr, err))
	}
	return nil
}

// verifyLANResolver asks the resolver every name after the `up`, which may have
// started or replaced it.
func (o *osBasementCoreOperations) verifyLANResolver(ctx context.Context, definition []byte) error {
	if basementCoreJoined(o.workspaceRoot) {
		return nil
	}
	domain, address, err := localevidence.BasementLANDNSSite(o.workspaceRoot)
	if err != nil {
		return err
	}
	resolver, err := observeLANResolver(ctx)
	if err != nil {
		return err
	}
	if resolver.ID == "" {
		return errors.New("Docker does not show the LAN resolver after its start")
	}
	names := append([]string{domain}, architecturev2renderer.BasementCoreLANSignInNames(definition, domain)...)
	return awaitLANResolverAnswers(ctx, resolver.ID, names, address, lanResolverStart)
}

// alsoAskLANResolver adds to a failed start of the core that the name service of
// this homelab does not answer, if that is so. The rest of the home needs it
// whichever service failed.
func (o *osBasementCoreOperations) alsoAskLANResolver(ctx context.Context, definition []byte, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	if err := o.verifyLANResolver(ctx, definition); err != nil {
		// Without wrapped errors: Apply prints only the innermost ones.
		return errors.Join(cause, fmt.Errorf("the name service of this homelab does not answer as it should: %v", err))
	}
	return cause
}

// holdLimit is how long a step held by holdStop may still take after the first
// Ctrl-C, its way back included.
const holdLimit = 2 * time.Minute

// holdStop keeps Ctrl-C and SIGTERM from ending the program in the middle of a
// step that has to end tidily. They cancel the step's first context; its second
// one stays for the way back and ends before holdLimit is over. Then, or at a
// second signal, the program ends whatever the step does. A step that was
// stopped never counts as done.
func holdStop(ctx context.Context, step func(ctx, tidy context.Context) error) error {
	stops := make(chan os.Signal, 2)
	for _, stop := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(stop) {
			signal.Notify(stops, stop)
		}
	}
	defer signal.Stop(stops)
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	tidy, end := context.WithCancel(context.WithoutCancel(ctx))
	defer end()
	over := make(chan error, 1)
	go func() { over <- step(held, tidy) }()
	var stopped os.Signal
	var limit <-chan time.Time
	stopping := func() {
		if limit == nil {
			limit = time.After(holdLimit)
			time.AfterFunc(holdLimit-2*dockerWaitDelay, end)
		}
	}
	cancelled := ctx.Done()
	var err error
	for running := true; running; {
		select {
		case stop := <-stops:
			if stopped != nil {
				running, err = false, errors.New("stopped at once; the next Apply brings the name service back")
				break
			}
			stopped = stop
			fmt.Fprintln(os.Stderr, "Stopping as soon as the name service of this homelab answers again, in two minutes at the latest. Press Ctrl-C again to stop at once; the next Apply then brings it back.")
			stopping()
			cancel()
		case <-cancelled:
			cancelled = nil
			stopping()
		case <-limit:
			running, err = false, errors.New("the name service did not come back in time; the next Apply brings it back")
		case err = <-over:
			running = false
		}
	}
	// A signal that came while the step ended counts, too.
	signal.Stop(stops)
	if stopped == nil {
		select {
		case stopped = <-stops:
		default:
			return errors.Join(err, ctx.Err())
		}
	}
	// Without a caller that listens itself, nobody else ends the program.
	if ctx.Err() == nil {
		if self, findErr := os.FindProcess(os.Getpid()); findErr == nil {
			err = errors.Join(err, self.Signal(stopped))
		}
	}
	return errors.Join(err, context.Canceled)
}

var errLANResolverAnswer = errors.New("the resolver does not answer with this server's address")

// awaitLANResolverAnswers asks every name once and then only those without the
// right answer again, until the wait is over.
func awaitLANResolverAnswers(ctx context.Context, id string, names []string, address netip.Addr, wait time.Duration) error {
	end := time.Now().Add(wait)
	for {
		results := make([]error, len(names))
		var asking sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i, name := range names {
			slots <- struct{}{}
			asking.Go(func() {
				defer func() { <-slots }()
				results[i] = askLANResolver(ctx, id, name, address)
			})
		}
		asking.Wait()
		var open []string
		var wrong, unasked error
		for i, err := range results {
			switch {
			case err == nil:
				continue
			case errors.Is(err, errLANResolverAnswer):
				wrong = err
			default:
				unasked = err
			}
			open = append(open, names[i])
		}
		if len(open) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(end) {
			if unasked != nil {
				return fmt.Errorf("the resolver could not be asked: %w", unasked)
			}
			return wrong
		}
		names = open
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

type lanResolverContainer struct {
	ID    string `json:"Id"`
	State struct {
		Running   bool
		StartedAt time.Time
	}
	Mounts []struct{ Source string }
}

// reads says whether the container was made with this zone file.
func (c lanResolverContainer) reads(zonePath string) bool {
	return slices.ContainsFunc(c.Mounts, func(mount struct{ Source string }) bool { return mount.Source == zonePath })
}

// observeLANResolver returns the one resolver container of the core project,
// or none. More than one is a fault: nothing says which of them answers.
func observeLANResolver(ctx context.Context) (lanResolverContainer, error) {
	output, err := fullLocalDockerQuery(ctx, "ps", "--all", "--quiet", "--no-trunc",
		"--filter", "label=com.docker.compose.project=stackkit-basement-core",
		"--filter", "label=com.docker.compose.service=lan-dns")
	if err != nil {
		return lanResolverContainer{}, err
	}
	ids := strings.Fields(string(output))
	if len(ids) == 0 {
		return lanResolverContainer{}, nil
	}
	if len(ids) > 1 {
		return lanResolverContainer{}, fmt.Errorf("%d containers claim to be the resolver of this homelab", len(ids))
	}
	raw, err := fullLocalDockerQuery(ctx, "container", "inspect", ids[0])
	if err != nil {
		return lanResolverContainer{}, err
	}
	var containers []lanResolverContainer
	if err := json.Unmarshal(raw, &containers); err != nil {
		return lanResolverContainer{}, err
	}
	if len(containers) != 1 || containers[0].ID != ids[0] {
		return lanResolverContainer{}, errors.New("Docker described another container than the resolver")
	}
	return containers[0], nil
}

// askLANResolver asks for the record the zone file holds for an address of this
// family. The two are compared as addresses, not as text. errLANResolverAnswer
// means that the resolver answered otherwise or not at all; every other error,
// that Docker did not let it be asked.
func askLANResolver(ctx context.Context, id, name string, address netip.Addr) error {
	kind := "A"
	if address.Is6() {
		kind = "AAAA"
	}
	wrong := fmt.Errorf("%w: %s at %s", errLANResolverAnswer, name, address)
	output, err := fullLocalDockerQuery(ctx, "exec", id, "drill", "@127.0.0.1", name, kind)
	if err != nil {
		if strings.Contains(err.Error(), "error sending query") { // What drill says when nothing answers.
			return wrong
		}
		return err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 5 || fields[0] != name+"." || fields[3] != kind {
			continue
		}
		if answer, err := netip.ParseAddr(fields[4]); err == nil && answer == address {
			return nil
		}
	}
	return wrong
}
