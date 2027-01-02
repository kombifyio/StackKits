package localowner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/householdapps"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// ApplicationSignInDiagnostic names the refusal of an application whose
// sign-in the homelab's Authority has not registered for this joined server.
const ApplicationSignInDiagnostic = "application_sign_in_needs_authority"

// ApplicationSignInRequests are the Pocket ID clients one application's bundle
// declares. The same request registers the client with this server's own Pocket
// ID, or with the Authority's on a joined server.
func ApplicationSignInRequests(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) []ApplicationOIDCClientRequest {
	requests := []ApplicationOIDCClientRequest{}
	for _, component := range bundle.Components {
		if component.PocketIDClient == nil {
			continue
		}
		secretRef := ApplicationOIDCClientSecretRef(bundle.WorkloadRef)
		if component.PocketIDClient.Public {
			secretRef = ""
		}
		requests = append(requests, ApplicationOIDCClientRequest{
			Public:            component.PocketIDClient.Public,
			WithoutPKCE:       component.PocketIDClient.WithoutPKCE,
			ClientID:          ApplicationOIDCClientID(bundle.WorkloadRef),
			RequiredPrivilege: bundle.RequiredPrivilege,
			Audience:          bundle.Route.Audience,
			Name:              "StackKit " + bundle.WorkloadRef,
			CallbackURLs: architecturev2renderer.PocketIDCallbackURLsForOrigins(component.PocketIDClient.CallbackURLs,
				architecturev2renderer.ApplicationRouteOrigins(bundle.Route)),
			SecretRef: secretRef,
		})
	}
	return requests
}

// ApplicationSignInDeclaration is the digest of what a client is issued for:
// its addresses, admission and kind.
func ApplicationSignInDeclaration(request ApplicationOIDCClientRequest) (string, error) {
	raw, err := json.Marshal(struct {
		ClientID     string   `json:"clientId"`
		CallbackURLs []string `json:"callbackUrls"`
		Privilege    string   `json:"requiredPrivilege"`
		Audience     any      `json:"audience"`
		Public       bool     `json:"public"`
		WithoutPKCE  bool     `json:"withoutPKCE,omitempty"`
	}{request.ClientID, request.CallbackURLs, request.RequiredPrivilege, request.Audience, request.Public, request.WithoutPKCE})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

// ApplicationSignIn is where an application on this server signs people in: this
// server's own Pocket ID, or the Authority's on a joined server.
type ApplicationSignIn struct {
	Issuer   string
	ClientID string
	// Hosts maps the issuer's names inside the application's containers, as
	// Compose extra_hosts entries.
	Hosts []string
	// Joined is true when the issuer is the Authority's Pocket ID.
	Joined bool
}

// ApplicationSignInIssuer resolves the issuer and how containers reach it.
func ApplicationSignInIssuer(workspace string) (ApplicationSignIn, error) {
	joined, err := localevidence.LoadJoinedCore(workspace)
	switch {
	case err == nil:
		if joined.AuthorityLANAddress == "" {
			return ApplicationSignIn{Issuer: "https://" + joined.AuthorityIdentityHost, Joined: true}, nil
		}
		return ApplicationSignIn{
			Issuer: "https://" + joined.AuthorityIdentityHost, Joined: true,
			Hosts: []string{joined.AuthorityIdentityHost + ":" + joined.AuthorityLANAddress},
		}, nil
	case !errors.Is(err, localevidence.ErrJoinedCoreMissing):
		return ApplicationSignIn{}, err
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(workspace)
	if err != nil {
		return ApplicationSignIn{}, err
	}
	signIn := ApplicationSignIn{Issuer: address.PocketIDOrigin(), Hosts: []string{address.ServiceHost("id") + ":host-gateway"}}
	if host := address.OwnSignInHost(); host != "" {
		// The issuer itself: no public DNS answers the key-bound site.
		signIn.Hosts = append(signIn.Hosts, host+":host-gateway")
	}
	return signIn, nil
}

// ResolveApplicationSignIn is the issuer and client of one application. On a
// joined server it fails until the Authority's client is bound here.
func ResolveApplicationSignIn(workspace, workloadRef string) (ApplicationSignIn, error) {
	signIn, err := ApplicationSignInIssuer(workspace)
	if err != nil {
		return ApplicationSignIn{}, err
	}
	signIn.ClientID = ApplicationOIDCClientID(workloadRef)
	if !signIn.Joined {
		return signIn, nil
	}
	client, err := localevidence.JoinedApplicationClientFor(workspace, workloadRef, "")
	if err != nil {
		return ApplicationSignIn{}, applicationSignInRefused(workloadRef, err)
	}
	signIn.ClientID = client.ClientID
	return signIn, nil
}

func applicationSignInRefused(workloadRef string, err error) error {
	if errors.Is(err, localevidence.ErrJoinedApplicationClientMissing) {
		return actionableerror.WithDiagnostic(ApplicationSignInDiagnostic,
			fmt.Errorf("application %s signs people in itself, and the homelab's Authority has not registered its current addresses for this joined server", workloadRef))
	}
	return err
}

// RequireJoinedApplicationSignIn reports whether this server is joined and, if
// it is, refuses an application whose only door is the home sign-in and that
// VerifyJoinedApplicationClients refuses.
func RequireJoinedApplicationSignIn(workspace string, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) (bool, error) {
	if _, err := localevidence.LoadJoinedCore(workspace); errors.Is(err, localevidence.ErrJoinedCoreMissing) {
		return false, nil
	} else if err != nil {
		return true, err
	}
	if !bundle.RegistersOwnSignIn() || bundle.SignInBesideOwnLogin() {
		return true, nil
	}
	return true, VerifyJoinedApplicationClients(workspace, bundle)
}

// VerifyJoinedApplicationClients refuses an application of a joined server
// whose clients the Authority has not issued for exactly what its bundle
// declares, or whose secret is not in custody.
func VerifyJoinedApplicationClients(workspace string, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) error {
	requests := ApplicationSignInRequests(bundle)
	if len(requests) == 0 {
		return applicationSignInRefused(bundle.WorkloadRef, localevidence.ErrJoinedApplicationClientMissing)
	}
	for _, request := range requests {
		declaration, err := ApplicationSignInDeclaration(request)
		if err != nil {
			return err
		}
		if _, err := localevidence.JoinedApplicationClientFor(workspace, bundle.WorkloadRef, declaration); err != nil {
			return applicationSignInRefused(bundle.WorkloadRef, err)
		}
		if request.Public {
			continue
		}
		secret, err := localevidence.ResolveLocalSecretMaterial(workspace, request.SecretRef)
		clear(secret)
		if err != nil {
			return applicationSignInRefused(bundle.WorkloadRef, localevidence.ErrJoinedApplicationClientMissing)
		}
	}
	return nil
}

// joinedApplicationClientIDPrefix starts the client id of every application of
// a joined server; the server's digest and the workload follow.
const joinedApplicationClientIDPrefix = "stackkit-joined-"

// JoinedApplicationClientIDPrefix is the prefix of all clients of one joined
// server's applications at the Authority.
func JoinedApplicationClientIDPrefix(serverRef string) string {
	return joinedApplicationClientIDPrefix + joinedServerDigest(serverRef) + "-"
}

func joinedServerDigest(serverRef string) string {
	sum := sha256.Sum256([]byte(serverRef))
	return hex.EncodeToString(sum[:8])
}

type oidcClientRemover interface {
	ListOIDCClientIDs(context.Context) ([]string, error)
	DeleteOIDCClient(context.Context, string) error
}

// ValidateJoinedApplicationRequest admits only what an application of the
// catalog declares: an application the household is granted by name with the
// user privilege, or the vault with its own. A joined server cannot name
// another application or a weaker admission.
func ValidateJoinedApplicationRequest(request ApplicationOIDCClientRequest) error {
	workloadRef := strings.TrimPrefix(request.ClientID, "stackkit-")
	admitted := householdapps.IsGrantable(workloadRef) && request.RequiredPrivilege == "user" ||
		workloadRef == "vault" && request.RequiredPrivilege == "vault"
	if !admitted || request.ClientID != ApplicationOIDCClientID(workloadRef) || (request.Public && (workloadRef != "smart-home" || request.WithoutPKCE)) {
		return fmt.Errorf("localowner: %s with admission %q is no application a joined server can register", workloadRef, request.RequiredPrivilege)
	}
	if _, err := applicationOIDCCallbackURLs(request); err != nil {
		return err
	}
	if request.Audience != nil {
		if _, err := request.Audience.Groups(); err != nil || workloadRef == "vault" {
			return errors.New("localowner: the audience of " + workloadRef + " is invalid")
		}
	}
	return nil
}

// EnsureJoinedApplicationOIDCClient registers or converges, at the Authority,
// the client of one application on the joined server serverRef. The request is
// the application's own declaration, so the same admission rules apply as for an
// application of this server. newSecret replaces the client, which ends every
// earlier secret; the returned secret is empty only for a public client or one
// that keeps its secret.
func (s *Service) EnsureJoinedApplicationOIDCClient(ctx context.Context, serverRef string, request ApplicationOIDCClientRequest, newSecret bool) (string, []byte, error) {
	if err := ValidateJoinedApplicationRequest(request); err != nil {
		return "", nil, err
	}
	callbackURLs, err := applicationOIDCCallbackURLs(request)
	workloadRef := strings.TrimPrefix(request.ClientID, "stackkit-")
	if err != nil || strings.TrimSpace(serverRef) == "" || strings.TrimSpace(request.Name) == "" {
		return "", nil, errors.New("localowner: joined application client request is invalid")
	}
	_, client, err := s.ready(ctx)
	if err != nil {
		return "", nil, err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return "", nil, err
	}
	updater, canUpdate := client.(oidcClientUpdater)
	remover, canRemove := client.(oidcClientRemover)
	if !canUpdate || !canRemove {
		return "", nil, errors.New("localowner: Pocket ID client cannot converge a joined application")
	}
	groupIDs, err := applicationOIDCGroupIDs(ctx, client, request)
	if err != nil {
		return "", nil, err
	}
	clientID := JoinedApplicationClientIDPrefix(serverRef) + workloadRef
	desired := pocketid.RegisterClientRequest{
		ID: clientID, Name: request.Name, CallbackURLs: callbackURLs,
		IsPublic: request.Public, PkceEnabled: !request.WithoutPKCE, IsGroupRestricted: true, SkipConsent: true,
	}
	if request.Audience != nil {
		if desired.Description, err = applicationAudienceDescription(*request.Audience); err != nil {
			return "", nil, errors.New("localowner: application audience decision is invalid")
		}
	}
	existing, err := client.GetOIDCClient(ctx, clientID)
	if err != nil && !errors.Is(err, pocketid.ErrNotFound) {
		return "", nil, errors.New("localowner: Pocket ID joined application client readback failed")
	}
	registered := err == nil
	if registered && (newSecret || existing.IsPublic != request.Public) {
		if err := remover.DeleteOIDCClient(ctx, clientID); err != nil {
			return "", nil, err
		}
		registered = false
	}
	if !registered && !newSecret && !request.Public {
		return "", nil, errors.New("localowner: the Authority holds no client of " + workloadRef + " for this server any more; write the request again with --rotate")
	}
	secret := ""
	if registered {
		// Admission first: new addresses never meet the earlier groups.
		if _, err := client.UpdateOIDCClientAllowedUserGroups(ctx, clientID, groupIDs); err != nil {
			return "", nil, errors.New("localowner: Pocket ID joined application client group binding failed")
		}
		if _, err := updater.UpdateOIDCClient(ctx, clientID, desired); err != nil {
			return "", nil, errors.New("localowner: Pocket ID joined application client update failed")
		}
	} else {
		// A restricted client admits nobody until its groups are bound below.
		created, err := client.RegisterOIDCClient(ctx, desired)
		if err != nil || created == nil || (!request.Public && strings.TrimSpace(created.Secret) == "") {
			return "", nil, errors.New("localowner: Pocket ID joined application client registration failed")
		}
		secret = created.Secret
	}
	if _, err := client.UpdateOIDCClientAllowedUserGroups(ctx, clientID, groupIDs); err != nil {
		return "", nil, errors.New("localowner: Pocket ID joined application client group binding failed")
	}
	observed, err := client.GetOIDCClient(ctx, clientID)
	if err != nil || observed == nil || observed.ID != clientID || observed.IsPublic != request.Public || observed.PkceEnabled != desired.PkceEnabled ||
		!observed.IsGroupRestricted || !observed.SkipConsent || (request.Audience != nil && observed.Description != desired.Description) || !slices.Equal(observed.CallbackURLs, callbackURLs) || !samePocketIDGroupIDs(observed.AllowedUserGroups, groupIDs) {
		return "", nil, errors.New("localowner: joined application client admission readback differs")
	}
	if workloadRef == "photos" {
		if err := s.EnsureImmichUserClaims(ctx); err != nil {
			return "", nil, err
		}
	}
	return clientID, []byte(secret), nil
}

// RemoveJoinedApplicationOIDCClients deletes every application client of the
// joined server serverRef except those of the workloads in keep, and the exact
// further client ids in also.
func (s *Service) RemoveJoinedApplicationOIDCClients(ctx context.Context, serverRef string, keep, also []string) ([]string, error) {
	if strings.TrimSpace(serverRef) == "" {
		return nil, errors.New("localowner: a joined server reference is required")
	}
	prefix := JoinedApplicationClientIDPrefix(serverRef)
	return s.removeJoinedClients(ctx, func(id string) bool {
		workload, ours := strings.CutPrefix(id, prefix)
		return (ours && !slices.Contains(keep, workload)) || slices.Contains(also, id)
	})
}

// JoinedApplicationWorkloads names the applications of the joined server
// serverRef that have a client at the Authority.
func (s *Service) JoinedApplicationWorkloads(ctx context.Context, serverRef string) ([]string, error) {
	_, client, err := s.ready(ctx)
	if err != nil {
		return nil, err
	}
	lister, ok := client.(oidcClientRemover)
	if !ok {
		return nil, errors.New("localowner: Pocket ID client cannot list a joined server's sign-in")
	}
	ids, err := lister.ListOIDCClientIDs(ctx)
	if err != nil {
		return nil, err
	}
	workloads := []string{}
	for _, id := range ids {
		if workload, ours := strings.CutPrefix(id, JoinedApplicationClientIDPrefix(serverRef)); ours {
			workloads = append(workloads, workload)
		}
	}
	slices.Sort(workloads)
	return workloads, nil
}

// joinedServerClientID matches an application client of a joined server; the
// group is the digest of the server's owner reference.
var (
	joinedServerClientID   = regexp.MustCompile(`^stackkit-joined-([0-9a-f]{16})-.+$`)
	joinedTinyAuthClientID = regexp.MustCompile(`^stackkit-tinyauth-[0-9a-f]{16}$`)
)

// ConvergeJoinedTinyAuthSkipConsent ensures already-joined servers' TinyAuth
// Pocket ID clients skip the consent page (and keep PKCE enabled) during
// Authority Apply, without rotating secrets or requiring the join to run again.
// Clients that do not yet exist in Pocket ID are skipped; clients outside the
// joined TinyAuth namespace are refused fail-closed, and clients whose policy
// shape does not match a joined TinyAuth client are left untouched.
func (s *Service) ConvergeJoinedTinyAuthSkipConsent(ctx context.Context, clientIDs []string) error {
	if len(clientIDs) == 0 {
		return nil
	}
	unique := make([]string, 0, len(clientIDs))
	seen := make(map[string]bool, len(clientIDs))
	for _, id := range clientIDs {
		if !joinedTinyAuthClientID.MatchString(id) {
			return fmt.Errorf("localowner: %q is not a joined server TinyAuth client id", id)
		}
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	slices.Sort(unique)
	_, client, err := s.ready(ctx)
	if err != nil {
		return err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return err
	}
	updater, ok := client.(oidcClientUpdater)
	if !ok {
		return errors.New("localowner: Pocket ID client cannot converge a joined server's sign-in")
	}
	for _, id := range unique {
		existing, err := client.GetOIDCClient(ctx, id)
		if errors.Is(err, pocketid.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if existing == nil || existing.ID != id {
			return errors.New("localowner: joined server TinyAuth client readback differs")
		}
		if existing.SkipConsent && existing.PkceEnabled {
			continue
		}
		if !isJoinedTinyAuthClientShape(existing) {
			continue
		}
		settings := existing.Settings()
		settings.PkceEnabled = true
		settings.SkipConsent = true
		if _, err := updater.UpdateOIDCClient(ctx, existing.ID, settings); err != nil {
			return errors.New("localowner: joined server TinyAuth SkipConsent update failed")
		}
		observed, err := client.GetOIDCClient(ctx, existing.ID)
		if err != nil || observed == nil || observed.ID != id || !observed.SkipConsent || !observed.PkceEnabled {
			return errors.New("localowner: joined server TinyAuth SkipConsent readback differs")
		}
	}
	return nil
}

func isJoinedTinyAuthClientShape(client *pocketid.OIDCClient) bool {
	if client == nil || client.IsPublic || !client.IsGroupRestricted ||
		!strings.HasPrefix(client.Name, "StackKits TinyAuth ") || len(client.CallbackURLs) == 0 {
		return false
	}
	for _, callback := range client.CallbackURLs {
		rest, ok := strings.CutPrefix(callback, "https://")
		if !ok {
			return false
		}
		host, ok := strings.CutSuffix(rest, "/api/oauth/callback/pocketid")
		if !ok || host == "" || strings.ContainsAny(host, "/?# \t\r\n") {
			return false
		}
	}
	return true
}

// RemoveUnlistedJoinedClients deletes every application client of a joined
// server that is not one of serverRefs, and every further client also names.
func (s *Service) RemoveUnlistedJoinedClients(ctx context.Context, serverRefs []string, also func(string) bool) ([]string, error) {
	current := map[string]bool{}
	for _, ref := range serverRefs {
		current[joinedServerDigest(ref)] = true
	}
	return s.removeJoinedClients(ctx, func(id string) bool {
		match := joinedServerClientID.FindStringSubmatch(id)
		return (match != nil && !current[match[1]]) || also(id)
	})
}

// removeJoinedClients reads what Pocket ID holds, so a client no record names is
// removed too, deletes what is obsolete and reads the result back.
func (s *Service) removeJoinedClients(ctx context.Context, obsolete func(string) bool) ([]string, error) {
	_, client, err := s.ready(ctx)
	if err != nil {
		return nil, err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return nil, err
	}
	remover, ok := client.(oidcClientRemover)
	if !ok {
		return nil, errors.New("localowner: Pocket ID client cannot remove a joined server's sign-in")
	}
	ids, err := remover.ListOIDCClientIDs(ctx)
	if err != nil {
		return nil, err
	}
	removed := []string{}
	for _, id := range ids {
		if !obsolete(id) {
			continue
		}
		if err := remover.DeleteOIDCClient(ctx, id); err != nil {
			return removed, err
		}
		removed = append(removed, id)
	}
	if len(removed) == 0 {
		return removed, nil
	}
	if ids, err = remover.ListOIDCClientIDs(ctx); err != nil {
		return removed, err
	}
	if slices.ContainsFunc(ids, obsolete) {
		return removed, errors.New("localowner: Pocket ID still holds a client of the joined server")
	}
	return removed, nil
}

var joinedPhotosClientID = regexp.MustCompile(`^stackkit-joined-[0-9a-f]{16}-photos$`)

// photosClients are the confidential, restricted clients of Photos on this
// server and on the joined servers.
func photosClients(ctx context.Context, client pocketIDOwnerClient) ([]string, error) {
	candidates := []string{ApplicationOIDCClientID("photos")}
	if remover, ok := client.(oidcClientRemover); ok {
		ids, err := remover.ListOIDCClientIDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if joinedPhotosClientID.MatchString(id) {
				candidates = append(candidates, id)
			}
		}
	}
	found := []string{}
	for _, id := range candidates {
		observed, err := client.GetOIDCClient(ctx, id)
		if errors.Is(err, pocketid.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if observed == nil || observed.ID != id || observed.IsPublic || !observed.IsGroupRestricted {
			return nil, errors.New("localowner: Immich claims require the confidential restricted Photos client")
		}
		found = append(found, id)
	}
	return found, nil
}
