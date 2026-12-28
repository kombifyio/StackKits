package hostsecurity

import (
	"bytes"
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
)

// StackKits-managed SSH certificate access. The user CA trust and the host
// certificate each have their own sshd drop-in, sorted before distribution
// drop-ins so their first-match settings win, and their own files under
// /etc/ssh. sshd reads the CA keys and principals files at every
// authentication, so emptying them revokes at once; only the drop-ins need a
// reload.
const (
	SSHAccessDir             = "/etc/ssh/stackkit"
	SSHTrustedUserCAKeysPath = SSHAccessDir + "/trusted_user_ca_keys"
	SSHPrincipalsDir         = SSHAccessDir + "/principals"
	SSHPrincipalsPattern     = SSHPrincipalsDir + "/%u"
	SSHUserCADropIn          = "/etc/ssh/sshd_config.d/01-stackkit-ssh-user-ca.conf"
	SSHHostCertificateDropIn = "/etc/ssh/sshd_config.d/01-stackkit-ssh-host-certificate.conf"

	maxSSHCAKeys         = 8
	maxSSHUsers          = 32
	maxSSHUserPrincipals = 64
	minSSHRSABits        = 3072
	// hostCertificateRenewShare is the remaining share of a host certificate's
	// validity below which it is reported as expiring.
	hostCertificateRenewShare = 5

	managedSSHHeader = "# Managed by StackKits host delivery. Do not edit."
)

// Reason codes of the SSH access controls.
const (
	ReasonSSHCleanupPending        = "ssh_access_cleanup_pending"
	ReasonHostCertificateExpired   = "ssh_host_certificate_expired"
	ReasonHostCertificateExpiring  = "ssh_host_certificate_expiring"
	ReasonHostCertificateNotForKey = "ssh_host_certificate_key_mismatch"
)

var (
	sshUserName  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	sshPrincipal = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,127}$`)
)

// SSHAccess is the SSH certificate access StackKits holds on this server: the
// owner's user CA keys, the principals each local user accepts, and one host
// certificate. No CA keys means no CA trust (revoked or never delivered).
type SSHAccess struct {
	CAKeys          []string
	Principals      map[string][]string
	HostCertificate string
}

// SSHAccessState is what node custody records for SSH access. Verify judges
// the host against it and repair reinstalls it.
type SSHAccessState struct {
	CAItemID      string
	CAItemVersion string
	Desired       SSHAccess
	// Recorded is false when custody never received SSH access; then the
	// controls still report managed files or effective foreign user-CA trust.
	Recorded bool
	// CleanupPending names revocation effects not yet completed on the target.
	CleanupPending []string
	// Failure explains why custody could not be read; the controls are unknown.
	Failure string
	// HostNames are the names a host certificate must carry. Empty uses the
	// system hostname.
	HostNames []string
}

// SSHAccessResult reports one SSH access change.
type SSHAccessResult struct {
	Changes        []string `json:"changes,omitempty"`
	ObserveFailure string   `json:"observeFailure,omitempty"`
	OperateFailure string   `json:"operateFailure,omitempty"`
	// CleanupPending names a revocation effect that could not be completed;
	// the revocation itself already holds (the CA keys file is empty).
	CleanupPending []string `json:"cleanupPending,omitempty"`
	// HostCertificatePath is where the host certificate was installed.
	HostCertificatePath string `json:"hostCertificatePath,omitempty"`
}

// IsAgentLogin reports whether a local user is one of the reserved agent accounts.
func IsAgentLogin(user string) bool {
	return slices.ContainsFunc(agentLogins, func(login agentLogin) bool { return login.user == user })
}

// Withheld reports that a delivered agent login was not installed.
func (r SSHAccessResult) Withheld(user string) bool {
	return (user == observeUser && r.ObserveFailure != "") || (user == operateUser && r.OperateFailure != "")
}

// NormalizeSSHUserCATrust validates CA keys and principals and returns their
// canonical form: comment-free authorized-key lines and sorted, de-duplicated
// principals. An empty key list is a revocation and carries no principals.
func NormalizeSSHUserCATrust(caKeys []string, principals map[string][]string) ([]string, map[string][]string, error) {
	keys := []string{}
	for _, line := range caKeys {
		key, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(line)))
		if err != nil || len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 || strings.ContainsAny(comment, "\r\n") {
			return nil, nil, errors.New("an SSH CA key is not a single OpenSSH public key line")
		}
		if err := acceptableCAKey(key); err != nil {
			return nil, nil, err
		}
		keys = append(keys, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))))
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) > maxSSHCAKeys {
		return nil, nil, fmt.Errorf("at most %d SSH CA keys may be trusted", maxSSHCAKeys)
	}
	normalized := map[string][]string{}
	if len(keys) == 0 {
		return keys, normalized, nil
	}
	if len(principals) == 0 || len(principals) > maxSSHUsers {
		return nil, nil, fmt.Errorf("SSH CA trust needs between 1 and %d local users with principals", maxSSHUsers)
	}
	for user, names := range principals {
		if !sshUserName.MatchString(user) || user == "root" {
			return nil, nil, fmt.Errorf("local user %q cannot accept CA-signed logins (a valid non-root user name is required)", user)
		}
		for _, login := range agentLogins {
			if user == login.user && login.granted(principals) == "" {
				return nil, nil, fmt.Errorf("the %s account requires exactly one generation-bound %s principal", login.name, login.name)
			}
		}
		var list []string
		for _, name := range names {
			if !sshPrincipal.MatchString(name) || reservedPrincipal(user, name) {
				return nil, nil, fmt.Errorf("principal %q of user %s is not a plain principal name", name, user)
			}
			list = append(list, name)
		}
		slices.Sort(list)
		list = slices.Compact(list)
		if len(list) == 0 || len(list) > maxSSHUserPrincipals {
			return nil, nil, fmt.Errorf("user %s needs between 1 and %d principals", user, maxSSHUserPrincipals)
		}
		normalized[user] = list
	}
	return keys, normalized, nil
}

// reservedPrincipal reports a principal that belongs to another agent login.
func reservedPrincipal(user, name string) bool {
	return slices.ContainsFunc(agentLogins, func(login agentLogin) bool { return user != login.user && login.reserved.MatchString(name) })
}

func acceptableCAKey(key ssh.PublicKey) error {
	switch key.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoSKED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKECDSA256:
		return nil
	case ssh.KeyAlgoRSA:
		if crypto, ok := key.(ssh.CryptoPublicKey); ok {
			if public, ok := crypto.CryptoPublicKey().(*rsa.PublicKey); ok && public.N.BitLen() >= minSSHRSABits {
				return nil
			}
		}
		return fmt.Errorf("an RSA SSH CA key needs at least %d bits", minSSHRSABits)
	}
	return fmt.Errorf("SSH CA key type %s is not accepted (certificates are never CA keys)", key.Type())
}

// --- reading what is installed ----------------------------------------------

type installedUserCA struct {
	keys       []string
	principals map[string][]string
	dropIn     []byte
	hasDropIn  bool
	hasKeys    bool
}

func (i installedUserCA) any() bool { return i.hasDropIn || i.hasKeys || len(i.principals) > 0 }

func managedLines(raw []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

func (e Engine) readUserCA() (installedUserCA, error) {
	var installed installedUserCA
	if raw, err := e.Host.ReadFile(SSHUserCADropIn); err == nil {
		installed.dropIn, installed.hasDropIn = raw, true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return installedUserCA{}, err
	}
	if raw, err := e.Host.ReadFile(SSHTrustedUserCAKeysPath); err == nil {
		installed.hasKeys = true
		for _, line := range managedLines(raw) {
			key, _, _, _, parseErr := ssh.ParseAuthorizedKey([]byte(line))
			if parseErr != nil {
				installed.keys = append(installed.keys, line)
				continue
			}
			installed.keys = append(installed.keys, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))))
		}
		slices.Sort(installed.keys)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return installedUserCA{}, err
	}
	installed.principals = map[string][]string{}
	users, err := e.Host.ReadDirNames(SSHPrincipalsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return installedUserCA{}, err
	}
	for _, user := range users {
		raw, readErr := e.Host.ReadFile(SSHPrincipalsDir + "/" + user)
		if readErr != nil {
			return installedUserCA{}, readErr
		}
		names := managedLines(raw)
		slices.Sort(names)
		installed.principals[user] = names
	}
	return installed, nil
}

func renderCAKeys(keys []string) []byte {
	return []byte(managedSSHHeader + "\n" + strings.Join(keys, "\n") + "\n")
}

func renderPrincipals(names []string) []byte {
	return []byte(managedSSHHeader + "\n" + strings.Join(names, "\n") + "\n")
}

func renderUserCADropIn() []byte {
	return []byte(managedSSHHeader + "\nTrustedUserCAKeys " + SSHTrustedUserCAKeysPath + "\nAuthorizedPrincipalsFile " + SSHPrincipalsPattern + "\n")
}

func intersectKeys(installed, desired []string) []string {
	var kept []string
	for _, key := range installed {
		if slices.Contains(desired, key) {
			kept = append(kept, key)
		}
	}
	return kept
}

func intersectPrincipals(installed, desired map[string][]string) map[string][]string {
	kept := map[string][]string{}
	for user, names := range installed {
		var list []string
		for _, name := range names {
			if slices.Contains(desired[user], name) {
				list = append(list, name)
			}
		}
		if len(list) > 0 {
			kept[user] = list
		}
	}
	return kept
}

func samePrincipals(left, right map[string][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for user, names := range left {
		if !slices.Equal(names, right[user]) {
			return false
		}
	}
	return true
}

// --- changing what is installed ---------------------------------------------

// sshFiles records and, when applying, performs file changes.
type sshFiles struct {
	engine  Engine
	apply   bool
	changes []string
}

func (f *sshFiles) write(path string, data []byte, mode os.FileMode) error {
	f.changes = append(f.changes, fmt.Sprintf("write %s (%04o)", path, mode))
	if !f.apply {
		return nil
	}
	return f.engine.Host.WriteFile(path, data, mode)
}

func (f *sshFiles) remove(path string) error {
	f.changes = append(f.changes, "remove "+path)
	if !f.apply {
		return nil
	}
	return f.engine.Host.Remove(path)
}

// removeInstalled removes a file that may already be gone.
func (f *sshFiles) removeInstalled(path string) error {
	if _, err := f.engine.Host.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return f.remove(path)
}

// distrust empties the CA keys file, which denies every CA-signed login at once.
func (f *sshFiles) distrust() error {
	if _, err := f.engine.Host.Stat(SSHTrustedUserCAKeysPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return f.write(SSHTrustedUserCAKeysPath, renderCAKeys(nil), 0o644)
}

// writePrincipals makes the principals directory hold exactly the given users.
// Withdrawing goes first and one that fails does not keep the others.
func (f *sshFiles) writePrincipals(installed, desired map[string][]string) error {
	var withdrawn error
	for user := range installed {
		if _, keep := desired[user]; !keep {
			withdrawn = errors.Join(withdrawn, f.remove(SSHPrincipalsDir+"/"+user))
		}
	}
	if withdrawn != nil {
		return withdrawn
	}
	users := make([]string, 0, len(desired))
	for user := range desired {
		users = append(users, user)
	}
	sort.Strings(users)
	for _, user := range users {
		if slices.Equal(installed[user], desired[user]) {
			continue
		}
		if err := f.write(SSHPrincipalsDir+"/"+user, renderPrincipals(desired[user]), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// reloadSSHD makes a running sshd service read its configuration again. A
// socket-activated sshd (no running service) reads it per connection.
func (e Engine) reloadSSHD(ctx context.Context) error {
	if _, ok := e.toolPath("systemctl"); !ok {
		return errors.New("systemctl is not available to reload sshd")
	}
	for _, unit := range []string{"ssh", "sshd"} {
		active, _ := e.run(ctx, "systemctl", "is-active", unit)
		if strings.TrimSpace(active.Stdout) != "active" {
			continue
		}
		output, err := e.run(ctx, "systemctl", "reload", unit)
		if err != nil {
			return err
		}
		if output.ExitCode != 0 {
			return fmt.Errorf("systemctl reload %s failed: %s", unit, boundedText(output.Stderr))
		}
		return nil
	}
	return nil
}

func (e Engine) testSSHD(ctx context.Context) error {
	if err := e.Host.MkdirAll("/run/sshd", 0o755); err != nil {
		return fmt.Errorf("create the sshd privilege separation directory: %w", err)
	}
	output, err := e.run(ctx, sshdBinary, "-t")
	if err != nil {
		return fmt.Errorf("sshd -t could not run: %w", err)
	}
	if output.ExitCode != 0 {
		return fmt.Errorf("sshd rejected the configuration: %s", boundedText(output.Stderr))
	}
	return nil
}

func (e Engine) effectiveSSHD(ctx context.Context) (*sshdObservation, string) {
	return (&observation{engine: e}).sshdEffective(ctx)
}

// ApplySSHUserCATrust makes this server trust exactly the given user CA keys
// for exactly the given principals. Revocations take effect first, by
// emptying the files sshd reads at every authentication, and are never undone:
// a failed change is rolled back only to what both the previous and the new
// trust allow. A full revocation (no keys) that cannot reload sshd still holds
// and reports the pending cleanup.
func (e Engine) ApplySSHUserCATrust(ctx context.Context, caKeys []string, principals map[string][]string) (SSHAccessResult, error) {
	return e.convergeUserCA(ctx, caKeys, principals, true)
}

//nolint:gocyclo // One guarded sequence: revoke first, grant, validate, reload, read back, roll back.
func (e Engine) convergeUserCA(ctx context.Context, caKeys []string, principals map[string][]string, apply bool) (SSHAccessResult, error) {
	keys, wanted, err := NormalizeSSHUserCATrust(caKeys, principals)
	if err != nil {
		return SSHAccessResult{}, blocked("%s", err.Error())
	}
	if apply && !e.isRoot() {
		return SSHAccessResult{}, blocked("%s", rootHint("change the sshd CA trust"))
	}
	files := &sshFiles{engine: e, apply: apply}
	if len(keys) == 0 {
		return e.revokeUserCA(ctx, files)
	}
	installed, err := e.readUserCA()
	if err != nil {
		// What must be withdrawn is unknown, so nothing stays trusted.
		return SSHAccessResult{Changes: files.changes}, errors.Join(fmt.Errorf("read the installed SSH CA trust: %w", err), files.distrust())
	}
	keptKeys, keptPrincipals := intersectKeys(installed.keys, keys), intersectPrincipals(installed.principals, wanted)
	grants, pending, err := e.withdrawChanged(ctx, files, &installed, wanted, keptKeys, keptPrincipals)
	if err != nil {
		return SSHAccessResult{Changes: files.changes}, err
	}

	rollback := func() {
		if installed.hasDropIn {
			_ = e.Host.WriteFile(SSHUserCADropIn, installed.dropIn, 0o600)
		} else {
			_ = e.Host.Remove(SSHUserCADropIn)
		}
		if installed.hasKeys || len(keptKeys) > 0 {
			_ = e.Host.WriteFile(SSHTrustedUserCAKeysPath, renderCAKeys(keptKeys), 0o644)
		} else {
			_ = e.Host.Remove(SSHTrustedUserCAKeysPath)
		}
		current, readErr := e.readUserCA()
		if readErr == nil {
			_ = (&sshFiles{engine: e, apply: true}).writePrincipals(current.principals, keptPrincipals)
		}
	}
	if !installed.hasKeys || !slices.Equal(installed.keys, keys) {
		if err := files.write(SSHTrustedUserCAKeysPath, renderCAKeys(keys), 0o644); err != nil {
			rollback()
			return SSHAccessResult{Changes: files.changes}, err
		}
	}
	if err := files.writePrincipals(installed.principals, wanted); err != nil {
		rollback()
		return SSHAccessResult{Changes: files.changes}, err
	}
	if !installed.hasDropIn || !bytes.Equal(installed.dropIn, renderUserCADropIn()) {
		if err := files.write(SSHUserCADropIn, renderUserCADropIn(), 0o600); err != nil {
			rollback()
			return SSHAccessResult{Changes: files.changes}, err
		}
	}
	result := SSHAccessResult{Changes: files.changes, CleanupPending: pending}
	if !apply {
		for _, login := range agentLogins {
			if principal := grants[login.user]; principal != "" {
				if err := e.stageLogin(ctx, files, login, principal); err != nil {
					return SSHAccessResult{Changes: files.changes}, err
				}
			}
		}
		result.Changes = files.changes
		return result, nil
	}
	if err := e.testSSHD(ctx); err != nil {
		rollback()
		return result, fmt.Errorf("%w; the previous SSH CA trust was restored without any revoked key", err)
	}
	if err := e.reloadSSHD(ctx); err != nil {
		rollback()
		_ = e.reloadSSHD(ctx)
		return result, fmt.Errorf("reload sshd: %w; the previous SSH CA trust was restored without any revoked key", err)
	}
	effective, failure := e.effectiveSSHD(ctx)
	if effective == nil {
		rollback()
		_ = e.reloadSSHD(ctx)
		return result, fmt.Errorf("the new sshd configuration could not be read back (%s); the previous SSH CA trust was restored without any revoked key", failure)
	}
	if effective.values["trustedusercakeys"] == nil || effective.values["trustedusercakeys"][0] != SSHTrustedUserCAKeysPath ||
		effective.values["authorizedprincipalsfile"] == nil || effective.values["authorizedprincipalsfile"][0] != SSHPrincipalsPattern {
		rollback()
		_ = e.reloadSSHD(ctx)
		return result, errors.New("another sshd setting overrides TrustedUserCAKeys or AuthorizedPrincipalsFile; remove it so the StackKits drop-in takes effect")
	}
	for _, login := range agentLogins {
		principal := grants[login.user]
		if principal == "" {
			continue
		}
		if err := e.stageLogin(ctx, files, login, principal); err != nil {
			if login.user == operateUser {
				result.OperateFailure = err.Error()
			} else {
				result.ObserveFailure = err.Error()
			}
		}
	}
	result.Changes = files.changes
	return result, nil
}

// withdrawChanged takes away every key, principal and agent login the new trust
// does not keep, before anything is granted. When one of them cannot be taken
// away, a certificate for it would still be accepted under a kept CA key, so the
// CA keys file is emptied instead: no CA-signed login works until a repair or a
// new delivery succeeds. Plain public-key logins are not affected.
func (e Engine) withdrawChanged(ctx context.Context, files *sshFiles, installed *installedUserCA, wanted map[string][]string, keptKeys []string, keptPrincipals map[string][]string) (map[string]string, []string, error) {
	grants := map[string]string{}
	var failed error
	for _, login := range agentLogins {
		grants[login.user] = login.granted(wanted)
		delete(wanted, login.user)
		failed = errors.Join(failed, files.removeInstalled(login.principalPath))
	}
	if files.apply && (len(keptKeys) < len(installed.keys) || !samePrincipals(keptPrincipals, installed.principals)) {
		if installed.hasKeys {
			failed = errors.Join(failed, files.write(SSHTrustedUserCAKeysPath, renderCAKeys(keptKeys), 0o644))
		}
		failed = errors.Join(failed, files.writePrincipals(installed.principals, keptPrincipals))
		installed.principals = keptPrincipals
	}
	if failed != nil {
		return nil, nil, fmt.Errorf("a withdrawn SSH access could not be removed, so no CA key is trusted until it is: %w", errors.Join(failed, files.distrust()))
	}
	// The principals are gone, so what is left of either login admits nobody.
	var pending []string
	if grants[observeUser] == "" {
		pending = append(pending, e.withdrawObserveSandbox(ctx, files)...)
	}
	if grants[operateUser] == "" {
		pending = append(pending, e.withdrawOperateUnits(ctx, files)...)
	}
	return grants, pending, nil
}

// revokeUserCA removes the CA trust. The keys file is emptied before anything
// else is read or removed: sshd, both launchers and the repair root side read it
// at every use, so that alone denies every CA-signed login. Each further step is
// tried whatever the others did; what is left is reported as pending cleanup,
// which host security repair retries.
func (e Engine) revokeUserCA(ctx context.Context, files *sshFiles) (SSHAccessResult, error) {
	var pending []string
	leave := func(what string, err error) {
		if err != nil {
			pending = append(pending, what+": "+err.Error())
		}
	}
	_, statErr := e.Host.Stat(SSHTrustedUserCAKeysPath)
	hasKeys := !errors.Is(statErr, fs.ErrNotExist)
	var trusted error
	if hasKeys {
		if trusted = files.distrust(); trusted != nil {
			// Without the file nothing is trusted either.
			if trusted = files.remove(SSHTrustedUserCAKeysPath); trusted == nil {
				hasKeys = false
			}
		}
	}
	for _, login := range agentLogins {
		leave("the "+login.name+" grant could not be removed", files.removeInstalled(login.principalPath))
	}
	pending = append(pending, e.withdrawOperateUnits(ctx, files)...)
	pending = append(pending, e.withdrawObserveSandbox(ctx, files)...)
	installed, err := e.readUserCA()
	leave("the installed SSH access cannot be read", err)
	leave("principals could not be removed", files.writePrincipals(installed.principals, nil))
	if installed.hasDropIn {
		leave("the CA trust drop-in could not be removed", files.remove(SSHUserCADropIn))
	}
	if files.apply && installed.hasDropIn {
		if err := e.testSSHD(ctx); err != nil {
			// The restored drop-in names the emptied keys file, so no CA is trusted.
			_ = e.Host.WriteFile(SSHUserCADropIn, installed.dropIn, 0o600)
			leave("sshd rejected its configuration without the CA trust drop-in, so the drop-in was kept and names the emptied CA keys file", err)
			hasKeys = false
		} else if err := e.reloadSSHD(ctx); err != nil {
			leave("sshd could not be reloaded; the running daemon still names the emptied CA keys file", err)
			hasKeys = false
		}
	}
	if hasKeys && trusted == nil {
		leave("the emptied CA keys file could not be removed", files.remove(SSHTrustedUserCAKeysPath))
	}
	result := SSHAccessResult{Changes: files.changes, CleanupPending: pending}
	if trusted != nil {
		return result, fmt.Errorf("the SSH CA trust could not be taken away: %w", trusted)
	}
	return result, nil
}
