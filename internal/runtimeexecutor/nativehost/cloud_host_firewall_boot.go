package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

// The kernel forgets the Cloud host ruleset at every restart. This unit loads
// it again before the network comes up. It reads root-only copies under
// hostsecurity.StateDir, never the workspace, which another account may write.
const (
	cloudHostFirewallUnitName = "stackkit-cloud-firewall.service"
	cloudHostFirewallUnitPath = "/etc/systemd/system/" + cloudHostFirewallUnitName
	cloudHostFirewallBootBase = hostsecurity.StateDir + "/cloud-firewall.nft"
	cloudHostFirewallBootEdge = hostsecurity.StateDir + "/cloud-firewall-edge.nft"
)

func cloudHostFirewallDaemonReloadArgs() []string {
	return []string{"systemctl", "daemon-reload"}
}

func cloudHostFirewallEnableArgs() []string {
	return []string{"systemctl", "enable", cloudHostFirewallUnitName}
}

// cloudHostFirewallUnit loads the base table and then the public edge chain
// the edge owner filled last. If the second load fails the table stays loaded
// and the declared sites stay closed. It has no ExecStop: the table must not
// disappear while a shutdown still has the network up. Without
// DefaultDependencies=no it would wait for the network it has to precede.
func cloudHostFirewallUnit(nft string) []byte {
	return []byte(strings.Join([]string{
		"# Managed by StackKits Cloud host security. Do not edit.",
		"[Unit]",
		"Description=StackKits Cloud host inbound firewall",
		"DefaultDependencies=no",
		"Wants=network-pre.target",
		"Before=network-pre.target docker.service containerd.service",
		"After=local-fs.target nftables.service",
		"",
		"[Service]",
		"Type=oneshot",
		"RemainAfterExit=yes",
		"ExecStart=" + nft + " -f " + cloudHostFirewallBootBase,
		"ExecStart=" + nft + " -f " + cloudHostFirewallBootEdge,
		"",
		"[Install]",
		"WantedBy=multi-user.target", "",
	}, "\n"))
}

// persistCloudHostFirewall makes the ruleset that was just read back from the
// host survive a restart. Callers write it only after the live table matched,
// so the unit never holds rules nft refused. The edge file of the last applied
// routes is kept: the edge owner replaces it in the same Apply.
func (o *osCloudHostSecurityOperations) persistCloudHostFirewall(ctx context.Context, ruleset string) error {
	nft, err := exec.LookPath("nft")
	if err != nil {
		return errors.New("required nft tooling is not installed")
	}
	if nft, err = filepath.Abs(nft); err != nil {
		return err
	}
	if err := writeCloudHostFirewallBootFile(cloudHostFirewallBootBase, []byte(ruleset), 0o600); err != nil {
		return err
	}
	if _, err := os.Lstat(cloudHostFirewallBootEdge); errors.Is(err, os.ErrNotExist) {
		if err := writeCloudHostFirewallBootFile(cloudHostFirewallBootEdge, []byte(renderCloudPublicEdgeChain(nil)), 0o600); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("observe the public edge rules of the boot firewall: %w", err)
	}
	if err := writeCloudHostFirewallBootFile(cloudHostFirewallUnitPath, cloudHostFirewallUnit(nft), 0o644); err != nil {
		return err
	}
	if _, err := o.runner.Run(ctx, cloudHostFirewallDaemonReloadArgs()); err != nil {
		return fmt.Errorf("reload systemd for the Cloud host firewall unit: %w", err)
	}
	if _, err := o.runner.Run(ctx, cloudHostFirewallEnableArgs()); err != nil {
		return fmt.Errorf("enable the Cloud host firewall at boot: %w", err)
	}
	return nil
}

// verifyCloudHostFirewallBoot proves that a restart brings back the ruleset
// that is live now.
func (o *osCloudHostSecurityOperations) verifyCloudHostFirewallBoot(ctx context.Context, ruleset string) error {
	raw, err := o.runner.Run(ctx, cloudHostSecurityIsEnabledArgs(cloudHostFirewallUnitName))
	if err != nil {
		return fmt.Errorf("observe the Cloud host firewall unit: %w", err)
	}
	if state := strings.TrimSpace(string(raw)); state != "enabled" {
		return fmt.Errorf("the Cloud host firewall would not return after a restart: %s is %q", cloudHostFirewallUnitName, state)
	}
	recorded, err := os.ReadFile(cloudHostFirewallBootBase)
	if err != nil || !bytes.Equal(recorded, []byte(ruleset)) {
		return errors.New("the Cloud host firewall loaded after a restart is not the enforced policy")
	}
	return nil
}

// writeCloudHostFirewallBootFile replaces one boot file atomically, so a power
// cut leaves the old or the new rules and never half of them.
func writeCloudHostFirewallBootFile(path string, content []byte, mode os.FileMode) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", directory, err)
	}
	staging, err := os.CreateTemp(directory, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("stage %s: %w", path, err)
	}
	defer func() { _ = os.Remove(staging.Name()) }()
	_, writeErr := staging.Write(content)
	if err := errors.Join(writeErr, staging.Chmod(mode), staging.Sync(), staging.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(staging.Name(), path); err != nil {
		return fmt.Errorf("install %s: %w", path, err)
	}
	return nil
}
