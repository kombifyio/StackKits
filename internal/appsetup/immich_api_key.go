package appsetup

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"

	skerrors "github.com/kombifyio/stackkits/internal/errors"
)

// ImmichAPIKeyResult carries the issued key only in memory; callers custody
// it and never copy it into setup evidence.
type ImmichAPIKeyResult struct {
	Secret      string `json:"-"`
	KeyID       string `json:"keyId"`
	OwnerUserID string `json:"ownerUserId"`
	Replaced    int    `json:"replaced"`
}

// ImmichAllPermissions is the full-access permission set of the add-ons that
// act on the owner library (Kiosk, Power Tools). An add-on that only reads
// states the narrow set it needs instead.
func ImmichAllPermissions() []string { return []string{"all"} }

// immichPermissionPattern admits the dotted permission names of the Immich
// permission enum (for example asset.statistics) and nothing else.
var immichPermissionPattern = regexp.MustCompile(`^[A-Za-z]+(\.[A-Za-z]+)*$`)

type immichKeyAction uint8

const (
	immichCreateOnly immichKeyAction = iota
	immichConfirm
	immichRotate
	immichReplaceNamed
)

// IssueImmichAddOnAPIKey signs in as the Immich owner, deletes an earlier key
// with the same name (one key per add-on, so a rotation never leaves an older
// StackKits key active), issues a new one carrying exactly permissions and
// signs out again. A caller states its permissions explicitly: Immich grants a
// key no more than the names it is created with.
func IssueImmichAddOnAPIKey(ctx context.Context, client *http.Client, baseURL, email, password, keyName string, permissions []string) (result ImmichAPIKeyResult, returnErr *skerrors.StackKitError) {
	return immichAddOnAPIKey(ctx, client, baseURL, email, password, keyName, permissions, immichReplaceNamed, "")
}

// ProvisionImmichAddOnAPIKey creates a first key without deleting anything.
// Explicit rotation may replace only one unambiguous owner resource. After
// revocation in Immich, the owner can explicitly create a replacement.
func ProvisionImmichAddOnAPIKey(ctx context.Context, client *http.Client, baseURL, email, password, keyName, activeID string, rotate bool) (ImmichAPIKeyResult, *skerrors.StackKitError) {
	action := immichCreateOnly
	if rotate {
		action = immichRotate
	}
	return immichAddOnAPIKey(ctx, client, baseURL, email, password, keyName, ImmichAllPermissions(), action, activeID)
}

// ImmichAddOnKeyRejected distinguishes a revoked key from a failed lookup.
const ImmichAddOnKeyRejected = "immich_api_key_rejected"

// ImmichAddOnKeyID proves which key the supplied material actually opens.
// Rotation can replace a value without changing the owner-visible key ID.
func ImmichAddOnKeyID(ctx context.Context, client *http.Client, baseURL, keyName string, material []byte) (string, *skerrors.StackKitError) {
	const endpoint = "/api/api-keys/me"
	denied := skerrors.NewValidationError("immich_api_key_material_unverified", "Immich did not confirm the stored add-on key. Check Immich and the key name before repeating setup")
	if client == nil || len(material) == 0 || keyName == "" {
		return "", denied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+endpoint, nil)
	if err != nil {
		return "", denied
	}
	req.Header.Set("x-api-key", string(material))
	// Do not send an Owner session or follow a redirect with the API key.
	onlyKey := *client
	onlyKey.Jar = nil
	onlyKey.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var current immichNamedKey
	if err := sendImmichRequest(&onlyKey, req, endpoint, &current); err != nil {
		if failure, ok := err.(*ImmichHTTPError); ok && failure.Status == http.StatusUnauthorized {
			return "", skerrors.NewValidationError(ImmichAddOnKeyRejected, "Immich rejected the stored add-on key. Inspect its owner and name before requesting an explicit rotation")
		}
		return "", denied
	}
	if current.Name != keyName || !immichKeyResourceID.MatchString(current.ID) {
		return "", denied
	}
	return current.ID, nil
}

var immichKeyResourceID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// ConfirmImmichAddOnAPIKey reads back a staged or active issuance under the same
// owner login. A missing, replaced or ambiguous key never triggers issuance.
func ConfirmImmichAddOnAPIKey(ctx context.Context, client *http.Client, baseURL, email, password, keyName, expectedID string) (ImmichAPIKeyResult, *skerrors.StackKitError) {
	return immichAddOnAPIKey(ctx, client, baseURL, email, password, keyName, nil, immichConfirm, expectedID)
}

func immichAddOnAPIKey(ctx context.Context, client *http.Client, baseURL, email, password, keyName string, permissions []string, action immichKeyAction, expectedID string) (result ImmichAPIKeyResult, returnErr *skerrors.StackKitError) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if err := validateImmichKeyRequest(baseURL, email, password, keyName, permissions, action, expectedID); err != nil {
		return ImmichAPIKeyResult{}, err
	}
	if client == nil {
		client = NewImmichHTTPClient()
		defer client.CloseIdleConnections()
	}
	var login struct {
		AccessToken string `json:"accessToken"`
		UserID      string `json:"userId"`
		IsAdmin     bool   `json:"isAdmin"`
	}
	if err := ImmichRequest(ctx, client, baseURL, http.MethodPost, "/api/auth/login", map[string]string{
		"email": email, "password": password,
	}, "", &login); err != nil {
		return ImmichAPIKeyResult{}, skerrors.NewValidationError("immich_owner_login_failed", "the Immich owner could not sign in to issue the add-on API key")
	}
	token := strings.TrimSpace(login.AccessToken)
	if token == "" || !login.IsAdmin {
		return ImmichAPIKeyResult{}, skerrors.NewValidationError("immich_owner_not_admin", "the add-on API key must be issued by the Immich administrator")
	}
	defer func() {
		if cleanupErr := LogoutImmichSession(context.Background(), client, baseURL, token); cleanupErr != nil && returnErr == nil {
			// A successful write cannot be undone by failed session cleanup.
			// The setup caller must stage the issued value before reporting it.
			if action != immichCreateOnly && action != immichRotate {
				result = ImmichAPIKeyResult{}
			}
			returnErr = cleanupErr
		}
	}()
	var existing []immichNamedKey
	if err := ImmichRequest(ctx, client, baseURL, http.MethodGet, "/api/api-keys", nil, token, &existing); err != nil {
		return ImmichAPIKeyResult{}, skerrors.NewValidationError("immich_api_keys_unreadable", "Immich did not list the owner's API keys")
	}
	matchedID, checkErr := checkImmichKeyChange(existing, keyName, action, expectedID)
	if checkErr != nil {
		return ImmichAPIKeyResult{}, checkErr
	}
	if action == immichConfirm {
		result.KeyID, result.OwnerUserID = matchedID, login.UserID
		return result, nil
	}
	for _, key := range existing {
		if action != immichReplaceNamed || key.Name != keyName {
			continue
		}
		if err := ImmichRequest(ctx, client, baseURL, http.MethodDelete, "/api/api-keys/"+key.ID, nil, token, nil); err != nil {
			return ImmichAPIKeyResult{}, skerrors.NewValidationError("immich_api_key_rotation_failed", "Immich did not delete the previous add-on API key")
		}
		result.Replaced++
	}
	var created struct {
		Secret string `json:"secret"`
		APIKey struct {
			ID string `json:"id"`
		} `json:"apiKey"`
	}
	endpoint := "/api/api-keys"
	var body any = map[string]any{"name": keyName, "permissions": permissions}
	if action == immichRotate && matchedID != "" {
		// The v3 endpoint keeps the resource and its permissions. A retry
		// after losing the response can safely select the same ID again.
		endpoint += "/" + matchedID + "/rotate"
		body = nil
		result.Replaced = 1
	}
	if err := ImmichRequest(ctx, client, baseURL, http.MethodPost, endpoint, body, token, &created); err != nil ||
		strings.TrimSpace(created.Secret) == "" || !immichKeyResourceID.MatchString(created.APIKey.ID) ||
		matchedID != "" && created.APIKey.ID != matchedID {
		return ImmichAPIKeyResult{}, skerrors.NewValidationError("immich_api_key_issue_failed", "Immich did not issue the add-on API key")
	}
	result.Secret, result.KeyID, result.OwnerUserID = created.Secret, created.APIKey.ID, login.UserID
	return result, nil
}

type immichNamedKey struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

// Inspect the whole owner listing before the first write. A matching name
// alone is insufficient to confirm a key or rotate a known active key.
func checkImmichKeyChange(existing []immichNamedKey, keyName string, action immichKeyAction, expectedID string) (string, *skerrors.StackKitError) {
	matches := 0
	var matchedID string
	var matchedPermissions []string
	for _, key := range existing {
		if action == immichRotate && expectedID != "" && key.ID == expectedID && key.Name != keyName {
			return "", skerrors.NewValidationError("immich_api_key_rotation_mismatch", "The active key has been renamed in Immich. Inspect it before rotating")
		}
		if key.Name == keyName {
			matches++
			matchedID = key.ID
			matchedPermissions = key.Permissions
		}
	}
	switch action {
	case immichConfirm:
		if matches != 1 || matchedID != expectedID {
			return "", skerrors.NewValidationError("immich_api_key_readback_mismatch", "Immich did not confirm the exact add-on key. Inspect its state before requesting an explicit rotation")
		}
		return matchedID, nil
	case immichCreateOnly:
		if matches != 0 || expectedID != "" {
			return "", skerrors.NewValidationError("immich_api_key_already_exists", "Immich already lists this add-on name. Verify ownership and resolve any conflicting key in Immich before requesting rotation")
		}
	case immichRotate:
		if matches > 1 || matches == 1 && (!immichKeyResourceID.MatchString(matchedID) || expectedID != "" && matchedID != expectedID) {
			return "", skerrors.NewValidationError("immich_api_key_rotation_mismatch", "The add-on key in Immich is ambiguous or has changed. Resolve it in Immich before rotating")
		}
		// A first response may have been lost before custody recorded an ID.
		// Rotation keeps the grant. Never adopt a different grant by name.
		if matches == 1 && expectedID == "" && !slices.Equal(matchedPermissions, ImmichAllPermissions()) {
			return "", skerrors.NewValidationError("immich_api_key_rotation_mismatch", "The matching key has different permissions. Inspect it in Immich before recovering the add-on")
		}
		return matchedID, nil
	case immichReplaceNamed:
		// The independent statistics integrations own all keys of their name.
	default:
		return "", skerrors.NewValidationError("immich_api_key_action", "Unknown Immich key action")
	}
	return "", nil
}

func validateImmichKeyRequest(baseURL, email, password, keyName string, permissions []string, action immichKeyAction, expectedID string) *skerrors.StackKitError {
	if baseURL == "" || strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" || strings.TrimSpace(keyName) == "" {
		return skerrors.NewValidationError(
			"setup_credentials_missing",
			"Immich API key issuance requires the Immich URL and the owner credentials",
		)
	}
	if action != immichConfirm {
		if err := validateImmichPermissions(permissions); err != nil {
			return err
		}
	} else if strings.TrimSpace(expectedID) == "" {
		return skerrors.NewValidationError("immich_api_key_readback_missing", "the recorded add-on key needs an issuance ID")
	}
	return nil
}

func validateImmichPermissions(permissions []string) *skerrors.StackKitError {
	if len(permissions) == 0 {
		return skerrors.NewValidationError("immich_api_key_permissions_missing", "an Immich API key needs an explicit permission list")
	}
	for _, permission := range permissions {
		if !immichPermissionPattern.MatchString(permission) {
			return skerrors.NewValidationError("immich_api_key_permission_invalid", "an Immich API key permission must be a dotted permission name")
		}
	}
	return nil
}
