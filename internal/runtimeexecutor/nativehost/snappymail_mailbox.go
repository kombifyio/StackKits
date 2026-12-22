package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
)

const snappyMailWorkloadModuleRef = "stackkits-snappymail-runtime"

// snappyMailNamePattern admits a lower-case DNS name or IPv4 address. Nothing
// else ever reaches the container argument list or a file name.
var snappyMailNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// snappyMailMailboxScript is the only program the setup runs in the
// SnappyMail container, as the application user. "set" keeps the previous
// domain file and disabled list, writes the new domain atomically and removes
// the domain from SnappyMail's disabled list; "revert" restores both.
const snappyMailMailboxScript = `set -eu
umask 077
data=/var/lib/snappymail/_data_/_default_
dir=$data/domains
prev=$data/stackkit-mailbox-previous
case "$1" in
set)
  domain=$2
  mkdir -p "$dir"
  rm -rf "$prev"
  mkdir -m 700 "$prev"
  printf '%s\n' "$domain" > "$prev/name"
  if [ -f "$dir/$domain.json" ]; then cp -p "$dir/$domain.json" "$prev/domain.json"; fi
  if [ -f "$dir/disabled" ]; then cp -p "$dir/disabled" "$prev/disabled"; fi
  printf '%s\n' "$3" > "$dir/.stackkit-domain.tmp"
  mv -f "$dir/.stackkit-domain.tmp" "$dir/$domain.json"
  if [ -f "$dir/disabled" ]; then
    grep -vxF "$domain" "$dir/disabled" > "$dir/.stackkit-disabled.tmp" || true
    mv -f "$dir/.stackkit-disabled.tmp" "$dir/disabled"
  fi
  ;;
revert)
  [ -d "$prev" ] || exit 0
  domain=$(cat "$prev/name")
  if [ -f "$prev/domain.json" ]; then cp -p "$prev/domain.json" "$dir/$domain.json"; else rm -f "$dir/$domain.json"; fi
  if [ -f "$prev/disabled" ]; then cp -p "$prev/disabled" "$dir/disabled"; fi
  rm -rf "$prev"
  ;;
*)
  exit 64
  ;;
esac
`

// SnappyMailServer is one validated owner mail server. Type follows
// SnappyMail's ConnectionSecurityType: 1 implicit TLS, 2 STARTTLS.
type SnappyMailServer struct {
	Host string
	Port int
	Type int
}

type snappyMailSSL struct {
	VerifyPeer         bool `json:"verify_peer"`
	VerifyPeerName     bool `json:"verify_peer_name"`
	AllowSelfSigned    bool `json:"allow_self_signed"`
	SNIEnabled         bool `json:"SNI_enabled"`
	DisableCompression bool `json:"disable_compression"`
	SecurityLevel      int  `json:"security_level"`
}

type snappyMailConnection struct {
	Host                 string        `json:"host"`
	Port                 int           `json:"port"`
	Type                 int           `json:"type"`
	Timeout              int           `json:"timeout"`
	ShortLogin           bool          `json:"shortLogin"`
	LowerLogin           bool          `json:"lowerLogin"`
	SASL                 []string      `json:"sasl"`
	SSL                  snappyMailSSL `json:"ssl"`
	DisabledCapabilities []string      `json:"disabled_capabilities,omitempty"`
	UseAuth              *bool         `json:"useAuth,omitempty"`
	SetSender            *bool         `json:"setSender,omitempty"`
	UsePHPMail           *bool         `json:"usePhpMail,omitempty"`
	Enabled              *bool         `json:"enabled,omitempty"`
}

// snappyMailDomainJSON renders SnappyMail's own domain file format with
// certificate verification enforced on both servers. The values mirror the
// upstream default domain except for the owner's servers, TLS and SMTP auth.
func snappyMailDomainJSON(imap, smtp SnappyMailServer) ([]byte, error) {
	sasl := []string{"SCRAM-SHA3-512", "SCRAM-SHA-512", "SCRAM-SHA-256", "SCRAM-SHA-1", "PLAIN", "LOGIN"}
	ssl := snappyMailSSL{VerifyPeer: true, VerifyPeerName: true, SNIEnabled: true, DisableCompression: true, SecurityLevel: 1}
	yes, no := true, false
	return json.Marshal(map[string]any{
		"IMAP": snappyMailConnection{Host: imap.Host, Port: imap.Port, Type: imap.Type, Timeout: 300, LowerLogin: true, SASL: sasl, SSL: ssl,
			DisabledCapabilities: []string{"METADATA", "OBJECTID", "PREVIEW", "STATUS=SIZE"}},
		"SMTP":      snappyMailConnection{Host: smtp.Host, Port: smtp.Port, Type: smtp.Type, Timeout: 60, LowerLogin: true, SASL: sasl, SSL: ssl, UseAuth: &yes, SetSender: &no, UsePHPMail: &no},
		"Sieve":     snappyMailConnection{Host: imap.Host, Port: 4190, Type: imap.Type, Timeout: 10, LowerLogin: true, SASL: sasl, SSL: ssl, Enabled: &no},
		"whiteList": "",
	})
}

// ConfigureStandaloneComposeSnappyMailDomain stores the owner's IMAP and SMTP
// servers as the SnappyMail domain of the mailbox address on the Mail
// workload's persistent data volume, keeping the previous domain for Revert.
// The call is closed: only the admitted SnappyMail deployment, its fixed
// component and script, a validated domain and two validated servers. No
// password is ever passed.
func ConfigureStandaloneComposeSnappyMailDomain(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, domain string, imap, smtp SnappyMailServer) error {
	if !snappyMailNamePattern.MatchString(domain) {
		return errors.New("the mailbox domain must be a lower-case DNS name")
	}
	for _, server := range []SnappyMailServer{imap, smtp} {
		if !snappyMailNamePattern.MatchString(server.Host) || server.Port < 1 || server.Port > 65535 || (server.Type != 1 && server.Type != 2) {
			return errors.New("mail servers must be DNS names or IPv4 addresses with a port and implicit TLS or STARTTLS")
		}
	}
	document, err := snappyMailDomainJSON(imap, smtp)
	if err != nil {
		return err
	}
	return runSnappyMailMailboxScript(ctx, workspace, deployment, "set", domain, string(document))
}

// RevertStandaloneComposeSnappyMailDomain restores the domain file and
// disabled list that were active before the last Configure call.
func RevertStandaloneComposeSnappyMailDomain(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) error {
	return runSnappyMailMailboxScript(ctx, workspace, deployment, "revert")
}

func runSnappyMailMailboxScript(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, operation ...string) error {
	errOutput := errors.New("mail servers belong only to the SnappyMail Mail workload")
	if deployment.ModuleRef != snappyMailWorkloadModuleRef {
		return errOutput
	}
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return err
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return errors.New("standalone Compose operations have an unexpected implementation")
	}
	project, err := o.prepare(ctx, deployment)
	if err != nil {
		return err
	}
	if err := o.verifyPersisted(project); err != nil {
		return err
	}
	if project.bundle.ModuleRef != snappyMailWorkloadModuleRef || project.bundle.EntryComponent != "snappymail" {
		return errOutput
	}
	args := []string{
		"compose", "--project-name", project.name, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"),
		"exec", "-T", "-u", "www-data", "snappymail", "/bin/sh", "-ec", snappyMailMailboxScript, "snappymail-mailbox",
	}
	args = append(args, operation...)
	if _, err := o.runner.Run(ctx, args, project.directory); err != nil {
		return fmt.Errorf("store the mail servers in the SnappyMail workload: %w", err)
	}
	return nil
}

// SnappyMailServerFrom converts a validated endpoint security mode.
func SnappyMailServerFrom(host string, port int, security string) (SnappyMailServer, error) {
	switch security {
	case "ssl":
		return SnappyMailServer{Host: host, Port: port, Type: 1}, nil
	case "starttls":
		return SnappyMailServer{Host: host, Port: port, Type: 2}, nil
	default:
		return SnappyMailServer{}, errors.New("mail server security must be ssl or starttls, got " + strconv.Quote(security))
	}
}
