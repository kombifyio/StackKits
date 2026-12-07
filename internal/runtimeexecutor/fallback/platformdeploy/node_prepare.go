package platformdeploy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	sshpin "github.com/kombifyio/stackkits/internal/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const komodoPeripherySetupURL = "https://raw.githubusercontent.com/moghtech/komodo/main/scripts/setup-periphery.py"

type SSHRunner interface {
	Run(ctx context.Context, target SSHBootstrap, script string) ([]byte, error)
}

type DefaultSSHRunner struct{}

func (DefaultSSHRunner) Run(ctx context.Context, target SSHBootstrap, script string) ([]byte, error) {
	target = normalizeSSHBootstrap(target)
	keyPath, cleanup, err := materializeNodeSSHKey(target)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return nil, err
	}
	if keyPath == "" {
		return nil, fmt.Errorf("supplemental node SSH private key is required")
	}
	knownHostsPath, cleanupKnownHosts, err := writeNodeKnownHosts(target)
	if cleanupKnownHosts != nil {
		defer cleanupKnownHosts()
	}
	if err != nil {
		return nil, err
	}
	args, err := nodeSSHArgs(target, keyPath, knownHostsPath)
	if err != nil {
		return nil, err
	}
	args = append(args, "sh", "-c", shellQuote(script))
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "ssh", args...) // #nosec G204 -- SSH argv is assembled without shell interpolation except a quoted script payload.
	output, err := cmd.CombinedOutput()
	if err != nil && sshpin.SSHVerificationFailed(string(output)) {
		return output, &sshpin.HostKeyError{Reason: sshpin.ReasonHostKeyMismatch, Address: target.Host, Err: err}
	}
	return output, err
}

func PrepareSupplementalNodeTargets(ctx context.Context, platform string, nodes []SupplementalNodeTarget, cfg HTTPConfig, runner SSHRunner) ([]NodePrepareResult, error) {
	platform = strings.ToLower(strings.TrimSpace(platform))
	if runner == nil {
		runner = DefaultSSHRunner{}
	}
	results := []NodePrepareResult{}
	for _, node := range normalizeSupplementalNodeTargets(nodes) {
		if node.Bootstrap != nil && node.Bootstrap.SSH != nil {
			if err := validateSSHBootstrapDestination(*node.Bootstrap.SSH); err != nil {
				return results, fmt.Errorf("supplemental node %q: %w", node.Name, err)
			}
		}
		result, err := prepareSupplementalNodeTarget(ctx, platform, node, cfg, runner)
		if result.NodeName != "" {
			results = append(results, result)
		}
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

func prepareSupplementalNodeTarget(ctx context.Context, platform string, node SupplementalNodeTarget, cfg HTTPConfig, runner SSHRunner) (NodePrepareResult, error) {
	result := NodePrepareResult{
		NodeName: node.Name,
		Role:     node.Role,
		Platform: platform,
		Services: append([]string(nil), node.Services...),
	}
	switch platform {
	case "coolify":
		if hasCoolifyNodePlatformIdentity(node.Platform) {
			result.Status = "observed"
			result.Detail = "coolify node uses existing platform server/destination identifiers"
			stampNodePreparePlatformResult(&result, node.Platform)
			return result, nil
		}
		return prepareCoolifySupplementalNode(ctx, node, cfg, runner, result)
	case "dokploy":
		if strings.TrimSpace(node.Platform.EnvironmentID) != "" {
			result.Status = "observed"
			result.Detail = "dokploy node uses existing environment identifier"
			stampNodePreparePlatformResult(&result, node.Platform)
			return result, nil
		}
		if len(node.Services) > 0 {
			return result, fmt.Errorf("dokploy supplemental node %q requires a real environment ID before services %s can be placed", node.Name, strings.Join(node.Services, ","))
		}
		result.Status = "skipped"
		result.Detail = "dokploy node has no requested services and no environment identifier"
		return result, nil
	case "komodo":
		return prepareKomodoSupplementalNode(ctx, node, cfg, runner, result)
	case "", "none":
		return result, fmt.Errorf("supplemental node %q requires a configured platform", node.Name)
	default:
		return result, fmt.Errorf("supplemental node preparation is not implemented for platform %q", platform)
	}
}

func prepareCoolifySupplementalNode(ctx context.Context, node SupplementalNodeTarget, cfg HTTPConfig, runner SSHRunner, result NodePrepareResult) (NodePrepareResult, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Token) == "" {
		if len(node.Services) > 0 {
			return result, fmt.Errorf("coolify supplemental node %q requires Coolify API base URL and token before services %s can be placed", node.Name, strings.Join(node.Services, ","))
		}
		result.Status = "skipped"
		result.Detail = "coolify node has no requested services and no platform API config"
		return result, nil
	}
	if node.Bootstrap == nil || node.Bootstrap.SSH == nil {
		if len(node.Services) > 0 {
			return result, fmt.Errorf("coolify supplemental node %q requires SSH bootstrap target before services %s can be placed", node.Name, strings.Join(node.Services, ","))
		}
		result.Status = "skipped"
		result.Detail = "coolify node has no requested services and no SSH bootstrap target"
		return result, nil
	}
	ssh := normalizeSSHBootstrap(*node.Bootstrap.SSH)
	if ssh.Host == "" {
		return result, fmt.Errorf("coolify supplemental node %q requires SSH host", node.Name)
	}
	script := coolifyDockerBootstrapScript()
	output, err := runner.Run(ctx, ssh, script)
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return result, fmt.Errorf("coolify supplemental node %q SSH bootstrap failed: %w: %s", node.Name, err, detail)
		}
		return result, fmt.Errorf("coolify supplemental node %q SSH bootstrap failed: %w", node.Name, err)
	}

	keyMaterial := coolifyPrivateKeyMaterial(ssh)
	if keyMaterial == "" {
		return result, fmt.Errorf("coolify supplemental node %q requires SSH private key material for Coolify server registration", node.Name)
	}
	client := apiClient{cfg: cfg, authMode: authBearer}
	keyUUID, err := createCoolifyPrivateKey(ctx, client, node.Name, keyMaterial)
	if err != nil {
		return result, err
	}
	serverUUID, err := createCoolifyServer(ctx, client, node, ssh, keyUUID)
	if err != nil {
		return result, err
	}
	if err := validateCoolifyServer(ctx, client, serverUUID); err != nil {
		return result, err
	}
	result.Status = "bootstrapped"
	result.Detail = "coolify server registered and validation started through API"
	result.ServerID = serverUUID
	result.PrivateKeyUUID = keyUUID
	stampNodePreparePlatformResult(&result, nodePlatformTargetWithConfigDefaults(node.Platform, cfg))
	return result, nil
}

func prepareKomodoSupplementalNode(ctx context.Context, node SupplementalNodeTarget, cfg HTTPConfig, runner SSHRunner, result NodePrepareResult) (NodePrepareResult, error) {
	if strings.TrimSpace(node.Platform.ServerID) != "" {
		result.Status = "observed"
		result.Detail = "komodo node uses existing server id"
		stampNodePreparePlatformResult(&result, node.Platform)
		return result, nil
	}
	if node.Bootstrap == nil {
		return result, fmt.Errorf("komodo supplemental node %q requires either a real server_id or bootstrap config", node.Name)
	}
	coreAddress := strings.TrimSpace(node.Bootstrap.KomodoCoreAddress)
	if coreAddress == "" {
		coreAddress = strings.TrimSpace(cfg.BaseURL)
	}
	if coreAddress == "" {
		return result, fmt.Errorf("komodo supplemental node %q requires komodo_core_address", node.Name)
	}
	onboardingKey := strings.TrimSpace(node.Bootstrap.KomodoOnboardingKey)
	if onboardingKey == "" {
		return result, fmt.Errorf("komodo supplemental node %q requires a real onboarding key", node.Name)
	}
	if node.Bootstrap.SSH == nil {
		return result, fmt.Errorf("komodo supplemental node %q requires SSH bootstrap target", node.Name)
	}
	ssh := normalizeSSHBootstrap(*node.Bootstrap.SSH)
	if ssh.Host == "" {
		return result, fmt.Errorf("komodo supplemental node %q requires SSH host", node.Name)
	}
	script, err := komodoPeripheryBootstrapScript(coreAddress, firstNonEmptyNodeName(node.Name, node.Host, node.IP), onboardingKey)
	if err != nil {
		return result, fmt.Errorf("komodo supplemental node %q: %w", node.Name, err)
	}
	output, err := runner.Run(ctx, ssh, script)
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return result, fmt.Errorf("komodo supplemental node %q bootstrap failed: %w: %s", node.Name, err, detail)
		}
		return result, fmt.Errorf("komodo supplemental node %q bootstrap failed: %w", node.Name, err)
	}
	result.Status = "bootstrapped"
	result.Detail = "komodo periphery setup completed through onboarding key"
	return result, nil
}

func normalizeSupplementalNodeTargets(nodes []SupplementalNodeTarget) []SupplementalNodeTarget {
	out := make([]SupplementalNodeTarget, 0, len(nodes))
	for _, node := range nodes {
		node.Name = strings.TrimSpace(node.Name)
		node.Role = normalizeSupplementalNodeRole(node.Role)
		node.IP = strings.TrimSpace(node.IP)
		node.Host = strings.TrimSpace(node.Host)
		node.Services = normalizeNodeServices(node.Services)
		node.Platform.ServerID = strings.TrimSpace(node.Platform.ServerID)
		node.Platform.DestinationUUID = strings.TrimSpace(node.Platform.DestinationUUID)
		node.Platform.EnvironmentID = strings.TrimSpace(node.Platform.EnvironmentID)
		node.Platform.ProjectUUID = strings.TrimSpace(node.Platform.ProjectUUID)
		node.Platform.EnvironmentUUID = strings.TrimSpace(node.Platform.EnvironmentUUID)
		if node.Bootstrap != nil {
			node.Bootstrap.KomodoCoreAddress = strings.TrimSpace(node.Bootstrap.KomodoCoreAddress)
			node.Bootstrap.KomodoOnboardingKey = strings.TrimSpace(node.Bootstrap.KomodoOnboardingKey)
			if node.Bootstrap.SSH != nil {
				ssh := normalizeSSHBootstrap(*node.Bootstrap.SSH)
				node.Bootstrap.SSH = &ssh
			}
		}
		if node.Name == "" {
			node.Name = firstNonEmptyNodeName(node.Host, node.IP, node.Role)
		}
		if isMainNodeRole(node.Role) || node.Name == "" {
			continue
		}
		out = append(out, node)
	}
	return out
}

func normalizeSupplementalNodeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "foundation", "standalone", "main", "control-plane", "control_plane":
		return "main"
	case "storage":
		return "storage"
	case "":
		return "worker"
	default:
		return strings.ToLower(strings.TrimSpace(role))
	}
}

func isMainNodeRole(role string) bool {
	return normalizeSupplementalNodeRole(role) == "main"
}

func normalizeNodeServices(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		key := strings.ToLower(strings.TrimSpace(value))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func hasCoolifyNodePlatformIdentity(target NodePlatformTarget) bool {
	return strings.TrimSpace(target.ServerID) != "" ||
		strings.TrimSpace(target.DestinationUUID) != "" ||
		strings.TrimSpace(target.EnvironmentID) != "" ||
		strings.TrimSpace(target.EnvironmentUUID) != ""
}

func stampNodePreparePlatformResult(result *NodePrepareResult, target NodePlatformTarget) {
	if result == nil {
		return
	}
	if value := strings.TrimSpace(target.ServerID); value != "" {
		result.ServerID = value
	}
	if value := strings.TrimSpace(target.DestinationUUID); value != "" {
		result.DestinationUUID = value
	}
	if value := strings.TrimSpace(target.EnvironmentID); value != "" {
		result.EnvironmentID = value
	}
	if value := strings.TrimSpace(target.ProjectUUID); value != "" {
		result.ProjectUUID = value
	}
	if value := strings.TrimSpace(target.EnvironmentUUID); value != "" {
		result.EnvironmentUUID = value
	}
}

func nodePlatformTargetWithConfigDefaults(target NodePlatformTarget, cfg HTTPConfig) NodePlatformTarget {
	if strings.TrimSpace(target.ServerID) == "" {
		target.ServerID = strings.TrimSpace(cfg.ServerID)
	}
	if strings.TrimSpace(target.DestinationUUID) == "" {
		target.DestinationUUID = strings.TrimSpace(cfg.DestinationUUID)
	}
	if strings.TrimSpace(target.EnvironmentID) == "" {
		target.EnvironmentID = strings.TrimSpace(cfg.EnvironmentID)
	}
	if strings.TrimSpace(target.ProjectUUID) == "" {
		target.ProjectUUID = strings.TrimSpace(cfg.ProjectUUID)
	}
	if strings.TrimSpace(target.EnvironmentUUID) == "" {
		target.EnvironmentUUID = strings.TrimSpace(cfg.EnvironmentUUID)
	}
	return target
}

func coolifyDockerBootstrapScript() string {
	return "set -eu\n" +
		"if ! command -v docker >/dev/null 2>&1; then\n" +
		"  curl -fsSL https://get.docker.com | sh\n" +
		"fi\n" +
		"docker version >/dev/null\n"
}

// coolifyPrivateKeyMaterial returns the inline key from the resolved access
// profile. It never reads a file: whatever it returns is uploaded to Coolify.
func coolifyPrivateKeyMaterial(target SSHBootstrap) string {
	return strings.TrimSpace(firstNonEmptyNodeName(target.ClientPrivateKey, target.PrivateKey, target.KeyPEM))
}

func createCoolifyPrivateKey(ctx context.Context, client apiClient, nodeName, privateKey string) (string, error) {
	payload := map[string]any{
		"name":        "stackkit-" + firstNonEmptyNodeName(nodeName, "supplemental-node"),
		"description": "Managed by StackKit supplemental node bootstrap",
		"private_key": privateKey,
	}
	var created map[string]any
	status, body, err := client.postJSON(ctx, "/api/v1/security/keys", payload, &created)
	if err != nil {
		if status == http.StatusConflict {
			if uuid := idFromBody(body); uuid != "" {
				return uuid, nil
			}
		}
		return "", fmt.Errorf("coolify private key create for node %q: %w", nodeName, err)
	}
	uuid := firstString(created, "uuid", "id")
	if uuid == "" {
		return "", fmt.Errorf("coolify private key create for node %q returned no uuid", nodeName)
	}
	return uuid, nil
}

func createCoolifyServer(ctx context.Context, client apiClient, node SupplementalNodeTarget, ssh SSHBootstrap, privateKeyUUID string) (string, error) {
	host := firstNonEmptyNodeName(ssh.Host, node.Host, node.IP)
	payload := map[string]any{
		"name":             firstNonEmptyNodeName(node.Name, host),
		"description":      "Managed by StackKit supplemental node bootstrap",
		"ip":               host,
		"port":             ssh.Port,
		"user":             ssh.User,
		"private_key_uuid": privateKeyUUID,
		"is_build_server":  false,
		"instant_validate": true,
		"proxy_type":       "traefik",
	}
	var created map[string]any
	status, body, err := client.postJSON(ctx, "/api/v1/servers", payload, &created)
	if err != nil {
		if status == http.StatusConflict {
			if uuid := idFromBody(body); uuid != "" {
				return uuid, nil
			}
		}
		return "", fmt.Errorf("coolify server create for node %q: %w", node.Name, err)
	}
	uuid := firstString(created, "uuid", "id")
	if uuid == "" {
		return "", fmt.Errorf("coolify server create for node %q returned no uuid", node.Name)
	}
	return uuid, nil
}

func validateCoolifyServer(ctx context.Context, client apiClient, serverUUID string) error {
	if strings.TrimSpace(serverUUID) == "" {
		return fmt.Errorf("coolify server validation requires server uuid")
	}
	var out map[string]any
	if _, _, err := client.getJSON(ctx, "/api/v1/servers/"+url.PathEscape(serverUUID)+"/validate", &out); err != nil {
		return fmt.Errorf("coolify server validate %q: %w", serverUUID, err)
	}
	return nil
}

// The periphery setup arguments reach a remote shell script. Each is single
// quoted there, and each must also match its own shape, which never starts
// with '-' (so the setup script cannot read it as an option) and carries no
// quote, whitespace or other shell metacharacter.
var (
	komodoCoreAddressPattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://[A-Za-z0-9._~:/\[\]@%=+,-]+$`)
	komodoConnectAsPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,252}$`)
	komodoOnboardingKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.~+/=:-]*$`)
)

func komodoPeripheryBootstrapScript(coreAddress, connectAs, onboardingKey string) (string, error) {
	if len(coreAddress) > 2048 || !komodoCoreAddressPattern.MatchString(coreAddress) {
		return "", fmt.Errorf("komodo_core_address must be a plain URL")
	}
	if !komodoConnectAsPattern.MatchString(connectAs) {
		return "", fmt.Errorf("komodo periphery connect-as name %q is invalid", connectAs)
	}
	if len(onboardingKey) > 4096 || !komodoOnboardingKeyPattern.MatchString(onboardingKey) {
		return "", fmt.Errorf("komodo onboarding key has an invalid shape")
	}
	return "set -eu\n" +
		"curl -sSL " + shellQuote(komodoPeripherySetupURL) +
		" | python3 - --core-address " + shellQuote(coreAddress) +
		" --connect-as " + shellQuote(connectAs) +
		" --onboarding-key " + shellQuote(onboardingKey) + "\n", nil
}

func normalizeSSHBootstrap(target SSHBootstrap) SSHBootstrap {
	target.Host = strings.TrimSpace(target.Host)
	target.User = strings.TrimSpace(target.User)
	target.KeyPEM = strings.TrimSpace(target.KeyPEM)
	target.PrivateKey = strings.TrimSpace(target.PrivateKey)
	target.ClientPrivateKey = strings.TrimSpace(target.ClientPrivateKey)
	target.ProxyJump = strings.TrimSpace(target.ProxyJump)
	if target.User == "" {
		target.User = "root"
	}
	if target.Port <= 0 {
		target.Port = 22
	}
	return target
}

// materializeNodeSSHKey writes the inline private key to a private temporary
// file for ssh -i. A caller-supplied key file path is never accepted.
func materializeNodeSSHKey(target SSHBootstrap) (string, func(), error) {
	key := strings.TrimSpace(firstNonEmptyNodeName(target.ClientPrivateKey, target.PrivateKey, target.KeyPEM))
	if key == "" {
		return "", nil, nil
	}
	dir, err := os.MkdirTemp("", "stackkits-node-ssh-")
	if err != nil {
		return "", nil, fmt.Errorf("create supplemental node SSH key dir: %w", err)
	}
	keyPath := filepath.Join(dir, "id_node")
	if err := os.WriteFile(keyPath, []byte(key+"\n"), 0600); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("write supplemental node SSH key: %w", err)
	}
	return keyPath, func() { _ = os.RemoveAll(dir) }, nil
}

// writeNodeKnownHosts writes the node's pinned host key into a private
// known_hosts file. A node without a pinned key is refused: ssh(1) must never
// run without host key verification.
func writeNodeKnownHosts(target SSHBootstrap) (string, func(), error) {
	hostKey := strings.TrimSpace(target.HostKey)
	if hostKey == "" {
		return "", nil, fmt.Errorf("%s: supplemental node SSH host key is required", sshpin.ReasonHostKeyRequired)
	}
	key, err := sshpin.ParseHostKey(hostKey)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", sshpin.ReasonHostKeyInvalid, err)
	}
	dir, err := os.MkdirTemp("", "stackkits-node-known-hosts-")
	if err != nil {
		return "", nil, fmt.Errorf("create supplemental node known_hosts dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	pin := sshpin.HostKeyPin{Key: key, Address: knownhosts.Normalize(net.JoinHostPort(target.Host, strconv.Itoa(target.Port)))}
	path := filepath.Join(dir, "known_hosts")
	if err := pin.WriteKnownHosts(path); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("write supplemental node known_hosts: %w", err)
	}
	return path, cleanup, nil
}

// nodeSSHArgs builds the ssh(1) argv for a supplemental node. The destination
// is validated here, at the point of use, so every caller of the runner is
// covered rather than only the request-intake path.
func nodeSSHArgs(target SSHBootstrap, keyPath, knownHostsPath string) ([]string, error) {
	if target.Host == "" {
		return nil, fmt.Errorf("supplemental node SSH host is required")
	}
	if err := validateSSHBootstrapDestination(target); err != nil {
		return nil, err
	}
	args := []string{
		"-i", keyPath,
		"-p", strconv.Itoa(target.Port),
		"-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + knownHostsPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "ConnectTimeout=20",
	}
	if target.ProxyJump != "" {
		args = append(args, "-J", target.ProxyJump)
	}
	// "--" ends option parsing so the destination can never become an option.
	return append(args, "--", target.User+"@"+target.Host), nil
}

var (
	sshBootstrapUserPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
	sshBootstrapHostPattern = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?|\[[0-9A-Fa-f:.]+\])$`)
	sshBootstrapJumpPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:\[\]-]*$`)
)

// validateSSHBootstrapDestination rejects login, host and jump values that
// ssh(1) could interpret as options or that carry shell or ssh_config
// metacharacters, before any runner receives a request-supplied node target.
func validateSSHBootstrapDestination(target SSHBootstrap) error {
	if !sshBootstrapUserPattern.MatchString(target.User) {
		return fmt.Errorf("supplemental node SSH user is invalid")
	}
	// An empty host keeps the existing "requires SSH host" error downstream.
	if _, err := netip.ParseAddr(target.Host); target.Host != "" && err != nil && !sshBootstrapHostPattern.MatchString(target.Host) {
		return fmt.Errorf("supplemental node SSH host is invalid")
	}
	if target.Port > 65535 {
		return fmt.Errorf("supplemental node SSH port is invalid")
	}
	for _, jump := range strings.Split(target.ProxyJump, ",") {
		if target.ProxyJump != "" && !sshBootstrapJumpPattern.MatchString(jump) {
			return fmt.Errorf("supplemental node SSH proxy jump is invalid")
		}
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func firstNonEmptyNodeName(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
