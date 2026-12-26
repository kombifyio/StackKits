// Package remotereach runs the Cloudflare Tunnel connector of a home server
// (homelab identity target §7, §8, §14 decisions 4 and 10): kombify.me tunnel
// mode (a remotely managed tunnel under the homelab's base, its token sealed to
// this node's local custody or delivered through the kombify Wallet), or a
// tunnel in the Owner's own Cloudflare account (provisioned by Homelab from a
// token in custody, or a tunnel token the Owner supplies in Standard Mode,
// whose ingress stays in the Owner's dashboard).
//
// The connector runs the pinned cloudflared image as its own Compose project,
// joined only to the connector network, where the alias
// stackkit-remote-listener.internal is the remote router's remote entrypoint;
// the Home firewall drops everything that bridge sends to the host or a
// private address. It holds no host port, no capability and no other network.
// Its token stays in Owner custody, readable only by the connector's account,
// and is never printed, logged or written to a receipt.
//
// A homelab on its own domain has a second connector beside the Owner's: its
// sign-in name lies in kombify Me's zone, which no tunnel of another Cloudflare
// account can serve (signin.go).
package remotereach

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

const (
	// ComposeProject is the connector's Compose project.
	ComposeProject = "stackkit-remote-reach"
	// ConnectorContainer is the connector's container name.
	ConnectorContainer = "stackkit-remote-reach-connector"
	// ConnectorNetwork is the Basement core's connector network.
	ConnectorNetwork = "stackkit-remote-connector"
	// ListenerAlias is the remote listener's name on the connector network.
	ListenerAlias = "stackkit-remote-listener.internal"
	// ListenerService is the ingress every reach tunnel targets.
	ListenerService = "http://" + ListenerAlias + ":8000"

	// The cloudflared image runs as its nonroot account.
	connectorUID = 65532
	connectorGID = 65532

	stateAPIVersion = "stackkit.remote-reach/v1"
	custodyDirName  = "remote-reach"
	tokenMount      = "/run/secrets/stackkit-remote-reach-token"
	maxTokenBytes   = 8 << 10
)

// Modes of the reach tunnel.
const (
	// ModeKombifyMe is kombify.me tunnel mode with the homelab's own Me
	// registration; the token is sealed to this node's local custody.
	ModeKombifyMe = "kombify-me"
	// ModeWalletItem takes the token from a Wallet item delivered to this node
	// (a kombify account's kombify.me tunnel, or a tunnel Homelab
	// provisioned in the Owner's Cloudflare account).
	ModeWalletItem = "wallet-item"
	// ModeOwnerToken runs a tunnel token the Owner supplies (Standard Mode).
	ModeOwnerToken = "owner-token"
)

// tunnelToken is the shape of a Cloudflare Tunnel token: base64 of a JSON
// object, never anything with whitespace or a line break.
var tunnelToken = regexp.MustCompile(`^[A-Za-z0-9+/=_-]+$`)

// tunnelID is the shape of a tunnel's UUID.
var tunnelID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// State is the public record of the running reach tunnel.
type State struct {
	APIVersion   string `json:"apiVersion"`
	Mode         string `json:"mode"`
	Base         string `json:"base,omitempty"`
	TunnelID     string `json:"tunnelId,omitempty"`
	WalletTenant string `json:"walletTenant,omitempty"`
	WalletItem   string `json:"walletItem,omitempty"`
	EnabledAt    string `json:"enabledAt"`
	// OwnDomain is the homelab's own domain this way in was switched on for:
	// its applications open away from home. Empty for every other way in,
	// also for a tunnel of the Owner's own that an earlier release started.
	OwnDomain string `json:"ownDomain,omitempty"`
	// SignInHost is the sign-in name that only kombify Me's connector can
	// serve; empty when this tunnel carries the sign-in too.
	SignInHost string `json:"signInHost,omitempty"`
	// OpenPending is set until an Apply opened the applications.
	OpenPending bool `json:"openPending,omitempty"`
	// TunnelGone says that kombify Me's tunnel of Base went with its revoked
	// registration.
	TunnelGone bool `json:"tunnelGone,omitempty"`
}

// Runner runs one host command and answers its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Host binds the connector lifecycle to one workspace.
type Host struct {
	Workspace string
	Image     string
	// DoorImage is the router image of the sign-in connector's door.
	DoorImage string
	Run       Runner
	Now       func() time.Time
	// Chown hands a file to the connector's account; os.Chown when nil.
	Chown func(path string, uid, gid int) error
	// Isolate confines the sign-in connector's bridge in the Home firewall, or
	// drops the rules again; the host's own firewall when nil.
	Isolate func(ctx context.Context, on bool) (bool, error)
}

func (h Host) dir(parts ...string) string {
	return filepath.Join(append([]string{h.Workspace, ".stackkit", "custody", custodyDirName}, parts...)...)
}

func (h Host) composeFile() string { return h.dir("compose.yaml") }
func (h Host) tokenFile() string   { return h.dir("connector", "token") }
func (h Host) stateFile() string   { return h.dir("state.json") }

// ValidToken reports whether raw is built like a tunnel token: base64 of the
// account, the tunnel and its secret, as cloudflared reads it.
func ValidToken(raw []byte) bool {
	return len(raw) <= maxTokenBytes && tunnelToken.Match(raw) && TunnelIDOf(raw) != ""
}

// Load reads the running reach tunnel's state; os.ErrNotExist when off.
func (h Host) Load() (State, error) {
	raw, err := os.ReadFile(h.stateFile())
	if err != nil {
		return State{}, err
	}
	var state State
	if json.Unmarshal(raw, &state) != nil || state.APIVersion != stateAPIVersion {
		return State{}, errors.New("remotereach: the reach state in custody is invalid")
	}
	return state, nil
}

// remoteRouterContainer is the Basement core's remote router, the only
// member of the connector network besides the connector itself.
const (
	remoteRouterContainer = "stackkit-basement-core-router-remote-1"
	bridgeName            = hostsecurity.RemoteConnectorBridge
	firewallTable         = hostsecurity.HomeFirewallTable
	// firewallConnectorChain is the forward hook hostsecurity renders for the
	// connector bridge (renderRemoteConnectorChain).
	firewallConnectorChain = "stackkits_home_remote_connector"
)

// RequireConnectorNetwork fails unless the connector can run isolated: the
// applied Basement core's connector network (bridge skremote0, not internal,
// whose only other member is the remote router) and the Home firewall that
// drops everything that bridge sends to the host or a private address
// (homelab identity target §7, §14 decision 10).
func (h Host) RequireConnectorNetwork(ctx context.Context) error {
	out, err := h.Run(ctx, "docker", "network", "inspect", "-f",
		`{{index .Labels "com.docker.compose.project"}}|{{index .Options "com.docker.network.bridge.name"}}|{{.Internal}}|{{range .Containers}}{{.Name}} {{end}}`, ConnectorNetwork)
	if err != nil {
		return fmt.Errorf("remotereach: the connector network %s does not exist; apply the Basement core first", ConnectorNetwork)
	}
	fields := strings.SplitN(strings.TrimSpace(string(out)), "|", 4)
	if len(fields) != 4 || fields[0] != "stackkit-basement-core" || fields[1] != bridgeName || fields[2] != "false" {
		return fmt.Errorf("remotereach: %s is not the Basement core's connector network with outbound reach", ConnectorNetwork)
	}
	for _, member := range strings.Fields(fields[3]) {
		switch member {
		case remoteRouterContainer, ConnectorContainer, SignInDoorContainer:
		default:
			return fmt.Errorf("remotereach: container %s joined the connector network; only the remote router, the connector and the sign-in door may", member)
		}
	}
	rules, err := h.Run(ctx, "nft", "list", "table", "inet", firewallTable)
	if err != nil {
		return errors.New("remotereach: the Home firewall table is not loaded; run 'stackkit host security repair' before enabling reach")
	}
	text := string(rules)
	if !strings.Contains(text, "chain "+firewallConnectorChain+" {") || !strings.Contains(text, `iifname "`+bridgeName+`" drop`) {
		return errors.New("remotereach: the Home firewall does not isolate the connector bridge from the host and the LAN; run 'stackkit host security repair' first")
	}
	return nil
}

// Install writes the token into custody for the connector's account only,
// writes the connector project and starts it, replacing a running one.
func (h Host) Install(ctx context.Context, state State, token []byte) error {
	if !ValidToken(token) {
		return errors.New("remotereach: the tunnel token does not have the shape of a Cloudflare Tunnel token")
	}
	switch state.Mode {
	case ModeKombifyMe, ModeWalletItem, ModeOwnerToken:
	default:
		return fmt.Errorf("remotereach: unknown reach mode %q", state.Mode)
	}
	if err := h.RequireConnectorNetwork(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(h.dir("connector"), 0o700); err != nil {
		return err
	}
	if err := h.writeFile(h.tokenFile(), token, 0o400, connectorUID, connectorGID); err != nil {
		_ = os.Remove(h.dir("connector")) // empty, it would say that somebody switched the way in off
		return fmt.Errorf("remotereach: store the tunnel token: %w", err)
	}
	if err := h.writeFile(h.composeFile(), []byte(h.compose()), 0o600, -1, -1); err != nil {
		return err
	}
	if _, err := h.Run(ctx, "docker", "compose", "-p", ComposeProject, "-f", h.composeFile(), "up", "-d", "--force-recreate", "--wait", "--wait-timeout", "120"); err != nil {
		return fmt.Errorf("remotereach: the connector did not become ready: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err // Somebody closed the way in while it started.
	}
	state.EnabledAt = h.now().UTC().Format(time.RFC3339)
	return h.Record(state)
}

// Record replaces the stored state of the running connector.
func (h Host) Record(state State) error {
	state.APIVersion = stateAPIVersion
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return h.writeFile(h.stateFile(), raw, 0o600, -1, -1)
}

// Token reads the running connector's token from custody, to start it again.
// The caller clears it.
func (h Host) Token() ([]byte, error) {
	token, err := os.ReadFile(h.tokenFile())
	if err != nil {
		return nil, fmt.Errorf("remotereach: read the tunnel token in custody: %w", err)
	}
	return token, nil
}

// TunnelIDOf reads the tunnel's public ID out of a tunnel token, "" when the
// token names none. DNS records point at it; it is no secret.
func TunnelIDOf(token []byte) string {
	raw, err := base64.StdEncoding.DecodeString(string(token))
	if err != nil {
		return ""
	}
	defer clear(raw)
	var named struct {
		Account  string `json:"a"`
		TunnelID string `json:"t"`
		Secret   []byte `json:"s"`
	}
	valid := json.Unmarshal(raw, &named) == nil && named.Account != "" && len(named.Secret) != 0
	clear(named.Secret)
	if !valid || !tunnelID.MatchString(named.TunnelID) {
		return ""
	}
	return strings.ToLower(named.TunnelID)
}

// TokenIn finds the tunnel token in what somebody copied from Cloudflare: the
// token alone, or a command that names it (service install <token>,
// --token <token>, --token=<token>). It answers nil when there is none.
func TokenIn(raw []byte) []byte {
	for _, field := range bytes.Fields(raw) {
		field = bytes.TrimPrefix(field, []byte("--token="))
		if field = bytes.Trim(field, "\"'"); ValidToken(field) {
			return bytes.Clone(field)
		}
	}
	return nil
}

// maxTokenFileBytes bounds what ReadTokenFile reads: a token or a command that
// names one is far shorter.
const maxTokenFileBytes = 64 << 10

// ReadTokenFile reads the token out of a file somebody saved it in. It takes a
// plain file only: root reads it, so a link or a device could make it read, or
// wait for, something else. shared says that other accounts can read the file.
func ReadTokenFile(path string) (token []byte, shared bool, err error) {
	named, err := os.Lstat(path)
	if err != nil {
		return nil, false, fmt.Errorf("read the tunnel token file: %w", err)
	}
	if named.Mode()&os.ModeSymlink != 0 {
		return nil, false, fmt.Errorf("%s is a link; name the file itself that holds the tunnel token", path)
	}
	if !named.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a plain file; save the tunnel token in one and name that", path)
	}
	file, err := os.OpenFile(path, os.O_RDONLY|openPlain, 0) // #nosec G304 -- The Owner names the file that holds their tunnel token; it is a plain file, checked above and again once open.
	if err != nil {
		return nil, false, fmt.Errorf("read the tunnel token file: %w", err)
	}
	defer func() { _ = file.Close() }()
	if opened, err := file.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(named, opened) {
		return nil, false, fmt.Errorf("%s changed while it was read; try again", path)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxTokenFileBytes+1))
	defer clear(raw)
	if err != nil {
		return nil, false, fmt.Errorf("read the tunnel token file: %w", err)
	}
	if len(raw) > maxTokenFileBytes {
		return nil, false, fmt.Errorf("%s is larger than 64 KiB, so it is not a file with a tunnel token", path)
	}
	if token = TokenIn(raw); token == nil {
		return nil, false, fmt.Errorf("%s holds no Cloudflare tunnel token; save the token or the install command Cloudflare shows for your tunnel in it", path)
	}
	return token, named.Mode().Perm()&0o077 != 0, nil
}

// Health is the connector container's health as the engine reports it.
func (h Host) Health(ctx context.Context) string {
	out, err := h.Run(ctx, "docker", "inspect", "-f", "{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}", ConnectorContainer)
	if err != nil {
		return "absent"
	}
	return strings.TrimSpace(string(out))
}

// Remote reach as the Owner's readiness reports it.
const (
	// ReachOff is a homelab without a connector: complete for home use, and it
	// never needs Internet access.
	ReachOff = "off"
	// ReachConnected is a connector with a live connection to its tunnel. It
	// says nothing about one app's own route.
	ReachConnected = "connected"
	// ReachDisconnected is an enabled connector that runs without a tunnel
	// connection, or does not run.
	ReachDisconnected = "disconnected"
	// ReachUnknown is a state this node could not read, or a connector that is
	// still starting.
	ReachUnknown = "unknown"
)

// Reach reports whether remote access works right now, as the connector's own
// check sees it. What cannot be observed is ReachUnknown, never a guess.
func (h Host) Reach(ctx context.Context) string {
	if _, err := h.Load(); errors.Is(err, os.ErrNotExist) {
		// Install writes the state last, so a connector can run without one:
		// that is not known to be closed.
		if len(h.Left(ctx)) != 0 {
			return ReachUnknown
		}
		return ReachOff
	} else if err != nil {
		return ReachUnknown
	}
	return worst(h.partStates(ctx))
}

// container answers the engine's state of one container, "" when there is none.
// A listing, not an inspect: it separates a container that is gone (no line)
// from an engine that does not answer (an error).
func (h Host) container(ctx context.Context, name string) (string, error) {
	out, err := h.Run(ctx, "docker", "ps", "--all", "--filter", "name=^/"+name+"$", "--format", "{{.State}}")
	return strings.TrimSpace(string(out)), err
}

// observe reports whether one container of a way in works right now.
func (h Host) observe(ctx context.Context, container string) string {
	state, err := h.container(ctx, container)
	if err != nil {
		return ReachUnknown
	}
	if state != "running" {
		return ReachDisconnected
	}
	// The newest probe (every 10 s), not the health status: that stays
	// "healthy" until nine probes in a row have failed. While it is "starting"
	// the engine still lists the probes of the run before.
	out, err := h.Run(ctx, "docker", "inspect", "-f", "{{if .State.Health}}{{.State.Health.Status}}{{range .State.Health.Log}} {{.ExitCode}}{{end}}{{end}}", container)
	probes := strings.Fields(string(out))
	if err != nil || len(probes) < 2 || probes[0] == "starting" {
		return ReachUnknown
	}
	if probes[len(probes)-1] == "0" {
		return ReachConnected
	}
	return ReachDisconnected
}

// Serving reports whether the connector is already installed for mode and
// base with the exact current compose definition (including the pinned image)
// and a live connected tunnel right now.
func (h Host) Serving(ctx context.Context, mode, base string) bool {
	state, err := h.Load()
	if err != nil || state.Mode != mode || state.Base != base {
		return false
	}
	currentCompose, err := os.ReadFile(h.composeFile())
	if err != nil || string(currentCompose) != h.compose() {
		return false
	}
	if h.Reach(ctx) != ReachConnected {
		return false
	}
	out, err := h.Run(ctx, "docker", "inspect", "-f", "{{.Config.Image}}", ConnectorContainer)
	return err == nil && strings.TrimSpace(string(out)) == h.Image
}

func (h Host) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// compose is the connector project: the pinned image, read-only, without
// capabilities, as the image's nonroot account, on the connector network only,
// resolving through public resolvers (the bridge may not reach a private one),
// the token from its custody file and metrics on its own loopback.
func (h Host) compose() string {
	return "name: " + ComposeProject + "\n" +
		"services:\n" +
		"  connector:\n" +
		"    image: " + h.Image + "\n" +
		"    container_name: " + ConnectorContainer + "\n" +
		"    restart: unless-stopped\n" +
		"    command: " + connectorCommand + "\n" +
		fmt.Sprintf("    user: \"%d:%d\"\n", connectorUID, connectorGID) +
		confinement("256m") + connectorDNS +
		bindMount(h.tokenFile(), tokenMount) +
		connectorHealth +
		"    networks: [remote-connector]\n" +
		"networks:\n" + connectorNetworkBlock
}

// What every connector project says the same way.
const (
	connectorCommand = "[\"tunnel\", \"--no-autoupdate\", \"--metrics\", \"127.0.0.1:20241\", \"run\", \"--token-file\", \"" + tokenMount + "\"]"
	connectorDNS     = "    dns: [\"1.1.1.1\", \"1.0.0.1\", \"2606:4700:4700::1111\"]\n"
	connectorHealth  = "    healthcheck:\n" +
		"      test: [\"CMD\", \"cloudflared\", \"tunnel\", \"--metrics\", \"127.0.0.1:20241\", \"ready\"]\n" +
		"      interval: 10s\n      timeout: 5s\n      retries: 9\n      start_period: 10s\n"
	connectorNetworkBlock = "  remote-connector:\n" +
		"    name: " + ConnectorNetwork + "\n" +
		"    external: true\n"
)

func confinement(memory string) string {
	return "    read_only: true\n" +
		"    cap_drop: [ALL]\n" +
		"    security_opt: [\"no-new-privileges:true\"]\n" +
		"    mem_limit: " + memory + "\n" +
		"    logging:\n      driver: json-file\n      options:\n        max-size: \"10m\"\n        max-file: \"3\"\n"
}

func bindMount(source, target string) string {
	return "    volumes:\n" +
		"      - type: bind\n        source: " + strconv.Quote(source) + "\n        target: " + target + "\n        read_only: true\n" +
		"        bind:\n          create_host_path: false\n"
}

// writeFile writes atomically with mode and, when uid >= 0, owner.
func (h Host) writeFile(path string, raw []byte, mode os.FileMode, uid, gid int) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".remote-reach-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err = temp.Chmod(mode); err == nil {
		_, err = temp.Write(raw)
	}
	if err == nil && uid >= 0 {
		chown := h.Chown
		if chown == nil {
			chown = os.Chown
		}
		err = chown(temp.Name(), uid, gid)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
