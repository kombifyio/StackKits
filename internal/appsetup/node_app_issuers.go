package appsetup

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the Subsonic protocol names MD5
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Immich: one key with the declared permissions.

func immichAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	// The household's counts: only an administrator's key with these
	// permissions gets them.
	return r.probe(ctx, "/api/server/statistics", nil, nodeAppHeader("x-api-key", c.Secret))
}

func issueImmichAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (nodeAppCredential, error) {
	var state struct {
		IsInitialized bool `json:"isInitialized"`
	}
	if err := r.call(ctx, http.MethodGet, "/api/server/config", "the setup state", nil, &state); err != nil {
		return nodeAppCredential{}, err
	}
	if !state.IsInitialized {
		return nodeAppCredential{}, ErrNodeAppOwnerMissing
	}
	issued, err := IssueImmichAddOnAPIKey(ctx, r.Client, r.Origin, r.Owner.Email, r.Owner.Password, NodeAppAccessName, r.Permissions)
	if err != nil {
		return nodeAppCredential{}, err
	}
	return nodeAppCredential{Secret: issued.Secret}, nil
}

// Gitea and Forgejo: one token of the owner account with the declared scopes.

func forgeAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/api/v1/user", nil, nodeAppHeader("Authorization", "Token "+c.Secret))
}

func issueForgeAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (nodeAppCredential, error) {
	owner := nodeAppBasic(r.Owner.Username, r.Owner.Password)
	tokens := "/api/v1/users/" + url.PathEscape(r.Owner.Username) + "/tokens"
	var refused *nodeAppStatusError
	if err := r.call(ctx, http.MethodDelete, tokens+"/"+NodeAppAccessName, "the earlier token", nil, nil, owner); err != nil &&
		(!errors.As(err, &refused) || refused.status != http.StatusNotFound) {
		return nodeAppCredential{}, err
	}
	var issued struct {
		Secret string   `json:"sha1"`
		Scopes []string `json:"scopes"`
	}
	if err := r.call(ctx, http.MethodPost, tokens, "the new token", map[string]any{"name": NodeAppAccessName, "scopes": r.Permissions}, &issued, owner); err != nil {
		return nodeAppCredential{}, err
	}
	slices.Sort(issued.Scopes)
	if issued.Secret == "" || !slices.Equal(issued.Scopes, slices.Sorted(slices.Values(r.Permissions))) {
		return nodeAppCredential{}, errors.New("the new token does not carry the declared scopes")
	}
	return nodeAppCredential{Secret: issued.Secret}, nil
}

// Nextcloud: an app password of the owner's own account.

// NextcloudAppPasswordHost is the closed app-password boundary inside the
// admitted Nextcloud container.
type NextcloudAppPasswordHost interface {
	UserInfo(ctx context.Context, userID string) (NextcloudUserInfo, bool, error)
	// IssueAppPassword replaces the app passwords of that name on one account.
	IssueAppPassword(ctx context.Context, userID, name string) (string, error)
	RevokeAppPassword(ctx context.Context, userID, name string) error
}

// NextcloudLocalOwner is the administrator Nextcloud was installed with.
const NextcloudLocalOwner = "owner"

func nextcloudAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	if c.Username != r.OwnerSubject {
		// The owner's own account appears with their first Pocket ID sign-in. Its
		// files are the ones to read, so the access moves there.
		account, err := nextcloudOwnerAccount(ctx, r)
		if err != nil || account != c.Username {
			return false, err
		}
	}
	return r.probe(ctx, "/ocs/v2.php/cloud/user?format=json", nil,
		nodeAppBasic(c.Username, c.Secret), nodeAppHeader("OCS-APIRequest", "true"))
}

func nextcloudOwnerAccount(ctx context.Context, r NodeAppAccessRequest) (string, error) {
	info, found, err := r.Nextcloud.UserInfo(ctx, r.OwnerSubject)
	if err != nil {
		return "", ErrNodeAppNotReady
	}
	if found && info.Enabled && info.UserID == r.OwnerSubject {
		return r.OwnerSubject, nil
	}
	return NextcloudLocalOwner, nil
}

func issueNextcloudAccess(ctx context.Context, r NodeAppAccessRequest, previous nodeAppCredential) (nodeAppCredential, error) {
	account, err := nextcloudOwnerAccount(ctx, r)
	if err != nil {
		return nodeAppCredential{}, err
	}
	if previous.Username != "" && previous.Username != account {
		if err := r.Nextcloud.RevokeAppPassword(ctx, previous.Username, NodeAppAccessName); err != nil {
			return nodeAppCredential{}, err
		}
	}
	secret, err := r.Nextcloud.IssueAppPassword(ctx, account, NodeAppAccessName)
	if err != nil {
		return nodeAppCredential{}, err
	}
	return nodeAppCredential{Username: account, Secret: secret}, nil
}

// Paperless-ngx: a separate account that may only view.

type paperlessUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Superuser bool   `json:"is_superuser"`
}

func paperlessUsers(ctx context.Context, r NodeAppAccessRequest) ([]paperlessUser, error) {
	var users struct {
		Results []paperlessUser `json:"results"`
	}
	err := r.call(ctx, http.MethodGet, "/api/users/?page_size=1000", "the account list", nil, &users, nodeAppBasic(r.Owner.Username, r.Owner.Password))
	return users.Results, err
}

func paperlessAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/api/documents/?page_size=1&fields=id", nil, nodeAppHeader("Authorization", "Token "+c.Secret))
}

func issuePaperlessAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (nodeAppCredential, error) {
	owner := nodeAppBasic(r.Owner.Username, r.Owner.Password)
	users, err := paperlessUsers(ctx, r)
	if err != nil {
		return nodeAppCredential{}, err
	}
	for _, user := range users {
		if user.Username != NodeAppAccessName {
			continue
		}
		if err := r.call(ctx, http.MethodDelete, fmt.Sprintf("/api/users/%d/", user.ID), "the earlier account", nil, nil, owner); err != nil {
			return nodeAppCredential{}, err
		}
	}
	password, err := nodeAppPassword()
	if err != nil {
		return nodeAppCredential{}, err
	}
	if err := r.call(ctx, http.MethodPost, "/api/users/", "the new account", map[string]any{
		"username": NodeAppAccessName, "password": password, "is_active": true, "is_staff": false, "is_superuser": false,
		"user_permissions": r.Permissions,
	}, nil, owner); err != nil {
		return nodeAppCredential{}, err
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := r.call(ctx, http.MethodPost, "/api/token/", "the new token", map[string]string{"username": NodeAppAccessName, "password": password}, &issued); err != nil {
		return nodeAppCredential{}, err
	}
	if issued.Token == "" {
		return nodeAppCredential{}, errors.New("Paperless issued no token")
	}
	return nodeAppCredential{Secret: issued.Token}, nil
}

// sharePaperlessOwnerDocuments lets the separate account view the documents of
// this server's owners. Paperless shows an account only documents without an
// owner and those shared with it, and what a person uploads belongs to them.
// A household member's documents are never shared here.
func sharePaperlessOwnerDocuments(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) error {
	owner := nodeAppBasic(r.Owner.Username, r.Owner.Password)
	users, err := paperlessUsers(ctx, r)
	if err != nil {
		return err
	}
	var account int64
	var owners []string
	for _, user := range users {
		if user.Username == NodeAppAccessName {
			account = user.ID
		} else if user.Superuser {
			owners = append(owners, strconv.FormatInt(user.ID, 10))
		}
	}
	if account == 0 || len(owners) == 0 {
		return errors.New("Paperless lists no owner or no separate account")
	}
	type page struct {
		Count   int `json:"count"`
		Results []struct {
			ID int64 `json:"id"`
		} `json:"results"`
	}
	list := func(size int, auth nodeAppAuth) (found page, err error) {
		err = r.call(ctx, http.MethodGet, fmt.Sprintf("/api/documents/?owner__id__in=%s&fields=id&page_size=%d", strings.Join(owners, ","), size),
			"the owners' documents", nil, &found, auth)
		return found, err
	}
	viewer := nodeAppHeader("Authorization", "Token "+c.Secret)
	all, err := list(1, owner)
	if err != nil {
		return err
	}
	shared, err := list(1, viewer)
	if err != nil || all.Count == shared.Count {
		return err
	}
	const everything = 100000
	if all, err = list(everything, owner); err != nil {
		return err
	}
	if shared, err = list(everything, viewer); err != nil {
		return err
	}
	visible := make(map[int64]bool, len(shared.Results))
	for _, document := range shared.Results {
		visible[document.ID] = true
	}
	var missing []int64
	for _, document := range all.Results {
		if !visible[document.ID] {
			missing = append(missing, document.ID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// merge keeps each document's owner and everyone it is already shared with.
	none := map[string]any{"users": []int64{}, "groups": []int64{}}
	return r.whileUnchanged(func() error {
		return r.call(ctx, http.MethodPost, "/api/documents/bulk_edit/", "sharing the owners' documents", map[string]any{
			"documents": missing, "method": "set_permissions",
			"parameters": map[string]any{"merge": true, "set_permissions": map[string]any{
				"view": map[string]any{"users": []int64{account}, "groups": []int64{}}, "change": none,
			}},
		}, nil, owner)
	})
}

// Jellyfin: a separate hidden account without administration, playback or
// download. Jellyfin's own API keys have no permission list.

func jellyfinAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/Users/Me", nil, nodeAppHeader("Authorization", c.Secret))
}

func issueJellyfinAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	var state struct {
		Completed bool `json:"StartupWizardCompleted"`
	}
	if err := r.call(ctx, http.MethodGet, "/System/Info/Public", "the setup state", nil, &state); err != nil {
		return result, err
	}
	if !state.Completed {
		return result, ErrNodeAppOwnerMissing
	}
	type session struct {
		AccessToken string
	}
	signIn := func(device, username, password string) (string, error) {
		identity := nodeAppHeader("Authorization", `MediaBrowser Client="kombify Connect", Device="`+device+`", DeviceId="`+device+`", Version="1"`)
		var opened session
		if err := r.call(ctx, http.MethodPost, "/Users/AuthenticateByName", "the sign-in", map[string]string{"Username": username, "Pw": password}, &opened, identity); err != nil {
			return "", err
		}
		if opened.AccessToken == "" || strings.ContainsAny(opened.AccessToken, "\r\n\\\"") {
			return "", errors.New("Jellyfin returned no session")
		}
		return `MediaBrowser Token="` + opened.AccessToken + `"`, nil
	}
	ownerSession, err := signIn(NodeAppAccessName+"-setup", r.Owner.Username, r.Owner.Password)
	if err != nil {
		return result, err
	}
	owner := nodeAppHeader("Authorization", ownerSession)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.call(cleanup, http.MethodPost, "/Sessions/Logout", "the end of the setup session", nil, nil, owner); err != nil && returnErr == nil {
			result, returnErr = nodeAppCredential{}, err
		}
	}()
	var users []struct{ ID, Name string }
	if err := r.call(ctx, http.MethodGet, "/Users", "the account list", nil, &users, owner); err != nil {
		return result, err
	}
	for _, user := range users {
		if user.Name != NodeAppAccessName {
			continue
		}
		if err := r.call(ctx, http.MethodDelete, "/Users/"+url.PathEscape(user.ID), "the earlier account", nil, nil, owner); err != nil {
			return result, err
		}
	}
	password, err := nodeAppPassword()
	if err != nil {
		return result, err
	}
	var created struct {
		ID     string
		Policy map[string]any
	}
	if err := r.call(ctx, http.MethodPost, "/Users/New", "the new account", map[string]string{"Name": NodeAppAccessName, "Password": password}, &created, owner); err != nil {
		return result, err
	}
	if created.ID == "" || len(created.Policy) == 0 {
		return result, errors.New("Jellyfin created no account")
	}
	// Everything Jellyfin can switch is off, also what a later release adds,
	// except what is declared. Without EnableAllDevices nobody can sign in.
	for name, value := range created.Policy {
		if _, isSwitch := value.(bool); isSwitch {
			created.Policy[name] = slices.Contains(r.Permissions, name)
		}
	}
	created.Policy["IsHidden"], created.Policy["EnableAllDevices"] = true, true
	if err := r.call(ctx, http.MethodPost, "/Users/"+url.PathEscape(created.ID)+"/Policy", "the account's limits", created.Policy, nil, owner); err != nil {
		return result, err
	}
	token, err := signIn(NodeAppAccessName, NodeAppAccessName, password)
	if err != nil {
		return result, err
	}
	// Jellyfin 12 takes no token outside its own Authorization form, so the
	// whole header value is the credential.
	return nodeAppCredential{Secret: token}, nil
}

// Emby accepts a raw session token. Users/Me fails on the pinned release,
// but the library list requires a valid session and needs no user ID.
func embyAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/emby/Library/MediaFolders", nil, nodeAppHeader("x-emby-token", c.Secret))
}

func issueEmbyAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	signIn := func(device, username, password string) (string, error) {
		identity := nodeAppHeader("X-Emby-Authorization", `Emby Client="kombify Connect", Device="`+device+`", DeviceId="`+device+`", Version="1"`)
		var login embyAuthenticationResult
		if err := r.call(ctx, http.MethodPost, "/emby/Users/AuthenticateByName", "the sign-in", map[string]string{"Username": username, "Pw": password}, &login, identity); err != nil {
			return "", err
		}
		if login.AccessToken == "" || strings.ContainsAny(login.AccessToken, "\r\n\\\"") {
			return "", errors.New("Emby returned no session")
		}
		return login.AccessToken, nil
	}
	token, err := signIn(NodeAppAccessName+"-setup", r.Owner.Username, r.Owner.Password)
	if err != nil {
		return result, err
	}
	owner := nodeAppHeader("x-emby-token", token)
	defer func() {
		if err := LogoutEmbySession(context.WithoutCancel(ctx), r.Client, r.Origin, token); err != nil && returnErr == nil {
			result, returnErr = nodeAppCredential{}, err
		}
	}()
	var config embyServerConfiguration
	if err := r.call(ctx, http.MethodGet, "/emby/System/Configuration", "the setup state", nil, &config, owner); err != nil {
		return result, err
	}
	if !config.WizardComplete {
		return result, ErrNodeAppOwnerMissing
	}
	var users struct{ Items []embyUserReadback }
	if err := r.call(ctx, http.MethodGet, "/emby/Users/Query", "the account list", nil, &users, owner); err != nil {
		return result, err
	}
	for _, user := range users.Items {
		if user.Name != NodeAppAccessName {
			continue
		}
		if !validEmbyUserID(user.ID) || user.Policy == nil || user.Policy.IsAdministrator {
			return result, errors.New("Emby cannot safely replace the earlier account")
		}
		if err := r.call(ctx, http.MethodDelete, "/emby/Users/"+user.ID, "the earlier account", nil, nil, owner); err != nil {
			return result, err
		}
	}
	password, err := nodeAppPassword()
	if err != nil {
		return result, err
	}
	var created struct {
		ID     string
		Policy map[string]any
	}
	if err := r.call(ctx, http.MethodPost, "/emby/Users/New", "the new account", map[string]string{"Name": NodeAppAccessName}, &created, owner); err != nil {
		return result, err
	}
	if !validEmbyUserID(created.ID) {
		return result, errors.New("Emby created no account")
	}
	// Users/New ignores passwords. Never leave a passwordless or only
	// partially restricted account behind if a later request fails.
	path := "/emby/Users/" + created.ID
	defer func() {
		if returnErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), embySessionCleanupTimeout)
			defer cancel()
			returnErr = errors.Join(returnErr, r.call(cleanup, http.MethodDelete, path, "the unfinished account", nil, nil, owner))
		}
	}()
	if err := r.call(ctx, http.MethodPost, path+"/Password", "the account password", map[string]string{"NewPw": password}, nil, owner); err != nil {
		return result, err
	}
	if len(created.Policy) == 0 {
		return result, errors.New("Emby returned no account policy")
	}
	for name, value := range created.Policy {
		if _, isSwitch := value.(bool); isSwitch {
			created.Policy[name] = slices.Contains(r.Permissions, name)
		}
	}
	created.Policy["IsHidden"], created.Policy["EnableAllDevices"] = true, true
	if err := r.call(ctx, http.MethodPost, path+"/Policy", "the account's limits", created.Policy, nil, owner); err != nil {
		return result, err
	}
	access, err := signIn(NodeAppAccessName, NodeAppAccessName, password)
	if err != nil {
		return result, err
	}
	return nodeAppCredential{Secret: access}, nil
}

// Audiobookshelf: an API key bound to a separate guest account.

func audiobookshelfAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/api/me", nil, nodeAppHeader("Authorization", "Bearer "+c.Secret))
}

func issueAudiobookshelfAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	var state struct {
		IsInit bool `json:"isInit"`
	}
	if err := r.call(ctx, http.MethodGet, "/status", "the setup state", nil, &state); err != nil {
		return result, err
	}
	if !state.IsInit {
		return result, ErrNodeAppOwnerMissing
	}
	var login struct {
		User struct{ AccessToken, RefreshToken string } `json:"user"`
	}
	if err := r.call(ctx, http.MethodPost, "/login", "the sign-in", map[string]string{"username": r.Owner.Username, "password": r.Owner.Password}, &login,
		nodeAppHeader("X-Return-Tokens", "true")); err != nil {
		return result, err
	}
	if login.User.AccessToken == "" || login.User.RefreshToken == "" {
		return result, errors.New("Audiobookshelf returned no session")
	}
	owner := nodeAppHeader("Authorization", "Bearer "+login.User.AccessToken)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.call(cleanup, http.MethodPost, "/logout", "the end of the setup session", nil, nil, nodeAppHeader("X-Refresh-Token", login.User.RefreshToken)); err != nil && returnErr == nil {
			result, returnErr = nodeAppCredential{}, err
		}
	}()
	var users struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := r.call(ctx, http.MethodGet, "/api/users", "the account list", nil, &users, owner); err != nil {
		return result, err
	}
	for _, user := range users.Users {
		if user.Username != NodeAppAccessName {
			continue
		}
		// Its API keys go with the account.
		if err := r.call(ctx, http.MethodDelete, "/api/users/"+url.PathEscape(user.ID), "the earlier account", nil, nil, owner); err != nil {
			return result, err
		}
	}
	password, err := nodeAppPassword()
	if err != nil {
		return result, err
	}
	var created struct {
		User struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"user"`
	}
	if err := r.call(ctx, http.MethodPost, "/api/users", "the new account", map[string]any{
		"username": NodeAppAccessName, "password": password, "type": "guest", "isActive": true,
		"permissions": r.grants("download", "update", "delete", "upload", "createEreader", "accessAllLibraries", "accessAllTags", "accessExplicitContent"),
	}, &created, owner); err != nil {
		return result, err
	}
	if created.User.ID == "" || created.User.Type != "guest" {
		return result, errors.New("Audiobookshelf created no guest account")
	}
	var issued struct {
		APIKey struct {
			Secret string `json:"apiKey"`
			UserID string `json:"userId"`
		} `json:"apiKey"`
	}
	if err := r.call(ctx, http.MethodPost, "/api/api-keys", "the new key", map[string]any{"name": NodeAppAccessName, "userId": created.User.ID, "isActive": true}, &issued, owner); err != nil {
		return result, err
	}
	if issued.APIKey.Secret == "" || issued.APIKey.UserID != created.User.ID {
		return result, errors.New("Audiobookshelf issued no key for the separate account")
	}
	return nodeAppCredential{Secret: issued.APIKey.Secret}, nil
}

// Navidrome: a separate account without administration. Navidrome issues no
// keys, so the account's own random password signs in. Its music interface
// (Subsonic) takes a salted token of it and never the password itself.

// navidromeAccessDisplayName marks the account as StackKits' own.
const navidromeAccessDisplayName = "kombify Connect"

// navidromeAccessWorks reads the account's own rights over the music interface:
// Navidrome admits only a few sign-ins a minute, and every request checks.
func navidromeAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	salt, err := nodeAppPassword()
	if err != nil {
		return false, err
	}
	token := md5.Sum([]byte(c.Secret + salt)) //nolint:gosec // the Subsonic protocol names MD5
	form := url.Values{"u": {c.Username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"stackkit"}, "f": {"json"}, "username": {c.Username}}
	var answer struct {
		Response struct {
			Status string `json:"status"`
			Error  struct {
				Code int `json:"code"`
			} `json:"error"`
			User struct {
				Username  string `json:"username"`
				AdminRole bool   `json:"adminRole"`
			} `json:"user"`
		} `json:"subsonic-response"`
	}
	// The sign-in travels in the body: an address ends up in logs.
	if works, err := credentialTaken(r.call(ctx, http.MethodPost, "/rest/getUser.view", "the credential check", form, &answer)); !works || err != nil {
		return works, err
	}
	const wrongCredential = 40
	if answer.Response.Error.Code == wrongCredential {
		return false, nil
	}
	if answer.Response.Status != "ok" {
		return false, ErrNodeAppNotReady
	}
	// An account somebody made an administrator is no longer used.
	return answer.Response.User.Username == c.Username && !answer.Response.User.AdminRole, nil
}

func issueNavidromeAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	// Navidrome has no sign-out: the owner's session is discarded with this call.
	var session struct {
		IsAdmin bool   `json:"isAdmin"`
		Token   string `json:"token"`
	}
	if err := r.call(ctx, http.MethodPost, "/auth/login", "the sign-in", map[string]string{"username": r.Owner.Username, "password": r.Owner.Password}, &session); err != nil {
		return result, err
	}
	if !session.IsAdmin || session.Token == "" || strings.ContainsAny(session.Token, "\r\n") {
		return result, errors.New("Navidrome returned no administrator session")
	}
	owner := nodeAppHeader("X-ND-Authorization", "Bearer "+session.Token)
	var users []struct {
		ID       string `json:"id"`
		UserName string `json:"userName"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		IsAdmin  bool   `json:"isAdmin"`
	}
	if err := r.call(ctx, http.MethodGet, "/api/user", "the account list", nil, &users, owner); err != nil {
		return result, err
	}
	for _, user := range users {
		// Navidrome compares account names without regard to case.
		if !strings.EqualFold(user.UserName, NodeAppAccessName) {
			continue
		}
		// Only an account as this function creates it is replaced. Somebody else's keeps its playlists and its rights.
		if user.IsAdmin || user.Email != "" || user.UserName != NodeAppAccessName || user.Name != navidromeAccessDisplayName {
			return result, ErrNodeAppAccountTaken
		}
		if err := r.call(ctx, http.MethodDelete, "/api/user/"+url.PathEscape(user.ID), "the earlier account", nil, nil, owner); err != nil {
			return result, err
		}
	}
	password, err := nodeAppPassword()
	if err != nil {
		return result, err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := r.call(ctx, http.MethodPost, "/api/user", "the new account", map[string]any{
		"userName": NodeAppAccessName, "name": navidromeAccessDisplayName, "password": password, "isAdmin": false,
	}, &created, owner); err != nil {
		return result, err
	}
	if created.ID == "" {
		return result, errors.New("Navidrome created no account")
	}
	// A new account sees only the libraries marked as default.
	if slices.Contains(r.Permissions, "library.read") {
		var libraries []struct {
			ID int `json:"id"`
		}
		if err := r.call(ctx, http.MethodGet, "/api/library", "the library list", nil, &libraries, owner); err != nil {
			return result, err
		}
		ids := make([]int, 0, len(libraries))
		for _, library := range libraries {
			ids = append(ids, library.ID)
		}
		if err := r.call(ctx, http.MethodPut, "/api/user/"+url.PathEscape(created.ID)+"/library", "the account's libraries", map[string]any{"libraryIds": ids}, nil, owner); err != nil {
			return result, err
		}
	}
	return nodeAppCredential{Username: NodeAppAccessName, Secret: password}, nil
}

// Coolify: a second token beside the one that can deploy.

func coolifyAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	return r.probe(ctx, "/api/v1/projects", nil, nodeAppHeader("Authorization", "Bearer "+c.Secret))
}

func issueCoolifyAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (nodeAppCredential, error) {
	secret, err := r.IssueCoolifyKey(ctx, NodeAppAccessName, r.Permissions)
	if err != nil {
		return nodeAppCredential{}, err
	}
	return nodeAppCredential{Secret: secret}, nil
}

// Papra: an API key of the owner with the declared permissions.

func papraAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	var current struct {
		APIKey struct {
			Permissions []string `json:"permissions"`
		} `json:"apiKey"`
	}
	works, err := r.probe(ctx, "/api/api-keys/current", &current, nodeAppHeader("Authorization", "Bearer "+c.Secret))
	if !works || err != nil {
		return works, err
	}
	// A key that carries other permissions than were issued is replaced.
	return papraSamePermissions(current.APIKey.Permissions, c.Permissions), nil
}

func papraSamePermissions(granted, declared []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(granted)), slices.Sorted(slices.Values(declared)))
}

func issuePapraAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	var health struct {
		IsEverythingOk bool `json:"isEverythingOk"`
	}
	if err := r.call(ctx, http.MethodGet, "/api/health", "the health check", nil, &health); err != nil {
		return result, err
	}
	if !health.IsEverythingOk {
		return result, ErrNodeAppNotReady
	}
	// Papra checks the origin of every signed-in call to its sign-in service,
	// and knows itself only by its route.
	origin := r.RouteOrigin
	if origin == "" {
		origin = r.Origin
	}
	routeOrigin := nodeAppHeader("Origin", origin)
	session, err := r.papraSignIn(ctx, origin)
	if err != nil {
		return result, err
	}
	owner := nodeAppHeader("Cookie", session)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.call(cleanup, http.MethodPost, "/api/auth/sign-out", "the end of the setup session", map[string]any{}, nil, owner, routeOrigin); err != nil && returnErr == nil {
			result, returnErr = nodeAppCredential{}, err
		}
	}()
	var keys struct {
		APIKeys []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"apiKeys"`
	}
	if err := r.call(ctx, http.MethodGet, "/api/api-keys", "the key list", nil, &keys, owner, routeOrigin); err != nil {
		return result, err
	}
	for _, key := range keys.APIKeys {
		if key.Name != NodeAppAccessName {
			continue
		}
		if err := r.call(ctx, http.MethodDelete, "/api/api-keys/"+url.PathEscape(key.ID), "the earlier key", nil, nil, owner, routeOrigin); err != nil {
			return result, err
		}
	}
	var issued struct {
		APIKey struct {
			Permissions []string `json:"permissions"`
		} `json:"apiKey"`
		Token string `json:"token"`
	}
	if err := r.call(ctx, http.MethodPost, "/api/api-keys", "the new key", map[string]any{"name": NodeAppAccessName, "permissions": r.Permissions}, &issued, owner, routeOrigin); err != nil {
		return result, err
	}
	if !strings.HasPrefix(issued.Token, "ppapi_") || !papraSamePermissions(issued.APIKey.Permissions, r.Permissions) {
		return result, errors.New("the new key does not carry the declared permissions")
	}
	return nodeAppCredential{Secret: issued.Token}, nil
}

// papraSignIn opens a session of the owner and returns its cookie.
func (r NodeAppAccessRequest) papraSignIn(ctx context.Context, origin string) (string, error) {
	raw, err := json.Marshal(map[string]string{"email": r.Owner.Email, "password": r.Owner.Password})
	if err != nil {
		return "", errors.New("cannot encode the sign-in")
	}
	defer clear(raw)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Origin+"/api/auth/sign-in/email", bytes.NewReader(raw))
	if err != nil {
		return "", errors.New("cannot prepare the sign-in")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", origin)
	response, err := r.Client.Do(request)
	if err != nil {
		return "", ErrNodeAppNotReady
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	clear(body)
	if err != nil || response.StatusCode >= http.StatusInternalServerError {
		return "", ErrNodeAppNotReady
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", &nodeAppStatusError{status: response.StatusCode, method: http.MethodPost, step: "the sign-in"}
	}
	// No cookie means a second factor is asked for: the owner turned it on.
	session := extractPapraSessionCookie(response.Cookies())
	if session == "" {
		return "", errors.New("Papra opened no session for the owner")
	}
	return session, nil
}

// OpenCloud: an app token of a separate account with the declared role.

// OpenCloudAppTokenHost is the closed app-token boundary inside the admitted
// OpenCloud container.
type OpenCloudAppTokenHost interface {
	// IssueAppToken issues a token of one account that expires after
	// expiration.
	IssueAppToken(ctx context.Context, username, expiration string) (string, error)
}

const (
	// OpenCloudAdmin is the administrator `opencloud init` creates.
	OpenCloudAdmin = "admin"
	// The administrator's token lives only while the account is set up and is
	// revoked right after.
	opencloudSetupTokenLifetime = "5m"
	// An expired token is refused, so it is replaced on the next request.
	opencloudAccessTokenLifetime = "168h"
)

var (
	opencloudExpirationPattern = regexp.MustCompile(`^[1-9][0-9]{0,3}[mh]$`)
	opencloudAppTokenPattern   = regexp.MustCompile(`^[a-z]+(-[a-z]+)*( [a-z]+(-[a-z]+)*){5,11}$`)
)

// ValidateOpenCloudAppTokenRequest admits only the administrator and the
// separate account, for at most 30 days.
func ValidateOpenCloudAppTokenRequest(username, expiration string) error {
	if username != OpenCloudAdmin && username != NodeAppAccessName {
		return errors.New("OpenCloud app tokens are issued only for the administrator and the separate account")
	}
	lifetime, err := time.ParseDuration(expiration)
	if !opencloudExpirationPattern.MatchString(expiration) || err != nil || lifetime > 30*24*time.Hour {
		return errors.New("OpenCloud app token lifetime is invalid")
	}
	return nil
}

// ParseOpenCloudAppToken reads the token from the output of `opencloud
// auth-app create`. Its errors never carry the output.
func ParseOpenCloudAppToken(raw []byte, username string) (string, error) {
	var confirmed bool
	var token []byte
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if string(line) == "App token created for "+username {
			confirmed = true
		} else if value, found := bytes.CutPrefix(line, []byte("token: ")); found {
			if token != nil {
				return "", errors.New("OpenCloud returned more than one app token")
			}
			token = value
		}
	}
	if !confirmed || !opencloudAppTokenPattern.Match(token) {
		return "", errors.New("OpenCloud returned no app token")
	}
	return string(token), nil
}

func opencloudAccessWorks(ctx context.Context, r NodeAppAccessRequest, c nodeAppCredential) (bool, error) {
	if c.Username != NodeAppAccessName {
		return false, nil
	}
	return r.probe(ctx, "/graph/v1.0/me", nil, nodeAppBasic(c.Username, c.Secret))
}

type opencloudUser struct {
	ID    string `json:"id"`
	Name  string `json:"onPremisesSamAccountName"`
	Roles []struct {
		AppRoleID string `json:"appRoleId"`
	} `json:"appRoleAssignments"`
}

func opencloudTokenPath(token string) string {
	return "/auth-app/tokens?" + url.Values{"token": {token}}.Encode()
}

func issueOpenCloudAccess(ctx context.Context, r NodeAppAccessRequest, _ nodeAppCredential) (result nodeAppCredential, returnErr error) {
	if r.OpenCloud == nil || len(r.Permissions) != 1 {
		return result, errors.New("OpenCloud access needs its container and exactly one declared role")
	}
	setup, err := r.OpenCloud.IssueAppToken(ctx, OpenCloudAdmin, opencloudSetupTokenLifetime)
	if err != nil {
		return result, err
	}
	admin := nodeAppBasic(OpenCloudAdmin, setup)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.call(cleanup, http.MethodDelete, opencloudTokenPath(setup), "the end of the setup token", nil, nil, admin); err != nil && returnErr == nil {
			result, returnErr = nodeAppCredential{}, err
		}
	}()
	var applications struct {
		Value []struct {
			ID       string `json:"id"`
			AppRoles []struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
			} `json:"appRoles"`
		} `json:"value"`
	}
	if err := r.call(ctx, http.MethodGet, "/graph/v1.0/applications", "the role list", nil, &applications, admin); err != nil {
		return result, err
	}
	var resourceID, roleID string
	for _, application := range applications.Value {
		for _, role := range application.AppRoles {
			if role.DisplayName == r.Permissions[0] && role.ID != "" && application.ID != "" {
				if roleID != "" {
					return result, errors.New("OpenCloud lists the declared role more than once")
				}
				resourceID, roleID = application.ID, role.ID
			}
		}
	}
	if roleID == "" {
		return result, errors.New("OpenCloud has no role of the declared name")
	}
	var users struct {
		Value []opencloudUser `json:"value"`
	}
	if err := r.call(ctx, http.MethodGet, "/graph/v1.0/users?%24expand=appRoleAssignments", "the account list", nil, &users, admin); err != nil {
		return result, err
	}
	var account opencloudUser
	for _, user := range users.Value {
		if user.Name == NodeAppAccessName {
			account = user
		}
	}
	if account.ID == "" {
		// No password: the account signs in with its app token only.
		if err := r.call(ctx, http.MethodPost, "/graph/v1.0/users", "the new account", map[string]any{
			"onPremisesSamAccountName": NodeAppAccessName, "displayName": NodeAppAccessName, "accountEnabled": true,
		}, &account, admin); err != nil {
			return result, err
		}
		if account.ID == "" || account.Name != NodeAppAccessName {
			return result, errors.New("OpenCloud created no account")
		}
		if err := r.call(ctx, http.MethodGet, "/graph/v1.0/users/"+url.PathEscape(account.ID)+"?%24expand=appRoleAssignments", "the new account's role", nil, &account, admin); err != nil {
			return result, err
		}
	}
	for _, role := range account.Roles {
		if role.AppRoleID != roleID {
			// An administrator or any other role is never handed out.
			return result, errors.New("OpenCloud's separate account holds another role than the declared one")
		}
	}
	if len(account.Roles) == 0 {
		if err := r.call(ctx, http.MethodPost, "/graph/v1.0/users/"+url.PathEscape(account.ID)+"/appRoleAssignments", "the account's role", map[string]string{
			"principalId": account.ID, "resourceId": resourceID, "appRoleId": roleID,
		}, nil, admin); err != nil {
			return result, err
		}
	}
	secret, err := r.OpenCloud.IssueAppToken(ctx, NodeAppAccessName, opencloudAccessTokenLifetime)
	if err != nil {
		return result, err
	}
	viewer := nodeAppBasic(NodeAppAccessName, secret)
	defer func() {
		if returnErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			returnErr = errors.Join(returnErr, r.call(cleanup, http.MethodDelete, opencloudTokenPath(secret), "the unfinished token", nil, nil, viewer))
		}
	}()
	// The token must not administer: OpenCloud refuses it the account list.
	var refused *nodeAppStatusError
	if err := r.call(ctx, http.MethodGet, "/graph/v1.0/users", "the administration check", nil, nil, viewer); !errors.As(err, &refused) || refused.status != http.StatusForbidden {
		return result, errors.New("OpenCloud did not refuse the separate account its administration")
	}
	// Earlier tokens of the account are withdrawn; the newest is this one.
	var tokens []struct {
		ID      string `json:"token"`
		Created string `json:"created_date"`
	}
	if err := r.call(ctx, http.MethodGet, "/auth-app/tokens", "the token list", nil, &tokens, viewer); err != nil {
		return result, err
	}
	created := make([]time.Time, len(tokens))
	var newest time.Time
	for i, token := range tokens {
		if created[i], err = time.Parse(time.RFC3339, token.Created); err != nil || token.ID == "" {
			return result, errors.New("OpenCloud listed the account's tokens in an unexpected form")
		}
		if created[i].After(newest) {
			newest = created[i]
		}
	}
	for i, token := range tokens {
		if !created[i].Before(newest) {
			continue
		}
		if err := r.call(ctx, http.MethodDelete, opencloudTokenPath(token.ID), "an earlier token", nil, nil, viewer); err != nil {
			return result, err
		}
	}
	return nodeAppCredential{Username: NodeAppAccessName, Secret: secret}, nil
}
