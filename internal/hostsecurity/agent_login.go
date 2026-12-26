package hostsecurity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// The controls that prove each agent login.
const (
	ControlSSHObserve = "ssh.observe_isolation"
	ControlSSHOperate = "ssh.operate_fence"
)

// agentLogin is one reserved account an agent reaches with a certificate for
// one command. The accounts differ in what the host lets the command do:
// observe runs it in an empty read-only sandbox (ADR-0057), operate as root
// inside a systemd fence (ADR-0058). Their grants are separate principals.
type agentLogin struct {
	name, user, profile, control string
	principal                    *regexp.Regexp
	// reserved are the principal names no other local user may accept.
	reserved             *regexp.Regexp
	principalPath, shell string
	dropIn, command      string
	authorize            string
	tools                []string
	expected, proved     string
	probeLines           string
	// before are the managed sshd drop-ins that may sort ahead of this one.
	before []string
}

var observeLogin = agentLogin{
	name: "observe", user: observeUser, profile: observeProfile, control: ControlSSHObserve,
	principal: observePrincipalPattern, reserved: regexp.MustCompile(`(?i)^observe-`),
	principalPath: observePrincipalPath, shell: observeShell, dropIn: observeDropIn, command: observeCommand, authorize: observeAuthorize,
	tools:      []string{"/usr/bin/bwrap", "/usr/bin/setpriv", "/usr/bin/prlimit", "/bin/busybox"},
	expected:   "only the delivered observe principal reaches the isolated shell",
	proved:     "write, protected read and onward connection refused",
	probeLines: "write refused\nprotected read refused\nonward connection refused\n",
}

var operateLogin = agentLogin{
	name: "operate", user: operateUser, profile: operateProfile, control: ControlSSHOperate,
	principal: operatePrincipalPattern, reserved: regexp.MustCompile(`(?i)^operate-[0-9a-f]{64}$`),
	principalPath: operatePrincipalPath, shell: operateShell, dropIn: operateDropIn, command: operateCommand, authorize: operateAuthorize,
	tools:      []string{operateBash},
	expected:   "only the delivered operate principal reaches the fenced root shell",
	proved:     "root repair ready; custody read, unmount and onward connection refused",
	probeLines: operateProbeLines,
	before:     []string{observeDropIn},
}

var agentLogins = []agentLogin{observeLogin, operateLogin}

// ObserveSSH is the proven endpoint of one agent login. Both profiles report
// this shape; Homelab reads the same fields.
type ObserveSSH struct {
	CAItemID           string `json:"ca_item_id"`
	CAItemVersion      string `json:"ca_item_version"`
	Profile            string `json:"profile"`
	Principal          string `json:"principal"`
	ConfiguredPort     int    `json:"configured_port"`
	HostPublicKey      string `json:"host_public_key"`
	HostKeyFingerprint string `json:"host_key_fingerprint"`
}

// agentCLI is the program behind both logins: the runtime Homelab installs and
// keeps current on a server it manages, else the CLI a person installed. A
// managed server made from an image can carry both, and only the runtime is
// updated there.
func (e Engine) agentCLI() string {
	if _, err := e.Host.Stat(managedCLI); !errors.Is(err, fs.ErrNotExist) {
		return managedCLI
	}
	return installedCLI
}

// observeAppArmor lets the observe launcher, and what it starts, make the user
// namespace of its sandbox. Only the login's own account may execute the
// launcher, so nobody else gets into this profile.
const (
	observeAppArmorPath = "/etc/apparmor.d/stackkit-observe"
	observeAppArmor     = managedSSHHeader + `
abi <abi/4.0>,

profile stackkit-observe ` + observeShell + ` flags=(unconfined) {
  userns,
}
`
)

func launcher(cli string) []byte { return []byte("#!" + cli + "\n") }

func (l agentLogin) sshdSettings(cli string) [][2]string {
	return [][2]string{
		{"AuthenticationMethods", "publickey"},
		{"PubkeyAuthentication", "yes"},
		{"PubkeyAcceptedAlgorithms", ssh.CertAlgoED25519v01},
		{"TrustedUserCAKeys", SSHTrustedUserCAKeysPath},
		{"AuthorizedPrincipalsFile", "none"},
		{"AuthorizedPrincipalsCommand", cli + " " + l.authorize + " %t %k"},
		{"AuthorizedPrincipalsCommandUser", l.user},
		{"AuthorizedKeysFile", "none"},
		{"AuthorizedKeysCommand", "none"},
		{"PasswordAuthentication", "no"},
		{"KbdInteractiveAuthentication", "no"},
		{"HostbasedAuthentication", "no"},
		{"DisableForwarding", "yes"},
		{"PermitTunnel", "no"},
		{"PermitTTY", "no"},
		{"PermitUserRC", "no"},
		{"ExposeAuthInfo", "yes"},
		{"MaxSessions", "1"},
		{"ForceCommand", l.command},
	}
}

func (l agentLogin) renderSSHD(cli string) []byte {
	var config strings.Builder
	config.WriteString(managedSSHHeader + "\nMatch User " + l.user + "\n")
	for _, setting := range l.sshdSettings(cli) {
		config.WriteString("    " + setting[0] + " " + setting[1] + "\n")
	}
	return []byte(config.String())
}

// prepareLogin gives the login what it needs on this server: a runtime folder
// its account may pass through, and for the sandbox two small distribution
// packages and, where AppArmor keeps user namespaces from everybody, the
// permission for this one launcher.
func (e Engine) prepareLogin(ctx context.Context, files *sshFiles, l agentLogin, cli string) (err error) {
	host := &repairer{engine: e, apply: files.apply}
	defer func() { files.changes = append(files.changes, host.changes...) }()
	if cli == managedCLI {
		// The Guard of an earlier release leaves the folder closed to everybody but root.
		if _, err := host.exec(ctx, "chmod", "0755", filepath.Dir(filepath.Dir(cli))); err != nil {
			return err
		}
	}
	if l.user != observeUser {
		return nil
	}
	wanted := []string{"bubblewrap", "busybox-static"}
	if host.packageInstalled(ctx, "busybox") {
		// Debian has the same tools in a form that does not run in an empty
		// sandbox; the static package takes the place of that one.
		wanted = append(wanted, "busybox-")
	}
	if err := host.ensurePackages(ctx, wanted...); err != nil {
		return err
	}
	restricted, err := e.Host.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	if err != nil || strings.TrimSpace(string(restricted)) != "1" {
		return nil
	}
	if err := host.write(observeAppArmorPath, []byte(observeAppArmor), 0o644); err != nil {
		return err
	}
	_, err = host.exec(ctx, "apparmor_parser", "--replace", observeAppArmorPath)
	return err
}

// withdrawObserveSandbox takes back what AppArmor allowed for the launcher.
func (e Engine) withdrawObserveSandbox(ctx context.Context, files *sshFiles) []string {
	if _, err := e.Host.Stat(observeAppArmorPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if files.apply {
		_, _ = e.run(ctx, "apparmor_parser", "--remove", observeAppArmorPath)
	}
	if err := files.removeInstalled(observeAppArmorPath); err != nil {
		return []string{"the AppArmor profile of the observe login could not be removed: " + err.Error()}
	}
	return nil
}

//nolint:gocyclo // One guarded sequence: account, root side, proof, sshd policy, grant last.
func (e Engine) stageLogin(ctx context.Context, files *sshFiles, l agentLogin, principal string) (stageErr error) {
	cli := e.agentCLI()
	if err := files.write(l.shell, launcher(cli), 0o700); err != nil {
		return err
	}
	if err := e.prepareLogin(ctx, files, l, cli); err != nil {
		return err
	}
	files.changes = append(files.changes, "ensure locked "+l.name+" account with no supplementary groups", "run the "+l.name+" sandbox refusal probe")
	if files.apply {
		account, err := e.run(ctx, "getent", "passwd", l.user)
		if err != nil {
			return err
		}
		if account.ExitCode == 2 {
			result, err := e.run(ctx, "useradd", "--system", "--user-group", "--no-create-home", "--home-dir", observeHome, "--shell", l.shell, l.user)
			if err != nil || result.ExitCode != 0 {
				return fmt.Errorf("could not create the locked %s account", l.name)
			}
		}
		for _, args := range [][]string{{"chown", "root:" + l.user, l.shell}, {"chmod", "0750", l.shell}} {
			if output, err := e.run(ctx, args[0], args[1:]...); err != nil || output.ExitCode != 0 {
				return fmt.Errorf("could not give the %s launcher to its account alone", l.name)
			}
		}
		if err := e.loginAccount(ctx, l); err != nil {
			return err
		}
	}
	if l.user == operateUser {
		if err := e.stageOperateUnits(ctx, files); err != nil {
			return err
		}
	}
	if files.apply {
		if err := e.loginRefusals(ctx, l); err != nil {
			return err
		}
	}
	previous, err := e.Host.ReadFile(l.dropIn)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := files.write(l.dropIn, l.renderSSHD(cli), 0o600); err != nil {
		return err
	}
	if files.apply {
		defer func() {
			if stageErr == nil {
				return
			}
			var restoreErr error
			if previous == nil {
				restoreErr = e.Host.Remove(l.dropIn)
			} else {
				restoreErr = e.Host.WriteFile(l.dropIn, previous, 0o600)
			}
			stageErr = errors.Join(stageErr, restoreErr, e.reloadSSHD(ctx))
		}()
		if err := e.testSSHD(ctx); err != nil {
			return err
		}
		settings, err := e.loginEffective(ctx, l)
		if err != nil {
			return err
		}
		if _, err := e.loginEndpoint(ctx, settings, l, principal); err != nil {
			return err
		}
		if err := e.reloadSSHD(ctx); err != nil {
			return err
		}
	}
	return files.write(l.principalPath, []byte(principal+"\n"), 0o644)
}

//nolint:gocyclo // One linear list of facts the reserved account must have.
func (e Engine) loginAccount(ctx context.Context, l agentLogin) error {
	for _, path := range []string{observeHome, "/etc/ssh/sshrc"} {
		if _, err := e.Host.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s requires %s to be absent", l.name, path)
		}
	}
	required := []string{l.shell, filepath.Dir(l.shell), SSHAccessDir, SSHTrustedUserCAKeysPath}
	for path := e.agentCLI(); path != "/"; path = filepath.Dir(path) {
		required = append(required, path)
	}
	for _, path := range append(required, l.tools...) {
		info, err := e.run(ctx, "stat", "-Lc", "%u %a", path)
		metadata := strings.Fields(info.Stdout)
		if err != nil || info.ExitCode != 0 || len(metadata) != 2 || metadata[0] != "0" {
			return fmt.Errorf("%s requires root-owned %s", l.name, path)
		}
		mode, err := strconv.ParseUint(metadata[1], 8, 32)
		if err != nil || mode&0o6022 != 0 {
			return fmt.Errorf("%s requires %s not to be set-ID or writable by other users", l.name, path)
		}
		if path == l.shell && mode&0o001 != 0 {
			return fmt.Errorf("%s requires that only its account may run %s", l.name, path)
		}
	}
	account, err := e.run(ctx, "getent", "passwd", l.user)
	fields := strings.Split(strings.TrimSpace(account.Stdout), ":")
	if err != nil || account.ExitCode != 0 || len(fields) != 7 || fields[0] != l.user || fields[5] != observeHome || fields[6] != l.shell {
		return fmt.Errorf("the %s account is not configured with the managed launcher and no home", l.name)
	}
	uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
	gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
	if uidErr != nil || gidErr != nil || uid == 0 || gid == 0 {
		return fmt.Errorf("the %s account must be unprivileged", l.name)
	}
	group, err := e.run(ctx, "getent", "group", l.user)
	groupFields := strings.Split(strings.TrimSpace(group.Stdout), ":")
	groups, groupsErr := e.run(ctx, "id", "-G", l.user)
	if err != nil || group.ExitCode != 0 || len(groupFields) != 4 || groupFields[0] != l.user || groupFields[2] != fields[3] || groupFields[3] != "" ||
		groupsErr != nil || groups.ExitCode != 0 || strings.TrimSpace(groups.Stdout) != fields[3] {
		return fmt.Errorf("the %s account must have an empty private group and no supplementary group", l.name)
	}
	shadow, err := e.run(ctx, "getent", "shadow", l.user)
	shadowFields := strings.SplitN(strings.TrimSpace(shadow.Stdout), ":", 3)
	if err != nil || shadow.ExitCode != 0 || len(shadowFields) != 3 || shadowFields[0] != l.user ||
		(!strings.HasPrefix(shadowFields[1], "!") && !strings.HasPrefix(shadowFields[1], "*")) {
		return fmt.Errorf("the %s account must not have a usable password", l.name)
	}
	return nil
}

func (e Engine) loginEffective(ctx context.Context, l agentLogin) (sshdObservation, error) {
	if err := e.loginMatchOrder(l); err != nil {
		return sshdObservation{}, err
	}
	if err := e.laterMatch(l, sshdConfig, false, 0); err != nil {
		return sshdObservation{}, err
	}
	var observed sshdObservation
	for _, address := range []string{"127.0.0.1", "192.0.2.1", "2001:db8::1"} {
		output, err := e.run(ctx, sshdBinary, "-T", "-C", "user="+l.user+",host="+l.user+",addr="+address)
		if err != nil || output.ExitCode != 0 {
			return sshdObservation{}, fmt.Errorf("could not read effective sshd policy for the %s account", l.name)
		}
		observed, err = parseSSHD(output.Stdout)
		if err != nil {
			return sshdObservation{}, err
		}
		for _, setting := range l.sshdSettings(e.agentCLI()) {
			if !slices.Equal(observed.values[strings.ToLower(setting[0])], []string{setting[1]}) {
				return sshdObservation{}, fmt.Errorf("sshd overrides %s setting %s", l.name, setting[0])
			}
		}
		if observed.first("usepam") != "yes" {
			return sshdObservation{}, fmt.Errorf("%s requires PAM for certificate login on the password-locked account", l.name)
		}
		if observed.first("permituserenvironment") != "no" || len(observed.values["setenv"]) != 0 {
			return sshdObservation{}, fmt.Errorf("sshd environment injection is incompatible with the %s profile", l.name)
		}
		for _, pattern := range strings.Fields(strings.Join(observed.values["acceptenv"], " ")) {
			switch pattern {
			case "LANG", "LC_*", "COLORTERM", "NO_COLOR":
			default:
				return sshdObservation{}, fmt.Errorf("sshd accepts environment variables outside the %s profile", l.name)
			}
		}
		if err := l.admission(observed); err != nil {
			return sshdObservation{}, err
		}
	}
	return observed, nil
}

func (l agentLogin) admission(observed sshdObservation) error {
	for _, directive := range []string{"allowusers", "allowgroups"} {
		patterns := strings.Fields(strings.Join(observed.values[directive], " "))
		if len(patterns) != 0 && !slices.Contains(patterns, l.user) && !slices.Contains(patterns, "*") {
			return fmt.Errorf("sshd %s does not explicitly admit %s", directive, l.name)
		}
	}
	for _, directive := range []string{"denyusers", "denygroups"} {
		for _, pattern := range strings.Fields(strings.Join(observed.values[directive], " ")) {
			if pattern == l.user || strings.ContainsAny(pattern, "*?!@") {
				return fmt.Errorf("sshd %s may deny %s", directive, l.name)
			}
		}
	}
	return nil
}

func (e Engine) loginMatchOrder(l agentLogin) error {
	config, err := e.Host.ReadFile(sshdConfig)
	if err != nil {
		return err
	}
	directory, file := filepath.Split(l.dropIn)
	failure := errors.New(l.name + " must be the first Match policy: include the managed sshd drop-in directory globally, before any other Include or Match")
	for _, line := range managedLines(config) {
		directive, _, _ := strings.Cut(line, "#")
		parts := strings.Fields(directive)
		if len(parts) == 0 {
			continue
		}
		keyword := strings.ToLower(parts[0])
		if keyword == "match" || strings.HasPrefix(keyword, "match=") || strings.HasPrefix(keyword, "include=") {
			return failure
		}
		if keyword != "include" {
			continue
		}
		if len(parts) != 2 || parts[1] != directory+"*.conf" {
			return failure
		}
		names, err := e.Host.ReadDirNames(filepath.Dir(l.dropIn))
		if err != nil {
			return err
		}
		for _, name := range names {
			if !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".conf") && name < file && !slices.Contains(l.before, directory+name) {
				return failure
			}
		}
		return nil
	}
	return failure
}

func (e Engine) loginRefusals(ctx context.Context, l agentLogin) error {
	output, err := e.run(ctx, "runuser", "-u", l.user, "--", l.shell, "--probe")
	if err != nil || output.ExitCode != 0 || output.Stdout != l.probeLines {
		return fmt.Errorf("the %s sandbox did not prove its refusals: %s", l.name, boundedText(strings.TrimSpace(output.Stdout+" "+output.Stderr)))
	}
	return nil
}

func (e Engine) loginEndpoint(ctx context.Context, settings sshdObservation, l agentLogin, principal string) (*ObserveSSH, error) {
	ports := settings.ports()
	if len(ports) != 1 {
		return nil, fmt.Errorf("%s needs a single configured sshd port", l.name)
	}
	if !slices.Contains(strings.Split(settings.first("hostkeyalgorithms"), ","), ssh.KeyAlgoED25519) {
		return nil, fmt.Errorf("%s needs sshd to offer raw Ed25519 host keys", l.name)
	}
	var publicKey ssh.PublicKey
	for _, path := range settings.values["hostkey"] {
		output, err := e.run(ctx, "ssh-keygen", "-y", "-f", path)
		if err != nil || output.ExitCode != 0 {
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(output.Stdout))
		if err != nil || key.Type() != ssh.KeyAlgoED25519 {
			continue
		}
		if publicKey != nil {
			return nil, fmt.Errorf("%s requires exactly one configured Ed25519 host key", l.name)
		}
		publicKey = key
	}
	if publicKey == nil {
		return nil, fmt.Errorf("%s needs a readable configured Ed25519 host key", l.name)
	}
	return &ObserveSSH{
		Profile: l.profile, Principal: principal, ConfiguredPort: ports[0],
		HostPublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(publicKey))), HostKeyFingerprint: ssh.FingerprintSHA256(publicKey),
	}, nil
}

func (o *observation) sshLogin(ctx context.Context, l agentLogin) (Control, *ObserveSSH) {
	state := o.options.SSHAccess
	if state == nil {
		return Control{}, nil
	}
	c := o.control(l.control, l.expected,
		Remediation{Capability: RemediationAutomatic, Action: "stackkit host security repair --apply --control " + l.control})
	installed, err := o.engine.Host.ReadFile(l.principalPath)
	if state.Failure != "" {
		if errors.Is(err, fs.ErrNotExist) {
			return Control{}, nil
		}
		return o.unknown(c, "the recorded SSH access cannot be read"), nil
	}
	principal := l.granted(state.Desired.Principals)
	if principal == "" && errors.Is(err, fs.ErrNotExist) {
		if left := o.engine.leftRootSide(l); left != "" {
			return o.finish(c, StateDrifted, "the repair login was withdrawn but its root side remains", left), nil
		}
		return Control{}, nil
	}
	if err != nil || principal == "" || !bytes.Equal(installed, []byte(principal+"\n")) {
		return o.finish(c, StateDrifted, l.name+" grant differs from custody", "the host must authorize exactly the delivered principal"), nil
	}
	cli := o.engine.agentCLI()
	managed := map[string][]byte{l.shell: launcher(cli), l.dropIn: l.renderSSHD(cli)}
	if l.user == operateUser {
		effective, failure := o.sshdEffective(ctx)
		if effective == nil {
			return o.unknown(c, failure), nil
		}
		if err := hideableHostKeys(effective.values["hostkey"]); err != nil {
			return o.finish(c, StateDrifted, "a host key cannot be hidden", err.Error()), nil
		}
		managed[operateSocketPath], managed[operateServicePath] = []byte(operateSocketUnit), o.engine.renderOperateService(effective.values["hostkey"])
	}
	for _, path := range slices.Sorted(maps.Keys(managed)) {
		actual, err := o.engine.Host.ReadFile(path)
		if err != nil || !bytes.Equal(actual, managed[path]) {
			return o.finish(c, StateDrifted, l.name+" launcher, unit or sshd policy differs", path), nil
		}
	}
	if !o.engine.isRoot() {
		return o.unknown(c, "verify "+l.name+" from the managed host as root"), nil
	}
	endpoint, err := o.engine.proveLogin(ctx, l, principal)
	if err != nil {
		return o.finish(c, StateDrifted, l.name+" profile is not proven", err.Error()), nil
	}
	if state.CAItemID == "" || state.CAItemVersion == "" {
		return o.unknown(c, "re-deliver SSH CA trust with its inventory reference"), nil
	}
	endpoint.CAItemID, endpoint.CAItemVersion = state.CAItemID, state.CAItemVersion
	return o.finish(c, StateCompliant, l.proved, ""), endpoint
}

// leftRootSide is what a withdrawn repair login still has on the host, or "".
func (e Engine) leftRootSide(l agentLogin) string {
	if l.user != operateUser {
		return ""
	}
	for _, path := range []string{operateSocketPath, operateServicePath, operateSocket} {
		if _, err := e.Host.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}
	return ""
}

func (e Engine) proveLogin(ctx context.Context, l agentLogin, principal string) (*ObserveSSH, error) {
	if err := e.loginAccount(ctx, l); err != nil {
		return nil, err
	}
	settings, err := e.loginEffective(ctx, l)
	if err != nil {
		return nil, err
	}
	if err := e.loginRefusals(ctx, l); err != nil {
		return nil, err
	}
	return e.loginEndpoint(ctx, settings, l, principal)
}

// granted is the one principal the delivered trust gives this login, or "".
func (l agentLogin) granted(principals map[string][]string) string {
	names := principals[l.user]
	if len(names) == 1 && l.principal.MatchString(names[0]) {
		return names[0]
	}
	return ""
}
