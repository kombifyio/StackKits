package nativehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
)

// A trial starts the services of a drafted application document once, before
// anybody approved it, and removes everything again. It takes the recipe of the
// real creation and changes only where the application stands: a project of its
// own on a bridge without any host address, no route, no published port, empty
// volumes and made-up secrets. The project has one fixed name per workspace, so
// a later call finds what a killed one left behind.
const (
	// TrialLimit bounds a trial up to its removal, image imports included.
	TrialLimit = 10 * time.Minute

	trialReadyLimit   = 3 * time.Minute
	trialRemovalLimit = 2 * time.Minute
	trialDirectory    = ".stackkit/runtime/own-application-trial"
	trialLabel        = "io.stackkit.own-trial"
	trialGatewayMode  = "com.docker.network.bridge.gateway_mode_ipv4"
	trialFreeMemory   = 256 << 20
)

// Reason codes of a trial that did not run or did not finish.
const (
	TrialUnavailable         = "trial_unavailable"
	TrialIsolationUnverified = "trial_isolation_unverified"
	TrialMemoryInsufficient  = "memory_insufficient"
	TrialDiskInsufficient    = "disk_insufficient"
	TrialTimeLimit           = "trial_time_limit"
	TrialInterrupted         = "trial_interrupted"
	TrialEngineFailed        = "trial_engine_failed"
	TrialRemovalIncomplete   = "trial_removal_incomplete"
)

// TrialRefusal is a trial without an answer, with the reason code a caller can
// act on. No application was touched.
type TrialRefusal struct {
	Code string
	Err  error
}

func (e *TrialRefusal) Error() string { return e.Err.Error() }
func (e *TrialRefusal) Unwrap() error { return e.Err }

func trialRefusal(code, format string, values ...any) error {
	return &TrialRefusal{Code: code, Err: fmt.Errorf(format, values...)}
}

// ownTrial marks the operations of a trial. Its secrets are made for this one
// run, keyed by custody reference, and custody is never read.
type ownTrial struct {
	project string
	secrets map[string]string
	// security is the path of the seccomp profile, confined what the engine has
	// to report of a container that uses it.
	security string
	confined []string
	disks    trialDisks
	// mounts are the volume paths of all services by image, volumes what their
	// volumes copy from the images imported so far.
	mounts  map[string][]string
	volumes trialSpace
	// imported holds each image once, however many services share it.
	imported map[string]trialImport
}

type trialImport struct {
	id     string
	config []byte
}

func (t *ownTrial) secret(ref string) ([]byte, error) {
	value, ok := t.secrets[ref]
	if !ok {
		return nil, errors.New("a trial holds no value for this secret reference")
	}
	return []byte(value), nil
}

// isolate moves the rendered application into the trial project.
func (t *ownTrial) isolate(document *standaloneComposeDocument) {
	ipv6 := false
	labels := map[string]string{trialLabel: "v1"}
	document.Name = t.project
	// The isolated gateway mode leaves the host without an address on the
	// bridge. A plain internal network still lets a container reach every port
	// the host listens on, its resolver included.
	document.Networks = map[string]standaloneComposeNetwork{"own-private": {
		Name: t.project + "_private", Internal: true, EnableIPv6: &ipv6, Labels: labels,
		DriverOpts: map[string]string{trialGatewayMode: "isolated"},
	}}
	for name := range document.Volumes {
		document.Volumes[name] = map[string]any{"labels": labels}
	}
	// A host that runs out of memory ends the trial before any application.
	expendable := 1000
	for name, service := range document.Services {
		service.OOMScoreAdj = &expendable
		service.Labels, service.Ports, service.MACAddress = labels, nil, ""
		// The trial itself starts an ended service again (observeTrial). Any
		// policy of the engine could bring it back after a power loss.
		service.Restart = "no"
		service.SecurityOpt = append(slices.Clone(service.SecurityOpt), "seccomp:"+t.security)
		// Docker answers service names only and forwards nothing from an
		// internal network; an unroutable resolver keeps that true by itself.
		service.DNS = []string{"192.0.2.53"}
		service.Sysctls = nil
		if _, err := os.Stat("/proc/sys/net/ipv6"); err == nil {
			service.Sysctls = map[string]string{"net.ipv6.conf.all.disable_ipv6": "1", "net.ipv6.conf.default.disable_ipv6": "1"}
		}
		document.Services[name] = service
	}
}

// trialProject is the one Compose project of this workspace's trials. Only
// StackKits chooses container names; labels an image may set itself.
func (r *OwnApplicationRuntime) trialProject() string {
	sum := sha256.Sum256([]byte(r.ops.workspaceRoot))
	return "stackkit-trial-" + hex.EncodeToString(sum[:6])
}

func (r *OwnApplicationRuntime) trialPath(elements ...string) string {
	return filepath.Join(append([]string{r.ops.workspaceRoot, filepath.FromSlash(trialDirectory)}, elements...)...)
}

// Trial runs the services of b in isolation and returns what it observed. The
// caller holds the lifecycle lock. secrets holds one value per custody
// reference; keepImage names the local images an application still needs.
func (r *OwnApplicationRuntime) Trial(ctx context.Context, b ownapplication.Bundle, secrets map[string]string, keepImage func(id string) bool) (services []TrialService, err error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil, trialRefusal(TrialUnavailable, "a trial enters the network of its containers to test their ports; run it as root on the Linux node")
	}
	ctx, expire := context.WithTimeoutCause(ctx, TrialLimit, trialRefusal(TrialTimeLimit, "the trial did not finish within %s; a very large image may need the real creation", TrialLimit))
	defer expire()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err = r.removeTrial(ctx, keepImage); err != nil {
		return nil, err
	}
	if err = trialMemoryAdmitted(b.Application); err != nil {
		return nil, err
	}
	trial := &ownTrial{project: r.trialProject(), secrets: secrets, security: r.trialPath("seccomp.json"), mounts: trialMounts(b), imported: map[string]trialImport{}}
	if trial.disks, err = r.trialDisks(ctx); err != nil {
		return nil, err
	}
	if err = trial.disks.admit(trialSpace{}); err != nil {
		return nil, err
	}
	defer func() {
		err = trialFailure(ctx, err)
		removal, cancel := context.WithTimeout(context.WithoutCancel(ctx), trialRemovalLimit)
		defer cancel()
		if left := r.removeTrial(removal, keepImage); left != nil {
			err = left
		}
	}()
	// From here on there is something to remove. The images that were there
	// before are written down first, so that also a later call knows them.
	if err = r.recordTrialImages(ctx); err != nil {
		return nil, err
	}
	allocations, err := r.confineTrial(ctx, trial, func(unanswered error) {
		stop(trialRefusal(TrialIsolationUnverified, "the trial ended, because it could not control one of its containers: %v", unanswered))
	})
	if err != nil {
		return nil, err
	}
	defer allocations.Close()
	go trial.disks.watch(ctx, func(full error) {
		allocations.Kill()
		stop(full)
	})
	r.imports, r.ops.trial = r.trialPath(), trial
	defer func() { r.imports, r.ops.trial = "", nil }()
	if b, err = r.AdmitImage(ctx, b); err != nil {
		return nil, err
	}
	project, err := r.prepareTrial(b)
	if err != nil {
		return nil, err
	}
	// The engine creates containers and fills their volumes even when nobody
	// waits any more. Wait, so that the removal finds them.
	creation, created := context.WithTimeout(context.WithoutCancel(ctx), trialRemovalLimit)
	_, err = r.ops.runner.Run(creation, standaloneComposeArgs(project, "create"), project.directory)
	created()
	if err != nil {
		return nil, fmt.Errorf("create the trial containers: %w", err)
	}
	if err = r.verifyTrialIsolation(ctx, project); err != nil {
		return nil, err
	}
	// A container that cannot start fails this call; the observation names it.
	start := append(standaloneComposeArgs(project, "ps")[:7:7], "start")
	_, startErr := r.ops.runner.Run(ctx, append(start, ownApplicationServiceNames(project.bundle)...), project.directory)
	// Never blame the application for a runtime that cannot apply the profile.
	if startErr != nil && strings.Contains(startErr.Error(), "seccomp") {
		return nil, trialNotIsolated("the container runtime cannot confine it: " + startErr.Error())
	}
	if services, err = r.observeTrial(ctx, project, secrets, startErr); err != nil {
		return nil, err
	}
	return services, nil
}

// trialFailure names why a started trial has no answer. A limit that ended it
// comes before the command that failed because of it.
func trialFailure(ctx context.Context, err error) error {
	var refused *TrialRefusal
	var image *ImageRefusal
	switch cause := context.Cause(ctx); {
	case err == nil:
		return nil
	case errors.As(cause, &refused):
		return cause
	case cause != nil:
		return trialRefusal(TrialInterrupted, "the trial was interrupted and removed")
	case errors.As(err, &refused) || errors.As(err, &image):
		return err
	}
	return &TrialRefusal{Code: TrialEngineFailed, Err: err}
}

// trialMounts are the volume paths of all services by the image they run.
func trialMounts(b ownapplication.Bundle) map[string][]string {
	mounts := map[string][]string{}
	if volume := b.Application.Volume; volume != nil {
		mounts[b.ResolvedImage] = []string{volume.MountPath}
	}
	for _, service := range b.Application.Services {
		image := b.ResolvedImages[service.Name]
		for _, volume := range service.VolumeList() {
			mounts[image] = append(mounts[image], volume.MountPath)
		}
	}
	return mounts
}

// confineTrial installs the seccomp profile of the trial and answers the calls
// it hands over.
func (r *OwnApplicationRuntime) confineTrial(ctx context.Context, t *ownTrial, refuse func(error)) (*trialAllocations, error) {
	options, err := trialDocker(ctx, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil {
		return nil, err
	}
	if !strings.Contains(options, "name=seccomp") {
		return nil, trialNotIsolated("the Docker engine has no seccomp, without which a container can take the whole disk at once")
	}
	// Outside the workspace, whose path may be too long for a socket.
	socket := filepath.Join("/run", t.project+".sock")
	profile, err := trialSeccompProfile(socket)
	if err != nil {
		return nil, err
	}
	t.confined = []string{"no-new-privileges:true", "seccomp=" + string(profile)}
	if err = writeOwnerFileAtomic(t.security, profile); err != nil {
		return nil, err
	}
	return answerTrialAllocations(socket, refuse)
}

func (r *OwnApplicationRuntime) prepareTrial(b ownapplication.Bundle) (standaloneComposeProject, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return standaloneComposeProject{}, err
	}
	descriptor, err := architecturev2renderer.OwnApplicationDescriptor(raw)
	if err != nil {
		return standaloneComposeProject{}, err
	}
	// Published ports belong to an adopted application and need its firewall.
	descriptor.OwnApplicationPorts, descriptor.OwnApplicationFirewalled = nil, false
	compose, environment, files, err := r.ops.render(descriptor)
	if err != nil {
		return standaloneComposeProject{}, err
	}
	project := standaloneComposeProject{name: r.trialProject(), directory: r.trialPath("project"), compose: compose, environment: environment, configFiles: files, bundle: descriptor}
	return project, r.ops.persist(project)
}

// ClearTrial removes what a killed trial of this workspace left behind. Its
// directory marks one.
func (r *OwnApplicationRuntime) ClearTrial(ctx context.Context, keepImage func(id string) bool) error {
	if _, err := os.Lstat(r.trialPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return r.removeTrial(ctx, keepImage)
}

// removeTrial removes everything a trial of this workspace created and proves
// that nothing of it is left.
func (r *OwnApplicationRuntime) removeTrial(ctx context.Context, keepImage func(id string) bool) error {
	incomplete := func(what string, err error) error {
		return trialRefusal(TrialRemovalIncomplete, "a trial could not remove its %s; call the trial again to finish it: %v", what, err)
	}
	project := r.trialProject()
	for _, kind := range []struct {
		name         string
		list, remove []string
	}{
		{"containers", []string{"ps", "--all", "--no-trunc", "--quiet", "--filter", "name=^/?" + project + "-"}, []string{"rm", "--force", "--volumes"}},
		{"volumes", []string{"volume", "ls", "--quiet", "--filter", "name=^" + project + "_"}, []string{"volume", "rm", "--force"}},
		{"network", []string{"network", "ls", "--no-trunc", "--quiet", "--filter", "name=^" + project + "_"}, []string{"network", "rm"}},
	} {
		found, err := trialDocker(ctx, kind.list...)
		if err == nil && len(strings.Fields(found)) != 0 {
			_, removeErr := trialDocker(ctx, append(kind.remove, strings.Fields(found)...)...)
			if found, err = trialDocker(ctx, kind.list...); err == nil && len(strings.Fields(found)) != 0 {
				err = errors.Join(errors.New("still present"), removeErr)
			}
		}
		if err != nil {
			return incomplete(kind.name, err)
		}
	}
	if err := r.clearTrialImages(ctx, keepImage); err != nil {
		return incomplete("images", err)
	}
	// The recipe with the trial's passwords goes last: while the directory
	// exists, the next mutation looks for leftovers.
	if err := os.RemoveAll(r.trialPath()); err != nil {
		return incomplete("files", err)
	}
	return nil
}

// ownImportedImages maps the import tags of the local engine to image IDs.
func ownImportedImages(ctx context.Context) (map[string]string, error) {
	listed, err := trialDocker(ctx, "image", "ls", "--no-trunc", "--format", "{{.Tag}} {{.ID}}", ownImportRepository)
	images := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(listed), "\n") {
		if tag, id, ok := strings.Cut(line, " "); ok {
			images[tag] = id
		}
	}
	return images, err
}

func (r *OwnApplicationRuntime) recordTrialImages(ctx context.Context) error {
	images, err := ownImportedImages(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(images)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(r.trialPath(), 0o700); err != nil {
		return err
	}
	return writeOwnerFileAtomic(r.trialPath("images.json"), raw)
}

// clearTrialImages removes the images the trial imported. One that was there
// before, that an application's custody names or that a container uses stays.
func (r *OwnApplicationRuntime) clearTrialImages(ctx context.Context, keepImage func(id string) bool) error {
	before := map[string]string{}
	raw, err := os.ReadFile(r.trialPath("images.json"))
	if err != nil || json.Unmarshal(raw, &before) != nil {
		// Killed before anything was imported.
		return nil
	}
	images, err := ownImportedImages(ctx)
	if err != nil {
		return err
	}
	for tag, id := range images {
		if _, present := before[tag]; present || keepImage(id) {
			continue
		}
		used, err := trialDocker(ctx, "ps", "--all", "--quiet", "--filter", "ancestor="+id)
		if err != nil {
			return err
		}
		if strings.TrimSpace(used) != "" {
			continue
		}
		if _, err = trialDocker(ctx, "image", "rm", ownImportRepository+":"+tag); err != nil {
			return err
		}
	}
	return nil
}

// trialDocker runs one local engine command with a bounded answer.
func trialDocker(ctx context.Context, args ...string) (string, error) {
	command := ownDocker(ctx, args...)
	output := &standaloneComposeBoundedBuffer{remaining: 4 << 20}
	diagnostic := &standaloneComposeTailBuffer{limit: 1 << 10}
	// The bare writers hide ReadFrom of the embedded buffers, which knows no bound.
	command.Stdout, command.Stderr = struct{ io.Writer }{output}, struct{ io.Writer }{diagnostic}
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(diagnostic.String()))
	}
	if output.exceeded {
		return "", fmt.Errorf("docker %s: the answer is too large", args[0])
	}
	return output.String(), nil
}

// trialMemoryAdmitted refuses a trial whose limits would take the memory the
// running applications need.
func trialMemoryAdmitted(a ownapplication.Application) error {
	needed := uint64(trialFreeMemory)
	if a.IsProject() {
		for _, service := range a.Services {
			needed += uint64(service.Limits().MemoryMiB) << 20 // #nosec G115 -- admitted limits are positive
		}
	} else {
		needed += uint64(a.Limits().MemoryMiB) << 20 // #nosec G115 -- admitted limits are positive
	}
	if available, ok := hostpreflight.AvailableMemory(); !ok || available < needed {
		return trialRefusal(TrialMemoryInsufficient, "a trial of this document needs %d MiB of free memory, the server has %d MiB", needed>>20, available>>20)
	}
	return nil
}

// trialContainer is what a trial reads of one container.
type trialContainer struct {
	ID     string `json:"Id"`
	Config struct{ Labels map[string]string }
	State  struct {
		Status, Error string
		ExitCode, Pid int
		OOMKilled     bool
		Health        *struct{ Status string }
	}
	HostConfig struct {
		Privileged, PublishAllPorts                bool
		CapAdd, CapDrop, SecurityOpt, VolumesFrom  []string
		NetworkMode, PidMode, IpcMode, UTSMode     string
		UsernsMode                                 string
		PortBindings                               map[string]json.RawMessage
		RestartPolicy                              struct{ Name string }
		Devices, DeviceRequests, DeviceCgroupRules []json.RawMessage
		Memory, MemorySwap, NanoCpus, PidsLimit    int64
	}
	Mounts          []trialMount
	NetworkSettings struct {
		Networks map[string]struct{ IPAddress string }
	}
}

type trialMount struct {
	Type, Name, Source, Destination string
	RW                              bool
}

// trialContainers reads every container of the trial, by service name.
func (r *OwnApplicationRuntime) trialContainers(ctx context.Context, p standaloneComposeProject) (map[string]trialContainer, error) {
	listed, err := trialDocker(ctx, "ps", "--all", "--no-trunc", "--quiet", "--filter", "name=^/?"+p.name+"-")
	if err != nil {
		return nil, err
	}
	raw, err := trialDocker(ctx, append([]string{"container", "inspect"}, strings.Fields(listed)...)...)
	if err != nil {
		return nil, err
	}
	var observed []trialContainer
	if err = json.Unmarshal([]byte(raw), &observed); err != nil {
		return nil, errors.New("the trial containers cannot be read")
	}
	containers := map[string]trialContainer{}
	for _, container := range observed {
		containers[container.Config.Labels["com.docker.compose.service"]] = container
	}
	for _, component := range p.bundle.Components {
		if _, ok := containers[component.ID]; !ok || len(containers) != len(p.bundle.Components) || len(observed) != len(containers) {
			return nil, errors.New("the trial containers differ from the services of the document")
		}
	}
	return containers, nil
}

func trialNotIsolated(what string) error {
	return trialRefusal(TrialIsolationUnverified, "the trial was not started: %s", what)
}

// verifyTrialIsolation reads the created, not yet started containers and their
// network back. Whatever the engine made of the recipe, nothing starts that
// could reach more than the other services of the same trial.
func (r *OwnApplicationRuntime) verifyTrialIsolation(ctx context.Context, p standaloneComposeProject) error {
	if err := verifyTrialNetwork(ctx, p.name+"_private"); err != nil {
		return err
	}
	containers, err := r.trialContainers(ctx, p)
	if err != nil {
		return err
	}
	for service, container := range containers {
		if unsafe := container.unsafe(p, r.ops.trial.confined); unsafe != "" {
			return trialNotIsolated("service " + service + " " + unsafe)
		}
	}
	return nil
}

// verifyTrialNetwork proves that the network is a bridge which the host has no
// address on.
func verifyTrialNetwork(ctx context.Context, name string) error {
	raw, err := trialDocker(ctx, "network", "inspect", name)
	if err != nil {
		return err
	}
	var networks []struct {
		ID         string `json:"Id"`
		Driver     string
		Internal   bool
		EnableIPv6 bool
		Options    map[string]string
	}
	if json.Unmarshal([]byte(raw), &networks) != nil || len(networks) != 1 || len(networks[0].ID) < 12 {
		return trialNotIsolated("its network cannot be read")
	}
	network := networks[0]
	if network.Driver != "bridge" || !network.Internal || network.EnableIPv6 || network.Options[trialGatewayMode] != "isolated" {
		return trialNotIsolated("its network is not an isolated internal bridge")
	}
	bridge, err := net.InterfaceByName("br-" + network.ID[:12])
	if err != nil {
		return trialNotIsolated("its bridge is not in the network of this host")
	}
	addresses, err := bridge.Addrs()
	if err != nil {
		return trialNotIsolated("the addresses of its bridge cannot be read")
	}
	for _, address := range addresses {
		if ip, _, err := net.ParseCIDR(address.String()); err != nil || ip.To4() != nil || !ip.IsLinkLocalUnicast() {
			return trialNotIsolated("the host has an address on its bridge; the Docker engine does not support isolated networks")
		}
	}
	return nil
}

// unsafe names what a created container has beyond an own application, or
// nothing.
func (c trialContainer) unsafe(p standaloneComposeProject, confined []string) string {
	host, network := c.HostConfig, p.name+"_private"
	allowed := architecturev2renderer.OwnApplicationCapabilities
	switch {
	case host.Privileged || !slices.Equal(host.CapDrop, []string{"ALL"}) || !slices.Equal(host.SecurityOpt, confined),
		slices.ContainsFunc(host.CapAdd, func(added string) bool { return !slices.Contains(allowed, strings.TrimPrefix(added, "CAP_")) }):
		return "has more rights than an own application"
	case len(host.Devices)+len(host.DeviceRequests)+len(host.DeviceCgroupRules)+len(host.VolumesFrom) != 0,
		host.PidMode != "" || host.UTSMode != "" || host.UsernsMode != "" || host.IpcMode == "host":
		return "shares something with the host"
	case host.Memory <= 0 || host.MemorySwap != host.Memory || host.NanoCpus <= 0 || host.PidsLimit != architecturev2renderer.OwnApplicationPidsLimit:
		return "has no limits"
	case host.RestartPolicy.Name != "no":
		return "would outlast the trial"
	case host.PublishAllPorts || len(host.PortBindings) != 0 || host.NetworkMode != network:
		return "is reachable from outside the trial"
	}
	return c.foreign(p, network)
}

// foreign names a network, router label or mount that is not the trial's own.
func (c trialContainer) foreign(p standaloneComposeProject, network string) string {
	for attached := range c.NetworkSettings.Networks {
		if attached != network {
			return "is attached to another network"
		}
	}
	for label := range c.Config.Labels {
		if strings.HasPrefix(label, "traefik.") {
			return "has a router label"
		}
	}
	for _, mount := range c.Mounts {
		volume := mount.Type == "volume" && strings.HasPrefix(mount.Name, p.name+"_")
		file := mount.Type == "bind" && !mount.RW && filepath.Dir(mount.Source) == filepath.Join(p.directory, "files")
		if !volume && !file {
			return "mounts something of the host at " + mount.Destination
		}
	}
	return ""
}

var trialControl = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|[\x00-\x08\x0b-\x1f\x7f]`)

// trialText makes text an untrusted container chose readable in a result.
func trialText(text string, redact func(string) string, limit int) string {
	text = redact(trialControl.ReplaceAllString(strings.ToValidUTF8(text, "?"), ""))
	if len(text) > limit {
		text = strings.ToValidUTF8(text[len(text)-limit:], "")
		if _, whole, cut := strings.Cut(text, "\n"); cut {
			text = whole
		}
	}
	return text
}

// trialLog returns the last lines both runs and restarts of a container wrote.
func trialLog(ctx context.Context, id string) (string, error) {
	command := ownDocker(ctx, "logs", "--tail", "60", id)
	tail := &standaloneComposeTailBuffer{limit: 64 << 10}
	command.Stdout = struct{ io.Writer }{tail}
	command.Stderr = command.Stdout
	if err := command.Run(); err != nil {
		return "", errors.New("the log of a trial container cannot be read")
	}
	raw := tail.Bytes()
	if len(raw) == tail.limit {
		// The first line may start inside a secret value.
		_, raw, _ = bytes.Cut(raw, []byte("\n"))
	}
	return string(raw), nil
}
