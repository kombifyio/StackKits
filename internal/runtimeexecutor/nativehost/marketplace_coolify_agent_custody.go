package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"github.com/kombifyio/stackkits/internal/extensions/deploy"
)

// CoolifyFacadeOperations lists the executable CLI and MCP operations.
// The underlying authorization policy also names non-executable approval gates.
func CoolifyFacadeOperations() []string {
	return []string{"status", "deploy", "restart", "domain-bind"}
}

// DescribeCoolifyFacade projects the same read-only contract for CLI and MCP.
// Read custody on each request so rotation and removal are visible immediately.
func DescribeCoolifyFacade(workspace string) map[string]any {
	return map[string]any{
		"engine":         "coolify",
		"deployContract": deploy.ContractVersion,
		"project":        coolify.AgentProjectName,
		"tools":          CoolifyFacadeOperations(),
		"agentScopes":    []string{coolify.ScopeRead, coolify.ScopeWrite, coolify.ScopeDeploy},
		"nodeCustody":    InspectCoolifyAgentCustody(workspace),
	}
}

// CoolifyAgentCustodySummary carries secret-free metadata about the installed
// Coolify kombify-agent-apps project on this node.
type CoolifyAgentCustodySummary struct {
	Installed           bool   `json:"installed"`
	Ready               bool   `json:"ready"`
	ProjectName         string `json:"projectName"`
	ProjectUUID         string `json:"projectUuid,omitempty"`
	EnvironmentName     string `json:"environmentName,omitempty"`
	ServerUUID          string `json:"serverUuid,omitempty"`
	Domain              string `json:"domain,omitempty"`
	TrustMode           string `json:"trustMode,omitempty"`
	HostIsolated        bool   `json:"hostIsolated"`
	PrivateListenerAddr string `json:"privateListenerAddr,omitempty"`
	Reason              string `json:"reason,omitempty"`
}

// CoolifyAgentCustody holds the private loopback connection and scoped agent
// token (read, write, deploy only) for the node's kombify-agent-apps project.
// Callers must never log or serialize Token.
type CoolifyAgentCustody struct {
	Endpoint        string
	ServerUUID      string
	ProjectName     string
	ProjectUUID     string
	EnvironmentName string
	Domain          string
	Token           string
	TokenScopes     []string
}

// MarketplaceBootstrapPHP returns the canonical Coolify bootstrap PHP source
// for contract verification in sensitive-boundary tests.
func MarketplaceBootstrapPHP() string {
	return marketplaceBootstrapPHP
}

// InspectCoolifyAgentCustody reads secret-free readiness metadata for the
// installed Coolify kombify-agent-apps project from node-private custody.
func InspectCoolifyAgentCustody(workspace string) CoolifyAgentCustodySummary {
	summary := CoolifyAgentCustodySummary{ProjectName: coolify.AgentProjectName}
	state, err := readMarketplaceCustodyFile(workspace)
	if err != nil {
		summary.Reason = err.Error()
		return summary
	}
	summary.Installed = true
	summary.Domain = state.Domain
	summary.ServerUUID = state.ServerID
	summary.ProjectUUID = state.AgentProjectUUID
	summary.EnvironmentName = state.AgentEnvironmentName
	if summary.EnvironmentName == "" {
		summary.EnvironmentName = marketplaceAgentEnvironmentName
	}
	summary.TrustMode = state.TrustMode
	if summary.TrustMode == "" {
		summary.TrustMode = string(coolify.TrustModeSingleNodeTrustedOwner)
	}
	summary.HostIsolated = summary.TrustMode == string(coolify.TrustModeIsolatedExtensionVM)
	summary.PrivateListenerAddr = state.PrivateListenerAddr
	if state.ServerID == "" || state.AgentProjectUUID == "" || state.AgentAPIToken == "" {
		summary.Reason = "Marketplace custody predates kombify-agent-apps bootstrap; rerun stackkit apply for marketplace to mint the scoped agent project and token"
		return summary
	}
	summary.Ready = true
	return summary
}

// LoadCoolifyAgentCustody loads the live loopback API endpoint and scoped
// agent token (read, write, deploy only) from node-private Marketplace custody.
func LoadCoolifyAgentCustody(ctx context.Context, workspace string) (CoolifyAgentCustody, error) {
	if ctx == nil {
		return CoolifyAgentCustody{}, errors.New("Coolify agent custody requires an execution context")
	}
	state, err := readMarketplaceCustodyFile(workspace)
	if err != nil {
		return CoolifyAgentCustody{}, err
	}
	if state.ServerID == "" || state.AgentProjectUUID == "" || state.AgentAPIToken == "" {
		return CoolifyAgentCustody{}, errors.New("Coolify kombify-agent-apps project or scoped agent token is not bootstrapped yet; rerun stackkit apply for marketplace")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return CoolifyAgentCustody{}, err
	}
	ops := &osMarketplaceOperations{workspace: abs}
	directory := filepath.Join(abs, filepath.FromSlash(marketplaceDirectory))
	endpoint, err := ops.endpoint(ctx, directory)
	if err != nil {
		return CoolifyAgentCustody{}, err
	}
	envName := strings.TrimSpace(state.AgentEnvironmentName)
	if envName == "" {
		envName = marketplaceAgentEnvironmentName
	}
	scopes := append([]string(nil), marketplaceAgentTokenAbilities...)
	if err := coolify.ValidateAgentTokenScopes(scopes); err != nil {
		return CoolifyAgentCustody{}, err
	}
	return CoolifyAgentCustody{
		Endpoint:        endpoint,
		ServerUUID:      state.ServerID,
		ProjectName:     coolify.AgentProjectName,
		ProjectUUID:     state.AgentProjectUUID,
		EnvironmentName: envName,
		Domain:          state.Domain,
		Token:           state.AgentAPIToken,
		TokenScopes:     scopes,
	}, nil
}

func readMarketplaceCustodyFile(workspace string) (marketplaceCustody, error) {
	var state marketplaceCustody
	if strings.TrimSpace(workspace) == "" {
		return state, errors.New("Marketplace custody requires an owner workspace path")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return state, err
	}
	root, err := confinedfs.Open(abs)
	if err != nil {
		return state, errors.New("Marketplace workspace is unavailable")
	}
	defer root.Close()
	view, err := root.View(marketplaceDirectory)
	if err != nil {
		return state, errors.New("Marketplace is not installed in this workspace")
	}
	file, err := view.Open("custody.json")
	if err != nil {
		return state, errors.New("Marketplace custody is not initialized in this workspace")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return state, errors.New("Marketplace custody permissions must remain private (0600)")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 65537))
	defer clear(raw)
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &state) != nil || state.Version != "stackkit.marketplace-custody/v1" {
		return state, errors.New("Marketplace custody is invalid")
	}
	return state, nil
}
