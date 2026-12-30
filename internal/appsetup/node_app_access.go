package appsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// NodeAppAccessName names the paired host's key or account inside every
// application, where the owner sees it and can remove it.
const NodeAppAccessName = "stackkits-kombify-connect"

var (
	// ErrNodeAppNotReady reports an application that did not answer. It never
	// costs the stored credential.
	ErrNodeAppNotReady = errors.New("the application does not answer yet")
	// ErrNodeAppOwnerMissing reports an application without its first owner.
	ErrNodeAppOwnerMissing = errors.New("the application has no owner yet")
	// ErrNodeAppAccountTaken reports an account of the paired host's name that
	// StackKits did not create or that somebody changed. It is never replaced.
	ErrNodeAppAccountTaken = errors.New("the application already has an account with the paired host's name that StackKits did not create or that was changed; rename or remove it there, then try again")
	// ErrNodeAppUnsupported reports an application without an issuer.
	ErrNodeAppUnsupported = errors.New("the application has no access for the paired host")
)

// NodeAppAccess is the paired host's credential for one application. The
// secret is handed over in memory only.
type NodeAppAccess struct {
	Username, Secret string
	// Incomplete reports a working credential that could not be given a view of
	// everything it should see.
	Incomplete bool
}

// NodeAppOwner is the installed application's administrator. It issues the
// dedicated credential and never leaves this node.
type NodeAppOwner struct{ Username, Email, Password string }

// NodeAppAccessRequest carries one application on its verified loopback
// address, with the permissions its use case declares.
type NodeAppAccessRequest struct {
	Workspace   string
	ModuleRef   string
	Client      *http.Client
	Origin      string
	Permissions []string
	Owner       NodeAppOwner
	// RouteOrigin is the address the application knows itself by, where it
	// checks the origin of a signed-in call. Empty means Origin.
	RouteOrigin string
	// Nextcloud issues inside the container; OwnerSubject is the owner's
	// Pocket ID subject, which is also their Nextcloud account.
	Nextcloud    NextcloudAppPasswordHost
	OwnerSubject string
	// OpenCloud issues app tokens inside the container.
	OpenCloud OpenCloudAppTokenHost
	// IssueCoolifyKey issues inside the container: Coolify has no API for it.
	IssueCoolifyKey func(ctx context.Context, name string, abilities []string) (string, error)
}

// nodeAppCredential is the encrypted custody record of one credential. The
// permissions it was issued with decide whether it still matches the use case.
type nodeAppCredential struct {
	Permissions []string `json:"permissions"`
	Username    string   `json:"username,omitempty"`
	Secret      string   `json:"secret"`
}

// nodeAppIssuer issues and checks the credential of one application. works
// uses a harmless read and reports false only when the application refused the
// credential. issue replaces an earlier credential of the same name.
type nodeAppIssuer struct {
	workloadRef, slot string
	// ownerAction is the setup action whose owner credentials issue it. Empty
	// where the application issues inside its container.
	ownerAction string
	works       func(context.Context, NodeAppAccessRequest, nodeAppCredential) (bool, error)
	issue       func(context.Context, NodeAppAccessRequest, nodeAppCredential) (nodeAppCredential, error)
	// complete brings what the credential may see up to date.
	complete func(context.Context, NodeAppAccessRequest, nodeAppCredential) error
}

// nodeAppIssuers is keyed by the module the signed Apply runs.
func nodeAppIssuers() map[string]nodeAppIssuer {
	immich := nodeAppIssuer{workloadRef: "photos", slot: "immich-api-key", ownerAction: "immich-owner-bootstrap", works: immichAccessWorks, issue: issueImmichAccess}
	forge := func(slot, ownerAction string) nodeAppIssuer {
		return nodeAppIssuer{workloadRef: "dev", slot: slot, ownerAction: ownerAction, works: forgeAccessWorks, issue: issueForgeAccess}
	}
	return map[string]nodeAppIssuer{
		"stackkits-immich-runtime":              immich,
		"stackkits-immich-lite-runtime":         immich,
		"stackkits-gitea-runtime":               forge("gitea-token", GiteaOwnerLoginAction),
		"stackkits-forgejo-runtime":             forge("forgejo-token", ForgejoOwnerLoginAction),
		"stackkits-nextcloud-runtime":           {workloadRef: "files", slot: "nextcloud-app-password", works: nextcloudAccessWorks, issue: issueNextcloudAccess},
		"stackkits-opencloud-runtime":           {workloadRef: "files", slot: "opencloud-app-token", works: opencloudAccessWorks, issue: issueOpenCloudAccess},
		"stackkits-paperless-runtime":           {workloadRef: "documents", slot: "paperless-token", ownerAction: PaperlessOwnerLoginAction, works: paperlessAccessWorks, issue: issuePaperlessAccess, complete: sharePaperlessOwnerDocuments},
		"stackkits-papra-runtime":               {workloadRef: "documents", slot: "papra-api-key", ownerAction: PapraOwnerBootstrapAction, works: papraAccessWorks, issue: issuePapraAccess},
		"stackkits-jellyfin-runtime":            {workloadRef: "media", slot: "jellyfin-token", ownerAction: "jellyfin-owner-bootstrap", works: jellyfinAccessWorks, issue: issueJellyfinAccess},
		"stackkits-emby-runtime":                {workloadRef: "media", slot: "emby-token", ownerAction: EmbyOwnerBootstrapAction, works: embyAccessWorks, issue: issueEmbyAccess},
		"stackkits-audiobookshelf-runtime":      {workloadRef: "media-audiobooks", slot: "audiobookshelf-api-key", ownerAction: AudiobookshelfOwnerBootstrapAction, works: audiobookshelfAccessWorks, issue: issueAudiobookshelfAccess},
		"stackkits-navidrome-runtime":           {workloadRef: "media-music", slot: "navidrome-password", ownerAction: NavidromeOwnerBootstrapAction, works: navidromeAccessWorks, issue: issueNavidromeAccess},
		"stackkits-marketplace-coolify-runtime": {workloadRef: "marketplace", slot: "coolify-token", works: coolifyAccessWorks, issue: issueCoolifyAccess},
	}
}

// NodeAppOwnerAction names the setup action whose owner credentials issue the
// access of one application module. It is empty where none are needed.
func NodeAppOwnerAction(moduleRef string) (action string, supported bool) {
	issuer, supported := nodeAppIssuers()[moduleRef]
	return issuer.ownerAction, supported
}

func (i nodeAppIssuer) custodyRef() string {
	return "secret://workloads/" + i.workloadRef + "-kombify-connect/" + i.slot
}

// EnsureNodeAppAccess returns the paired host's credential for one
// application. It is issued on first use and again when the application no
// longer takes it, for example after a restore, or when the use case declares
// other permissions. An application that does not answer never costs the
// existing credential.
func EnsureNodeAppAccess(ctx context.Context, request NodeAppAccessRequest) (NodeAppAccess, error) {
	issuer, ok := nodeAppIssuers()[request.ModuleRef]
	if !ok {
		return NodeAppAccess{}, ErrNodeAppUnsupported
	}
	// Issuing replaces the credential by name, so two readers must not do it at
	// once: the first would be handed a credential the second has withdrawn.
	release, err := localevidence.AcquireCustodyLock(request.Workspace, ".stackkit/custody/home-verifier/app-access-"+issuer.workloadRef, 1000)
	if err != nil {
		return NodeAppAccess{}, fmt.Errorf("another request holds this application's access: %w", err)
	}
	defer release()
	ref := issuer.custodyRef()
	var current nodeAppCredential
	if raw, readErr := localevidence.ResolveEncryptedLocalIssuedSecret(request.Workspace, ref); readErr == nil {
		if json.Unmarshal(raw, &current) != nil {
			current = nodeAppCredential{}
		}
		clear(raw)
	}
	usable := current.Secret != "" && slices.Equal(current.Permissions, request.Permissions)
	if usable {
		if usable, err = issuer.works(ctx, request, current); err != nil {
			return NodeAppAccess{}, err
		}
	}
	if !usable {
		// Absent, refused by the application or no longer readable with this
		// owner's key: a new one replaces it.
		issued, issueErr := issuer.issue(ctx, request, current)
		if issueErr != nil {
			return NodeAppAccess{}, issueErr
		}
		issued.Permissions = request.Permissions
		if usable, err = issuer.works(ctx, request, issued); err != nil {
			return NodeAppAccess{}, err
		}
		if !usable {
			return NodeAppAccess{}, errors.New("the application refused the credential it has just issued")
		}
		raw, encodeErr := json.Marshal(issued)
		if encodeErr != nil {
			return NodeAppAccess{}, errors.New("cannot encode the issued credential")
		}
		storeErr := localevidence.StoreEncryptedLocalIssuedSecret(request.Workspace, ref, raw)
		clear(raw)
		if storeErr != nil {
			return NodeAppAccess{}, fmt.Errorf("custody the paired host's credential: %w", storeErr)
		}
		current = issued
	}
	access := NodeAppAccess{Username: current.Username, Secret: current.Secret}
	if issuer.complete != nil {
		access.Incomplete = issuer.complete(ctx, request, current) != nil
	}
	return access, nil
}

// RemoveNodeAppAccess drops the paired host's credentials for a removed
// workload. Kept application data still names the key or account; nobody holds
// its secret any more, and a new installation replaces it.
func RemoveNodeAppAccess(workspace, workloadRef string) error {
	for _, issuer := range nodeAppIssuers() {
		if issuer.workloadRef != workloadRef {
			continue
		}
		if err := localevidence.RemoveLocalIssuedSecret(workspace, issuer.custodyRef()); err != nil {
			return fmt.Errorf("remove the paired host's credential: %w", err)
		}
	}
	return nil
}

// nodeAppStatusError names a refused call without its body, which can reflect
// credentials.
type nodeAppStatusError struct {
	status       int
	method, step string
}

func (e *nodeAppStatusError) Error() string {
	return fmt.Sprintf("%s %s was refused (HTTP %d)", e.method, e.step, e.status)
}

type nodeAppAuth func(*http.Request)

func nodeAppBasic(username, password string) nodeAppAuth {
	return func(r *http.Request) { r.SetBasicAuth(username, password) }
}

func nodeAppHeader(name, value string) nodeAppAuth {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

// call sends one bounded request to the admitted application. step names it in
// errors, which never carry an address, a credential or a response body.
func (r NodeAppAccessRequest) call(ctx context.Context, method, path, step string, payload, out any, auth ...nodeAppAuth) error {
	var body io.Reader
	contentType := "application/json"
	if payload != nil {
		var raw []byte
		if form, ok := payload.(url.Values); ok {
			raw, contentType = []byte(form.Encode()), "application/x-www-form-urlencoded"
		} else {
			var err error
			if raw, err = json.Marshal(payload); err != nil {
				return fmt.Errorf("cannot encode %s", step)
			}
		}
		defer clear(raw)
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, r.Origin+path, body)
	if err != nil {
		return fmt.Errorf("cannot prepare %s", step)
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", contentType)
	}
	for _, apply := range auth {
		apply(request)
	}
	response, err := r.Client.Do(request)
	if err != nil {
		return ErrNodeAppNotReady
	}
	defer func() { _ = response.Body.Close() }()
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	defer clear(raw)
	if err != nil || response.StatusCode >= http.StatusInternalServerError {
		return ErrNodeAppNotReady
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &nodeAppStatusError{status: response.StatusCode, method: method, step: step}
	}
	if len(raw) > limit || out != nil && json.Unmarshal(raw, out) != nil {
		return fmt.Errorf("%s returned an unexpected answer", step)
	}
	return nil
}

// probe reads path with the stored credential. Only a refusal means the
// credential is gone; every other failure leaves it alone.
func (r NodeAppAccessRequest) probe(ctx context.Context, path string, out any, auth ...nodeAppAuth) (bool, error) {
	return credentialTaken(r.call(ctx, http.MethodGet, path, "the credential check", nil, out, auth...))
}

// credentialTaken reads the outcome of a credential check: false means that the
// application refused the credential, every other failure costs nothing.
func credentialTaken(err error) (bool, error) {
	var refused *nodeAppStatusError
	if errors.As(err, &refused) && (refused.status == http.StatusUnauthorized || refused.status == http.StatusForbidden) {
		return false, nil
	}
	if errors.As(err, &refused) {
		return false, ErrNodeAppNotReady
	}
	return err == nil, err
}

// nodeAppPassword is the throwaway password of a separate account. It signs in
// once to obtain the token and is kept nowhere.
func nodeAppPassword() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", errors.New("cannot create the account password")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// grants reports each named permission as on when it was declared.
func (r NodeAppAccessRequest) grants(names ...string) map[string]bool {
	granted := make(map[string]bool, len(names))
	for _, name := range names {
		granted[name] = slices.Contains(r.Permissions, name)
	}
	return granted
}
