package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/dataprofilev1"

	"github.com/kombifyio/stackkits/internal/hostpackages"
)

// --- package installation ----------------------------------------------------

func (r *repairer) ensurePackages(ctx context.Context, packages ...string) error {
	var missing []string
	for _, name := range packages {
		if !r.packageInstalled(ctx, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	profile, profileErr := dataprofile.FromBootEnv()
	if profileErr != nil {
		return profileErr
	}
	if profile.Loc == dataprofile.LocalityLocal {
		return blocked("Full Local offline prerequisite missing: %s; no package download was started", strings.Join(missing, ", "))
	}
	if _, apt := r.engine.toolPath("apt-get"); !apt {
		return blocked("%s is missing and this host has no apt to install it; install it with the host's package manager", strings.Join(missing, ", "))
	}
	run := func(ctx context.Context, name string, args ...string) (string, error) {
		output, err := r.engine.run(ctx, name, args...)
		if err == nil && output.ExitCode != 0 {
			err = fmt.Errorf("%s ended with %d: %s", name, output.ExitCode, boundedText(output.Stderr))
		}
		return output.Stdout + output.Stderr, err
	}
	r.changes = append(r.changes, "install "+strings.Join(missing, ", "))
	if !r.apply {
		return nil
	}
	// Homelab ends the command that waits here after five minutes, before it
	// could record what it changed. The installation itself goes on.
	ctx, cancel := context.WithTimeout(ctx, 210*time.Second)
	defer cancel()
	if err := hostpackages.Install(ctx, run, "host-security", missing...); err != nil {
		return fmt.Errorf("install %s: %w", strings.Join(missing, ", "), err)
	}
	return nil
}

func (r *repairer) packageInstalled(ctx context.Context, name string) bool {
	output, err := r.engine.run(ctx, "dpkg-query", "-W", "-f=${Status}", name)
	if err == nil {
		return strings.Contains(output.Stdout, "ok installed")
	}
	// Without dpkg, fall back to the command the package provides.
	command := map[string]string{"nftables": "nft", "fail2ban": "fail2ban-client", "unattended-upgrades": "unattended-upgrade"}[name]
	_, found := r.engine.toolPath(command)
	return found
}

func (r *repairer) systemdRunning() bool {
	_, err := r.engine.Host.Stat("/run/systemd/system")
	return err == nil
}

// --- kernel parameters -------------------------------------------------------

const sysctlDropIn = "/etc/sysctl.d/99-stackkit-foundation-hardening.conf"

func (r *repairer) repairSysctl(ctx context.Context) error {
	var lines []string
	for _, key := range managedSysctls {
		lines = append(lines, fmt.Sprintf("%s=%d", key.Key, key.Minimum))
	}
	if err := r.write(sysctlDropIn, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	_, err := r.exec(ctx, "sysctl", "-p", sysctlDropIn)
	return err
}

// --- automatic updates -------------------------------------------------------

const unattendedDropIn = "/etc/apt/apt.conf.d/99-stackkits-host-security"

func (r *repairer) repairUnattended(ctx context.Context) error {
	profile, err := dataprofile.FromBootEnv()
	if err != nil {
		return err
	}
	if profile.Loc == dataprofile.LocalityLocal {
		return blocked("Full Local does not enable host update downloads; existing operator-owned timers were left unchanged")
	}
	if _, apt := r.engine.toolPath("apt-get"); !apt {
		return blocked("automatic security updates are restored on apt hosts only; this host has no apt")
	}
	if err := r.ensurePackages(ctx, unattendedPackageName); err != nil {
		return err
	}
	content := strings.Join([]string{
		"// Managed by StackKits host security. Do not edit.",
		`APT::Periodic::Update-Package-Lists "1";`,
		`APT::Periodic::Unattended-Upgrade "1";`,
		`APT::Periodic::AutocleanInterval "7";`,
		`Unattended-Upgrade::Automatic-Reboot "false";`, "",
	}, "\n")
	if err := r.write(unattendedDropIn, []byte(content), 0o644); err != nil {
		return err
	}
	if r.systemdRunning() {
		_, err := r.exec(ctx, "systemctl", "enable", "--now", "apt-daily.timer", unattendedTimerUnit)
		return err
	}
	return nil
}

// --- ssh ---------------------------------------------------------------------

const sshdDropIn = "/etc/ssh/sshd_config.d/00-stackkits-host-security.conf"

// repairSSH writes the managed sshd drop-in. Both ssh controls take a password
// login away, so nothing is written until the owner's own key login is proven,
// and the previous configuration returns when sshd would no longer accept it.
//
//nolint:gocyclo // One linear sequence of guarded writes, each with its own rollback.
func (r *repairer) repairSSH(ctx context.Context) error {
	settings, failure := r.obs.sshdEffective(ctx)
	if settings == nil {
		return blocked("the effective sshd configuration is not readable: %s", failure)
	}
	if r.options.SiteKind == SiteCloud {
		// The reload below must not move SSH away from the ports the firewall admits.
		if _, _, settled, err := r.obs.cloudSSHRules(ctx); err != nil && !errors.Is(err, ErrNoSSHSeen) {
			return blocked("the addresses and ports ssh listens on could not be read: %s", err)
		} else if err == nil && !settled {
			return blocked("ssh listens on other addresses or ports than sshd is set up for; reloading it could close the port you sign in on")
		}
		return r.repairCloudSignIn(ctx)
	}
	password, _ := r.control(ControlSSHPassword)
	root, _ := r.control(ControlSSHRootLogin)
	lines := []string{"# Managed by StackKits host security. Do not edit."}
	login, problem := r.obs.provenLogin(ctx)
	if problem != "" {
		return &blockedError{code: ReasonNoAuthorizedKey, reason: loginRefusal(problem)}
	}
	if password.State != StateException && (password.State != StateDrifted || r.selected[ControlSSHPassword]) {
		lines = append(lines,
			"PasswordAuthentication no", "KbdInteractiveAuthentication no", "ChallengeResponseAuthentication no",
			"PermitEmptyPasswords no", "PubkeyAuthentication yes")
	}
	if root.State == StateDrifted && r.selected[ControlSSHRootLogin] {
		lines = append(lines, "PermitRootLogin prohibit-password")
	} else if kept := r.previousRootLoginLine(); kept != "" && root.State != StateException {
		lines = append(lines, kept)
	}
	content := strings.Join(lines, "\n") + "\n"

	previous, hadPrevious := r.readPrevious(sshdDropIn)
	if !r.apply {
		return r.write(sshdDropIn, []byte(content), 0o600)
	}
	restore := func() {
		if hadPrevious {
			_ = r.engine.Host.WriteFile(sshdDropIn, previous, 0o600)
		} else {
			_ = r.engine.Host.Remove(sshdDropIn)
		}
	}
	if err := r.write(sshdDropIn, []byte(content), 0o600); err != nil {
		return err
	}
	if output, err := r.engine.run(ctx, sshdBinary, "-t"); err != nil || output.ExitCode != 0 {
		restore()
		return fmt.Errorf("sshd rejected the new configuration and the previous one was restored: %s", boundedText(output.Stderr))
	}
	if _, err := r.exec(ctx, "systemctl", "reload", "ssh"); err != nil {
		// Ubuntu socket-activates ssh: an inactive ssh.service cannot be
		// reloaded, and every new connection reads the drop-in anyway.
		if active, _ := r.engine.run(ctx, "systemctl", "is-active", "ssh"); strings.TrimSpace(active.Stdout) == "active" {
			restore()
			_, _ = r.engine.run(ctx, "systemctl", "reload", "ssh")
			return fmt.Errorf("reload sshd: %w", err)
		}
	}
	effective, failure := (&observation{engine: r.engine, options: r.options.Options}).sshdEffective(ctx)
	if effective == nil {
		restore()
		return fmt.Errorf("the new sshd configuration could not be read back and the previous one was restored: %s", failure)
	}
	if password.State == StateDrifted && r.selected[ControlSSHPassword] && effective.first("passwordauthentication") != "no" {
		restore()
		_, _ = r.engine.run(ctx, "systemctl", "reload", "ssh")
		return errors.New("another sshd setting still allows password logins; the drop-in was removed. Edit /etc/ssh/sshd_config so it no longer sets PasswordAuthentication yes")
	}
	if _, admitted := r.engine.keyLoginSettings(ctx, login); !admitted {
		restore()
		_, _ = r.engine.run(ctx, "systemctl", "reload", "ssh")
		return errors.New("the new sshd configuration would no longer accept your proven key login, so the previous one was restored")
	}
	return nil
}

// repairCloudSignIn switches the password sign-in of a Cloud server off for the
// account this run was started from, with the same way back as its first setup.
func (r *repairer) repairCloudSignIn(ctx context.Context) error {
	e := r.engine
	if r.apply {
		if err := e.finishSSHReturn(ctx); err != nil {
			return err
		}
	}
	login, problem := r.obs.provenLogin(ctx)
	if problem != "" {
		return &blockedError{code: ReasonNoAuthorizedKey, reason: loginRefusal(problem)}
	}
	if !e.canBecomeRoot(ctx, login.user) {
		return blocked("the account in use could not be shown to administer this server")
	}
	account, problem := r.obs.accountWithKey(ctx, login.user, loginProofWindow)
	if problem != "" {
		return &blockedError{code: ReasonNoAuthorizedKey, reason: loginRefusal(problem)}
	}
	content, goal := cloudSignInKeyOnly, CloudSignInKeyOnly
	if root, _ := r.control(ControlSSHRootLogin); login.user == "root" || root.State == StateException {
		content, goal = cloudSignInRootKey, CloudSignInRootKey
	}
	r.changes = append(r.changes, "write "+CloudSSHDropIn+" (0600)")
	if !r.apply {
		return nil
	}
	problem, err := e.changeCloudSignIn(ctx, content, goal, account)
	if err == nil && problem != "" {
		return blocked("%s", problem)
	}
	return err
}

func (r *repairer) readPrevious(path string) ([]byte, bool) {
	raw, err := r.engine.Host.ReadFile(path)
	return raw, err == nil
}

func (r *repairer) previousRootLoginLine() string {
	raw, err := r.engine.Host.ReadFile(sshdDropIn)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "PermitRootLogin ") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}
