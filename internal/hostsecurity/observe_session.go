package hostsecurity

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	observeUser          = "stackkit-observe"
	observeProfile       = "stackkit.observe/v1"
	installedCLI         = "/usr/local/bin/stackkit"
	managedCLI           = "/app/.stackkit/bin/stackkit"
	observeShell         = "/usr/local/libexec/stackkit-observe"
	observePrincipalPath = SSHAccessDir + "/observe-principal"
	observeDropIn        = "/etc/ssh/sshd_config.d/00-stackkit-observe.conf"
	observeHome          = "/nonexistent"
	observeCommand       = "stackkit-observe"
	observeAuthorize     = "--observe-authorize"
)

var observePrincipalPattern = regexp.MustCompile(`^observe-[0-9a-f]{64}$`)

// sessionKeyID is the key ID kombify Vault signs into a certificate of an agent
// login: the CA item and signing operation, then the receipt's operation and the
// SHA-256 of the exact command that receipt recorded. The signer takes both from
// the receipt, so a certificate is good for that one command.
var sessionKeyID = regexp.MustCompile(`^wallet:itm_[a-z2-7]{26}:agent:sign:[0-9a-f-]{36}:([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}):([0-9a-f]{64})$`)

// recordedSession is what a certificate was signed for.
type recordedSession struct{ operation, digest string }

func sessionOf(cert *ssh.Certificate) (recordedSession, bool) {
	if cert == nil {
		return recordedSession{}, false
	}
	parts := sessionKeyID.FindStringSubmatch(cert.KeyId)
	if parts == nil {
		return recordedSession{}, false
	}
	return recordedSession{operation: parts[1], digest: parts[2]}, true
}

// admits reports that the certificate was signed for exactly these bytes.
func (s recordedSession) admits(command string) bool {
	return s.digest == fmt.Sprintf("%x", sha256.Sum256([]byte(command)))
}

// AgentLoginEntrypoint serves the hidden invocations of the reserved agent
// logins: sshd's principals command, the two launchers and the operate root side.
func AgentLoginEntrypoint(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	if len(args) == 1 && args[0] == operateServe {
		return serveOperate(), true
	}
	for _, login := range agentLogins {
		switch args[0] {
		case login.authorize:
			return login.printPrincipal(args[1:]), true
		case login.shell:
			return login.launch(args[1:]), true
		}
	}
	return 0, false
}

func (l agentLogin) printPrincipal(args []string) int {
	if len(args) != 2 || args[0] != ssh.CertAlgoED25519v01 || os.Geteuid() <= 0 {
		return 1
	}
	cert := l.admittedCertificate(args[1])
	if cert == nil {
		return 1
	}
	if _, err := fmt.Fprintln(os.Stdout, "restrict "+cert.ValidPrincipals[0]); err != nil {
		return 1
	}
	return 0
}

// launch is the account's shell. It runs unprivileged, admits the certificate
// of this very SSH session again and hands over the one command.
func (l agentLogin) launch(args []string) int {
	if os.Geteuid() <= 0 {
		return 1
	}
	if slices.Equal(args, []string{"--probe"}) {
		if l.user == operateUser {
			return requestOperate(operateRequest{Probe: true})
		}
		return runObserveSandbox(observeProbe)
	}
	command := os.Getenv("SSH_ORIGINAL_COMMAND")
	if !slices.Equal(args, []string{"-c", l.command}) || !validAgentCommand(command) {
		return 1
	}
	authPath := os.Getenv("SSH_USER_AUTH")
	if !strings.HasPrefix(authPath, "/tmp/sshauth.") || strings.Contains(authPath[len("/tmp/sshauth."):], "/") {
		return 1
	}
	auth := strings.Fields(readObserveFile(authPath, 17000))
	if len(auth) != 3 || auth[0] != "publickey" || auth[1] != ssh.CertAlgoED25519v01 {
		return 1
	}
	if session, ok := sessionOf(l.admittedCertificate(auth[2])); !ok || !session.admits(command) {
		return 1
	}
	if l.user == operateUser {
		return requestOperate(operateRequest{Certificate: auth[2], Command: command})
	}
	return runObserveSandbox(command)
}

func validAgentCommand(command string) bool {
	return strings.TrimSpace(command) != "" && len(command) <= 4096
}

func readObserveFile(path string, limit int64) string {
	file, err := os.Open(path) // #nosec G703 -- every caller passes a fixed constant path or SSH_USER_AUTH, which the caller admits only when it starts with /tmp/sshauth. and has no further slash
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return ""
	}
	return string(data)
}

// admittedCertificate returns the certificate when the installed CA signed it
// for exactly the installed principal and it is valid now.
func (l agentLogin) admittedCertificate(encoded string) *ssh.Certificate {
	if len(encoded) > 16384 {
		return nil
	}
	blob, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil
	}
	key, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return nil
	}
	principal := strings.TrimSpace(readObserveFile(l.principalPath, 128))
	if !l.certificateOK(key, principal, time.Now()) {
		return nil
	}
	cert := key.(*ssh.Certificate)
	for _, line := range managedLines([]byte(readObserveFile(SSHTrustedUserCAKeysPath, 32768))) {
		caKey, _, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || len(options) != 0 || !slices.Equal(caKey.Marshal(), cert.SignatureKey.Marshal()) {
			continue
		}
		checker := ssh.CertChecker{SupportedCriticalOptions: []string{"source-address"}}
		if checker.CheckCert(principal, cert) == nil {
			return cert
		}
	}
	return nil
}

func (l agentLogin) certificateOK(key ssh.PublicKey, principal string, now time.Time) bool {
	cert, ok := key.(*ssh.Certificate)
	if !ok || cert.Type() != ssh.CertAlgoED25519v01 || cert.CertType != ssh.UserCert ||
		!l.principal.MatchString(principal) || !slices.Equal(cert.ValidPrincipals, []string{principal}) ||
		len(cert.Extensions) != 0 || cert.ValidBefore <= cert.ValidAfter || cert.ValidBefore-cert.ValidAfter > 120 {
		return false
	}
	if _, ok := sessionOf(cert); !ok {
		return false
	}
	for option := range cert.CriticalOptions {
		if option != "source-address" {
			return false
		}
	}
	seconds := now.Unix()
	return seconds >= 0 && cert.ValidAfter <= uint64(seconds) && uint64(seconds) < cert.ValidBefore // #nosec G115 -- seconds >= 0 is checked first in the same expression
}

const observeProbe = `
set -eu
test -n "$(head -n 1 /host/cpuinfo)"
printf ready > /scratch/check
test "$(cat /scratch/check)" = ready
if (printf drift > /host/stackkit-observe-drift-probe) 2>/scratch/write-error; then exit 1; fi
printf 'write refused\n'
if cat /etc/shadow >/scratch/shadow-result 2>&1 || cat /etc/passwd >/scratch/passwd-result 2>&1; then exit 1; fi
test ! -e /run/docker.sock
printf 'protected read refused\n'
if output=$(busybox nc -w 1 127.0.0.1 1 2>&1); then exit 1; fi
case "$output" in *'Operation not permitted'*) ;; *) exit 1 ;; esac
printf 'onward connection refused\n'
`
