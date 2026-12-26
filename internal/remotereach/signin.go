package remotereach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/hostsecurity"
)

// The sign-in connector of a homelab on its own domain. The homelab signs in at
// h<...>.kombifyid.com, a name in kombify Me's zone, and Cloudflare leads a name
// only to a tunnel of the account that holds its zone. So the Owner's tunnel
// carries the applications, and kombify Me's tunnel beside it carries the
// sign-in name.
//
// kombify Me's tunnel also has a fixed rule for *.<base>.kombify.me, which this
// homelab must not answer, and its rules are kombify Me's to set. So its
// connector is on a network of its own (hostsecurity.SignInConnectorNetwork)
// whose only other member is a door: a router with exactly one rule, the
// sign-in name. The name every rule leads to, ListenerAlias, is the door there.
// Only the door is on the remote router's network too, and the Home firewall
// drops what the connector's bridge sends to the host or a private address, so
// a rule of any kind (HTTP, TCP, private network) finds nothing but the door.
//
// Both containers belong to the connector's Compose project, so the "down
// --remove-orphans" of an earlier release removes them too. They have a Compose
// file of their own, so starting one connector never touches the other.
const (
	// SignInConnectorContainer runs kombify Me's tunnel for the sign-in name.
	SignInConnectorContainer = "stackkit-remote-signin-connector"
	// SignInDoorContainer lets only the sign-in name through that tunnel.
	SignInDoorContainer = "stackkit-remote-signin-door"

	// SignInNetwork holds the sign-in connector and its door, nothing else.
	SignInNetwork = hostsecurity.SignInConnectorNetwork

	doorConfigMount = "/etc/stackkit/door.yaml"
)

// signInHost is the shape of a name a homelab signs in at; the door's rule is
// made of it.
var signInHost = regexp.MustCompile(`^[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$`)

// Parts of a way in from outside, as Parts names them.
const (
	PartApplications = "applications"
	PartSignIn       = "sign-in"
)

// SignInState is the public record of the sign-in connector. Without EnabledAt
// it says only that kombify Me may hold a tunnel for this homelab: one that is
// being set up, or one it did not confirm removed.
type SignInState struct {
	APIVersion string `json:"apiVersion"`
	Host       string `json:"host"`
	Base       string `json:"base"`
	TunnelID   string `json:"tunnelId,omitempty"`
	EnabledAt  string `json:"enabledAt,omitempty"`
	// Unknown says that a tunnel is there whose base nothing here tells.
	Unknown bool `json:"unknown,omitempty"`
	// Gone says that the tunnel of Base went with its revoked registration.
	Gone bool `json:"gone,omitempty"`
	// Earlier are bases whose tunnel kombify Me did not confirm removed before
	// this homelab got another one.
	Earlier []string `json:"earlier,omitempty"`
}

// Running reports a connector that was started and not stopped again.
func (s SignInState) Running() bool { return s.EnabledAt != "" }

func (h Host) signInComposeFile() string { return h.dir("signin", "compose.yaml") }
func (h Host) signInTokenFile() string   { return h.dir("signin", "token") }
func (h Host) signInDoorFile() string    { return h.dir("signin", "door.yaml") }
func (h Host) signInStateFile() string   { return h.dir("signin", "state.json") }

// LoadSignIn reads the sign-in connector's state; os.ErrNotExist when this
// homelab has none and kombify Me holds nothing for one.
func (h Host) LoadSignIn() (SignInState, error) {
	raw, err := os.ReadFile(h.signInStateFile())
	if err != nil {
		return SignInState{}, err
	}
	var state SignInState
	if json.Unmarshal(raw, &state) != nil || state.APIVersion != stateAPIVersion {
		return SignInState{}, errors.New("remotereach: the sign-in connector's state in custody is invalid")
	}
	return state, nil
}

func (h Host) recordSignIn(state SignInState) error {
	state.APIVersion = stateAPIVersion
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.dir("signin"), 0o700); err != nil {
		return err
	}
	return h.writeFile(h.signInStateFile(), raw, 0o600, -1, -1)
}

// NoteTunnel records that kombify Me may hold a tunnel of base, before it is
// asked for one or before the connector that used it goes. A later call can then
// have it removed. A sign-in connector that runs for base stays recorded, and a
// tunnel of another base is not forgotten.
func (h Host) NoteTunnel(base, host string) error {
	state, err := h.LoadSignIn()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return h.recordSignIn(SignInState{Base: base, Host: host}) // Unreadable: the registration tells the base.
	}
	if err == nil && state.Base == base && !state.Gone && (state.Host == host || host == "") {
		return nil
	}
	next := SignInState{Base: base, Host: host, Earlier: state.Earlier}
	if state.Base != "" && state.Base != base && !state.Gone && !slices.Contains(next.Earlier, state.Base) {
		next.Earlier = append(next.Earlier, state.Base)
	}
	next.Earlier = slices.DeleteFunc(next.Earlier, func(earlier string) bool { return earlier == base })
	return h.recordSignIn(next)
}

// keepTunnelNote records a tunnel whose own record is lost or unreadable while
// its connector's traces are still there.
func (h Host) keepTunnelNote() error {
	_, err := h.LoadSignIn()
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		_, tokenErr := os.Lstat(h.signInTokenFile())
		if _, projectErr := os.Lstat(h.signInComposeFile()); tokenErr != nil && projectErr != nil {
			return nil
		}
	}
	return h.recordSignIn(SignInState{Unknown: true})
}

// NoteRevoked records that kombify Me revoked the registration of base, and its
// tunnel with it.
func (h Host) NoteRevoked(base string) error {
	if state, err := h.Load(); err == nil && state.Mode == ModeKombifyMe && state.Base == base {
		state.TunnelGone = true
		if err := h.Record(state); err != nil {
			return err
		}
	}
	state, err := h.LoadSignIn()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || state.Unknown {
		// It was this base's. The record alone changes: a connector may run.
		return h.recordSignIn(SignInState{Base: base, Gone: true, Earlier: slices.DeleteFunc(state.Earlier, func(earlier string) bool { return earlier == base })})
	}
	state.Earlier = slices.DeleteFunc(state.Earlier, func(earlier string) bool { return earlier == base })
	if state.Base == base {
		state.Gone = true
	}
	return h.recordSignIn(state)
}

// SignIn observes the sign-in connector and its door.
func (h Host) SignIn(ctx context.Context) string {
	return worst([]Part{
		{PartSignIn, h.observe(ctx, SignInDoorContainer)}, {PartSignIn, h.observe(ctx, SignInConnectorContainer)},
	})
}

// RemoveSignIn removes the sign-in connector alone; the record of its tunnel
// stays until ForgetTunnel.
func (h Host) RemoveSignIn(ctx context.Context) error {
	errs := []error{h.keepTunnelNote(), removeFile(h.signInTokenFile())}
	if _, err := os.Lstat(h.signInComposeFile()); err == nil {
		_, _ = h.Run(ctx, "docker", "compose", "-p", ComposeProject, "-f", h.signInComposeFile(), "down")
	}
	for _, container := range []string{SignInConnectorContainer, SignInDoorContainer} {
		state, err := h.container(ctx, container)
		if err == nil && state != "" {
			_, err = h.Run(ctx, "docker", "rm", "-f", container)
		}
		if err != nil {
			return errors.Join(append(errs, fmt.Errorf("remotereach: the container %s did not stop: %w", container, err))...)
		}
	}
	errs = append(errs, h.removeSignInNetwork(ctx), removeFile(h.signInComposeFile()), removeFile(h.signInDoorFile()))
	if state, err := h.LoadSignIn(); err == nil && state.EnabledAt != "" {
		state.EnabledAt = ""
		errs = append(errs, h.recordSignIn(state))
	}
	return errors.Join(errs...)
}

// removeSignInNetwork deletes the sign-in connector's network once it is empty.
// Its firewall rules match nothing then; that they go too is tidiness, and a
// firewall somebody changed keeps them.
func (h Host) removeSignInNetwork(ctx context.Context) error {
	out, err := h.Run(ctx, "docker", "network", "ls", "--quiet", "--filter", "name=^"+SignInNetwork+"$")
	if err != nil {
		return nil //nolint:nilerr // Without containers it leads nowhere.
	}
	if strings.TrimSpace(string(out)) != "" {
		if _, err := h.Run(ctx, "docker", "network", "rm", SignInNetwork); err != nil {
			return fmt.Errorf("remotereach: remove the sign-in connector's network: %w", err)
		}
	} else if _, err := os.Lstat(h.signInComposeFile()); err != nil {
		return nil //nolint:nilerr // This homelab had none, so its firewall is left alone.
	} // Otherwise "compose down" took it along already.
	_, _ = h.isolate(ctx, false)
	return nil
}

// ForgetTunnel deletes what NoteTunnel recorded about base, once kombify Me
// holds nothing for it. A tunnel of an earlier base stays recorded.
func (h Host) ForgetTunnel(base string) error {
	state, err := h.LoadSignIn()
	if err == nil {
		if earlier := slices.DeleteFunc(state.Earlier, func(earlier string) bool { return earlier == base }); len(earlier) != 0 {
			if state.Base != base && !state.Unknown {
				state.Earlier = earlier
				return h.recordSignIn(state)
			}
			return h.recordSignIn(SignInState{Earlier: earlier})
		}
	}
	return os.RemoveAll(h.dir("signin"))
}

// InstallSignIn starts the sign-in connector behind its door, replacing a
// running one. The Owner's connector is not touched.
func (h Host) InstallSignIn(ctx context.Context, state SignInState, token []byte) error {
	if !ValidToken(token) {
		return errors.New("remotereach: the tunnel token does not have the shape of a Cloudflare Tunnel token")
	}
	if !signInHost.MatchString(state.Host) {
		return fmt.Errorf("remotereach: %q is not a sign-in name", state.Host)
	}
	if err := h.RequireConnectorNetwork(ctx); err != nil {
		return err
	}
	// Before the bridge exists, so the connector never runs without it.
	if managed, err := h.isolate(ctx, true); err != nil {
		return fmt.Errorf("remotereach: confine the sign-in connector's network: %w", err)
	} else if !managed {
		return errors.New("remotereach: the Home firewall cannot confine the sign-in connector's network; run 'stackkit host security repair' first")
	}
	if err := h.startSignIn(ctx, state.Host, token); err != nil {
		// Nothing half started stays, also when ctx ended; the note of the
		// tunnel does.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		return errors.Join(err, h.RemoveSignIn(cleanup))
	}
	if recorded, err := h.LoadSignIn(); err == nil {
		state.Earlier = recorded.Earlier
	}
	state.EnabledAt = h.now().UTC().Format(time.RFC3339)
	return h.recordSignIn(state)
}

func (h Host) startSignIn(ctx context.Context, host string, token []byte) error {
	if err := os.MkdirAll(h.dir("signin"), 0o700); err != nil {
		return err
	}
	if err := h.writeFile(h.signInTokenFile(), token, 0o400, connectorUID, connectorGID); err != nil {
		return fmt.Errorf("remotereach: store the tunnel token: %w", err)
	}
	if err := h.writeFile(h.signInDoorFile(), []byte(DoorConfig(host, "http://"+remoteRouterContainer+":8000")), 0o400, connectorUID, connectorGID); err != nil {
		return err
	}
	if err := h.writeFile(h.signInComposeFile(), []byte(h.signInCompose()), 0o600, -1, -1); err != nil {
		return err
	}
	if _, err := h.Run(ctx, "docker", "compose", "-p", ComposeProject, "-f", h.signInComposeFile(), "up", "-d", "--force-recreate", "--wait", "--wait-timeout", "120"); err != nil {
		return fmt.Errorf("remotereach: the sign-in connector did not become ready: %w", err)
	}
	if err := h.requireSignInNetwork(ctx); err != nil {
		return err
	}
	return ctx.Err() // Somebody closed the way in while it started.
}

// requireSignInNetwork fails unless the sign-in connector is alone with its
// door: on its own network only, on the bridge the Home firewall confines.
func (h Host) requireSignInNetwork(ctx context.Context) error {
	out, err := h.Run(ctx, "docker", "network", "inspect", "-f",
		`{{index .Options "com.docker.network.bridge.name"}}|{{range .Containers}}{{.Name}} {{end}}`, SignInNetwork)
	bridge, members, _ := strings.Cut(strings.TrimSpace(string(out)), "|")
	if err != nil || bridge != hostsecurity.SignInConnectorBridge {
		return fmt.Errorf("remotereach: %s is not the sign-in connector's own network", SignInNetwork)
	}
	for _, member := range strings.Fields(members) {
		if member != SignInConnectorContainer && member != SignInDoorContainer {
			return fmt.Errorf("remotereach: container %s joined the sign-in connector's network; only its door may", member)
		}
	}
	out, err = h.Run(ctx, "docker", "inspect", "-f", "{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}", SignInConnectorContainer)
	if networks := strings.Fields(string(out)); err != nil || len(networks) != 1 || networks[0] != SignInNetwork {
		return errors.New("remotereach: the sign-in connector is on another network than its own")
	}
	return nil
}

// InstallForOwnDomain starts the connector of the Owner's tunnel for a homelab
// on its own domain, or leaves it alone when state is the one that is connected
// already. signInHost names what kombify Me's connector has to serve beside it.
// The applications count as not opened yet until the caller records otherwise,
// except after an earlier run that finished.
func (h Host) InstallForOwnDomain(ctx context.Context, domain, signInHost string, state State, token []byte) error {
	before, err := h.Load()
	opened := err == nil && before.OwnDomain == domain && !before.OpenPending
	state.OwnDomain, state.SignInHost, state.OpenPending = domain, signInHost, !opened
	state.TunnelID = TunnelIDOf(token)
	if state.EnabledAt != "" && h.observe(ctx, ConnectorContainer) == ReachConnected {
		return h.Record(state)
	}
	return h.Install(ctx, state, token)
}

// Opens reports whether the Owner switched on the way in from outside for the
// homelab at its own domain, and every connector for it was started.
func (h Host) Opens(domain string) bool {
	state, err := h.Load()
	if off, _ := h.SwitchedOff(); off || err != nil || state.OwnDomain == "" || !strings.EqualFold(state.OwnDomain, strings.Trim(strings.TrimSpace(domain), ".")) {
		return false
	}
	if state.SignInHost == "" {
		return true
	}
	signIn, err := h.LoadSignIn()
	return err == nil && signIn.Running() && signIn.Host == state.SignInHost
}

// Part is one part of a way in from outside and how it does (ReachConnected,
// ReachDisconnected or ReachUnknown).
type Part struct {
	Name  string `json:"part"`
	State string `json:"state"`
}

// Parts observes the connectors of a way in that has two; nil for any other.
func (h Host) Parts(ctx context.Context) []Part {
	if state, err := h.Load(); err != nil || state.SignInHost == "" {
		return nil
	}
	return h.partStates(ctx)
}

func (h Host) partStates(ctx context.Context) []Part {
	parts := []Part{{PartApplications, h.observe(ctx, ConnectorContainer)}}
	state, err := h.Load()
	if err != nil || state.SignInHost == "" {
		return parts
	}
	signIn := Part{PartSignIn, ReachDisconnected}
	if recorded, err := h.LoadSignIn(); err != nil && !errors.Is(err, os.ErrNotExist) {
		signIn.State = ReachUnknown
	} else if err == nil && recorded.Running() && recorded.Host == state.SignInHost {
		signIn.State = h.SignIn(ctx)
	}
	return append(parts, signIn)
}

// worst is the state of a way in whose parts all have to work.
func worst(parts []Part) string {
	state := ReachConnected
	for _, part := range parts {
		if part.State == ReachDisconnected {
			return ReachDisconnected
		}
		if part.State != ReachConnected {
			state = ReachUnknown
		}
	}
	return state
}

// DoorConfig is the door's only rule: requests for host go to backend with
// their name unchanged, everything else is answered 404 by the router itself.
func DoorConfig(host, backend string) string {
	return "http:\n" +
		"  routers:\n" +
		"    sign-in:\n" +
		"      rule: " + strconv.Quote("Host(`"+host+"`)") + "\n" +
		"      entryPoints: [door]\n" +
		"      service: remote-listener\n" +
		"  services:\n" +
		"    remote-listener:\n" +
		"      loadBalancer:\n" +
		"        servers:\n" +
		"          - url: " + strconv.Quote(backend) + "\n"
}

// DoorArguments are the door's router arguments.
func DoorArguments(listen, health, config string) []string {
	return []string{
		"--ping=true", "--global.checknewversion=false", "--global.sendanonymoususage=false",
		"--entrypoints.traefik.address=" + health, "--entrypoints.door.address=" + listen,
		"--providers.file.filename=" + config, "--providers.file.watch=false",
	}
}

// signInCompose is the sign-in connector's project file. The connector is the
// Owner's connector with one difference: its network, where the door answers.
func (h Host) signInCompose() string {
	quoted := make([]string, 0, 8)
	for _, argument := range DoorArguments(":8000", "127.0.0.1:8080", doorConfigMount) {
		quoted = append(quoted, strconv.Quote(argument))
	}
	account := fmt.Sprintf("    user: \"%d:%d\"\n", connectorUID, connectorGID)
	return "name: " + ComposeProject + "\n" +
		"services:\n" +
		"  signin-door:\n" +
		"    image: " + h.DoorImage + "\n" +
		"    container_name: " + SignInDoorContainer + "\n" +
		"    restart: unless-stopped\n" +
		"    command: [" + strings.Join(quoted, ", ") + "]\n" +
		account + confinement("128m") +
		bindMount(h.signInDoorFile(), doorConfigMount) +
		"    healthcheck:\n" +
		"      test: [\"CMD\", \"traefik\", \"healthcheck\", \"--ping\"]\n" +
		"      interval: 10s\n      timeout: 5s\n      retries: 9\n      start_period: 10s\n" +
		"    networks:\n" +
		"      remote-connector: {}\n" +
		"      remote-signin:\n        aliases: [\"" + ListenerAlias + "\"]\n" +
		"  signin-connector:\n" +
		"    image: " + h.Image + "\n" +
		"    container_name: " + SignInConnectorContainer + "\n" +
		"    restart: unless-stopped\n" +
		"    command: " + connectorCommand + "\n" +
		account + confinement("256m") + connectorDNS +
		bindMount(h.signInTokenFile(), tokenMount) +
		connectorHealth +
		"    networks: [remote-signin]\n" +
		"networks:\n" + connectorNetworkBlock +
		"  remote-signin:\n" +
		"    name: " + SignInNetwork + "\n" +
		"    driver_opts:\n      com.docker.network.bridge.name: " + hostsecurity.SignInConnectorBridge + "\n"
}
