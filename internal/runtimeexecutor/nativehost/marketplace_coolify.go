package nativehost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const marketplaceDirectory = localbackuppolicy.MarketplaceRuntimeDirectory
const marketplaceProject = localbackuppolicy.MarketplaceComposeProject

// MarketplaceRevokedAccess reports access the Marketplace bootstrap revoked.
type MarketplaceRevokedAccess struct {
	RootTeamMembers int `json:"rootTeamMembers"`
	OIDCIdentities  int `json:"oidcIdentities"`
	// RootTeamInvitations counts pending team-0 invitations, which another
	// account could accept after the Apply to regain root-team access.
	RootTeamInvitations int `json:"rootTeamInvitations"`
}

type MarketplaceObservation struct {
	Status              string                     `json:"status"`
	RootAdmin           bool                       `json:"rootAdmin"`
	RegistrationClosed  bool                       `json:"registrationClosed"`
	AutoUpdateDisabled  bool                       `json:"autoUpdateDisabled"`
	PocketIDClientID    string                     `json:"pocketIdClientId"`
	ServerID            string                     `json:"serverId"`
	Proxy               string                     `json:"proxy"`
	APIPrivate          bool                       `json:"apiPrivate"`
	Image               string                     `json:"image"`
	UIProtected         bool                       `json:"uiProtected"`
	TrustMode           string                     `json:"trustMode,omitempty"`
	HostIsolated        bool                       `json:"hostIsolated"`
	PrivateListenerAddr string                     `json:"privateListenerAddr,omitempty"`
	OwnHostSSH          bool                       `json:"ownHostSSH"`
	SSH                 *marketplaceSSHObservation `json:"ssh,omitempty"`
	// APITokenAbilities and APITokenTeamWide are the read-back grant of the
	// node's Coolify API token; APITokenRolled reports a roll on this Apply.
	APITokenAbilities []string `json:"apiTokenAbilities"`
	APITokenTeamWide  bool     `json:"apiTokenTeamWide"`
	APITokenRolled    bool     `json:"apiTokenRolled"`
	// Dedicated kombify-agent-apps project and least-privilege agent token
	// read-back (ADR-0054 §3: read, write, deploy only; never read:sensitive or delete).
	AgentProjectUUID     string   `json:"agentProjectUuid,omitempty"`
	AgentProjectName     string   `json:"agentProjectName,omitempty"`
	AgentEnvironmentName string   `json:"agentEnvironmentName,omitempty"`
	AgentTokenAbilities  []string `json:"agentTokenAbilities,omitempty"`
	AgentTokenRolled     bool     `json:"agentTokenRolled,omitempty"`
	// RevokedForeignAccess counts root-team memberships and OIDC identities of
	// other accounts that the bootstrap revoked on this Apply.
	RevokedForeignAccess *MarketplaceRevokedAccess `json:"revokedForeignAccess,omitempty"`
}

type MarketplaceOperations interface {
	ApplyMarketplace(context.Context, architecturev2renderer.MarketplaceCoolifyDocument) (MarketplaceObservation, error)
}

// MarketplaceUpgradeAuthority is supplied by the installed lifecycle owner.
// It must verify the signed target-Apply join and prior executor checkpoint.
type MarketplaceUpgradeAuthority func(context.Context, architecturev2renderer.MarketplaceCoolifyDocument) error

type osMarketplaceOperations struct {
	workspace string
	upgrade   MarketplaceUpgradeAuthority
}
type marketplaceCustody struct {
	Version          string `json:"version"`
	OwnerRef         string `json:"ownerRef"`
	SiteRef          string `json:"siteRef"`
	NodeRef          string `json:"nodeRef"`
	Domain           string `json:"domain"`
	AppID            string `json:"appId"`
	AppKey           string `json:"appKey"`
	AdminPassword    string `json:"adminPassword"`
	DatabasePassword string `json:"databasePassword"`
	RedisPassword    string `json:"redisPassword"`
	PusherKey        string `json:"pusherKey"`
	PusherSecret     string `json:"pusherSecret"`
	APIToken         string `json:"apiToken,omitempty"`
	// PendingAPIToken is the replacement secret of an API token roll that has
	// not been confirmed by the bootstrap yet.
	PendingAPIToken      string            `json:"pendingApiToken,omitempty"`
	AgentProjectUUID     string            `json:"agentProjectUuid,omitempty"`
	AgentEnvironmentName string            `json:"agentEnvironmentName,omitempty"`
	AgentAPIToken        string            `json:"agentApiToken,omitempty"`
	PendingAgentAPIToken string            `json:"pendingAgentApiToken,omitempty"`
	TrustMode            string            `json:"trustMode,omitempty"`
	PrivateListenerAddr  string            `json:"privateListenerAddr,omitempty"`
	ServerID             string            `json:"serverId,omitempty"`
	CuratedProjects      map[string]string `json:"curatedProjects,omitempty"`
}

func NewOSMarketplaceOperations(workspace string, upgrade ...MarketplaceUpgradeAuthority) (MarketplaceOperations, error) {
	if len(upgrade) > 1 {
		return nil, errors.New("Marketplace requires one installed upgrade authority")
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil || strings.TrimSpace(workspace) == "" {
		return nil, errors.New("Marketplace requires its owner workspace")
	}
	root, err := confinedfs.Open(absolute)
	if err != nil {
		return nil, err
	}
	root.Close()
	operations := &osMarketplaceOperations{workspace: absolute}
	if len(upgrade) == 1 {
		operations.upgrade = upgrade[0]
	}
	return operations, nil
}

// marketplaceAPITokenAbilities is the least-privilege grant of the node's
// Coolify API token, in Coolify's stored order: it creates and changes the
// curated projects and services, deploys them and, since Coolify 4.6, needs
// its own delete ability to remove them. It never holds root or the separate
// read:sensitive/write:sensitive abilities. The token covers the root team:
// at Coolify 4.7 creating a project, and controlling the owner's store apps
// across projects, need a team-wide token, so it carries no project scope.
var marketplaceAPITokenAbilities = []string{"read", "write", "deploy", "delete"}

// marketplaceAgentProjectName and marketplaceAgentTokenAbilities implement the
// ADR-0054 §3 Layer-3 agent boundary: one dedicated Coolify project and one
// separate Sanctum token holding ONLY read, write and deploy (never delete or
// read:sensitive).
const (
	marketplaceAgentProjectName     = "kombify-agent-apps"
	marketplaceAgentEnvironmentName = "production"
)

var marketplaceAgentTokenAbilities = []string{"read", "write", "deploy"}

// marketplaceRollCandidate is the replacement plain-text token of a roll.
// Rolling keeps the Sanctum row, so the candidate keeps the held token's ID
// and only replaces its secret, in Coolify's own secret shape.
func marketplaceRollCandidate(held string) (string, error) {
	id, _, ok := strings.Cut(held, "|")
	if !ok || id == "" || strings.Trim(id, "0123456789") != "" {
		return "", errors.New("Marketplace API token custody is not a Coolify token")
	}
	entropy := make([]byte, 20)
	if _, err := rand.Read(entropy); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(entropy)
	return fmt.Sprintf("%s|%s%08x", id, secret, crc32.ChecksumIEEE([]byte(secret))), nil
}
