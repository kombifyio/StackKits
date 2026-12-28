package hostsecurity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// --- host certificates --------------------------------------------------------

// HostNames returns the names a host certificate for this server must carry:
// the explicit names, or the system hostname.
func (e Engine) HostNames(explicit []string) []string {
	if len(explicit) > 0 {
		return explicit
	}
	raw, err := e.Host.ReadFile("/etc/hostname")
	if err != nil {
		return nil
	}
	if name := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0]); name != "" {
		return []string{name}
	}
	return nil
}

func parseHostCertificate(line string) (*ssh.Certificate, string, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(line)))
	if err != nil || len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return nil, "", errors.New("the host certificate is not a single OpenSSH certificate line")
	}
	cert, ok := key.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.HostCert {
		return nil, "", errors.New("the host certificate is not an OpenSSH host certificate")
	}
	return cert, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert))), nil
}

// hostKeyFor finds the host key the certificate certifies among sshd's
// configured host keys.
func (e Engine) hostKeyFor(ctx context.Context, cert *ssh.Certificate) (string, error) {
	effective, failure := e.effectiveSSHD(ctx)
	if effective == nil {
		return "", fmt.Errorf("the configured host keys cannot be read: %s", failure)
	}
	want := cert.Key.Marshal()
	for _, path := range effective.values["hostkey"] {
		raw, err := e.Host.ReadFile(path + ".pub")
		if err != nil {
			continue
		}
		public, _, _, _, err := ssh.ParseAuthorizedKey(raw)
		if err == nil && bytes.Equal(public.Marshal(), want) {
			return path, nil
		}
	}
	return "", errors.New("the host certificate certifies a key this server does not hold as a host key")
}

// certificateTime converts an SSH certificate validity bound. A bound above the
// signed range (CertTimeInfinity is 2^64-1) saturates instead of wrapping into
// the past.
func certificateTime(seconds uint64) time.Time {
	if seconds > math.MaxInt64 {
		seconds = math.MaxInt64
	}
	return time.Unix(int64(seconds), 0).UTC() // #nosec G115 -- seconds is clamped to math.MaxInt64 above
}

// ValidateHostCertificate checks one host certificate for this server: an
// OpenSSH host certificate, signed, currently valid, with a finite lifetime,
// naming every host name as a principal and certifying one of sshd's
// configured host keys. It returns the canonical line and the host key path.
func (e Engine) ValidateHostCertificate(ctx context.Context, line string, hostNames []string) (string, string, error) {
	cert, canonical, err := parseHostCertificate(line)
	if err != nil {
		return "", "", err
	}
	if cert.ValidBefore == ssh.CertTimeInfinity {
		return "", "", errors.New("the host certificate never expires; a host certificate must have a finite lifetime")
	}
	names := e.HostNames(hostNames)
	if len(names) == 0 {
		return "", "", errors.New("this server's host names are unknown; name them explicitly")
	}
	checker := ssh.CertChecker{Clock: e.Host.Now}
	for _, name := range names {
		if !slices.Contains(cert.ValidPrincipals, name) {
			return "", "", fmt.Errorf("the host certificate does not name this server's host name %q", name)
		}
		if err := checker.CheckCert(name, cert); err != nil {
			return "", "", fmt.Errorf("the host certificate is not valid: %w", err)
		}
	}
	keyPath, err := e.hostKeyFor(ctx, cert)
	if err != nil {
		return "", "", err
	}
	return canonical, keyPath, nil
}

func hostCertificateDropInPath(raw []byte) string {
	for _, line := range managedLines(raw) {
		if path, ok := strings.CutPrefix(line, "HostCertificate "); ok {
			return strings.TrimSpace(path)
		}
	}
	return ""
}

// ApplySSHHostCertificate installs the host certificate beside the host key it
// certifies and points sshd at it. An empty line removes a StackKits-installed
// host certificate. A change sshd rejects or does not take is rolled back.
func (e Engine) ApplySSHHostCertificate(ctx context.Context, line string, hostNames []string) (SSHAccessResult, error) {
	return e.convergeHostCertificate(ctx, line, hostNames, true)
}

//nolint:gocyclo // One guarded sequence: validate, write, test, reload, read back, roll back.
func (e Engine) convergeHostCertificate(ctx context.Context, line string, hostNames []string, apply bool) (SSHAccessResult, error) {
	if apply && !e.isRoot() {
		return SSHAccessResult{}, blocked("%s", rootHint("change the sshd host certificate"))
	}
	previousDropIn, dropInErr := e.Host.ReadFile(SSHHostCertificateDropIn)
	hadDropIn := dropInErr == nil
	previousPath := ""
	if hadDropIn {
		previousPath = hostCertificateDropInPath(previousDropIn)
	}
	files := &sshFiles{engine: e, apply: apply}
	if line == "" {
		if !hadDropIn {
			return SSHAccessResult{}, nil
		}
		previousCert, previousCertErr := e.Host.ReadFile(previousPath)
		if err := files.remove(SSHHostCertificateDropIn); err != nil {
			return SSHAccessResult{Changes: files.changes}, err
		}
		if previousPath != "" {
			if err := files.remove(previousPath); err != nil {
				return SSHAccessResult{Changes: files.changes}, err
			}
		}
		if !apply {
			return SSHAccessResult{Changes: files.changes}, nil
		}
		if err := e.testSSHD(ctx); err != nil {
			if previousPath != "" && previousCertErr == nil {
				_ = e.Host.WriteFile(previousPath, previousCert, 0o644)
			}
			_ = e.Host.WriteFile(SSHHostCertificateDropIn, previousDropIn, 0o600)
			return SSHAccessResult{Changes: files.changes}, fmt.Errorf("%w; the previous host certificate configuration was restored", err)
		}
		return SSHAccessResult{Changes: files.changes}, e.reloadSSHD(ctx)
	}
	canonical, keyPath, err := e.ValidateHostCertificate(ctx, line, hostNames)
	if err != nil {
		return SSHAccessResult{}, blocked("%s", err.Error())
	}
	certPath := keyPath + "-cert.pub"
	previousCert, certErr := e.Host.ReadFile(certPath)
	hadCert := certErr == nil
	rollback := func() {
		if hadCert {
			_ = e.Host.WriteFile(certPath, previousCert, 0o644)
		} else {
			_ = e.Host.Remove(certPath)
		}
		if hadDropIn {
			_ = e.Host.WriteFile(SSHHostCertificateDropIn, previousDropIn, 0o600)
		} else {
			_ = e.Host.Remove(SSHHostCertificateDropIn)
		}
	}
	content := []byte(canonical + "\n")
	if !hadCert || !bytes.Equal(previousCert, content) {
		if err := files.write(certPath, content, 0o644); err != nil {
			rollback()
			return SSHAccessResult{Changes: files.changes}, err
		}
	}
	if !hadDropIn || !bytes.Equal(previousDropIn, renderHostCertificateDropIn(certPath)) {
		if err := files.write(SSHHostCertificateDropIn, renderHostCertificateDropIn(certPath), 0o600); err != nil {
			rollback()
			return SSHAccessResult{Changes: files.changes}, err
		}
	}
	result := SSHAccessResult{Changes: files.changes, HostCertificatePath: certPath}
	if !apply {
		return result, nil
	}
	if err := e.testSSHD(ctx); err != nil {
		rollback()
		return result, fmt.Errorf("%w; the previous host certificate configuration was restored", err)
	}
	if err := e.reloadSSHD(ctx); err != nil {
		rollback()
		_ = e.reloadSSHD(ctx)
		return result, fmt.Errorf("reload sshd: %w; the previous host certificate configuration was restored", err)
	}
	effective, failure := e.effectiveSSHD(ctx)
	if effective == nil || !slices.Contains(effective.values["hostcertificate"], certPath) {
		rollback()
		_ = e.reloadSSHD(ctx)
		if effective == nil {
			return result, fmt.Errorf("the new sshd configuration could not be read back (%s); the previous host certificate configuration was restored", failure)
		}
		return result, errors.New("sshd does not load the installed host certificate; the previous host certificate configuration was restored")
	}
	if previousPath != "" && previousPath != certPath {
		if err := e.Host.Remove(previousPath); err != nil {
			result.CleanupPending = append(result.CleanupPending, "the previous host certificate file could not be removed: "+err.Error())
		}
	}
	return result, nil
}

func renderHostCertificateDropIn(path string) []byte {
	return []byte(managedSSHHeader + "\nHostCertificate " + path + "\n")
}
