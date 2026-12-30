package nativehost

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/logging"
)

const (
	// trialStable is how long every service keeps running after the last answer.
	trialStable = 5 * time.Second
	// trialQuiet ends the wait for a service that listens, but not as declared,
	// once nothing about the trial changes any more.
	trialQuiet = 45 * time.Second
	// An ended service is started again like the real creation does, after 0.5
	// seconds and twice as long each time: in a project half a minute long,
	// because it may need another service that is not ready yet.
	trialRestarts        = 2
	trialProjectRestarts = 6
)

// TrialService is what a trial observed of one service. Text in it comes from
// an untrusted container: bounded, with every secret of the trial removed.
type TrialService struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// State is the last container state; ExitCode counts once it is not running.
	State      string `json:"state"`
	ExitCode   int    `json:"exitCode"`
	Restarts   int    `json:"restarts"`
	StartError string `json:"startError,omitempty"`
	// Health is the state of the health check the image declares, if any.
	Health      string `json:"health,omitempty"`
	OutOfMemory bool   `json:"outOfMemory"`
	// MemoryPeakMiB includes file cache; it is absent when the kernel does not
	// report it.
	MemoryPeakMiB  int             `json:"memoryPeakMiB,omitempty"`
	MemoryLimitMiB int             `json:"memoryLimitMiB"`
	Listening      []TrialListener `json:"listening,omitempty"`
	Answers        []TrialAnswer   `json:"answers,omitempty"`
	// ReachedOut: a process tried to connect to an address outside the trial.
	ReachedOut            bool     `json:"reachedOut"`
	WrittenOutsideVolumes []string `json:"writtenOutsideVolumes,omitempty"`
	LogTail               string   `json:"logTail,omitempty"`
}

// TrialListener is one TCP port a process in the container listens on.
type TrialListener struct {
	Port         int  `json:"port"`
	LoopbackOnly bool `json:"loopbackOnly"`
}

// TrialAnswer is the answer of one declared web port to GET /.
type TrialAnswer struct {
	Port int `json:"port"`
	// Ready: the answer opens the address in the real creation. Connected: the
	// port accepts connections. HTTPStatus is absent without an HTTP answer.
	Ready      bool `json:"ready"`
	Connected  bool `json:"connected"`
	HTTPStatus int  `json:"httpStatus,omitempty"`
	// limit is the first status the real creation does not accept.
	limit int
}

// trialObservation follows the started containers of one trial.
type trialObservation struct {
	runtime    *OwnApplicationRuntime
	project    standaloneComposeProject
	services   map[string]*TrialService
	containers map[string]trialContainer
	// again is when an ended service starts again, restarts how often it may.
	again    map[string]time.Time
	restarts int
}

// trialReading is the state of all services at one moment.
type trialReading struct {
	// running and ready hold for every service, the others for any.
	running, ready             bool
	ended, listening, checking bool
	state                      string
}

func (r *OwnApplicationRuntime) newTrialObservation(p standaloneComposeProject) *trialObservation {
	o := &trialObservation{runtime: r, project: p, services: map[string]*TrialService{}, again: map[string]time.Time{}, restarts: trialRestarts}
	for _, component := range p.bundle.Components {
		image := component.ImageRef
		if component.ImageDigest != "" {
			image += "@" + component.ImageDigest
		}
		limit, _ := strconv.Atoi(strings.TrimSuffix(component.Resources.MemoryLimit, "m"))
		o.services[component.ID] = &TrialService{Name: component.ID, Image: image, MemoryLimitMiB: limit}
	}
	if len(o.services) > 1 {
		o.restarts = trialProjectRestarts
	}
	// The same answers the real creation waits for (completeOwnApplication).
	entry := o.services[p.bundle.EntryComponent]
	entry.Answers = append(entry.Answers, TrialAnswer{Port: p.bundle.Route.TargetPort, limit: http.StatusBadRequest})
	for _, own := range p.bundle.OwnApplicationRoutes {
		o.services[own.Component].Answers = append(o.services[own.Component].Answers, TrialAnswer{Port: own.Route.TargetPort, limit: http.StatusInternalServerError})
	}
	return o
}

// observeTrial waits until every declared web port answers and every service
// stays up, one of them ends for good, or nothing more is to be expected.
func (r *OwnApplicationRuntime) observeTrial(ctx context.Context, p standaloneComposeProject, secrets map[string]string, startErr error) ([]TrialService, error) {
	o := r.newTrialObservation(p)
	deadline, changed, last := time.Now().Add(trialReadyLimit), time.Now(), ""
	for {
		now, err := o.read(ctx)
		if err != nil {
			return nil, err
		}
		if startErr != nil && !now.ended {
			return nil, fmt.Errorf("start the trial containers: %w", startErr)
		}
		if now.state != last {
			changed, last = time.Now(), now.state
		}
		quiet := time.Since(changed)
		works := now.running && now.ready && quiet >= trialStable
		settled := now.running && now.listening && !now.checking && quiet >= trialQuiet
		if now.ended || works || settled || time.Now().After(deadline) {
			return o.report(ctx, trialRedaction(secrets))
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("own application trial interrupted")
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (o *trialObservation) read(ctx context.Context) (trialReading, error) {
	var err error
	if o.containers, err = o.runtime.trialContainers(ctx, o.project); err != nil {
		return trialReading{}, err
	}
	now := trialReading{running: true, ready: true}
	for _, component := range o.project.bundle.Components {
		service, container := o.services[component.ID], o.containers[component.ID]
		service.observe(container)
		now.running = now.running && container.State.Status == "running"
		now.ended = o.startAgain(ctx, service, container) || now.ended
		// The real creation waits for the health check of an image, too.
		now.ready = o.answers(ctx, service, container) && (service.Health == "" || service.Health == "healthy") && now.ready
		now.checking = now.checking || service.Health == "starting"
		now.listening = now.listening || len(service.Answers) != 0 && len(service.Listening) != 0
		now.state += fmt.Sprint(service.State, service.Restarts, service.Health, service.Listening, service.Answers, ";")
	}
	return now, nil
}

// startAgain starts an ended service once its pause is over. It reports
// whether the service ended for good.
func (o *trialObservation) startAgain(ctx context.Context, service *TrialService, container trialContainer) bool {
	if container.State.Error != "" {
		return true
	}
	if container.State.Status != "exited" && container.State.Status != "dead" {
		return false
	}
	if service.Restarts == o.restarts {
		return true
	}
	at, waiting := o.again[service.Name]
	if !waiting {
		o.again[service.Name] = time.Now().Add(500 * time.Millisecond << service.Restarts)
	} else if time.Now().After(at) {
		delete(o.again, service.Name)
		service.Restarts++
		// One that cannot start names its error in the next reading.
		_, _ = trialDocker(ctx, "start", container.ID)
	}
	return false
}

// answers asks every declared web port of a running service.
func (o *trialObservation) answers(ctx context.Context, service *TrialService, container trialContainer) bool {
	ready := true
	for index := range service.Answers {
		answer := &service.Answers[index]
		if container.State.Status == "running" {
			address := net.JoinHostPort(container.NetworkSettings.Networks[o.project.name+"_private"].IPAddress, strconv.Itoa(answer.Port))
			answer.Connected, answer.HTTPStatus = trialProbe(ctx, container.State.Pid, address)
		}
		answer.Ready = answer.HTTPStatus >= http.StatusOK && answer.HTTPStatus < answer.limit
		ready = ready && answer.Ready
	}
	return ready
}

// report completes the last reading with what the containers leave behind.
func (o *trialObservation) report(ctx context.Context, redact func(string) string) ([]TrialService, error) {
	result := make([]TrialService, 0, len(o.services))
	for _, component := range o.project.bundle.Components {
		service, container := o.services[component.ID], o.containers[component.ID]
		log, err := trialLog(ctx, container.ID)
		if err != nil {
			return nil, err
		}
		service.LogTail = trialText(log, redact, 8<<10)
		service.StartError = trialText(container.State.Error, redact, 400)
		changes, err := trialDocker(ctx, "container", "diff", container.ID)
		if err != nil {
			// More changes than fit are not listed; the rest of the facts stands.
			changes = ""
		}
		for _, written := range trialWrites(changes, container) {
			service.WrittenOutsideVolumes = append(service.WrittenOutsideVolumes, trialText(written, redact, 200))
		}
		result = append(result, *service)
	}
	return result, nil
}

// observe adds one reading. What only a running process shows is kept from the
// last reading that had one.
func (s *TrialService) observe(container trialContainer) {
	s.State, s.ExitCode = container.State.Status, container.State.ExitCode
	if container.State.Health != nil {
		s.Health = container.State.Health.Status
	}
	if container.State.OOMKilled {
		s.OutOfMemory, s.MemoryPeakMiB = true, s.MemoryLimitMiB
	}
	if container.State.Status != "running" || container.State.Pid <= 0 {
		return
	}
	pid := container.State.Pid
	if peak, killed, ok := trialMemory(pid, container.ID); ok {
		s.MemoryPeakMiB, s.OutOfMemory = max(s.MemoryPeakMiB, peak), s.OutOfMemory || killed
	}
	s.ReachedOut = s.ReachedOut || trialReachedOut(pid)
	loopbackOnly := map[int]bool{}
	for _, address := range hostpreflight.ListeningTCP(pid) {
		if address.Addr().String() == "127.0.0.11" {
			continue // Docker's own name service
		}
		port := int(address.Port())
		only, seen := loopbackOnly[port]
		loopbackOnly[port] = address.Addr().IsLoopback() && (only || !seen)
	}
	if len(loopbackOnly) != 0 {
		s.Listening = nil
	}
	for _, port := range slices.Sorted(maps.Keys(loopbackOnly)) {
		if len(s.Listening) < 16 {
			s.Listening = append(s.Listening, TrialListener{Port: port, LoopbackOnly: loopbackOnly[port]})
		}
	}
}

// trialProbe asks one port from inside the container's own network, the only
// place that reaches it, on the address the router would use.
func trialProbe(ctx context.Context, pid int, address string) (bool, int) {
	var connected atomic.Bool
	transport := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10, DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
		connection, err := dialFromProcessNetwork(ctx, pid, address)
		if err == nil {
			connected.Store(true)
		}
		return connection, err
	}}
	defer transport.CloseIdleConnections()
	status, _ := probeWithTransport(ctx, transport, "http://"+address+"/", nil)
	return connected.Load(), status
}

// trialMemory reads the highest memory use and any out-of-memory kill from the
// container's control group, on either cgroup version.
func trialMemory(pid int, id string) (peakMiB int, killed, ok bool) {
	groups, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return 0, false, false
	}
	for _, line := range strings.Split(string(groups), "\n") {
		fields := strings.SplitN(line, ":", 3)
		// The process may have ended and its number may belong to another one.
		if len(fields) != 3 || !strings.Contains(fields[2], id) || path.Clean(fields[2]) != fields[2] {
			continue
		}
		root, peak, events := "/sys/fs/cgroup", "memory.peak", "memory.events"
		if fields[1] == "memory" {
			root, peak, events = "/sys/fs/cgroup/memory", "memory.max_usage_in_bytes", "memory.oom_control"
		} else if fields[0] != "0" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, fields[2], peak)) // #nosec G304 G703 -- the kernel names this clean path
		if err != nil {
			continue
		}
		used, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			continue
		}
		raw, _ = os.ReadFile(filepath.Join(root, fields[2], events)) // #nosec G304 G703 -- the kernel names this clean path
		for _, event := range strings.Split(string(raw), "\n") {
			name, count, _ := strings.Cut(event, " ")
			killed = killed || name == "oom_kill" && count != "0"
		}
		return int(used >> 20), killed, true
	}
	return 0, false, false
}

// trialReachedOut reports whether the network of a trial container refused a
// connection because it leads nowhere: the kernel counts each one.
func trialReachedOut(pid int) bool {
	file, err := os.Open(fmt.Sprintf("/proc/%d/net/snmp", pid))
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	var names []string
	for lines := bufio.NewScanner(io.LimitReader(file, 64<<10)); lines.Scan(); {
		fields := strings.Fields(lines.Text())
		if len(fields) == 0 || fields[0] != "Ip:" {
			continue
		}
		if names == nil {
			names = fields
			continue
		}
		index := slices.Index(names, "OutNoRoutes")
		return index > 0 && index < len(fields) && fields[index] != "0"
	}
	return false
}

// trialWrites lists what a container changed in its image outside its volumes;
// a recreated container loses it. A new directory stands for everything in it.
func trialWrites(changes string, container trialContainer) []string {
	within := func(name, directory string) bool { return name == directory || strings.HasPrefix(name, directory+"/") }
	kinds, children := map[string]string{}, map[string][]string{}
	for _, line := range strings.Split(changes, "\n") {
		kind, name, ok := strings.Cut(line, " ")
		if !ok || kind == "D" || slices.ContainsFunc([]string{"/tmp", "/var/tmp", "/run", "/var/run", "/dev", "/proc", "/sys"}, func(temporary string) bool { return within(name, temporary) }) {
			continue
		}
		// The engine creates the path of a mount itself.
		if slices.ContainsFunc(container.Mounts, func(mount trialMount) bool {
			return within(name, mount.Destination) || within(mount.Destination, name)
		}) {
			continue
		}
		kinds[name] = kind
		children[path.Dir(name)] = append(children[path.Dir(name)], name)
	}
	written := []string{}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		// A changed directory only says that something in it did.
		if kinds[name] == "A" && kinds[path.Dir(name)] == "A" || kinds[name] == "C" && len(children[name]) != 0 {
			continue
		}
		for len(children[name]) == 1 && len(children[children[name][0]]) != 0 {
			name = children[name][0]
		}
		if written = append(written, name); len(written) == 20 {
			break
		}
	}
	return written
}

// trialRedaction removes every secret of the trial from text, longer values
// first, and the common shapes of credentials after them.
func trialRedaction(secrets map[string]string) func(string) string {
	values := slices.Collect(maps.Values(secrets))
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return func(text string) string {
		for _, value := range values {
			text = strings.ReplaceAll(text, value, "[REDACTED]")
		}
		return logging.RedactText(text)
	}
}
