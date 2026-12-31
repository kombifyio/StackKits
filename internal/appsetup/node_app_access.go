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
	"os"
	"path/filepath"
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
	// Installation names this installation of the application, when it was asked
	// for. It is empty when the name could not be kept.
	Installation string
	// Incomplete reports a working credential that could not be given a view of
	// everything it should see.
	Incomplete bool
}

// NodeAppOwner is the installed application's administrator. It issues the
// dedicated credential and never leaves this node.
type NodeAppOwner struct{ Username, Email, Password string }

// NodeAppAccessRequest carries one application on its verified loopback
// address, with the declared permissions the Owner confirmed.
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
	// NameInstallation asks for the name an owner's decision to share the
	// application is tied to.
	NameInstallation bool
	// WhileUnchanged runs whatever leaves something behind, in the application or
	// in custody, while nothing else changes this server, or refuses it. A
	// credential in use is only read without it.
	WhileUnchanged func(change func() error) error
}

func (r NodeAppAccessRequest) whileUnchanged(change func() error) error {
	if r.WhileUnchanged == nil {
		return change()
	}
	return r.WhileUnchanged(change)
}

// nodeAppCredential is the encrypted custody record of one credential. The
// permissions it was issued with decide whether it still matches the request.
type nodeAppCredential struct {
	Permissions []string `json:"permissions"`
	Username    string   `json:"username,omitempty"`
	Secret      string   `json:"secret"`
	// Installation is a random name without any meaning outside this node. It
	// survives restarts, updates and new permissions. It goes with the
	// credential when the application is removed, and a new one replaces it when
	// the application no longer knows the credential, as after a reset.
	Installation string `json:"installation,omitempty"`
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
	// complete brings what the credential may see up to date. It changes the
	// application only through the request's whileUnchanged.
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
// longer takes it, for example after a restore, or when the permissions the
// caller admits differ. An application that does not answer never costs the
// existing credential.
func EnsureNodeAppAccess(ctx context.Context, request NodeAppAccessRequest) (NodeAppAccess, error) {
	issuer, ok := nodeAppIssuers()[request.ModuleRef]
	if !ok {
		return NodeAppAccess{}, ErrNodeAppUnsupported
	}
	// Issuing replaces the credential by name, so two readers must not do it at
	// once: the first would be handed a credential the second has withdrawn. The
	// removal of the application takes the same lock. The record is read and the
	// application asked under it, and every write follows its answer: a removal
	// that waits deletes what was written, and after one there is no record and no
	// application left that could answer.
	release, err := localevidence.AcquireCustodyLock(request.Workspace, nodeAppLock(issuer.workloadRef), 1000)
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
	// A credential with other permissions is replaced either way. Whether the
	// application still knows it decides if this is the same installation.
	known := usable || current.Installation != "" && current.Secret != ""
	if known {
		if known, err = issuer.works(ctx, request, current); err != nil {
			return NodeAppAccess{}, err
		}
		usable = usable && known
	}
	if !known {
		current.Installation = ""
	}
	unnamed := request.NameInstallation && current.Installation == ""
	if unnamed {
		if current.Installation, err = newInstallationName(); err != nil {
			return NodeAppAccess{}, err
		}
	}
	if !usable {
		// Absent, refused by the application or no longer readable with this
		// owner's key: a new one replaces it.
		if err := request.whileUnchanged(func() error {
			issued, err := issuer.issue(ctx, request, current)
			if err != nil {
				return err
			}
			issued.Permissions, issued.Installation = request.Permissions, current.Installation
			works, err := issuer.works(ctx, request, issued)
			if err != nil {
				return err
			}
			if !works {
				return errors.New("the application refused the credential it has just issued")
			}
			if err := storeNodeAppCredential(request.Workspace, ref, issued); err != nil {
				return err
			}
			current = issued
			return nil
		}); err != nil {
			return NodeAppAccess{}, err
		}
	} else if unnamed && request.whileUnchanged(func() error {
		return storeNodeAppCredential(request.Workspace, ref, current)
	}) != nil {
		// The access itself works. A name nobody kept would change with the next
		// request, so none is given and the application cannot be shared yet.
		current.Installation = ""
	}
	access := NodeAppAccess{Username: current.Username, Secret: current.Secret}
	if request.NameInstallation {
		access.Installation = current.Installation
	}
	if issuer.complete != nil {
		access.Incomplete = issuer.complete(ctx, request, current) != nil
	}
	return access, nil
}

func nodeAppLock(workloadRef string) string {
	return ".stackkit/custody/home-verifier/app-access-" + workloadRef
}

func storeNodeAppCredential(workspace, ref string, credential nodeAppCredential) error {
	raw, err := json.Marshal(credential)
	if err != nil {
		return errors.New("cannot encode the issued credential")
	}
	defer clear(raw)
	if err := localevidence.StoreEncryptedLocalIssuedSecret(workspace, ref, raw); err != nil {
		return fmt.Errorf("custody the paired host's credential: %w", err)
	}
	return nil
}

func newInstallationName() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", errors.New("cannot name the installation")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// RemoveNodeAppAccess drops the paired host's credentials for a removed
// workload. Kept application data still names the key or account; nobody holds
// its secret any more, and a new installation replaces it.
//
// It waits longer than one request for an access may take: a request under way
// could otherwise write the credential back after it was dropped here.
func RemoveNodeAppAccess(workspace, workloadRef string) error {
	var issuers []nodeAppIssuer
	for _, issuer := range nodeAppIssuers() {
		if issuer.workloadRef == workloadRef {
			issuers = append(issuers, issuer)
		}
	}
	if _, err := os.Lstat(filepath.Join(workspace, ".stackkit", "custody")); len(issuers) == 0 || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	release, err := localevidence.AcquireCustodyLock(workspace, nodeAppLock(workloadRef), 2500)
	if err != nil {
		return fmt.Errorf("another request holds this application's access: %w", err)
	}
	defer release()
	for _, issuer := range issuers {
		if err := localevidence.RemoveLocalIssuedSecret(workspace, issuer.custodyRef()); err != nil {
			return fmt.Errorf("remove the paired host's credential: %w", err)
		}
	}
	if workloadRef == "photos" {
		return DropPhotoImportKey(workspace)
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
