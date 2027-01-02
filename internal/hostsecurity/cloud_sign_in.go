package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// CloudSSHDropIn sorts before provider and cloud-init defaults, because
	// OpenSSH keeps the first value obtained across included drop-ins.
	CloudSSHDropIn       = "/etc/ssh/sshd_config.d/00-stackkits-cloud-host-security.conf"
	CloudSSHLegacyDropIn = "/etc/ssh/sshd_config.d/60-stackkits-cloud-host-security.conf"

	// SetupAccountPath holds the name of the account whose own sign-in connected
	// this server to Homelab. The Homelab installer writes it as root. It names a
	// candidate only: the sign-in itself is proven from sshd's own journal.
	SetupAccountPath = StateDir + "/setup-account"

	// cloudSignInDecided is written once a setup has decided about the sign-in.
	// Its time ends what was named before: an update or a repeated apply leaves
	// the sign-in as it is.
	cloudSignInDecided = StateDir + "/cloud-sign-in-decided"

	// setupLoginWindow is how old the sign-in of that account may be at the
	// setup. Connecting a server and setting it up is one sitting, which may take
	// longer than the two hours of a repair.
	setupLoginWindow = 24 * time.Hour
)

const (
	cloudSignInKeyOnly = "# Managed by StackKits Cloud host security. Do not edit.\n" +
		"PasswordAuthentication no\nKbdInteractiveAuthentication no\nChallengeResponseAuthentication no\n" +
		"PermitRootLogin no\nPubkeyAuthentication yes\n"
	cloudSignInRootKey = "# Managed by StackKits Cloud host security. Do not edit.\n" +
		"PasswordAuthentication no\nKbdInteractiveAuthentication no\nChallengeResponseAuthentication no\n" +
		"PermitRootLogin prohibit-password\nPubkeyAuthentication yes\n"
)

// CloudSignIn is how people sign in to a Cloud server over SSH, as sshd applies
// it now.
type CloudSignIn string

const (
	// CloudSignInKeyOnly: no password and no root, the goal of the plan.
	CloudSignInKeyOnly CloudSignIn = "key-only"
	// CloudSignInRootKey: no password, root with a key only.
	CloudSignInRootKey CloudSignIn = "key-only-root-by-key"
	// CloudSignInOpen: the settings of the person are untouched, and a password
	// may open the server.
	CloudSignInOpen CloudSignIn = "password-possible"
)

// CloudSignInResult says what the setup found or did. OpenPoint is empty only
// when the goal is reached. It names neither an account nor an address or key.
type CloudSignInResult struct {
	State     CloudSignIn
	OpenPoint string
}

const (
	openRootByKey = "root can still sign in over SSH with a key"
	ownRootKey    = ", because that is the sign-in of yours that was proven here"
	openPassword  = "the sign-in over SSH was left as it was, and a password may open this server"
)

// KombifyMadeServer reports a server kombify itself created or prepared. Nobody
// signs in there with a password or key of their own.
func (e Engine) KombifyMadeServer() bool {
	return slices.ContainsFunc([]string{
		"/var/lib/kombify/host-prep/v1.status", "/var/lib/kombify/host-prep/v2.status", "/usr/local/lib/kombify/guard-bootstrap", "/etc/systemd/system/kombify-host-prep-v2.service",
	}, func(path string) bool {
		_, err := e.Host.Stat(path)
		return err == nil
	})
}

// CloudSignInState reads what applies now.
func (e Engine) CloudSignInState(ctx context.Context) (CloudSignInResult, error) {
	settings, failure := (&observation{engine: e}).sshdEffective(ctx)
	if settings == nil {
		return CloudSignInResult{}, errors.New(failure)
	}
	root := settings.first("permitrootlogin")
	switch {
	case !passwordsOff(*settings) || settings.first("pubkeyauthentication") != "yes":
		return CloudSignInResult{CloudSignInOpen, openPassword}, nil
	case root == "no":
		return CloudSignInResult{State: CloudSignInKeyOnly}, nil
	case root == "prohibit-password" || root == "without-password":
		return CloudSignInResult{CloudSignInRootKey, openRootByKey}, nil
	}
	return CloudSignInResult{CloudSignInOpen, "the root sign-in over SSH was left as it was"}, nil
}

func passwordsOff(settings sshdObservation) bool {
	return settings.first("passwordauthentication") == "no" && settings.first("kbdinteractiveauthentication") == "no"
}

// SecureCloudSignIn switches off what it can switch off without locking the
// person out, in a setup for which they named their account. Any other run
// leaves the sign-in as it is. Passwords go only when a sign-in with their own key is proven for
// an account that can become root; root goes only when that account is not root.
// Everything is asked again after the change, over a new connection too, and
// the old settings return when one answer is no or missing. They also return
// when this process does not live to ask.
//
// The error is for a server on which the old settings could not be put back.
func (e Engine) SecureCloudSignIn(ctx context.Context) (CloudSignInResult, error) {
	if !e.isRoot() {
		return CloudSignInResult{}, errors.New(rootHint("set up the sign-in of this server"))
	}
	if err := e.finishSSHReturn(ctx); err != nil {
		return CloudSignInResult{}, err
	}
	if e.KombifyMadeServer() {
		return e.closeCloudSignIn(ctx)
	}
	result, err := e.decideCloudSignIn(ctx)
	if err != nil {
		return CloudSignInResult{}, err
	}
	if err := e.Host.WriteFile(cloudSignInDecided, nil, 0o600); err != nil {
		return CloudSignInResult{}, fmt.Errorf("record the decision about the SSH sign-in: %w", err)
	}
	return result, nil
}

func (e Engine) decideCloudSignIn(ctx context.Context) (CloudSignInResult, error) {
	found, err := e.CloudSignInState(ctx)
	if err != nil || found.State == CloudSignInKeyOnly {
		return found, err
	}
	account, problem := (&observation{engine: e}).setupAccount(ctx)
	if problem != "" {
		found.OpenPoint += ": " + problem
		return found, nil
	}
	content, goal := cloudSignInKeyOnly, CloudSignInKeyOnly
	if account.user == "root" {
		if found.State == CloudSignInRootKey {
			found.OpenPoint += ownRootKey
			return found, nil
		}
		content, goal = cloudSignInRootKey, CloudSignInRootKey
	}
	problem, err = e.changeCloudSignIn(ctx, content, goal, account)
	if err != nil {
		return CloudSignInResult{}, err
	}
	result, err := e.CloudSignInState(ctx)
	if err == nil && problem != "" {
		result.OpenPoint = strings.TrimPrefix(result.OpenPoint+": "+problem, ": ")
	} else if result.State == CloudSignInRootKey {
		result.OpenPoint += ownRootKey
	}
	return result, err
}

// closeCloudSignIn sets the goal at once on a server kombify made, where nobody
// has a sign-in of their own to lose.
func (e Engine) closeCloudSignIn(ctx context.Context) (CloudSignInResult, error) {
	if err := e.writeCloudSignIn(ctx, cloudSignInKeyOnly); err != nil {
		return CloudSignInResult{}, err
	}
	result, err := e.CloudSignInState(ctx)
	if err == nil && result.State != CloudSignInKeyOnly {
		err = errors.New("another setting of sshd still allows a password or root to sign in")
	}
	return result, err
}

func (e Engine) writeCloudSignIn(ctx context.Context, content string) error {
	if err := e.Host.WriteFile(CloudSSHDropIn, []byte(content), 0o600); err != nil {
		return fmt.Errorf("save the sign-in settings of sshd: %w", err)
	}
	if err := e.Host.Remove(CloudSSHLegacyDropIn); err != nil {
		return fmt.Errorf("remove the superseded sign-in settings of sshd: %w", err)
	}
	if err := e.testSSHD(ctx); err != nil {
		return err
	}
	return e.reloadSSHD(ctx)
}

// setupAccount is an account whose own key opens this server now.
type setupAccount struct {
	ownLogin
	key ssh.PublicKey
}

// setupAccount proves the account the person named for this setup. No other one
// stands in for it: when it cannot be proven, problem says why, and the sign-in
// stays as it is.
func (o *observation) setupAccount(ctx context.Context) (account setupAccount, problem string) {
	name, problem := o.namedAccount()
	switch {
	case problem != "":
		return setupAccount{}, problem
	case !o.engine.canBecomeRoot(ctx, name):
		return setupAccount{}, "the account you signed in with could not be shown to administer this server"
	}
	return o.accountWithKey(ctx, name, setupLoginWindow)
}

// accountWithKey proves the key with which the account signed in last.
func (o *observation) accountWithKey(ctx context.Context, name string, window time.Duration) (account setupAccount, problem string) {
	for _, login := range slices.Backward(o.keyLogins(ctx, name, window)) {
		account := setupAccount{ownLogin: ownLogin{user: name, address: login.address}}
		var usable bool
		if account.key, usable = o.listedKey(ctx, account.ownLogin, login.fingerprint); !usable {
			continue
		}
		if err := o.engine.offersKey(ctx, account); err != nil {
			return setupAccount{}, "a new connection with your SSH key could not be checked"
		}
		return account, ""
	}
	return setupAccount{}, "no sign-in of yours with an SSH key was seen on this server"
}

var linuxAccount = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)

// namedAccount is the account the person named for this setup: the one that
// connected this server, or the one they confirmed for it, whichever was named
// last. A name counts for one setup only, so it must be newer than the last
// decision about the sign-in and not older than one sitting. Without any, a
// first setup started by hand counts the account it was started from.
func (o *observation) namedAccount() (name, problem string) {
	const (
		unread = "the account you set this server up with could not be read"
		none   = "the account you set this server up with is not known"
	)
	now := o.now()
	since, decided := now.Add(-setupLoginWindow), false
	switch info, err := o.engine.Host.Stat(cloudSignInDecided); {
	case err == nil:
		decided = true
		if info.ModTime().After(since) {
			since = info.ModTime()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", unread
	}
	var named string
	for _, file := range []string{SetupAccountPath, OwnAccessPath} {
		info, err := o.engine.Host.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", unread
		}
		if at := info.ModTime(); at.After(since) && !at.After(now) {
			since, named = at, file
		}
	}
	switch {
	case named == SetupAccountPath:
		if raw, err := o.engine.Host.ReadFile(SetupAccountPath); err == nil {
			name = strings.TrimSpace(string(raw))
		}
	case named == OwnAccessPath:
		record, _ := o.ownAccess()
		name = record.User
	case decided:
		return "", "only a new setup of yours decides about the sign-in again"
	case !o.engine.absent(CloudSSHDropIn) || !o.engine.absent(CloudSSHLegacyDropIn):
		return "", none
	default:
		if name = o.sessionUser(o.inSSHSession()); name == "" {
			return "", none
		}
	}
	switch {
	case name == kombifyChannelUser:
		return "", "this server was set up over kombify's own channel, which is not a sign-in of yours"
	case !linuxAccount.MatchString(name):
		return "", unread
	}
	return name, ""
}

func (e Engine) absent(path string) bool {
	_, err := e.Host.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// sudoEverything is the entry of `sudo -l` that allows any command as root.
var sudoEverything = regexp.MustCompile(`(?m)^\s*\((?:ALL|root)(?:\s*:\s*\S+)?\)\s+((?:[A-Z_]+:\s*)*)ALL\s*$`)

// canBecomeRoot reports whether the account administers this server: it is root,
// or sudo allows it everything, without a password or with its own one.
func (e Engine) canBecomeRoot(ctx context.Context, user string) bool {
	if user == "root" {
		return true
	}
	output, err := e.run(ctx, "sudo", "-n", "-l", "-U", user)
	if err != nil || output.ExitCode != 0 {
		return false
	}
	entries := sudoEverything.FindAllStringSubmatch(output.Stdout, -1)
	// "!" takes commands away again, and the other three ask for the password of
	// another account.
	if len(entries) == 0 || slices.ContainsFunc([]string{"!", "rootpw", "targetpw", "runaspw"}, func(word string) bool {
		return strings.Contains(output.Stdout, word)
	}) {
		return false
	}
	// The last entry that fits decides.
	return strings.Contains(entries[len(entries)-1][1], "NOPASSWD:") || e.hasPassword(user)
}

func (e Engine) hasPassword(user string) bool {
	raw, err := e.Host.ReadFile("/etc/shadow")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if fields := strings.Split(line, ":"); fields[0] == user && len(fields) > 1 {
			return strings.HasPrefix(fields[1], "$")
		}
	}
	return false
}

// offeredKey stands in for the key of the person, whose private half never
// comes here. sshd asks for a signature only after it accepted the public key
// for the account, and that question is the answer.
type offeredKey struct {
	key      ssh.PublicKey
	accepted *bool
}

var errKeyAccepted = errors.New("sshd accepts this key")

func (k offeredKey) PublicKey() ssh.PublicKey { return k.key }

func (k offeredKey) Sign(_ io.Reader, _ []byte) (*ssh.Signature, error) {
	*k.accepted = true
	return nil, errKeyAccepted
}

func (k offeredKey) SignWithAlgorithm(_ io.Reader, _ []byte, _ string) (*ssh.Signature, error) {
	*k.accepted = true
	return nil, errKeyAccepted
}

func (k offeredKey) Algorithms() []string {
	if k.key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{k.key.Type()}
}

// offersKey opens a new connection to every SSH port of this server and offers
// the public key of the account.
func (e Engine) offersKey(ctx context.Context, account setupAccount) error {
	listeners, _, err := (&observation{engine: e}).sshListeners(ctx)
	if err != nil {
		return err
	}
	var targets []netip.AddrPort
	for _, listener := range listeners {
		address := listener.Addr()
		if address.IsUnspecified() {
			address = netip.AddrFrom4([4]byte{127, 0, 0, 1})
			if listener.Addr().Is6() {
				address = netip.IPv6Loopback()
			}
		}
		if target := netip.AddrPortFrom(address, listener.Port()); !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	for _, target := range targets {
		if err := e.offerKeyAt(ctx, target, account); err != nil {
			return err
		}
	}
	return nil
}

func (e Engine) offerKeyAt(ctx context.Context, target netip.AddrPort, account setupAccount) error {
	var last error
	// A reload closes the port for a moment, and sshd turns an address away for
	// some seconds after several unfinished sign-ins from it.
	for range 7 {
		accepted := false
		config := &ssh.ClientConfig{
			User: account.user, Auth: []ssh.AuthMethod{ssh.PublicKeys(offeredKey{key: account.key, accepted: &accepted})},
			// #nosec G106 -- the connection stays on this server and carries no secret.
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 10 * time.Second,
		}
		dialer := net.Dialer{Timeout: config.Timeout}
		connection, err := dialer.DialContext(ctx, "tcp", target.String())
		if err == nil {
			_ = connection.SetDeadline(e.Host.Now().Add(config.Timeout))
			_, _, _, err = ssh.NewClientConn(connection, target.String(), config)
			_ = connection.Close()
		}
		if accepted {
			return nil
		}
		if last = err; last == nil {
			last = errors.New("sshd let the account in without a key")
		}
		if last != nil && strings.Contains(last.Error(), "unable to authenticate") {
			break
		}
		if err := e.Host.Sleep(ctx, 5*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("sshd does not accept the key over a new connection: %w", last)
}

// changeCloudSignIn replaces the drop-in, with the way back prepared first. An
// empty problem means that the change stands.
func (e Engine) changeCloudSignIn(ctx context.Context, content string, goal CloudSignIn, account setupAccount) (problem string, err error) {
	const untouched = "the settings were not changed, because the way back could not be prepared"
	if err := e.armSSHReturn(ctx); err != nil {
		if e.closeSSHReturn(ctx) {
			return untouched, nil
		}
		if backErr := e.finishSSHReturn(ctx); backErr != nil {
			return "", backErr
		}
		return untouched, nil
	}
	problem = e.tryCloudSignIn(ctx, content, goal, account)
	if problem == "" {
		if e.closeSSHReturn(ctx) {
			return "", nil
		}
		problem = "the settings went back to the earlier ones, because the check took too long"
	}
	// The way back must not depend on how this run ends.
	back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return problem, e.finishSSHReturn(back)
}

func (e Engine) tryCloudSignIn(ctx context.Context, content string, goal CloudSignIn, account setupAccount) string {
	const back = "the settings went back to the earlier ones, because "
	if err := e.Host.WriteFile(sshReturnNext, []byte(content), 0o600); err != nil {
		return back + "the new ones could not be saved"
	}
	// The script writes under the lock of the way back, and only while that one
	// is still armed.
	switch output, err := e.run(ctx, "sh", sshReturnScript, "set"); {
	case err == nil && output.ExitCode == sshReturnGone:
		return "the settings were not changed, because the setup stood still for too long"
	case err != nil || output.ExitCode != 0:
		return back + "sshd did not take over the new ones"
	}
	if err := e.Host.Sleep(ctx, time.Second); err != nil {
		return back + "the check was broken off"
	}
	now, err := e.CloudSignInState(ctx)
	if err != nil || now.State != goal {
		return back + "another setting of sshd still decides"
	}
	// The same questions for this account and the address it comes from: a
	// Match block may answer them differently.
	settings, admitted := e.keyLoginSettings(ctx, account.ownLogin)
	if !admitted || !passwordsOff(settings) {
		return back + "sshd would treat your own sign-in differently"
	}
	if _, usable := (&observation{engine: e}).listedKey(ctx, account.ownLogin, ssh.FingerprintSHA256(account.key)); !usable {
		return back + "your SSH key is no longer listed for the account"
	}
	if !e.canBecomeRoot(ctx, account.user) {
		return back + "the account could no longer be shown to administer this server"
	}
	if err := e.offersKey(ctx, account); err != nil {
		return back + "a new connection with your SSH key did not get through"
	}
	return ""
}

// The way back is a timer of the server itself, so it also runs when this
// process or the server dies in between. Its service reads the saved drop-ins
// and does nothing once the marker is gone. The same script writes the new
// settings, so both hold one lock and nothing new is written after the return.
const (
	sshReturnDir    = StateDir + "/ssh-return"
	sshReturnMarker = sshReturnDir + "/armed"
	sshReturnScript = sshReturnDir + "/return.sh"
	sshReturnNext   = sshReturnDir + "/next"
	sshReturnUnit   = "stackkits-ssh-return"
	sshReturnTimer  = "/etc/systemd/system/" + sshReturnUnit + ".timer"
	sshReturnSvc    = "/etc/systemd/system/" + sshReturnUnit + ".service"
	// sshReturnGone is the answer of the script when it may not write any more.
	sshReturnGone = 3
)

const sshReturnScriptText = `#!/bin/sh
# Managed by StackKits. Puts the earlier sign-in settings of this server back
# when a change of them was not checked to the end. With "set" it writes the new
# ones, as long as that way back is still open. With "keep" it closes the way
# back, as long as nothing was put back.
set -eu
dir=` + sshReturnDir + `
exec 9>"$dir/lock"
flock 9
put() {
  if [ -e "$dir/$1" ]; then
    cp "$dir/$1" "$2.return"
    chmod 600 "$2.return"
    sync "$2.return"
    mv -f "$2.return" "$2"
  else
    rm -f "$2"
  fi
}
take() {
  put "$1" ` + CloudSSHDropIn + `
  put "$2" ` + CloudSSHLegacyDropIn + `
  sync
  mkdir -p /run/sshd
  sshd -t
  for unit in ssh sshd; do
    state=$(systemctl show --property=ActiveState --value "$unit")
    case "$state" in
      active)
        systemctl reload "$unit"
        return
        ;;
      # It reads the settings when it starts.
      inactive | failed) ;;
      *)
        echo "no clear answer whether $unit runs: $state" >&2
        exit 1
        ;;
    esac
  done
}
if [ "${1:-}" = set ]; then
  [ -e "$dir/armed" ] && [ -e "$dir/next" ] || exit 3
  take next none
  exit 0
fi
if [ "${1:-}" = keep ]; then
  [ -e "$dir/armed" ] || exit 3
  [ ! -e "$dir/next" ] || cmp -s "$dir/next" ` + CloudSSHDropIn + ` || exit 3
  rm -f "$dir/armed"
  sync
  exit 0
fi
[ -e "$dir/armed" ] || exit 0
take current legacy
rm -f "$dir/armed"
`

const sshReturnServiceText = `[Unit]
Description=Put the earlier SSH sign-in settings back (StackKits)
ConditionPathExists=` + sshReturnMarker + `

[Service]
Type=oneshot
ExecStart=/bin/sh ` + sshReturnScript + `
Restart=on-failure
RestartSec=10
`

const sshReturnTimerText = `[Unit]
Description=Put the earlier SSH sign-in settings back unless they were checked (StackKits)

[Timer]
OnActiveSec=2min
AccuracySec=1s

[Install]
WantedBy=timers.target
`

func (e Engine) armSSHReturn(ctx context.Context) error {
	if err := e.Host.Remove(sshReturnNext); err != nil {
		return err
	}
	for name, source := range map[string]string{"current": CloudSSHDropIn, "legacy": CloudSSHLegacyDropIn} {
		raw, err := e.Host.ReadFile(source)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = e.Host.Remove(sshReturnDir + "/" + name)
		case err == nil:
			err = e.Host.WriteFile(sshReturnDir+"/"+name, raw, 0o600)
		}
		if err != nil {
			return err
		}
	}
	for _, file := range []struct {
		path, content string
		mode          fs.FileMode
	}{
		{sshReturnScript, sshReturnScriptText, 0o700}, {sshReturnSvc, sshReturnServiceText, 0o644}, {sshReturnTimer, sshReturnTimerText, 0o644},
		{sshReturnMarker, "", 0o600},
	} {
		if err := e.Host.WriteFile(file.path, []byte(file.content), file.mode); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", sshReturnUnit + ".timer"}, {"is-active", "--quiet", sshReturnUnit + ".timer"}} {
		if output, err := e.run(ctx, "systemctl", args...); err != nil || output.ExitCode != 0 {
			return fmt.Errorf("systemctl %s: %s", args[0], errors.Join(err, errors.New(boundedText(output.Stderr))))
		}
	}
	// A power cut from here on must find the way back on the disk.
	if output, err := e.run(ctx, "sync"); err != nil || output.ExitCode != 0 {
		return errors.Join(err, errors.New("the way back could not be written to the disk"))
	}
	return nil
}

// closeSSHReturn ends the way back. It says false when the earlier settings
// are back already, or when nothing could be closed; the timer stays then.
func (e Engine) closeSSHReturn(ctx context.Context) bool {
	if output, err := e.run(ctx, "sh", sshReturnScript, "keep"); err != nil || output.ExitCode != 0 {
		return false
	}
	e.clearSSHReturn(ctx)
	return true
}

// finishSSHReturn puts the earlier settings back now, if a change is still
// open: one of this run, or of one that died.
func (e Engine) finishSSHReturn(ctx context.Context) error {
	if _, err := e.Host.Stat(sshReturnMarker); errors.Is(err, fs.ErrNotExist) {
		e.clearSSHReturn(ctx)
		return nil
	} else if err != nil {
		return err
	}
	output, err := e.run(ctx, "sh", sshReturnScript)
	if err != nil || output.ExitCode != 0 {
		// The timer stays and tries again.
		return fmt.Errorf("the earlier SSH sign-in settings could not be put back yet; this server tries again by itself: %s", errors.Join(err, errors.New(boundedText(output.Stderr))))
	}
	e.clearSSHReturn(ctx)
	return nil
}

// clearSSHReturn removes what is left of the way back. Without the marker none
// of it does anything.
func (e Engine) clearSSHReturn(ctx context.Context) {
	if _, err := e.Host.Stat(sshReturnTimer); err != nil {
		return
	}
	_, _ = e.run(ctx, "systemctl", "disable", "--now", sshReturnUnit+".timer")
	for _, path := range []string{sshReturnTimer, sshReturnSvc, sshReturnScript, sshReturnNext, sshReturnDir + "/current", sshReturnDir + "/legacy", sshReturnDir + "/lock", sshReturnDir} {
		_ = e.Host.Remove(path)
	}
	_, _ = e.run(ctx, "systemctl", "daemon-reload")
}
