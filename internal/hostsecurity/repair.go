package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// StepStatus is what became of one control in a repair.
type StepStatus string

const (
	StepPlanned StepStatus = "planned"
	StepApplied StepStatus = "applied"
	StepNoop    StepStatus = "noop"
	StepBlocked StepStatus = "blocked"
	StepManual  StepStatus = "manual"
	StepFailed  StepStatus = "failed"
)

// Outcome summarizes a whole repair.
type Outcome string

const (
	OutcomeNothingToDo Outcome = "nothing_to_do"
	OutcomePlanned     Outcome = "planned"
	OutcomeApplied     Outcome = "applied"
	OutcomeManual      Outcome = "manual_required"
	OutcomeBlocked     Outcome = "blocked"
	OutcomeFailed      Outcome = "failed"
)

// RepairOptions select what to repair. Without Apply nothing is changed.
type RepairOptions struct {
	Options
	// BaselineApply is set only by the local Home installer's full baseline.
	// Its explicit list of enforced controls is not a targeted repair.
	BaselineApply bool
	// Controls restricts the repair to the named controls. Empty repairs every
	// drifted control that can be restored automatically.
	Controls []string
	// Apply carries the plan out. It is the only switch that changes the host.
	Apply bool
}

// ControlSnapshot is one control's state at a moment.
type ControlSnapshot struct {
	State    State  `json:"state"`
	Observed string `json:"observed"`
}

// RepairStep reports one control: what would be, or was, done to it.
type RepairStep struct {
	Control string     `json:"control"`
	Status  StepStatus `json:"status"`
	Summary string     `json:"summary,omitempty"`
	Changes []string   `json:"changes,omitempty"`
	Reason  string     `json:"reason,omitempty"`
	// ReasonCode is a stable code for a refusal, for example no_authorized_key.
	ReasonCode string           `json:"reason_code,omitempty"`
	Before     *ControlSnapshot `json:"before,omitempty"`
	After      *ControlSnapshot `json:"after,omitempty"`
}

// RepairReport is the stackkit.host-security-repair/v1 document.
type RepairReport struct {
	SchemaVersion string          `json:"schema_version"`
	Outcome       Outcome         `json:"outcome"`
	Applied       bool            `json:"applied"`
	StartedAt     time.Time       `json:"started_at"`
	FinishedAt    time.Time       `json:"finished_at"`
	Management    ManagementPath  `json:"management_path"`
	Steps         []RepairStep    `json:"steps"`
	Before        Evidence        `json:"before"`
	After         *Evidence       `json:"after,omitempty"`
	Firewall      *FirewallPolicy `json:"firewall_policy,omitempty"`
	// Notices are sentences for the owner about who reaches SSH now.
	Notices []string `json:"notices,omitempty"`
}

// blockedError marks a refusal made before the change that would have been
// unsafe, or after its way back is proven. Nothing of the step is left.
type blockedError struct {
	reason string
	code   string
}

func (e *blockedError) Error() string { return e.reason }

func blocked(format string, args ...any) error {
	return &blockedError{reason: fmt.Sprintf(format, args...)}
}

// repairer carries one repair run.
type repairer struct {
	engine   Engine
	obs      *observation
	apply    bool
	options  RepairOptions
	before   Evidence
	path     ManagementPath
	changes  []string
	notices  []string
	firewall *FirewallPolicy
	// selected are the controls this repair was asked to restore.
	selected map[string]bool
}

func snapshot(evidence Evidence, id string) *ControlSnapshot {
	for _, control := range evidence.Controls {
		if control.ID == id {
			return &ControlSnapshot{State: control.State, Observed: control.Observed}
		}
	}
	return nil
}

func (r *repairer) control(id string) (Control, bool) {
	for _, control := range r.before.Controls {
		if control.ID == id {
			return control, true
		}
	}
	return Control{}, false
}

// write records a file change and performs it when applying.
func (r *repairer) write(path string, data []byte, mode os.FileMode) error {
	r.changes = append(r.changes, fmt.Sprintf("write %s (%04o)", path, mode))
	if !r.apply {
		return nil
	}
	return r.engine.Host.WriteFile(path, data, mode)
}

// exec records a mutating command and runs it when applying. In a plan it
// reports success, because the plan only describes the change.
func (r *repairer) exec(ctx context.Context, name string, args ...string) (Output, error) {
	r.changes = append(r.changes, "run "+name+" "+strings.Join(args, " "))
	if !r.apply {
		return Output{}, nil
	}
	output, err := r.engine.run(ctx, name, args...)
	if err == nil && output.ExitCode != 0 {
		return output, fmt.Errorf("%s %s failed: %s", name, strings.Join(args, " "), boundedText(output.Stderr+" "+output.Stdout))
	}
	return output, err
}

// Repair restores drifted controls. Without opts.Apply it only plans. It never
// changes a control it cannot observe, never changes one the owner approved an
// exception for, and never cuts the management path: a change that would is
// refused before it is made.
func (e Engine) Repair(ctx context.Context, opts RepairOptions) RepairReport {
	report := RepairReport{SchemaVersion: RepairSchemaVersion, Applied: opts.Apply, StartedAt: e.Host.Now().UTC()}
	e = e.inWorkspace(opts.WorkspaceRoot)
	before := e.Verify(ctx, opts.Options)
	report.Before = before
	if opts.SiteKind == "" {
		opts.SiteKind = SiteUnknown
		opts.Options.SiteKind = SiteUnknown
	}
	obs := &observation{engine: e, options: opts.Options}
	settings, _ := obs.sshdEffective(ctx)
	path := obs.detectManagementPath(ctx, settings)
	report.Management = path

	r := &repairer{engine: e, obs: obs, apply: opts.Apply, options: opts, before: before, path: path}
	report.Steps = r.run(ctx)
	report.Firewall, report.Notices = r.firewall, r.notices
	report.Outcome = outcomeOf(report.Steps)

	if opts.Apply {
		if state := opts.SSHAccess; state != nil && len(state.CleanupPending) > 0 && stepApplied(report.Steps, ControlSSHUserCA) {
			// The repair finished the pending revocation cleanup.
			cleaned := *state
			cleaned.CleanupPending = nil
			opts.Options.SSHAccess = &cleaned
		}
		after := e.Verify(ctx, opts.Options)
		report.After = &after
		for i := range report.Steps {
			step := &report.Steps[i]
			step.After = snapshot(after, step.Control)
			// A first Home firewall also establishes the previously unknown
			// SSH port comparison. Require both controls on readback.
			if step.Control == ControlFirewall && step.Status == StepApplied && r.needsInitialHomePolicy() {
				if !hasCompliantControl(after.Controls, ControlSSHPort) ||
					!slices.ContainsFunc(after.Controls, func(c Control) bool {
						return c.ID == ControlFirewall && c.State == StateCompliant && c.ReasonCode != reasonEquivalentFirewall
					}) {
					step.Status, step.Reason = StepFailed, "the initial Home firewall and ssh port policy could not both be verified"
				}
			}
			if step.Status == StepApplied && step.After != nil && step.After.State != StateCompliant && step.After.State != StateException {
				step.Status = StepFailed
				step.Reason = fmt.Sprintf("the change was made but the control is still %s: %s", step.After.State, step.After.Observed)
			}
		}
		report.Outcome = outcomeOf(report.Steps)
	}
	report.FinishedAt = e.Host.Now().UTC()
	return report
}

func stepApplied(steps []RepairStep, control string) bool {
	return slices.ContainsFunc(steps, func(step RepairStep) bool { return step.Control == control && step.Status == StepApplied })
}

func outcomeOf(steps []RepairStep) Outcome {
	var failed, blockedCount, done, planned, manual int
	for _, step := range steps {
		switch step.Status {
		case StepFailed:
			failed++
		case StepBlocked:
			blockedCount++
		case StepApplied:
			done++
		case StepPlanned:
			planned++
		case StepManual:
			manual++
		}
	}
	switch {
	case failed > 0:
		return OutcomeFailed
	case blockedCount > 0:
		return OutcomeBlocked
	case done > 0:
		return OutcomeApplied
	case planned > 0:
		return OutcomePlanned
	case manual > 0:
		return OutcomeManual
	}
	return OutcomeNothingToDo
}

// repairOrder is the order controls are restored in: packages and kernel
// settings first, the firewall before ssh so a failed ssh change leaves the
// path the firewall already admits.
var repairOrder = []string{
	ControlSysctl, ControlUnattended, ControlBruteForce, ControlFirewall, ControlSSHPort,
	ControlSSHPassword, ControlSSHRootLogin, ControlSSHUserCA, ControlSSHObserve, ControlSSHOperate, ControlSSHHostCertificate,
}

// A preinstalled default-deny firewall (for example UFW) protects the
// machine but cannot supply the Home policy used to verify SSH ports.
// The full Home installer can run locally even when Homelab started it.
// Its baseline request identifies the install, independent of the channel.
func (r *repairer) needsInitialHomePolicy() bool {
	if !r.options.BaselineApply || r.options.SiteKind != SiteHome ||
		(r.options.Mode != ModeStandard && r.options.Mode != ModeAdvanced) ||
		!slices.Contains(r.options.Controls, ControlFirewall) || !slices.Contains(r.options.Controls, ControlSSHPort) {
		return false
	}
	firewall, _ := r.control(ControlFirewall)
	port, _ := r.control(ControlSSHPort)
	return firewall.State == StateCompliant && firewall.ReasonCode == reasonEquivalentFirewall &&
		firewall.Remediation.Capability == RemediationAutomatic &&
		port.State == StateUnknown && port.ReasonCode == reasonMissingFirewallPolicy
}

//nolint:gocyclo // One linear selection over every control and the ways it can be unrepairable.
func (r *repairer) run(ctx context.Context) []RepairStep {
	named := map[string]bool{}
	for _, id := range r.options.Controls {
		named[id] = true
	}
	var steps []RepairStep
	for id := range named {
		if _, known := r.control(id); !known {
			steps = append(steps, RepairStep{Control: id, Status: StepBlocked, Reason: "names no control of this baseline"})
		}
	}
	repairable := map[string]bool{}
	firewall, _ := r.control(ControlFirewall)
	firewallPlanned := firewall.State == StateDrifted && firewall.Remediation.Capability == RemediationAutomatic &&
		(len(named) == 0 || named[ControlFirewall] || named[ControlSSHPort])
	initial := r.needsInitialHomePolicy()
	for _, control := range r.before.Controls {
		if len(named) > 0 && !named[control.ID] {
			continue
		}
		before := &ControlSnapshot{State: control.State, Observed: control.Observed}
		switch {
		case initial && control.ID == ControlFirewall:
			repairable[ControlFirewall] = true
		case control.ID == ControlSSHPort && control.State == StateUnknown && (firewallPlanned || initial):
			// Until a firewall policy is recorded the ssh port has nothing to
			// be compared with; the firewall repair records it.
			repairable[ControlFirewall] = true
			steps = append(steps, RepairStep{Control: control.ID, Status: StepNoop, Before: before,
				Summary: "established by the firewall repair, which records the ports it keeps open"})
		case control.State == StateDrifted && control.Remediation.Capability == RemediationAutomatic && slices.Contains(repairOrder, control.ID):
			repairable[control.ID] = true
		case control.State == StateDrifted:
			steps = append(steps, RepairStep{Control: control.ID, Status: StepManual, Before: before,
				Summary: control.Remediation.Action, Reason: "this control is not restored by host security repair"})
		case len(named) > 0 && control.State == StateUnknown:
			steps = append(steps, RepairStep{Control: control.ID, Status: StepBlocked, Before: before,
				Reason: "an unobserved control cannot be repaired: " + control.Reason})
		case len(named) > 0:
			steps = append(steps, RepairStep{Control: control.ID, Status: StepNoop, Before: before,
				Summary: "already " + string(control.State)})
		}
	}
	// ssh.port drifts only when the firewall does not admit sshd's port; the
	// firewall repair re-renders from the current ports, so it is that repair.
	if repairable[ControlSSHPort] {
		repairable[ControlFirewall] = true
		steps = append(steps, RepairStep{Control: ControlSSHPort, Status: StepNoop, Summary: "restored by the firewall repair",
			Before: snapshot(r.before, ControlSSHPort)})
		delete(repairable, ControlSSHPort)
	}
	sshSelected := repairable[ControlSSHPassword] || repairable[ControlSSHRootLogin]
	sshDone := false
	for _, id := range repairOrder {
		if !repairable[id] {
			continue
		}
		if id == ControlSSHPassword || id == ControlSSHRootLogin {
			// One drop-in carries both ssh controls, so it is written once.
			if sshDone || !sshSelected {
				continue
			}
			sshDone = true
		}
		steps = append(steps, r.step(ctx, id, repairable)...)
	}
	if !repairable[ControlFirewall] && (len(named) == 0 || named[ControlFirewall]) {
		// A compliant firewall keeps its unit file, so an apply is what moves
		// an earlier unit to the current boot order.
		if err := r.refreshFirewallUnit(ctx); err != nil {
			steps = append(steps, RepairStep{Control: ControlFirewall, Status: StepFailed, Before: snapshot(r.before, ControlFirewall),
				Reason: "the firewall unit could not be updated: " + err.Error()})
		}
	}
	return steps
}

func (r *repairer) step(ctx context.Context, id string, repairable map[string]bool) []RepairStep {
	r.changes = nil
	var err error
	ids := []string{id}
	switch id {
	case ControlSysctl:
		err = r.repairSysctl(ctx)
	case ControlUnattended:
		err = r.repairUnattended(ctx)
	case ControlBruteForce:
		err = r.repairBruteForce(ctx)
	case ControlFirewall:
		err = r.repairFirewall(ctx)
	case ControlSSHUserCA, ControlSSHObserve, ControlSSHOperate:
		err = r.repairSSHUserCA(ctx, id)
	case ControlSSHHostCertificate:
		err = r.repairSSHHostCertificate(ctx)
	default:
		ids = nil
		for _, candidate := range []string{ControlSSHPassword, ControlSSHRootLogin} {
			if repairable[candidate] {
				ids = append(ids, candidate)
			}
		}
		r.selected = repairable
		err = r.repairSSH(ctx)
	}
	steps := make([]RepairStep, 0, len(ids))
	for _, control := range ids {
		step := RepairStep{Control: control, Before: snapshot(r.before, control)}
		var block *blockedError
		switch {
		case errors.As(err, &block):
			step.Status, step.Reason, step.ReasonCode = StepBlocked, block.reason, block.code
		case err != nil:
			step.Status, step.Reason = StepFailed, err.Error()
			step.Changes = r.changes
		case r.apply:
			step.Status, step.Changes = StepApplied, r.changes
		default:
			step.Status, step.Changes = StepPlanned, r.changes
		}
		steps = append(steps, step)
	}
	return steps
}

// --- brute-force protection --------------------------------------------------

const fail2banDropIn = "/etc/fail2ban/jail.d/00-stackkits-sshd.conf"

func (r *repairer) repairBruteForce(ctx context.Context) error {
	if !r.path.SSHInstalled {
		return blocked("there is no sshd on this host, so there is no ssh login for fail2ban to protect")
	}
	systemd := r.systemdRunning()
	packages := []string{"fail2ban"}
	if _, apt := r.engine.toolPath("apt-get"); systemd && apt {
		// The systemd backend reads the journal through python3-systemd. Debian 12 lists it
		// only as a recommendation of fail2ban and packages are installed without
		// recommendations, so without naming it the sshd jail never loads there.
		packages = append(packages, "python3-systemd")
	}
	if err := r.ensurePackages(ctx, packages...); err != nil {
		return err
	}
	// The management path is never banned: its addresses are ignored by the jail.
	ignore := []string{"127.0.0.1/8", "::1"}
	for _, peer := range r.path.allPeers {
		ignore = append(ignore, peer.String())
	}
	ignore = append(ignore, r.path.ManagementSources...)
	backend := "auto"
	if systemd {
		backend = "systemd"
	}
	ports := r.path.SSHPorts
	if len(ports) == 0 {
		ports = []int{22}
	}
	content := strings.Join([]string{
		"# Managed by StackKits host security. Do not edit.",
		"[DEFAULT]",
		"ignoreip = " + strings.Join(dedupe(ignore), " "),
		"",
		"[sshd]",
		"enabled = true",
		"port = " + joinInts(ports),
		"backend = " + backend,
		"maxretry = 5",
		"findtime = 10m",
		"bantime = 1h", "",
	}, "\n")
	if err := r.write(fail2banDropIn, []byte(content), 0o644); err != nil {
		return err
	}
	if systemd {
		if _, err := r.exec(ctx, "systemctl", "enable", "--now", fail2banUnit); err != nil {
			return err
		}
		if _, err := r.exec(ctx, "systemctl", "restart", fail2banUnit); err != nil {
			return err
		}
	} else if _, err := r.exec(ctx, "fail2ban-client", "-x", "start"); err != nil {
		return err
	}
	if !r.apply {
		return nil
	}
	var last string
	for attempt := 0; attempt < 30; attempt++ {
		output, err := r.engine.run(ctx, "fail2ban-client", "status", "sshd")
		if err == nil && output.ExitCode == 0 {
			return nil
		}
		if err == nil {
			last = strings.TrimSpace(output.Stderr)
			if last == "" {
				last = strings.TrimSpace(output.Stdout)
			}
		} else {
			last = err.Error()
		}
		if err := r.engine.Host.Sleep(ctx, time.Second); err != nil {
			return err
		}
	}
	if last != "" {
		return fmt.Errorf("the fail2ban sshd jail did not become ready within 30s: %s", boundedText(last))
	}
	return errors.New("the fail2ban sshd jail did not become ready within 30s")
}

func dedupe(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
