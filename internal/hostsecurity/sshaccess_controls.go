package hostsecurity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// --- observation ----------------------------------------------------------------

func (o *observation) sshAccess(ctx context.Context) []Control {
	state := o.options.SSHAccess
	if state == nil {
		return nil
	}
	var controls []Control
	if control, ok := o.sshUserCA(ctx, *state); ok {
		controls = append(controls, control)
	}
	if control, ok := o.sshHostCertificate(ctx, *state); ok {
		controls = append(controls, control)
	}
	return controls
}

//nolint:gocyclo // One linear judgment over each way the CA trust can differ.
func (o *observation) sshUserCA(ctx context.Context, state SSHAccessState) (Control, bool) {
	c := o.control(ControlSSHUserCA, "sshd trusts the owner's SSH user CA for exactly the delivered principals, and nothing once it is revoked",
		Remediation{Capability: RemediationAutomatic, Action: "stackkit host security repair --apply --control " + ControlSSHUserCA})
	installed, err := o.engine.readUserCA()
	if err != nil {
		return o.unknown(c, "the installed SSH CA trust cannot be read: "+err.Error()), true
	}
	if state.Failure != "" {
		// Without readable custody the control only reports StackKits files
		// that exist; a host that never received SSH access stays unchanged.
		if !installed.any() {
			return Control{}, false
		}
		return o.unknown(c, "the recorded SSH access cannot be read: "+state.Failure), true
	}
	keys, principals, normalizeErr := NormalizeSSHUserCATrust(state.Desired.CAKeys, state.Desired.Principals)
	if normalizeErr != nil {
		c.Remediation = Remediation{Capability: RemediationManual, Action: "deliver the SSH CA trust again (ssh-ca-trust)"}
		return o.finish(c, StateDrifted, "the recorded SSH CA trust is invalid", normalizeErr.Error()), true
	}
	for _, login := range agentLogins {
		delete(principals, login.user)
	}
	if len(state.CleanupPending) > 0 {
		c.ReasonCode = ReasonSSHCleanupPending
		return o.finish(c, StateDrifted, "an SSH CA revocation is not fully cleaned up", strings.Join(state.CleanupPending, "; ")), true
	}
	if len(keys) == 0 {
		if installed.any() {
			return o.finish(c, StateDrifted, "StackKits SSH CA trust files are installed", "the SSH CA trust was revoked or never delivered, but its files remain"), true
		}
		// Removing our first-match drop-in can expose another CA trust source.
		// Check sshd's effective policy even when our files are already gone.
		effective, failure := o.sshdEffective(ctx)
		if effective == nil {
			if !state.Recorded {
				return Control{}, false
			}
			return o.unknown(c, failure), true
		}
		for _, setting := range []string{"trustedusercakeys", "authorizedprincipalsfile"} {
			if value := effective.first(setting); value != "" && value != "none" {
				c.Remediation = Remediation{Capability: RemediationManual, Action: "review and remove the sshd " + setting + " setting outside StackKits custody"}
				return o.finish(c, StateDrifted, setting+" "+value, "sshd retains SSH CA trust or principals outside StackKits custody after trust was revoked or never delivered"), true
			}
		}
		if !state.Recorded {
			return Control{}, false
		}
		return o.finish(c, StateCompliant, "no StackKits SSH CA trust is installed", ""), true
	}
	switch {
	case !slices.Equal(installed.keys, keys):
		return o.finish(c, StateDrifted, fmt.Sprintf("%d CA keys installed", len(installed.keys)), "the installed CA keys differ from the delivered trust"), true
	case !samePrincipals(installed.principals, principals):
		return o.finish(c, StateDrifted, "principals differ", "the installed principals differ from the delivered trust"), true
	case !installed.hasDropIn || !bytes.Equal(installed.dropIn, renderUserCADropIn()):
		return o.finish(c, StateDrifted, "the CA trust drop-in is missing or changed", "sshd is not pointed at the StackKits CA trust"), true
	}
	effective, failure := o.sshdEffective(ctx)
	if effective == nil {
		return o.unknown(c, failure), true
	}
	if effective.first("trustedusercakeys") != strings.ToLower(SSHTrustedUserCAKeysPath) || effective.first("authorizedprincipalsfile") != strings.ToLower(SSHPrincipalsPattern) {
		return o.finish(c, StateDrifted, "trustedusercakeys "+effective.first("trustedusercakeys"), "another sshd setting overrides the StackKits CA trust"), true
	}
	users := make([]string, 0, len(principals))
	for user := range principals {
		users = append(users, user)
	}
	sort.Strings(users)
	return o.finish(c, StateCompliant, fmt.Sprintf("%d CA key(s) trusted for %s", len(keys), strings.Join(users, ", ")), ""), true
}

//nolint:gocyclo // One linear judgment over each way the host certificate can be wrong.
func (o *observation) sshHostCertificate(ctx context.Context, state SSHAccessState) (Control, bool) {
	c := o.control(ControlSSHHostCertificate, "sshd presents a valid host certificate for this server's host key",
		Remediation{Capability: RemediationAutomatic, Action: "stackkit host security repair --apply --control " + ControlSSHHostCertificate})
	renew := Remediation{Capability: RemediationManual, Action: "deliver a renewed host certificate (ssh-host-certificate)"}
	dropIn, dropInErr := o.engine.Host.ReadFile(SSHHostCertificateDropIn)
	if state.Failure != "" {
		if dropInErr != nil {
			return Control{}, false
		}
		return o.unknown(c, "the recorded SSH access cannot be read: "+state.Failure), true
	}
	installedPath := ""
	if dropInErr == nil {
		installedPath = hostCertificateDropInPath(dropIn)
	}
	desired := state.Desired.HostCertificate
	if desired == "" {
		if dropInErr != nil {
			return Control{}, false
		}
		return o.finish(c, StateDrifted, "a StackKits host certificate is installed at "+installedPath, "custody holds no host certificate for this server"), true
	}
	cert, canonical, err := parseHostCertificate(desired)
	if err != nil {
		c.Remediation = renew
		return o.finish(c, StateDrifted, "the recorded host certificate is invalid", err.Error()), true
	}
	now := o.now()
	validAfter, validBefore := certificateTime(cert.ValidAfter), certificateTime(cert.ValidBefore)
	switch {
	case !now.Before(validBefore):
		c.Remediation, c.ReasonCode = renew, ReasonHostCertificateExpired
		return o.finish(c, StateDrifted, "expired at "+validBefore.Format(time.RFC3339), "the host certificate expired"), true
	case now.Before(validAfter):
		c.Remediation = renew
		return o.finish(c, StateDrifted, "valid only from "+validAfter.Format(time.RFC3339), "the host certificate is not valid yet"), true
	}
	if installedPath == "" {
		return o.finish(c, StateDrifted, "no host certificate drop-in", "sshd is not pointed at the StackKits host certificate"), true
	}
	installed, readErr := o.engine.Host.ReadFile(installedPath)
	if readErr != nil || strings.TrimSpace(string(installed)) != canonical {
		return o.finish(c, StateDrifted, "the installed host certificate differs", "the file at "+installedPath+" is not the recorded host certificate"), true
	}
	if public, err := o.engine.Host.ReadFile(strings.TrimSuffix(installedPath, "-cert.pub") + ".pub"); err == nil {
		key, _, _, _, parseErr := ssh.ParseAuthorizedKey(public)
		if parseErr != nil || !bytes.Equal(key.Marshal(), cert.Key.Marshal()) {
			c.Remediation, c.ReasonCode = renew, ReasonHostCertificateNotForKey
			return o.finish(c, StateDrifted, "the host key changed", "the host certificate certifies a different key than the host key beside it"), true
		}
	}
	effective, failure := o.sshdEffective(ctx)
	if effective == nil {
		return o.unknown(c, failure), true
	}
	if !slices.Contains(effective.values["hostcertificate"], installedPath) {
		return o.finish(c, StateDrifted, "sshd does not load "+installedPath, "another sshd setting keeps the host certificate from loading"), true
	}
	observed := fmt.Sprintf("valid until %s for %s", validBefore.Format(time.RFC3339), strings.Join(cert.ValidPrincipals, ", "))
	if lifetime := validBefore.Sub(validAfter); validBefore.Sub(now) < lifetime/hostCertificateRenewShare {
		c.Remediation, c.ReasonCode = renew, ReasonHostCertificateExpiring
		return o.finish(c, StateDrifted, observed, "less than a fifth of the host certificate's lifetime remains"), true
	}
	return o.finish(c, StateCompliant, observed, ""), true
}

// --- repair -------------------------------------------------------------------

func (r *repairer) sshAccessDesired() (*SSHAccessState, error) {
	state := r.options.SSHAccess
	if state == nil {
		return nil, blocked("the recorded SSH access was not loaded, so there is nothing to reinstall from")
	}
	if state.Failure != "" {
		return nil, blocked("the recorded SSH access cannot be read: %s", state.Failure)
	}
	return state, nil
}

func (r *repairer) repairSSHUserCA(ctx context.Context, control string) error {
	state, err := r.sshAccessDesired()
	if err != nil {
		return err
	}
	result, err := r.engine.convergeUserCA(ctx, state.Desired.CAKeys, state.Desired.Principals, r.apply)
	r.changes = append(r.changes, result.Changes...)
	if err != nil {
		return err
	}
	if control == ControlSSHObserve && result.ObserveFailure != "" {
		return errors.New(result.ObserveFailure)
	}
	if control == ControlSSHOperate && result.OperateFailure != "" {
		return errors.New(result.OperateFailure)
	}
	if len(result.CleanupPending) > 0 {
		return errors.New(strings.Join(result.CleanupPending, "; "))
	}
	if len(state.CleanupPending) > 0 {
		// What was pending is sshd reading the cleaned-up configuration.
		r.changes = append(r.changes, "run sshd -t", "reload sshd")
		if r.apply {
			if err := r.engine.testSSHD(ctx); err != nil {
				return err
			}
			return r.engine.reloadSSHD(ctx)
		}
	}
	return nil
}

func (r *repairer) repairSSHHostCertificate(ctx context.Context) error {
	state, err := r.sshAccessDesired()
	if err != nil {
		return err
	}
	result, err := r.engine.convergeHostCertificate(ctx, state.Desired.HostCertificate, state.HostNames, r.apply)
	r.changes = append(r.changes, result.Changes...)
	return err
}
