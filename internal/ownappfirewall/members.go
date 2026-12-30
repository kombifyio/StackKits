package ownappfirewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Container is one admitted container of a firewalled project.
type Container struct {
	Service string
	ID      string
}

// The Docker restart policy of a firewalled container is "no": after a host
// reboot Docker would start it before the reviewed rules exist. The watcher
// therefore restarts a member of a project that failed, as Docker does for a
// project without outbound Internet, and only while the rules verify.
const (
	memberRestartFirst = 3 * time.Second
	memberRestartMax   = time.Minute
	memberStable       = time.Minute
	memberStartTimeout = 20 * time.Second
	memberResumeWait   = 45 * time.Second
)

// memberControl is what the kit tells a live watcher about single members.
// Held members were stopped on purpose, for a backup or a restore, and are not
// restarted; Start asks for one start of a member whatever its exit code.
type memberControl struct {
	Held  []string `json:"held,omitempty"`
	Start []string `json:"start,omitempty"`
}

func controlPath(network string) string { return filepath.Join(watchRoot, Table(network)+".members") }

// withMemberControl runs change under the exclusive lock the watcher also
// takes around every start, so a member held here is never started afterwards.
func withMemberControl(network string, change func(*memberControl) error) error {
	if err := os.MkdirAll(watchRoot, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(controlPath(network)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = lockFile(lock); err != nil {
		return err
	}
	control, err := readMemberControl(network)
	if err != nil {
		return err
	}
	before, _ := json.Marshal(control)
	if err = change(&control); err != nil {
		return err
	}
	after, err := json.Marshal(control)
	if err != nil || string(after) == string(before) {
		return err
	}
	return writeAtomic(watchRoot, controlPath(network), after, 0o600)
}

func readMemberControl(network string) (memberControl, error) {
	raw, err := os.ReadFile(controlPath(network))
	if errors.Is(err, os.ErrNotExist) {
		return memberControl{}, nil
	}
	var control memberControl
	if err != nil || json.Unmarshal(raw, &control) != nil {
		return memberControl{}, errors.New("own firewall: member control of the project unavailable")
	}
	return control, nil
}

func removeMemberControl(network string) error {
	return errors.Join(removeFile(controlPath(network)), removeFile(controlPath(network)+".lock"))
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func without(ids []string, id string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(other string) bool { return other == id })
}

// Hold keeps the watcher from restarting one member of a project before the
// kit stops it. It does nothing for a one-container application, whose
// container the watcher never restarts.
func Hold(network, id string) error {
	g, err := projectSnapshot(network)
	if g == nil || err != nil {
		return err
	}
	if !g.watches(id) {
		return errors.New("own firewall: container is not part of the reviewed project")
	}
	return withMemberControl(network, func(control *memberControl) error {
		control.Start = without(control.Start, id)
		control.Held = append(without(control.Held, id), id)
		return nil
	})
}

// HoldProject and ReleaseProject are Hold for every member, around a restore
// that stops and starts the whole Compose project itself.
func HoldProject(network string) error {
	g, err := projectSnapshot(network)
	if g == nil || err != nil {
		return err
	}
	return withMemberControl(network, func(control *memberControl) error {
		control.Start, control.Held = nil, nil
		for _, container := range g.containers {
			control.Held = append(control.Held, container.ID)
		}
		return nil
	})
}

func ReleaseProject(network string) error {
	g, err := projectSnapshot(network)
	if g == nil || err != nil {
		return err
	}
	return withMemberControl(network, func(control *memberControl) error {
		control.Start, control.Held = nil, nil
		return nil
	})
}

// projectSnapshot is the live watcher snapshot of a project, or nil when the
// network has none or belongs to a one-container application.
func projectSnapshot(network string) (*Guard, error) {
	g, err := loadWatcher(watchPath(network))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(g.containers) == 0 {
		return nil, nil
	}
	return g, nil
}

// watches reports whether id is a container of this guard.
func (g *Guard) watches(id string) bool {
	if len(g.containers) == 0 {
		return id != "" && g.container == id
	}
	return slices.ContainsFunc(g.containers, func(container Container) bool { return container.ID == id })
}

func (g *Guard) containerIDs() []string {
	if len(g.containers) == 0 {
		return []string{g.container}
	}
	ids := make([]string, 0, len(g.containers))
	for _, container := range g.containers {
		ids = append(ids, container.ID)
	}
	return ids
}

// admitContainers requires exactly the members the policy names, each with its
// own container.
func (g *Guard) admitContainers() error {
	if len(g.Policy.Members) == 0 {
		if len(g.containers) != 0 || !containerID.MatchString(g.container) {
			return errors.New("own firewall: exact application container required")
		}
		return nil
	}
	seen := map[string]bool{}
	services := []string{}
	for _, container := range g.containers {
		if !containerID.MatchString(container.ID) || seen[container.ID] {
			return errors.New("own firewall: exact project containers required")
		}
		seen[container.ID] = true
		services = append(services, container.Service)
	}
	slices.Sort(services)
	if g.container != "" || !slices.Equal(services, g.Policy.Members) {
		return errors.New("own firewall: project containers differ from the reviewed members")
	}
	return nil
}

type memberState struct {
	Running   bool
	Status    string
	ExitCode  int
	OOMKilled bool
}

// failed reports a member that ended by itself. A clean end and the exit codes
// of a stop signal are left alone: somebody stopped it, or it was done.
func (s memberState) failed() bool {
	if s.Running || s.Status != "exited" {
		return false
	}
	return s.OOMKilled || RestartsExit(s.ExitCode)
}

// RestartsExit reports an exit code the watcher answers with a restart.
func RestartsExit(code int) bool { return !slices.Contains([]int{0, 130, 137, 143}, code) }

// verifyMembers is verifyContainer for a project: every member is attached to
// the project network alone, with the address its rules name.
//
// The member Docker is starting right now is left out: Docker answers an
// inspection only after the start, which may take longer than one check, and it
// cannot attach that container elsewhere before. The check after the start
// covers it again.
func (g *Guard) verifyMembers(ctx context.Context) error {
	g.inspecting.Lock()
	defer g.inspecting.Unlock()
	containers := slices.DeleteFunc(slices.Clone(g.containers), func(container Container) bool { return container.ID == g.starting })
	if len(containers) == 0 {
		return nil
	}
	arguments := []string{"--host", localDocker, "inspect"}
	for _, container := range containers {
		arguments = append(arguments, container.ID)
	}
	raw, err := g.run(ctx, "docker", arguments, nil)
	if err != nil {
		return err
	}
	var entries []struct {
		ID              string `json:"Id"`
		State           memberState
		NetworkSettings struct {
			Networks map[string]struct{ MacAddress string }
		}
	}
	if json.Unmarshal(raw, &entries) != nil || len(entries) != len(containers) {
		return errors.New("own firewall: project container observation unavailable")
	}
	states := maps.Clone(g.states)
	if states == nil {
		states = map[string]memberState{}
	}
	for index, entry := range entries {
		container := containers[index]
		endpoint, ok := entry.NetworkSettings.Networks[g.Policy.Network]
		if entry.ID != container.ID || !ok || len(entry.NetworkSettings.Networks) != 1 {
			return errors.New("own firewall: service " + container.Service + " is attached to a second or missing network")
		}
		if (entry.State.Running || endpoint.MacAddress != "") && !strings.EqualFold(endpoint.MacAddress, MemberMAC(g.Policy.Network, container.Service)) {
			return errors.New("own firewall: service " + container.Service + " network or MAC differs")
		}
		states[container.ID] = entry.State
	}
	g.states = states
	return nil
}

// startContainers performs the unit's own start: the one container of an
// application, or every member of a project that is not held, in the reviewed
// order.
func (g *Guard) startContainers(ctx context.Context) error {
	if len(g.containers) == 0 {
		_, err := docker(ctx, "start", g.container)
		return err
	}
	for _, container := range g.containers {
		if err := g.startMember(ctx, container.ID); err != nil {
			return fmt.Errorf("start service %s: %w", container.Service, err)
		}
	}
	return nil
}

// setStarting names the member being started. It waits for a check already
// under way, so that check never meets the start.
func (g *Guard) setStarting(id string) {
	g.inspecting.Lock()
	defer g.inspecting.Unlock()
	g.starting = id
}

func (g *Guard) startMember(ctx context.Context, id string) error {
	return withMemberControl(g.Policy.Network, func(control *memberControl) error {
		if slices.Contains(control.Held, id) {
			return nil
		}
		ctx, done := context.WithTimeout(ctx, memberStartTimeout)
		defer done()
		g.setStarting(id)
		defer g.setStarting("")
		if _, err := docker(ctx, "start", id); err != nil {
			return err
		}
		control.Start = without(control.Start, id)
		return nil
	})
}

// memberSupervisor restarts failed members with a growing pause and carries
// out requested starts. Rules are verified by the caller right before.
type memberSupervisor struct {
	failures map[string]int
	next     map[string]time.Time
	running  map[string]time.Time
}

// due lists the members to start now, in the reviewed order.
func (m *memberSupervisor) due(containers []Container, states map[string]memberState, control memberControl, now time.Time) []string {
	if m.failures == nil {
		m.failures, m.next, m.running = map[string]int{}, map[string]time.Time{}, map[string]time.Time{}
	}
	ids := []string{}
	for _, container := range containers {
		id, state := container.ID, states[container.ID]
		if state.Running {
			if m.running[id].IsZero() {
				m.running[id] = now
			}
			if now.Sub(m.running[id]) >= memberStable {
				delete(m.failures, id)
			}
			delete(m.next, id)
			continue
		}
		delete(m.running, id)
		if slices.Contains(control.Held, id) {
			continue
		}
		if slices.Contains(control.Start, id) {
			ids = append(ids, id)
			continue
		}
		if !state.failed() {
			continue
		}
		if m.next[id].IsZero() {
			pause := memberRestartFirst << min(m.failures[id], 5)
			m.next[id] = now.Add(min(pause, memberRestartMax))
			m.failures[id]++
			continue
		}
		if !now.Before(m.next[id]) {
			delete(m.next, id)
			ids = append(ids, id)
		}
	}
	return ids
}

// dueMembers lists the members to start after a check that just succeeded.
func (g *Guard) dueMembers(m *memberSupervisor, now time.Time) ([]string, error) {
	if len(g.containers) == 0 {
		return nil, nil
	}
	control, err := readMemberControl(g.Policy.Network)
	if err != nil {
		return nil, err
	}
	return m.due(g.containers, g.states, control, now), nil
}

// startMembers starts what is due. A failed start is retried like a failed
// member; it never ends the watcher.
func (g *Guard) startMembers(ctx context.Context, ids []string) {
	for _, id := range ids {
		if err := g.startMember(ctx, id); err != nil {
			fmt.Fprintln(os.Stderr, "own firewall: restart of a project service failed; retrying")
		}
	}
}

// memberRequested reports an outstanding start request, so the watcher answers
// it before its next regular check.
func (g *Guard) memberRequested() bool {
	if len(g.containers) == 0 {
		return false
	}
	control, err := readMemberControl(g.Policy.Network)
	return err != nil || len(control.Start) != 0
}

// resumeMember starts one held member of a project again after a backup. The
// watcher stays the only starter: a live one gets a request, a dead one is
// started again on the exact reviewed snapshot, with the other held members
// still held.
func (g *Guard) resumeMember(ctx context.Context, id string) error {
	network := g.Policy.Network
	err := withMemberControl(network, func(control *memberControl) error {
		control.Held = without(control.Held, id)
		control.Start = append(without(control.Start, id), id)
		return nil
	})
	if err != nil {
		return err
	}
	if err = g.VerifyWatcher(ctx); err != nil {
		if err = g.Verify(ctx); err != nil {
			return err
		}
		if err = g.ObserveEgress(ctx, g.workspace); err != nil {
			return err
		}
		if err = g.start(ctx, false); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(memberResumeWait)
	for {
		if err = g.verifyMembers(ctx); err != nil {
			return err
		}
		if g.states[id].Running {
			return g.VerifyWatcher(ctx)
		}
		if time.Now().After(deadline) {
			return errors.New("own firewall: the watcher did not start the service again")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
