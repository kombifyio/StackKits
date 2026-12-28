// Package localowner realizes and verifies the init-owned human identity in
// the local PocketID runtime without exposing its bootstrap credential.
package localowner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
)

const (
	tinyAuthClientName     = "StackKits TinyAuth"
	ownerEnrollmentTTL     = 24 * time.Hour
	pocketIDHealthTimeout  = 2 * time.Minute
	ownerEnrollmentRelPath = ".stackkit/custody/pocketid-owner-enrollment.json"
)

// pocketIDLocalAPI is this Authority's Pocket ID API: its loopback
// publication on the host, or its name on the Basement core network when
// stackkit-server runs inside the core (STACKKIT_POCKETID_LOCAL_API). No
// other address is accepted, so the setting cannot point custody elsewhere.
var pocketIDLocalAPI = resolvePocketIDLocalAPI(os.Getenv(PocketIDLocalAPIEnvironment))

// PocketIDLocalAPIEnvironment selects the core network address of Pocket ID.
const PocketIDLocalAPIEnvironment = "STACKKIT_POCKETID_LOCAL_API"

const (
	pocketIDLoopbackAPI    = "http://127.0.0.1:1411"
	pocketIDCoreNetworkAPI = "http://pocketid:1411"
)

// PocketIDLocalAPI is the address this process reaches the Authority's
// Pocket ID API at.
func PocketIDLocalAPI() string { return pocketIDLocalAPI }

func resolvePocketIDLocalAPI(value string) string {
	if strings.TrimSpace(value) == pocketIDCoreNetworkAPI {
		return pocketIDCoreNetworkAPI
	}
	return pocketIDLoopbackAPI
}

// pocketIDMembershipClient is required for projected household effects. Legacy
// owner bootstrap remains compatible with an unpatched standalone provider.
type pocketIDMembershipClient interface {
	RequireMembershipCAS(context.Context) error
	GetMembership(context.Context, string) (*pocketid.MembershipSnapshot, error)
	UpdateMembership(context.Context, pocketid.MembershipSnapshot, []string) (*pocketid.MembershipSnapshot, error)
	DeleteMembership(context.Context, pocketid.MembershipSnapshot) error
}

type pocketIDOwnerClient interface {
	WaitHealthy(context.Context, time.Duration) error
	BootstrapInitialAdmin(context.Context, string, string, string) (string, error)
	GetGroupIDByName(context.Context, string) (string, error)
	CreateUserGroup(context.Context, pocketid.CreateUserGroupRequest) (*pocketid.UserGroup, error)
	FindUsersByUsername(context.Context, string) ([]pocketid.User, error)
	ListUsers(context.Context) ([]pocketid.User, error)
	CreateUser(context.Context, pocketid.CreateUserRequest) (*pocketid.User, error)
	GetUser(context.Context, string) (*pocketid.User, error)
	DeleteUser(context.Context, string) error
	EnableUser(context.Context, string) (*pocketid.User, error)
	UpdateUserGroups(context.Context, string, []string) (*pocketid.User, error)
	ConfigureEmailVerificationSMTP(context.Context, pocketid.SMTPConfiguration) error
	DisableOwnAccountEdit(context.Context) error
	CreateOneTimeAccessToken(context.Context, string, time.Duration) (string, error)
	RetireOneTimeAccessToken(context.Context, string) error
	ListUserWebAuthnCredentials(context.Context, string) ([]pocketid.WebAuthnCredential, error)
	DeleteUserWebAuthnCredential(context.Context, string, string) error
	RevokeUserSessions(context.Context, string) error
	GetOIDCClient(context.Context, string) (*pocketid.OIDCClient, error)
	RegisterOIDCClient(context.Context, pocketid.RegisterClientRequest) (*pocketid.OIDCClient, error)
	CreateOIDCClientSecret(context.Context, string) (string, error)
	UpdateOIDCClientAllowedUserGroups(context.Context, string, []string) (*pocketid.OIDCClient, error)
}

type Service struct {
	workspaceRoot string
	client        pocketIDOwnerClient
	domainRuntime domainRuntimeHandoffRuntime
	now           func() time.Time
	// welcomeRouted reports whether the running core serves the guided welcome
	// page; nil means it does.
	welcomeRouted func(context.Context) bool
}

type Result struct {
	Binding        localevidence.OwnerRuntimeBinding
	EnrollmentPath string
}

func NewService(workspaceRoot string) (*Service, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil || strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("localowner: workspace root is required")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("localowner: workspace root must be an existing plain directory")
	}
	return &Service{workspaceRoot: filepath.Clean(absolute), domainRuntime: newDomainRuntimeHost(), now: time.Now, welcomeRouted: pocketidruntime.RoutesWelcomePage}, nil
}

func newServiceForTest(workspaceRoot string, client pocketIDOwnerClient, now time.Time) *Service {
	return &Service{workspaceRoot: workspaceRoot, client: client, now: func() time.Time { return now }}
}

// errPocketIDRuntimeLost marks the one divergence a rollout may repair on its
// own: PocketID no longer holds a resource this workspace recorded, because the
// host's containers and volumes were removed underneath it. A resource that is
// present but different is never this error — that is a genuine conflict, and
// overwriting it would take an identity the workspace does not own.
var errPocketIDRuntimeLost = errors.New("localowner: PocketID no longer holds the recorded runtime identity")

// Verify performs only authenticated readback. It verifies custody and the
// signed binding before any network request and never creates or updates a
// PocketID resource.
func (s *Service) Verify(ctx context.Context) (localevidence.OwnerRuntimeBinding, error) {
	return s.verifyOwnerRuntime(ctx, true)
}

// The retired-domain bridge may read the prior confidential client before
// enabling PKCE in place. Ordinary verification always requires current policy.
func (s *Service) verifyOwnerRuntime(ctx context.Context, requirePKCE bool) (localevidence.OwnerRuntimeBinding, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if err := s.verifyBoundOwnerRuntime(ctx, owner, client, binding, requirePKCE); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	return binding, nil
}

func (s *Service) verifyBoundOwnerRuntime(
	ctx context.Context,
	owner localevidence.OwnerCustody,
	client pocketIDOwnerClient,
	binding localevidence.OwnerRuntimeBinding,
	requirePKCE bool,
) error {
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return err
	}
	if err := s.verifyBoundOwner(ctx, client, owner, binding); err != nil {
		return err
	}
	groupIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return err
	}
	return s.verifyTinyAuthPocketIDBindingPolicy(ctx, client, owner, groupIDs, requirePKCE)
}

func (s *Service) ready(ctx context.Context) (localevidence.OwnerCustody, pocketIDOwnerClient, error) {
	if ctx == nil {
		return localevidence.OwnerCustody{}, nil, errors.New("localowner: context is required")
	}
	if err := ctx.Err(); err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	if s == nil || s.workspaceRoot == "" || s.now == nil {
		return localevidence.OwnerCustody{}, nil, errors.New("localowner: service is not initialized")
	}
	owner, err := localevidence.LoadOwnerCustody(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	client := s.client
	if client == nil {
		pocketClient := pocketid.NewClient(pocketIDLocalAPI, key)
		pocketClient.AuthorityLock = localevidence.PocketIDConfigurationLock(s.workspaceRoot)
		client = pocketClient
	}
	return owner, client, nil
}

var _ pocketIDOwnerClient = (*pocketid.Client)(nil)
