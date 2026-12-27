package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
)

// vpnStopRuntime stops the add-on's containers and drops its guard whatever
// else failed, so a tool never keeps running without its opt-in.
func vpnStopRuntime(ctx context.Context, h vpnHost) []error {
	var errs []error
	if _, err := os.Stat(h.composeFile()); err == nil {
		if err := vpnCompose(ctx, h, "down", "--remove-orphans"); err != nil {
			errs = append(errs, fmt.Errorf("stop the containers: %w", err))
		}
	}
	for _, name := range []string{vpnHeadscaleContainer, vpnNodeContainer, vpnNewtContainer} {
		if _, err := homeOverlayRun(ctx, "docker", "inspect", "-f", "{{.Id}}", name); err == nil {
			if _, err := homeOverlayRun(ctx, "docker", "rm", "-f", name); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
			}
		}
	}
	if err := removeVPNGuard(ctx); err != nil {
		errs = append(errs, err)
	}
	return errs
}

// applyVPNNodeGuard confines the Tailscale node's interface: only the bound
// peers of active devices pass beyond the peer service.
func applyVPNNodeGuard(ctx context.Context, root, tool string) error {
	sources, err := identity.HomeVPNBoundAddresses(root, tool, time.Now().UTC())
	if err != nil {
		return err
	}
	return applyVPNGuard(ctx, root, vpnGuardSpec{iface: vpnNodeInterface, restricted: true, sources: sources})
}

// ---- Compose runtime shared by the container tools --------------------------

func (h vpnHost) composeFile() string { return h.dir("compose.yaml") }

func vpnCompose(ctx context.Context, h vpnHost, args ...string) error {
	full := append([]string{"compose", "-p", vpnComposeProject, "-f", h.composeFile()}, args...)
	_, err := homeOverlayRun(ctx, "docker", full...)
	return err
}

// writeVPNPrivateFile writes a 0600 file below the add-on's custody.
func writeVPNPrivateFile(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".vpn-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err = temp.Chmod(0o600); err == nil {
		_, err = temp.Write(raw)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// envFile renders KEY=value lines; values are checked to one line.
func envFile(values map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var out bytes.Buffer
	for _, key := range keys {
		if strings.ContainsAny(values[key], "\n\r\x00") {
			return nil, fmt.Errorf("VPN add-on: %s holds a line break", key)
		}
		fmt.Fprintf(&out, "%s=%s\n", key, values[key])
	}
	return out.Bytes(), nil
}

// vpnNodeService is the Authority's Tailscale node: kernel networking on the
// standard interface (the host firewall's overlay trust names it), the site
// address as its one route, no DNS takeover.
func vpnNodeService(h vpnHost, image, extraArgs string, caMounted bool) string {
	// The host's netfilter backend decides (nftables on Ubuntu 26.04; the
	// image's legacy iptables cannot initialize there).
	environment := "      TS_STATE_DIR: /var/lib/tailscale\n      TS_USERSPACE: \"false\"\n      TS_ACCEPT_DNS: \"false\"\n      TS_DEBUG_FIREWALL_MODE: auto\n" +
		"      TS_HOSTNAME: stackkit-authority\n      TS_ROUTES: " + h.site.String() + "/32\n" +
		// A fixed port the Owner can forward for direct paths.
		"      TS_TAILSCALED_EXTRA_ARGS: --port=41641\n"
	if extraArgs != "" {
		environment += "      TS_EXTRA_ARGS: \"" + extraArgs + "\"\n"
	}
	volumes := "      - " + h.dir("node", "state") + ":/var/lib/tailscale\n"
	if caMounted {
		environment += "      SSL_CERT_FILE: /etc/stackkit-vpn/ca.pem\n"
		volumes += "      - " + h.dir("ca.pem") + ":/etc/stackkit-vpn/ca.pem:ro\n"
	}
	return "  node:\n    image: " + image + "\n    container_name: " + vpnNodeContainer + "\n    network_mode: host\n    restart: unless-stopped\n" +
		"    cap_add: [NET_ADMIN, NET_RAW]\n    devices: [\"/dev/net/tun:/dev/net/tun\"]\n" +
		"    env_file: [" + h.dir("node.env") + "]\n    environment:\n" + environment + "    volumes:\n" + volumes
}

// requireVPNNodeInterfaceFree refuses a host that already runs its own
// Tailscale: two tailscaled on one host fight over the interface, routing
// table 52 and the ts-input and ts-forward chains.
func requireVPNNodeInterfaceFree(ctx context.Context) error {
	if _, err := homeOverlayRun(ctx, "ip", "link", "show", "dev", vpnNodeInterface); err != nil {
		return nil
	}
	if out, err := homeOverlayRun(ctx, "docker", "inspect", "-f", "{{.State.Running}}", vpnNodeContainer); err == nil && strings.TrimSpace(string(out)) == "true" {
		return nil
	}
	return errors.New("VPN add-on: this host already runs Tailscale (" + vpnNodeInterface + " exists); the Headscale and Tailscale tools need the host's Tailscale node for the add-on alone")
}

// ensureVPNNodeKey writes the node's single-use join key into its env file
// only while the node has no state yet; a registered node never needs it.
func ensureVPNNodeKey(h vpnHost, mint func() (string, error)) error {
	entries, err := os.ReadDir(h.dir("node", "state"))
	if err == nil && len(entries) > 0 {
		return writeVPNPrivateFile(h.dir("node.env"), []byte{})
	}
	if err := os.MkdirAll(h.dir("node", "state"), 0o700); err != nil {
		return err
	}
	key, err := mint()
	if err != nil {
		return err
	}
	env, err := envFile(map[string]string{"TS_AUTHKEY": key})
	if err != nil {
		return err
	}
	return writeVPNPrivateFile(h.dir("node.env"), env)
}

// vpnLeftoversError reports entries a coordination server still holds after
// the add-on's runtime stopped; they reach nothing, so switching off goes on.
type vpnLeftoversError struct{ err error }

func (e vpnLeftoversError) Error() string {
	return "the runtime is stopped; the coordination server could not be checked or cleaned of add-on entries, which reach nothing now (" + e.err.Error() + ")"
}

func (e vpnLeftoversError) Unwrap() error { return e.err }

// ---- shared -----------------------------------------------------------------

func waitVPN(ctx context.Context, what string, ready func() bool) error {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		if ready() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("VPN add-on: %s did not become ready within 3 minutes (see docker logs)", what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
