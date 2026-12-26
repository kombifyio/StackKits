package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	operateUser          = "stackkit-operate"
	operateProfile       = "stackkit.operate/v1"
	operateShell         = "/usr/local/libexec/stackkit-operate"
	operatePrincipalPath = SSHAccessDir + "/operate-principal"
	operateDropIn        = "/etc/ssh/sshd_config.d/00-stackkit-operate.conf"
	operateCommand       = "stackkit-operate"
	operateAuthorize     = "--operate-authorize"
	operateServe         = "--operate-serve"
	operateBash          = "/bin/bash"
	operateSocket        = "/run/stackkit-operate.sock"
	operateUsed          = "/run/stackkit-operate"
	operateSocketName    = "stackkit-operate.socket"
	operateInstances     = "stackkit-operate@*.service"
	operateSocketPath    = "/etc/systemd/system/" + operateSocketName
	operateServicePath   = "/etc/systemd/system/stackkit-operate@.service"
	operateProbeLines    = "root repair ready\ncustody read refused\nunmount refused\nonward connection refused\n"
	hiddenPathsKey       = "InaccessiblePaths="
)

// certificateLifetime is what the signer grants from the moment it signs. It
// backdates the start by the same time, so the encoded window is 120 s.
const certificateLifetime = 60 * time.Second

// clockDifference is how far the signer's clock may be ahead of this server's:
// the backdating lets a certificate in up to that point.
const clockDifference = 60 * time.Second

// signedBeforeStart reports a certificate that may have been signed, and used,
// before this server started at the given moment. The signer's clock wrote the
// certificate and this server's the start, so the difference between them counts
// against the certificate.
func signedBeforeStart(cert *ssh.Certificate, start time.Time) bool {
	return certificateTime(cert.ValidBefore).Add(-certificateLifetime).Before(start.Add(clockDifference))
}

// claimSession records that a receipt's certificate is used and fails when it
// already was. The exclusive create decides between two connections at once.
func claimSession(directory, operation string, serial uint64, now time.Time) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("the record of used certificates is not available: %w", err)
	}
	for _, entry := range entries {
		// No certificate is valid for longer than two minutes.
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > 10*time.Minute {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
	record, err := os.OpenFile(filepath.Join(directory, operation), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- operation is a UUID from the signed key ID
	if errors.Is(err, fs.ErrExist) {
		return errors.New("the certificate was already used")
	}
	if err != nil {
		return fmt.Errorf("the use of the certificate cannot be recorded: %w", err)
	}
	_, writeErr := fmt.Fprintf(record, "%d\n", serial)
	return errors.Join(writeErr, record.Close())
}

var operatePrincipalPattern = regexp.MustCompile(`^operate-[0-9a-f]{64}$`)

// operateRequest is what the unprivileged launcher hands to the root side, with
// its three standard streams attached to the same message.
type operateRequest struct {
	Probe       bool   `json:"probe,omitempty"`
	Certificate string `json:"certificate,omitempty"`
	Command     string `json:"command,omitempty"`
}

type operateReply struct {
	Exit int `json:"exit"`
}

// operateHidden is what a repair session does not see: custody, delivery and
// identity keys, Guard state, application secrets and the container engines.
// Homes and /root are hidden by ProtectHome.
var operateHidden = []string{
	"/etc/homelab", "/etc/stackkit", "/etc/stackkit-vpn", "/etc/stackkits", "/etc/wireguard",
	"/opt/kombify", "/opt/stackkit", "/opt/stackkits",
	"/run/containerd", "/run/crio", "/run/docker", "/run/docker.sock", "/run/homelab-guard", "/run/homelab-guard-executor.sock",
	"/run/homelab-guard-terminal", "/run/homelab-guard-terminal.sock", "/run/homelab-ril", "/run/podman", "/run/secrets",
	"/run/stackkit", "/run/stackkit-homekit", "/run/stackkit-identity-signer", "/run/stackkit-server",
	"/var/lib/containerd", "/var/lib/containers", "/var/lib/docker", "/var/lib/homelab", "/var/lib/homelab-guard-executor",
	"/var/lib/kombify", "/var/lib/stackkit", "/var/lib/stackkit-identity", "/var/lib/stackkit-server", "/var/lib/stackkits",
}

// operateReadOnly are the platform's own programs and units, the sshd drop-ins
// with the SSH grant, and the usual places of a person's data disks.
var operateReadOnly = []string{
	SSHAccessDir, "/etc/ssh/sshd_config.d", installedCLI, filepath.Dir(filepath.Dir(managedCLI)), observeShell, operateShell, operateSocketPath, operateServicePath,
	"/usr/local/bin/homelab", "/usr/local/bin/stackkit-server", "/usr/local/libexec/homelab-stackkit-operations",
	"/usr/local/lib/kombify", "/usr/local/lib/stackkit",
	// Data disks: a repair sees how full they are and changes nothing on them.
	"/media", "/mnt", "/srv",
	"/etc/systemd/system/homelab-agent.service", "/etc/systemd/system/homelab-guard-executor.socket", "/etc/systemd/system/homelab-guard-executor@.service",
	"/etc/systemd/system/homelab-guard-terminal.socket", "/etc/systemd/system/homelab-guard-terminal@.service",
}

const operateSocketUnit = managedSSHHeader + `
[Unit]
Description=StackKits repair session socket

[Socket]
ListenStream=` + operateSocket + `
SocketUser=` + operateUser + `
SocketGroup=` + operateUser + `
SocketMode=0600
Accept=yes
MaxConnections=8
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
`

// operateServiceUnit is the fence around one repair command (ADR-0058). It is
// root, so the fence stops direct access and accidents, not a command that asks
// systemd to run something outside it. Three choices carry the direct part:
//   - without CAP_SYS_ADMIN nothing can be unmounted, without CAP_SYS_PTRACE
//     /proc/<pid>/root of a more privileged process stays closed, and without
//     CAP_DAC_READ_SEARCH a hidden file cannot be opened by its handle;
//   - no block devices, so a hidden file cannot be read from the raw disk;
//   - ProtectControlGroups keeps a command from leaving the cgroup its
//     network rule is attached to.
//
// RuntimeDirectory holds the used certificates and outlives each session, so a
// restart of the unit forgets none. ExitType=cgroup keeps the fence around work
// left in the background until it ends or RuntimeMaxSec does. NoNewPrivileges,
// ProtectSystem and RestrictSUIDSGID stay off because dpkg needs what they
// forbid.
const operateServiceUnit = managedSSHHeader + `
[Unit]
Description=StackKits repair session %i
CollectMode=inactive-or-failed

[Service]
Type=exec
ExitType=cgroup
ExecStart=` + installedCLI + ` ` + operateServe + `
StandardInput=socket
StandardOutput=null
StandardError=journal
RuntimeDirectory=stackkit-operate
RuntimeDirectoryMode=0700
RuntimeDirectoryPreserve=yes
RuntimeMaxSec=900
TimeoutStopSec=10
KillMode=control-group
OOMScoreAdjust=500
CapabilityBoundingSet=~CAP_SYS_ADMIN CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SYS_MODULE CAP_SYS_RAWIO CAP_SYS_BOOT CAP_MKNOD CAP_BPF CAP_PERFMON CAP_CHECKPOINT_RESTORE CAP_MAC_ADMIN CAP_MAC_OVERRIDE
PrivateDevices=yes
DevicePolicy=closed
ProtectHome=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
ProtectClock=yes
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
SystemCallArchitectures=native
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
IPAddressDeny=any
IPAddressAllow=localhost
`

func (e Engine) renderOperateService(hostKeys []string) []byte {
	hidden := slices.Clone(operateHidden)
	for _, key := range hostKeys {
		hidden = append(hidden, filepath.Clean(key))
	}
	if workspace := filepath.Clean(e.Workspace); filepath.IsAbs(workspace) && !hiddenFromRepair(workspace) {
		hidden = append(hidden, filepath.Join(workspace, ".stackkit"))
	}
	slices.Sort(hidden)
	unit := strings.Replace(operateServiceUnit, installedCLI, e.agentCLI(), 1)
	for _, path := range slices.Compact(hidden) {
		unit += hiddenPathsKey + "-" + path + "\n"
	}
	for _, path := range operateReadOnly {
		unit += "ReadOnlyPaths=-" + path + "\n"
	}
	return []byte(unit)
}

// hideableHostKeys refuses a host key the fence could not name.
func hideableHostKeys(hostKeys []string) error {
	for _, key := range hostKeys {
		if !filepath.IsAbs(key) || strings.ContainsAny(key, " \t%\"'\\") {
			return fmt.Errorf("operate needs every sshd HostKey as a plain absolute path, not %q", key)
		}
	}
	return nil
}

func hiddenFromRepair(path string) bool {
	return slices.ContainsFunc(append([]string{"/home", "/root"}, operateHidden...), func(root string) bool {
		return path == root || strings.HasPrefix(path, root+"/")
	})
}

// stageOperateUnits installs the socket and the fence and starts the socket.
func (e Engine) stageOperateUnits(ctx context.Context, files *sshFiles) error {
	effective, failure := e.effectiveSSHD(ctx)
	if effective == nil {
		if files.apply {
			return errors.New(failure)
		}
		effective = &sshdObservation{}
	}
	if err := hideableHostKeys(effective.values["hostkey"]); err != nil {
		return err
	}
	if err := files.write(operateServicePath, e.renderOperateService(effective.values["hostkey"]), 0o644); err != nil {
		return err
	}
	if err := files.write(operateSocketPath, []byte(operateSocketUnit), 0o644); err != nil {
		return err
	}
	files.changes = append(files.changes, "enable "+operateSocketName)
	if !files.apply {
		return nil
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", operateSocketName}, {"restart", operateSocketName}} {
		output, err := e.run(ctx, "systemctl", args...)
		if err != nil {
			return err
		}
		if output.ExitCode != 0 {
			return fmt.Errorf("systemctl %s failed: %s", strings.Join(args, " "), boundedText(output.Stderr))
		}
	}
	return nil
}

// withdrawOperateUnits ends running repair sessions and removes the root side.
// It tries every step whatever the others did and returns what is still there.
func (e Engine) withdrawOperateUnits(ctx context.Context, files *sshFiles) []string {
	traces := []string{operateShell, operateSocketPath, operateServicePath, operateSocket}
	if !slices.ContainsFunc(traces, func(path string) bool { _, err := e.Host.Stat(path); return !errors.Is(err, fs.ErrNotExist) }) {
		return nil
	}
	if files.apply {
		_, _ = e.run(ctx, "systemctl", "disable", "--now", operateSocketName)
		_, _ = e.run(ctx, "systemctl", "stop", operateSocketName, operateInstances)
	}
	var pending []string
	for _, path := range []string{operateSocketPath, operateServicePath} {
		if err := files.removeInstalled(path); err != nil {
			pending = append(pending, "the repair unit could not be removed: "+err.Error())
		}
	}
	if !files.apply {
		return pending
	}
	_, _ = e.run(ctx, "systemctl", "daemon-reload")
	left, err := e.run(ctx, "systemctl", "list-units", "--plain", "--no-legend", "--state=active,activating,deactivating", operateSocketName, operateInstances)
	if err != nil || left.ExitCode != 0 {
		pending = append(pending, "systemd did not say whether a repair session still runs")
	} else if running := strings.Fields(left.Stdout); len(running) > 0 {
		pending = append(pending, running[0]+" is still active")
	}
	return pending
}
