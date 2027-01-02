package identity

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/householdapps"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

// Applications that sign people in themselves on a joined server (homelab
// identity target §4). A joined server runs no Pocket ID, so the Authority
// registers their clients. The joined server lists every such application of
// its plan in one request signed with its state-read key, the Owner approves
// exactly that request with a passkey step-up of class client-registration, and
// the Authority answers with the clients, signed by its device credential
// issuer, each secret sealed to a key that never left the joined server. The
// two documents may be carried by anyone: neither holds a readable secret and
// neither can be altered or used for another server.
//
// The list is complete by definition: an application that is no longer in it
// loses its client, and removing the server deletes them all.
const (
	HomeJoinAppsRequestSchema = "stackkit.homelab-app-sign-in-request/v1"
	HomeJoinAppsSchema        = "stackkit.homelab-app-sign-in/v1"

	homeJoinAppsRequestType = "stackkit-join-apps-request+jwt"
	homeJoinAppsType        = "stackkit-join-apps+jwt"
	homeJoinAppsPendingPath = homeJoinDir + "/apps-request.json"
	homeJoinAppsMaxAge      = time.Hour
	homeJoinAppsCaptureInfo = "stackkit.homelab-app-sign-in-capture/v1\x00"
	homeJoinMaxApps         = 32
	homeJoinMaxCallbacks    = 64
)

var (
	homeJoinTinyAuthClient = regexp.MustCompile(`^stackkit-tinyauth-[0-9a-f]{16}$`)
	homeJoinAppRef         = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
	// homeJoinFixedCallbacks are the callbacks of an application that are not on
	// its own address: the sign-in return of the Immich phone app.
	homeJoinFixedCallbacks = map[string][]string{"photos": {"app.immich:///oauth-callback", "https://kombify.io/app/immich-oauth"}}
)

// HomeJoinAppsDocument carries a signed request or answer.
type HomeJoinAppsDocument struct {
	Schema string `json:"schema"`
	Signed string `json:"signed"`
}

// homeJoinApp is what one application on the joined server declares.
type homeJoinApp struct {
	WorkloadRef       string                  `json:"workloadRef"`
	CallbackURLs      []string                `json:"callbackUrls"`
	RequiredPrivilege string                  `json:"requiredPrivilege,omitempty"`
	Audience          *householdapps.Audience `json:"audience,omitempty"`
	Public            bool                    `json:"public,omitempty"`
	WithoutPKCE       bool                    `json:"withoutPKCE,omitempty"`
	// BesideOwnLogin tells Homelab that the application also runs without this
	// sign-in, so a refused registration does not hold the deploy.
	BesideOwnLogin bool `json:"besideOwnLogin,omitempty"`
	// NewSecret asks for a new secret; the earlier one ends.
	NewSecret bool `json:"newSecret,omitempty"`
}

func (app homeJoinApp) request() localowner.ApplicationOIDCClientRequest {
	return localowner.ApplicationOIDCClientRequest{
		Public: app.Public, WithoutPKCE: app.WithoutPKCE, ClientID: localowner.ApplicationOIDCClientID(app.WorkloadRef), RequiredPrivilege: app.RequiredPrivilege,
		Audience: app.Audience, CallbackURLs: app.CallbackURLs,
	}
}

type homeJoinAppsRequestClaims struct {
	jwt.Claims
	RecipientKey string        `json:"recipientKey"`
	Applications []homeJoinApp `json:"applications"`
}

type homeJoinAppClient struct {
	WorkloadRef  string `json:"workloadRef"`
	ClientID     string `json:"clientId"`
	SealedSecret string `json:"sealedSecret,omitempty"`
}

type homeJoinAppsClaims struct {
	jwt.Claims
	PocketIDIssuer string              `json:"pocketIdIssuer"`
	Clients        []homeJoinAppClient `json:"clients"`
}

// homeJoinAppsPending is the joined server's side of one open request: the
// private key its secrets are sealed to and what it asked for.
type homeJoinAppsPending struct {
	ID           string        `json:"id"`
	RecipientKey []byte        `json:"recipientKey"`
	RequestedAt  time.Time     `json:"requestedAt"`
	Applications []homeJoinApp `json:"applications"`
}

func homeJoinAppsCaptureContext(requestID, serverRef, issuer string, client homeJoinAppClient) []byte {
	return []byte(homeJoinAppsCaptureInfo + strings.Join([]string{requestID, serverRef, issuer, client.WorkloadRef, client.ClientID}, "\n"))
}

func signHomeJoinDocument(key ed25519.PrivateKey, keyID, typ string, claims any) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key},
		(&jose.SignerOptions{}).WithType(jose.ContentType(typ)).WithHeader("kid", keyID))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func parseHomeJoinAppsDocument(raw []byte, schema, typ string) (HomeJoinAppsDocument, *jwt.JSONWebToken, error) {
	var document HomeJoinAppsDocument
	if len(raw) == 0 || len(raw) > homeJoinMaxBytes || decodeHomeJoinStrict(raw, &document) != nil || document.Schema != schema {
		return document, nil, ErrHomeJoinRefused
	}
	token, err := jwt.ParseSigned(document.Signed, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil || len(token.Headers) != 1 || token.Headers[0].JSONWebKey != nil || token.Headers[0].ExtraHeaders[jose.HeaderType] != typ {
		return document, nil, ErrHomeJoinRefused
	}
	return document, token, nil
}

// RequestHomeJoinedApps runs on the joined server's host: it signs the complete
// list of applications of the current plan that sign people in themselves. An
// application keeps its secret unless it has none here or rotate asks for a new
// one. The key the secrets are sealed to stays in this server's custody until
// the answer is bound; a new request replaces an open one.
//
// The returned code is what the Owner compares with the one the Hub shows.
func RequestHomeJoinedApps(root string, bundles []architecturev2renderer.ApplicationDeliveryBundleDescriptor, rotate bool, now time.Time) (document HomeJoinAppsDocument, refs []string, code string, err error) {
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return HomeJoinAppsDocument{}, nil, "", errors.New("identity: this server has not joined an Authority; its own Pocket ID registers its applications with stackkit apply")
	}
	now = now.UTC().Truncate(time.Second)
	apps := []homeJoinApp{}
	refs = []string{}
	for _, deployed := range bundles {
		if !deployed.RegistersOwnSignIn() {
			continue
		}
		requests := localowner.ApplicationSignInRequests(deployed)
		if len(requests) != 1 {
			return HomeJoinAppsDocument{}, nil, "", errors.New("identity: application " + deployed.WorkloadRef + " does not declare exactly one sign-in client")
		}
		request := requests[0]
		app := homeJoinApp{WorkloadRef: deployed.WorkloadRef, CallbackURLs: request.CallbackURLs, WithoutPKCE: request.WithoutPKCE, RequiredPrivilege: request.RequiredPrivilege,
			Audience: request.Audience, Public: request.Public, BesideOwnLogin: deployed.SignInBesideOwnLogin()}
		if !app.Public {
			_, boundErr := localevidence.JoinedApplicationClientFor(root, deployed.WorkloadRef, "")
			secret, secretErr := localevidence.ResolveLocalSecretMaterial(root, request.SecretRef)
			clear(secret)
			app.NewSecret = rotate || boundErr != nil || secretErr != nil
		}
		apps, refs = append(apps, app), append(refs, app.WorkloadRef)
	}
	slices.SortFunc(apps, func(a, b homeJoinApp) int { return strings.Compare(a.WorkloadRef, b.WorkloadRef) })
	slices.Sort(refs)
	recipient, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return HomeJoinAppsDocument{}, nil, "", err
	}
	key, err := loadHomeJoinKey(root, homeJoinClientKeyPath, "state-read")
	if err != nil {
		return HomeJoinAppsDocument{}, nil, "", err
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return HomeJoinAppsDocument{}, nil, "", errors.New("identity: unreadable state-read key")
	}
	id := base64.RawURLEncoding.EncodeToString(randomHomeJoinBytes())
	claims := homeJoinAppsRequestClaims{
		Claims: jwt.Claims{Issuer: bundle.Server.OwnerRef, Audience: jwt.Audience{bundle.DeviceIssuer.Issuer},
			IssuedAt: jwt.NewNumericDate(now), ID: id},
		RecipientKey: base64.RawURLEncoding.EncodeToString(recipient.PublicKey().Bytes()), Applications: apps,
	}
	signed, err := signHomeJoinDocument(private, bundle.ClientKeyThumbprint, homeJoinAppsRequestType, claims)
	if err != nil {
		return HomeJoinAppsDocument{}, nil, "", err
	}
	pending, err := json.Marshal(homeJoinAppsPending{ID: id, RecipientKey: recipient.Bytes(), RequestedAt: now, Applications: apps})
	if err != nil {
		return HomeJoinAppsDocument{}, nil, "", err
	}
	defer clear(pending)
	if err := writeHomePrivate(root, homeJoinAppsPendingPath, pending, false); err != nil {
		return HomeJoinAppsDocument{}, nil, "", err
	}
	return HomeJoinAppsDocument{Schema: HomeJoinAppsRequestSchema, Signed: signed}, refs, homeJoinAppsCode(signed), nil
}

// homeJoinedHostRefusal says why a joined server may not have host as the
// address of a sign-in client, or "" when it may: the host lies inside the names
// the Owner approved for the server and covers none of the Authority's.
func homeJoinedHostRefusal(server HomeJoinServer, authorityNames []string, host string) string {
	inside := func(name, tree string) bool { return name == tree || strings.HasSuffix(name, "."+tree) }
	if !homeJoinHostname.MatchString(host) || !slices.ContainsFunc(server.Hostnames, func(tree string) bool { return inside(host, tree) }) {
		return "lies outside the names the Owner approved for " + server.NodeRef
	}
	for _, name := range authorityNames {
		if inside(host, name) || inside(name, host) {
			return "cannot cover the Authority's name " + name
		}
	}
	return ""
}

func verifyHomeJoinApps(server HomeJoinServer, authorityNames []string, apps []homeJoinApp) error {
	if len(apps) > homeJoinMaxApps {
		return ErrHomeJoinRefused
	}
	seen := map[string]bool{}
	for _, app := range apps {
		if !homeJoinAppRef.MatchString(app.WorkloadRef) || seen[app.WorkloadRef] || len(app.CallbackURLs) == 0 || len(app.CallbackURLs) > homeJoinMaxCallbacks ||
			(app.Public && app.NewSecret) {
			return ErrHomeJoinRefused
		}
		if err := localowner.ValidateJoinedApplicationRequest(app.request()); err != nil {
			return err
		}
		seen[app.WorkloadRef] = true
		own := false
		for _, callback := range app.CallbackURLs {
			if slices.Contains(homeJoinFixedCallbacks[app.WorkloadRef], callback) {
				continue
			}
			parsed, err := url.Parse(callback)
			// Only the one plain spelling: Pocket ID compares the text, and the
			// check below must read the host a browser will.
			if err != nil || !strings.HasPrefix(parsed.Path, "/") || callback != (&url.URL{Scheme: "https", Host: parsed.Hostname(), Path: parsed.Path}).String() {
				return errors.New("identity: the callback address of " + app.WorkloadRef + " is not a plain https address")
			}
			if refusal := homeJoinedHostRefusal(server, authorityNames, parsed.Hostname()); refusal != "" {
				return errors.New("identity: the address " + parsed.Hostname() + " of " + app.WorkloadRef + " " + refusal)
			}
			own = true
		}
		if !own {
			return ErrHomeJoinRefused
		}
	}
	return nil
}

// currentHomeJoinedServer is the current registry entry whose key signed token.
func currentHomeJoinedServer(root, keyID string, now time.Time) (homeJoinedServer, error) {
	servers, err := loadHomeJoinedServers(root)
	if err != nil {
		return homeJoinedServer{}, errors.New("identity: this Authority has no joined servers")
	}
	for _, entry := range servers.Servers {
		// A Modern Homelab Cloud member runs no application with its own sign-in.
		if keyID != "" && entry.MemberKeyID == "" && !entry.Removed && now.Before(entry.ExpiresAt) && entry.ClientKey.KeyID == keyID {
			return entry, nil
		}
	}
	return homeJoinedServer{}, errors.New("identity: the request is not signed by a current joined server of this Authority")
}

// homeJoinAppsCode is the short code of one signed request, shown on the joined
// server and in the Hub.
func homeJoinAppsCode(signed string) string {
	digest := sha256.Sum256([]byte(signed))
	return hex.EncodeToString(digest[:4]) + "-" + hex.EncodeToString(digest[4:8])
}

// homeJoinAppsSummary tells the Owner what the step-up approves: the server and
// its names, every application with an admission other than its usual one, and
// the applications that lose their sign-in.
func homeJoinAppsSummary(server HomeJoinServer, apps []homeJoinApp, removed []string, code string) (string, error) {
	list := make([]string, 0, len(apps))
	for _, app := range apps {
		text := app.WorkloadRef
		if app.Audience != nil {
			text += " [only " + app.Audience.Members + "]"
			if app.Audience.Members == "household" {
				text = app.WorkloadRef + " [every member]"
			}
		}
		list = append(list, text)
	}
	summary := "Own sign-in on " + server.NodeRef + " at " + strings.Join(server.Hostnames, ", ")
	if len(list) > 0 {
		summary += " for " + strings.Join(list, ", ")
	}
	if len(removed) > 0 {
		summary += "; ends " + strings.Join(removed, ", ")
	}
	summary += " (request " + code + ")"
	if len(summary) <= homeStepUpSummaryMax {
		return summary, nil
	}
	// The names were approved with the join; the applications are never cut.
	summary = strings.Replace(summary, " at "+strings.Join(server.Hostnames, ", "), "", 1)
	if len(summary) > homeStepUpSummaryMax {
		return "", errors.New("identity: the request names more applications than one approval can show")
	}
	return summary, nil
}

// HomeJoinedAppsResult names what one registration changed at the Authority.
type HomeJoinedAppsResult struct {
	Registered []string `json:"registered"`
	Removed    []string `json:"removed"`
}

// RegisterHomeJoinedApps runs on the Authority's host. It admits a request
// signed by a current joined server, at most homeJoinAppsMaxAge old, whose
// addresses lie inside the names the Owner approved for that server. After the
// Owner's passkey step-up it holds the joined-servers registry, checks the
// server again, deletes the clients of applications that are no longer listed
// and registers or converges the listed ones under the same admission rules as
// this server's own applications. The same request may be registered again
// within its age; every run needs its own step-up.
//
//nolint:gocyclo // One ordered list of independent refusals before the effects.
func RegisterHomeJoinedApps(ctx context.Context, root string, raw []byte, approve func(context.Context, HomeStepUpAction, string) error, clock func() time.Time) (HomeJoinAppsDocument, HomeJoinedAppsResult, error) {
	fail := func(err error) (HomeJoinAppsDocument, HomeJoinedAppsResult, error) {
		return HomeJoinAppsDocument{}, HomeJoinedAppsResult{}, err
	}
	document, token, err := parseHomeJoinAppsDocument(raw, HomeJoinAppsRequestSchema, homeJoinAppsRequestType)
	if err != nil {
		return fail(err)
	}
	issuer, err := loadHomeDeviceIssuer(root)
	if err != nil {
		return fail(errors.New("identity: the Authority has no device credential issuer yet; enroll a device first"))
	}
	address, err := homeIdentityAddress(root)
	if err != nil {
		return fail(err)
	}
	authority, err := homeAuthority(root)
	if err != nil {
		return fail(err)
	}
	// verify runs before the step-up and again under the registry lock: the
	// approval takes up to minutes, and the server may be gone by then.
	verify := func(now time.Time) (homeJoinedServer, homeJoinAppsRequestClaims, []byte, error) {
		var claims homeJoinAppsRequestClaims
		entry, err := currentHomeJoinedServer(root, token.Headers[0].KeyID, now)
		if err != nil {
			return entry, claims, nil, err
		}
		if token.Claims(entry.ClientKey.Key, &claims) != nil || claims.Issuer != entry.Server.OwnerRef ||
			len(claims.Audience) != 1 || claims.Audience[0] != issuer.issuer || claims.IssuedAt == nil || len(claims.ID) < 22 {
			return entry, claims, nil, ErrHomeJoinRefused
		}
		issued := claims.IssuedAt.Time()
		if issued.After(now.Add(HomeClockLeeway)) || now.Sub(issued) > homeJoinAppsMaxAge {
			return entry, claims, nil, errors.New("identity: the request is older than one hour; write a new one on the joined server")
		}
		recipient, err := base64.RawURLEncoding.Strict().DecodeString(claims.RecipientKey)
		if err != nil || len(recipient) != 32 {
			return entry, claims, nil, ErrHomeJoinRefused
		}
		names := append(homeJoinIdentityNames(address), loadHomeAuthorityHosts(root)...)
		return entry, claims, recipient, verifyHomeJoinApps(entry.Server, names, claims.Applications)
	}
	entry, claims, _, err := verify(clock().UTC())
	if err != nil {
		return fail(err)
	}
	service, err := localowner.NewService(root)
	if err != nil {
		return fail(err)
	}
	held, err := service.JoinedApplicationWorkloads(ctx, entry.Server.OwnerRef)
	if err != nil {
		return fail(err)
	}
	ended := slices.DeleteFunc(slices.Clone(held), func(workload string) bool {
		return slices.ContainsFunc(claims.Applications, func(app homeJoinApp) bool { return app.WorkloadRef == workload })
	})
	for _, app := range claims.Applications {
		if !app.Public && !app.NewSecret && !slices.Contains(held, app.WorkloadRef) {
			return fail(errors.New("identity: this Authority holds no sign-in of " + app.WorkloadRef + " for this server any more; write the request again with --rotate"))
		}
	}
	summary, err := homeJoinAppsSummary(entry.Server, claims.Applications, ended, homeJoinAppsCode(document.Signed))
	if err != nil {
		return fail(err)
	}
	digest := sha256.Sum256([]byte(document.Signed))
	action, err := NewHomeStepUpAction(HomeStepUpClientRegistration, struct {
		AuthoritySiteRef string        `json:"authoritySiteRef"`
		ServerRef        string        `json:"serverRef"`
		RequestSHA256    string        `json:"requestSha256"`
		Applications     []homeJoinApp `json:"applications"`
	}{authority.SiteRef, entry.Server.OwnerRef, hex.EncodeToString(digest[:]), claims.Applications})
	if err != nil {
		return fail(err)
	}
	if approve == nil {
		return fail(ErrHomeStepUpDenied)
	}
	if err := approve(ctx, action, summary); err != nil {
		return fail(err)
	}
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return fail(err)
	}
	defer release()
	now := clock().UTC().Truncate(time.Second)
	entry, claims, recipient, err := verify(now)
	if err != nil {
		return fail(err)
	}
	public, err := ecdh.X25519().NewPublicKey(recipient)
	if err != nil {
		return fail(ErrHomeJoinRefused)
	}
	sealKey, err := hpke.NewDHKEMPublicKey(public)
	if err != nil {
		return fail(ErrHomeJoinRefused)
	}
	result := HomeJoinedAppsResult{Registered: []string{}}
	for _, app := range claims.Applications {
		result.Registered = append(result.Registered, app.WorkloadRef)
	}
	if result.Removed, err = service.RemoveJoinedApplicationOIDCClients(ctx, entry.Server.OwnerRef, result.Registered, nil); err != nil {
		return fail(err)
	}
	answer := homeJoinAppsClaims{
		Claims: jwt.Claims{Issuer: issuer.issuer, Audience: jwt.Audience{entry.Server.OwnerRef}, IssuedAt: jwt.NewNumericDate(now), ID: claims.ID},
		// The device credential issuer signs it, so the joined server verifies it
		// with the key of its installed trust bundle.
		PocketIDIssuer: address.PocketIDOrigin(), Clients: []homeJoinAppClient{},
	}
	for _, app := range claims.Applications {
		request := app.request()
		request.Name = "StackKit " + app.WorkloadRef + " on " + entry.Server.NodeRef
		clientID, secret, err := service.EnsureJoinedApplicationOIDCClient(ctx, entry.Server.OwnerRef, request, app.NewSecret)
		if err != nil {
			return fail(fmt.Errorf("identity: register the sign-in of %s; register the same request again: %w", app.WorkloadRef, err))
		}
		client := homeJoinAppClient{WorkloadRef: app.WorkloadRef, ClientID: clientID}
		if len(secret) > 0 {
			sealed, sealErr := hpke.Seal(sealKey, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(),
				homeJoinAppsCaptureContext(claims.ID, entry.Server.OwnerRef, answer.PocketIDIssuer, client), secret)
			clear(secret)
			if sealErr != nil {
				return fail(errors.New("identity: the client secret could not be sealed to the joined server"))
			}
			client.SealedSecret = base64.RawURLEncoding.EncodeToString(sealed)
		}
		answer.Clients = append(answer.Clients, client)
	}
	signed, err := signHomeJoinDocument(issuer.private, issuer.keyID, homeJoinAppsType, answer)
	if err != nil {
		return fail(err)
	}
	return HomeJoinAppsDocument{Schema: HomeJoinAppsSchema, Signed: signed}, result, nil
}

// BindHomeJoinedApps runs on the joined server's host: it admits only the
// Authority's answer to this server's open request, opens the secrets into
// issued-secret custody and records the clients. Applications the request no
// longer listed lose their record and secret here too. The next apply configures
// the applications with it.
func BindHomeJoinedApps(root string, raw []byte, now time.Time) (localevidence.JoinedApplicationClients, error) {
	fail := func(err error) (localevidence.JoinedApplicationClients, error) {
		return localevidence.JoinedApplicationClients{}, err
	}
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return fail(errors.New("identity: this server has not joined an Authority"))
	}
	signIn, err := localowner.ApplicationSignInIssuer(root)
	if err != nil {
		return fail(err)
	}
	pendingRaw, err := readHomePrivate(root, homeJoinAppsPendingPath, homeJoinMaxBytes)
	if err != nil {
		return fail(errors.New("identity: this server has no open sign-in request; an answer is bound once"))
	}
	defer clear(pendingRaw)
	var pending homeJoinAppsPending
	if decodeHomeJoinStrict(pendingRaw, &pending) != nil || pending.ID == "" {
		return fail(errors.New("identity: unreadable sign-in request custody"))
	}
	defer clear(pending.RecipientKey)
	_, token, err := parseHomeJoinAppsDocument(raw, HomeJoinAppsSchema, homeJoinAppsType)
	if err != nil {
		return fail(err)
	}
	public, ok := bundle.DeviceIssuer.Key.Key.(ed25519.PublicKey)
	var answer homeJoinAppsClaims
	if !ok || token.Headers[0].KeyID != bundle.DeviceIssuer.KeyID || token.Claims(public, &answer) != nil ||
		answer.Issuer != bundle.DeviceIssuer.Issuer || len(answer.Audience) != 1 || answer.Audience[0] != bundle.Server.OwnerRef ||
		answer.ID != pending.ID || answer.IssuedAt == nil || answer.IssuedAt.Time().After(now.Add(HomeClockLeeway)) ||
		!signIn.Joined || answer.PocketIDIssuer != signIn.Issuer || len(answer.Clients) != len(pending.Applications) {
		return fail(errors.New("identity: the document is not the Authority's answer to this server's open sign-in request"))
	}
	private, err := ecdh.X25519().NewPrivateKey(pending.RecipientKey)
	if err != nil {
		return fail(errors.New("identity: unreadable sign-in request custody"))
	}
	openKey, err := hpke.NewDHKEMPrivateKey(private)
	if err != nil {
		return fail(err)
	}
	prefix := localowner.JoinedApplicationClientIDPrefix(bundle.Server.OwnerRef)
	secrets, bound := map[string][]byte{}, []localevidence.JoinedApplicationClient{}
	defer func() {
		for _, secret := range secrets {
			clear(secret)
		}
	}()
	// Everything is verified and opened before the first custody write.
	for index, app := range pending.Applications {
		client := answer.Clients[index]
		if client.WorkloadRef != app.WorkloadRef || client.ClientID != prefix+app.WorkloadRef || (app.Public && client.SealedSecret != "") ||
			(app.NewSecret && client.SealedSecret == "") {
			return fail(errors.New("identity: the Authority's answer names another client for " + app.WorkloadRef))
		}
		if client.SealedSecret != "" {
			sealed, err := base64.RawURLEncoding.Strict().DecodeString(client.SealedSecret)
			if err != nil {
				return fail(ErrHomeJoinRefused)
			}
			secret, err := hpke.Open(openKey, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(),
				homeJoinAppsCaptureContext(pending.ID, bundle.Server.OwnerRef, answer.PocketIDIssuer, homeJoinAppClient{WorkloadRef: client.WorkloadRef, ClientID: client.ClientID}), sealed)
			if err != nil || len(secret) < 32 {
				return fail(errors.New("identity: the secret of " + app.WorkloadRef + " does not open with this server's key"))
			}
			secrets[app.WorkloadRef] = secret
		}
		declaration, err := localowner.ApplicationSignInDeclaration(app.request())
		if err != nil {
			return fail(err)
		}
		bound = append(bound, localevidence.JoinedApplicationClient{WorkloadRef: app.WorkloadRef, ClientID: client.ClientID, Public: app.Public, Declaration: declaration})
	}
	prior, err := localevidence.LoadJoinedApplicationClients(root)
	if err != nil && !errors.Is(err, localevidence.ErrJoinedApplicationClientMissing) {
		return fail(err)
	}
	// A crash in between leaves an application without its secret or record,
	// which Apply refuses; the same answer can be bound again.
	for _, application := range prior.Applications {
		if application.Public || slices.ContainsFunc(bound, func(client localevidence.JoinedApplicationClient) bool {
			return client.WorkloadRef == application.WorkloadRef
		}) {
			continue
		}
		if err := localevidence.RemoveLocalIssuedSecret(root, localowner.ApplicationOIDCClientSecretRef(application.WorkloadRef)); err != nil {
			return fail(err)
		}
	}
	for ref, secret := range secrets {
		if err := localevidence.StoreLocalIssuedSecret(root, localowner.ApplicationOIDCClientSecretRef(ref), secret); err != nil {
			return fail(err)
		}
	}
	record, err := localevidence.StoreJoinedApplicationClients(root, bound, now)
	if err != nil {
		return fail(err)
	}
	if err := removeHomePrivate(root, homeJoinAppsPendingPath); err != nil {
		return fail(err)
	}
	return record, nil
}

// discardHomeJoinedApps ends the applications' sign-in on a server that leaves
// its Authority: the open request, the record and the secrets go. This server's
// own Pocket ID registers the applications again with the next apply.
func discardHomeJoinedApps(root string) error {
	if err := removeHomePrivate(root, homeJoinAppsPendingPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return localevidence.DiscardJoinedApplicationClients(root, func(application localevidence.JoinedApplicationClient) error {
		if application.Public {
			return nil
		}
		return localevidence.RemoveLocalIssuedSecret(root, localowner.ApplicationOIDCClientSecretRef(application.WorkloadRef))
	})
}

// EndHomeJoinedServer ends a joined server at the Authority: first its trust
// (RemoveHomeJoinedServer), then every sign-in client it holds here, its
// TinyAuth's and its applications'. When Pocket ID does not confirm the deletion
// it fails and names no success; the server stays removed, and running it again
// finishes the deletion.
func EndHomeJoinedServer(ctx context.Context, root, ref string, now time.Time) ([]string, error) {
	removeErr := RemoveHomeJoinedServer(root, ref, now)
	if removeErr != nil && !errors.Is(removeErr, ErrHomeDeviceNotFound) {
		return nil, removeErr
	}
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return nil, err
	}
	defer release()
	servers, err := loadHomeJoinedServers(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	found, removed := false, []string{}
	for _, entry := range servers.Servers {
		if !entry.Removed || (entry.Server.OwnerRef != ref && entry.Server.NodeRef != ref) {
			continue
		}
		found = true
		clients, err := endHomeJoinedClients(ctx, root, entry.Server)
		removed = append(removed, clients...)
		if err != nil {
			return removed, fmt.Errorf("identity: %s is removed, but its sign-in clients are not confirmed deleted; run the removal again: %w", entry.Server.OwnerRef, err)
		}
	}
	if !found {
		return nil, ErrHomeDeviceNotFound
	}
	return removed, nil
}

func endHomeJoinedClients(ctx context.Context, root string, server HomeJoinServer) ([]string, error) {
	service, err := localowner.NewService(root)
	if err != nil {
		return nil, err
	}
	return service.RemoveJoinedApplicationOIDCClients(ctx, server.OwnerRef, nil, []string{HomeJoinClientID(server)})
}

// ReconcileHomeJoinedClients runs with every apply of an Authority: Pocket ID
// keeps application sign-ins only for servers the registry holds as joined, and
// existing joined servers' TinyAuth clients converge SkipConsent/PKCE without
// re-running join. It finishes a removal Pocket ID did not confirm, and after a
// restore, which brings no registry back, it ends the applications of servers
// that must join again. An expired join keeps its clients; only a removal ends
// them.
//
// A TinyAuth client of a joined server carries the same kind of id as one of
// this server's own sign-in zones. zoneClients are the clients of the applied
// zones; without them (nil) only the TinyAuth clients of servers the registry
// holds as removed end.
func ReconcileHomeJoinedClients(ctx context.Context, root string, zoneClients []string) error {
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedServersPath, homeJoinedServersLockAttempts)
	if err != nil {
		return err
	}
	defer release()
	servers, err := loadHomeJoinedServers(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	refs, removed, current, currentIDs := []string{}, map[string]bool{}, map[string]bool{}, []string{}
	for _, entry := range servers.Servers {
		id := HomeJoinClientID(entry.Server)
		if entry.Removed {
			removed[id] = true
		} else {
			refs = append(refs, entry.Server.OwnerRef)
			if !current[id] {
				current[id] = true
				currentIDs = append(currentIDs, id)
			}
		}
	}
	service, err := localowner.NewService(root)
	if err != nil {
		return err
	}
	if _, err = service.RemoveUnlistedJoinedClients(ctx, refs, func(id string) bool {
		if current[id] || slices.Contains(zoneClients, id) {
			return false
		}
		return removed[id] || (zoneClients != nil && homeJoinTinyAuthClient.MatchString(id))
	}); err != nil {
		return err
	}
	return service.ConvergeJoinedTinyAuthSkipConsent(ctx, currentIDs)
}
