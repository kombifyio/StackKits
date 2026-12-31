package hostconnector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// A new server can be paired without a pairing text (kombify-Gateway
// docs/connect/guard-host-profile.md, section 7). The connector makes its key
// here, the Guard of this server vouches for it, the owner approves the server
// once on kombify's pairing page, and the connector collects its credential.
// Homelab only says that asking is switched on.
const (
	// RequestKey: the Guard has to vouch for ConnectorKey first.
	RequestKey = "key"
	// RequestWaiting: the owner has not approved this server; ask again.
	RequestWaiting = "waiting"
	// RequestTextRequired: this server is paired with a pairing text; stop asking.
	RequestTextRequired = "text_required"
	// RequestPaired: this server keeps a pairing; stop asking.
	RequestPaired = "paired"
	// RequestFailed: kombify was not asked or did not answer; ask again later.
	RequestFailed = "failed"

	// requestKeyFile is the connector's key while its pairing is not in service.
	requestKeyFile = "server-key"
)

// PairingRequest is where the pairing of this server stands. It names no account.
type PairingRequest struct {
	State string `json:"state"`
	// Reason is one of requestReasons for a failed request, never text from
	// elsewhere.
	Reason       string `json:"reason,omitempty"`
	ServerID     string `json:"serverId"`
	ConnectorKey string `json:"connectorKey,omitempty"`
}

// requestReasons are the connector's codes that may leave this command; any
// other is reported as unknown.
var requestReasons = []string{
	"rate_limited", "gateway_unreachable", "gateway_refused", "route_not_managed", "guard_proof_required", "guard_proof_invalid",
	"host_proof_required", "host_proof_expired", "host_proof_invalid", "connection_disconnecting",
	"connector_credential_unavailable", "homelab_pairing_credential_changed",
}

// requestPath holds a pairing nobody approved yet. It becomes the connector's
// state in one step once kombify handed out the credential.
func (host Host) requestPath(declared contract) string {
	return host.path(declared.State.Directory + "-request")
}

// RequestPairing asks once whether the owner approved this server and switches
// the connector on when they did. Without guardProof it only answers the key.
func (host Host) RequestPairing(ctx context.Context, serverID, guardProof string) (PairingRequest, error) {
	answer := PairingRequest{ServerID: serverID}
	declared, err := loadContract()
	if err != nil {
		return answer, err
	}
	own, err := host.selfInstalled(declared)
	if err != nil {
		return answer, err
	}
	if len(own) > 0 {
		answer.State = RequestTextRequired
		return answer, host.dropRequest(declared)
	}
	kept, err := host.exists(host.path(declared.State.Directory))
	if err != nil {
		return answer, err
	}
	if kept {
		// Whatever a request left beside this pairing is over.
		answer.State = RequestPaired
		return answer, errors.Join(host.dropRequest(declared), host.finishRequest(ctx, declared))
	}
	if err := host.ReadyToPair(); err != nil {
		return answer, err
	}
	request := host.requestPath(declared)
	state := filepath.Join(request, filepath.Base(declared.State.Connector))
	if err := os.MkdirAll(filepath.Dir(request), 0o750); err != nil {
		return answer, fmt.Errorf("create the connector's state: %w", err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return answer, fmt.Errorf("create the connector's state: %w", err)
	}
	got, err := host.askConnector(ctx, declared, state, serverID, guardProof)
	if err != nil {
		return answer, err
	}
	answer.State, answer.ConnectorKey = got.State, got.ConnectorKey
	switch got.State {
	case RequestKey, RequestWaiting:
		return answer, nil
	case RequestTextRequired:
		// An interrupted run may have left a credential here that nobody uses.
		return answer, host.dropRequest(declared)
	case RequestFailed:
		if answer.Reason = got.Reason; !slices.Contains(requestReasons, answer.Reason) {
			answer.Reason = "unknown"
		}
		return answer, nil
	case RequestPaired:
	default:
		return answer, errors.New("the connector gave an answer this StackKits release does not know")
	}
	settings, err := declared.requestSettings(got, serverID)
	if err != nil {
		return answer, err
	}
	if err := os.WriteFile(filepath.Join(request, filepath.Base(declared.State.SettingsFile)), settings, 0o600); err != nil {
		return answer, fmt.Errorf("write the connector's settings: %w", err)
	}
	// A pairing a person pasted meanwhile stays: its directory is in the way.
	if err := os.Rename(request, host.path(declared.State.Directory)); err != nil {
		return answer, fmt.Errorf("keep the pairing: %w", err)
	}
	return answer, host.finishRequest(ctx, declared)
}

// dropRequest deletes a request that ended, with the key and any credential in it.
func (host Host) dropRequest(declared contract) error {
	if err := os.RemoveAll(host.requestPath(declared)); err != nil {
		return fmt.Errorf("delete the server's own request: %w", err)
	}
	return nil
}

// finishRequest puts a collected pairing into service. The key file marks one
// that is not there yet, so an interrupted switch-on is taken up again, and one
// the owner switched off later stays off.
func (host Host) finishRequest(ctx context.Context, declared contract) error {
	marker := filepath.Join(host.path(declared.State.Connector), requestKeyFile)
	if open, err := host.exists(marker); err != nil || !open {
		return err
	}
	// Without a pairing kombify ended it already; there is nothing to switch on.
	if host.paired(declared) {
		if err := host.Enable(ctx); err != nil {
			return err
		}
	}
	return os.Remove(marker)
}

type connectorAnswer struct {
	State          string `json:"state"`
	Reason         string `json:"reason"`
	ConnectorKey   string `json:"connectorKey"`
	GatewayBaseURL string `json:"gatewayBaseUrl"`
	Identity       struct {
		OrgID               string `json:"orgId"`
		OwnerID             string `json:"ownerId"`
		ConnectorInstanceID string `json:"connectorInstanceId"`
		ResourceID          string `json:"resourceId"`
	} `json:"identity"`
	WalletAuthorityKey   string `json:"walletAuthorityKey"`
	WalletAuthorityKeyID string `json:"walletAuthorityKeyId"`
}

func (host Host) askConnector(ctx context.Context, declared contract, state, serverID, guardProof string) (connectorAnswer, error) {
	question, err := json.Marshal(map[string]string{"serverId": serverID, "guardProof": guardProof})
	if err != nil {
		return connectorAnswer{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, host.PairWindow)
	defer cancel()
	var output bytes.Buffer
	var problem tail
	command := exec.CommandContext(ctx, host.path(declared.Program.Path), "server-key") // #nosec G204 -- The declared program, verified against its signed record.
	command.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", ownProgramMode, stateDirEnv + "=" + state}
	command.Dir = "/"
	command.Stdin, command.Stdout, command.Stderr = bytes.NewReader(question), &output, &problem
	command.WaitDelay = 5 * time.Second
	if err := command.Run(); err != nil {
		return connectorAnswer{}, fmt.Errorf("the connector could not ask kombify%s", problem.lastLine())
	}
	var answer connectorAnswer
	if err := json.Unmarshal(output.Bytes(), &answer); err != nil {
		return connectorAnswer{}, errors.New("the connector's answer cannot be read")
	}
	return answer, nil
}

// requestSettings are the settings a pasted pairing carries, under the same rules.
func (declared contract) requestSettings(answer connectorAnswer, serverID string) ([]byte, error) {
	var settings bytes.Buffer
	values := map[string]string{
		"gateway-base-url": answer.GatewayBaseURL, "org-id": answer.Identity.OrgID, "owner-id": answer.Identity.OwnerID,
		"connector-instance-id": answer.Identity.ConnectorInstanceID, "resource-id": answer.Identity.ResourceID, "server-id": serverID,
	}
	// Public, and absent while kombify has no Wallet key to pin.
	if answer.WalletAuthorityKey != "" || answer.WalletAuthorityKeyID != "" {
		values["wallet-authority-key"], values["wallet-authority-key-id"] = answer.WalletAuthorityKey, answer.WalletAuthorityKeyID
	}
	for name, value := range values {
		accepted, known := declared.Pairing.Settings[name]
		if matched, err := regexp.MatchString(accepted.Pattern, value); err != nil || !known || !matched {
			return nil, fmt.Errorf("the pairing has no valid %s", name)
		}
		// The accepted patterns hold no quote, backslash, dollar or line break.
		fmt.Fprintf(&settings, "%s=\"%s\"\n", accepted.Env, value)
	}
	return settings.Bytes(), nil
}
