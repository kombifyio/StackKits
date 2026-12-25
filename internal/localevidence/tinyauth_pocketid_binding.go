package localevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	TinyAuthPocketIDBindingAPIVersion = "stackkit.tinyauth-pocketid-binding/v1"
	tinyAuthPocketIDBindingRelDir     = ".stackkit/custody/tinyauth-pocketid"
	tinyAuthPocketIDEnvRelPath        = "tinyauth.env"
	tinyAuthPocketIDRecordRelPath     = "binding.json"
	tinyAuthPocketIDBindingDomain     = "stackkit.tinyauth-pocketid-binding/v1\x00"
	TinyAuthPocketIDClientID          = "stackkit-tinyauth"
	tinyAuthPocketIDStagingPrefix     = ".tinyauth-pocketid-"
)

func TinyAuthPocketIDCallbackURL(address IdentityRuntimeAddress) string {
	return address.TinyAuthOrigin() + "/api/oauth/callback/pocketid"
}

var ErrTinyAuthPocketIDBindingMissing = errors.New("localevidence: no TinyAuth PocketID binding")

// ErrTinyAuthCustodyDamaged marks a TinyAuth client record, primary or of an
// owned zone, that is this home's own and whose content does not verify. It is
// never used. A rollout may discard it and register the client again. Never
// this error: a record that names another owner or a joined server's Authority,
// a file that could not be read, and one that is a link, no plain file or in
// another account's hands.
var ErrTinyAuthCustodyDamaged = errors.New("localevidence: TinyAuth client custody is damaged")

// ErrTinyAuthCustodyNotPrivate marks this home's own TinyAuth client custody
// whose content verifies but whose files are not mode 0600. It is not used as
// it is; a rollout sets the mode back and keeps the client.
var ErrTinyAuthCustodyNotPrivate = errors.New("localevidence: TinyAuth client custody verifies, but its files are not private to their account (mode 0600)")

type tinyAuthCustodyDamage string

func (damage tinyAuthCustodyDamage) Error() string        { return string(damage) }
func (damage tinyAuthCustodyDamage) Is(target error) bool { return target == ErrTinyAuthCustodyDamaged }

// tinyAuthRecordOfAnother reports whether a record names another owner or a
// joined server's binding. It reads the claim before anything is verified, so
// that a foreign record is refused as it is and never replaced.
func tinyAuthRecordOfAnother(raw []byte, owner OwnerCustody) bool {
	var claim struct {
		Kind     string `json:"kind"`
		OwnerRef string `json:"ownerRef"`
		KeyID    string `json:"keyId"`
	}
	return json.Unmarshal(raw, &claim) == nil && (claim.Kind == joinedTinyAuthBindingKind ||
		claim.OwnerRef != "" && claim.OwnerRef != owner.OwnerRef ||
		claim.KeyID != "" && claim.KeyID != owner.KeyID)
}

// readTinyAuthEnvironment reads a private client environment. A missing file
// is damage; a failed read is not.
func readTinyAuthEnvironment(path string, damage tinyAuthCustodyDamage) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil, damage // refuseForeignTinyAuthFiles names a file that is no plain one.
	}
	if err != nil {
		return nil, fmt.Errorf("localevidence: inspect private TinyAuth environment: %w", err)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // fixed custody path
	if err != nil {
		return nil, fmt.Errorf("localevidence: read private TinyAuth environment: %w", err)
	}
	return raw, nil
}

// refuseForeignTinyAuthFiles keeps a load that failed from being repaired when
// the files are not this installation's to change: a link, something else than a
// plain file, or a file of another account. Files that verify pass as before.
func refuseForeignTinyAuthFiles(workspaceRoot string, loadErr error, directory string, files ...string) error {
	if !errors.Is(loadErr, ErrTinyAuthCustodyDamaged) && !errors.Is(loadErr, ErrTinyAuthCustodyNotPrivate) &&
		!errors.Is(loadErr, ErrTinyAuthPocketIDBindingMissing) && !errors.Is(loadErr, ErrTinyAuthZoneClientMissing) {
		return loadErr
	}
	for index, path := range append([]string{directory}, files...) {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("localevidence: inspect TinyAuth client custody: %w", err)
		}
		if index == 0 && !info.IsDir() || index > 0 && !info.Mode().IsRegular() {
			return fmt.Errorf("localevidence: %s is a link or no plain file or directory, so it was not made by StackKits; it was left as it is, remove it and apply again", path)
		}
		if !ownedByInstallation(workspaceRoot, info) {
			return fmt.Errorf("localevidence: %s belongs to another account of this server; it was left as it is, give it back to the account of this homelab and apply again", path)
		}
	}
	return loadErr
}

// makeTinyAuthFilesPrivate sets mode 0600 on custody whose content verified.
// The change stays inside the workspace, whatever a path is swapped for.
func makeTinyAuthFilesPrivate(workspaceRoot string, relPaths ...string) error {
	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, relative := range relPaths {
		if err := root.Chmod(relative, ownerKeyFileMode); err != nil {
			return fmt.Errorf("localevidence: make TinyAuth client custody private again: %w", err)
		}
	}
	return nil
}

// MakeBasementTinyAuthPocketIDBindingPrivate answers
// ErrTinyAuthCustodyNotPrivate of the primary binding.
func MakeBasementTinyAuthPocketIDBindingPrivate(workspaceRoot string) error {
	return makeTinyAuthFilesPrivate(workspaceRoot,
		tinyAuthPocketIDBindingRelDir+"/"+tinyAuthPocketIDEnvRelPath, tinyAuthPocketIDBindingRelDir+"/"+tinyAuthPocketIDRecordRelPath)
}

// RemoveTinyAuthPocketIDStaging removes what a bind that was cut off left: a
// staging directory that may hold an issued secret and that nothing reads. The
// caller holds the lifecycle mutation lock, so no bind is running.
func RemoveTinyAuthPocketIDStaging(workspaceRoot string) error {
	parent, err := confinedCustodyPath(workspaceRoot, filepath.Dir(tinyAuthPocketIDBindingRelDir))
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(parent)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("localevidence: inspect TinyAuth custody staging: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), tinyAuthPocketIDStagingPrefix) {
			if err := os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				return fmt.Errorf("localevidence: remove TinyAuth custody staging: %w", err)
			}
		}
	}
	return nil
}

type TinyAuthPocketIDBindingRequest struct {
	ClientID     string
	ClientSecret string
	GroupIDs     []string
}

// TinyAuthPocketIDBinding is the owner-signed, secret-free receipt for the
// private TinyAuth OAuth environment installed after PocketID creates the
// client secret. The secret itself is only represented by an owner-keyed MAC.
type TinyAuthPocketIDBinding struct {
	APIVersion  string   `json:"apiVersion"`
	Kind        string   `json:"kind"`
	OwnerRef    string   `json:"ownerRef"`
	KeyID       string   `json:"keyId"`
	ClientID    string   `json:"clientId"`
	CallbackURL string   `json:"callbackUrl"`
	GroupIDs    []string `json:"groupIds"`
	// Issuer, TenantRef and ItemRef are set only on a joined server: the
	// Authority's Pocket ID and the Wallet item that delivered the secret.
	Issuer    string    `json:"issuer,omitempty"`
	TenantRef string    `json:"tenantRef,omitempty"`
	ItemRef   string    `json:"itemRef,omitempty"`
	EnvMAC    string    `json:"envMac"`
	BoundAt   time.Time `json:"boundAt"`
	Signature string    `json:"signature"`
}

func BindBasementTinyAuthPocketID(
	workspaceRoot string,
	request TinyAuthPocketIDBindingRequest,
) (TinyAuthPocketIDBinding, error) {
	address, err := LocalIdentityRuntimeAddress(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	request.ClientID = strings.TrimSpace(request.ClientID)
	request.ClientSecret = strings.TrimSpace(request.ClientSecret)
	request.GroupIDs = normalizeTinyAuthGroupIDs(request.GroupIDs)
	if request.ClientID != TinyAuthPocketIDClientID || len(request.ClientSecret) < 32 ||
		len(request.GroupIDs) != 3 {
		return TinyAuthPocketIDBinding{}, errors.New("localevidence: TinyAuth PocketID binding input is incomplete")
	}
	if existing, loadErr := LoadBasementTinyAuthPocketIDBinding(workspaceRoot); loadErr == nil {
		if existing.ClientID != request.ClientID || !slices.Equal(existing.GroupIDs, request.GroupIDs) {
			return TinyAuthPocketIDBinding{}, errors.New("localevidence: TinyAuth PocketID binding differs from established custody")
		}
		return existing, nil
	} else if !errors.Is(loadErr, ErrTinyAuthPocketIDBindingMissing) {
		return TinyAuthPocketIDBinding{}, loadErr
	}

	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	callbackURL := TinyAuthPocketIDCallbackURL(address)
	env := renderTinyAuthPocketIDEnvironment(address, owner.PocketID.Email, request.ClientID, request.ClientSecret)
	record := TinyAuthPocketIDBinding{
		APIVersion:  TinyAuthPocketIDBindingAPIVersion,
		Kind:        "TinyAuthPocketIDBinding",
		OwnerRef:    owner.OwnerRef,
		KeyID:       owner.KeyID,
		ClientID:    request.ClientID,
		CallbackURL: callbackURL,
		GroupIDs:    append([]string(nil), request.GroupIDs...),
		EnvMAC:      basementRuntimeFileMAC(key, tinyAuthPocketIDEnvRelPath, env),
		BoundAt:     time.Now().UTC().Truncate(time.Second),
	}
	signingBytes, err := tinyAuthPocketIDSigningBytes(record)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	record.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signingBytes))
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: encode TinyAuth PocketID binding: %w", err)
	}

	finalDirectory, err := confinedCustodyPath(workspaceRoot, tinyAuthPocketIDBindingRelDir)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	if _, statErr := os.Lstat(finalDirectory); statErr == nil {
		return TinyAuthPocketIDBinding{}, errors.New("localevidence: TinyAuth PocketID custody exists without a valid binding")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: inspect TinyAuth PocketID custody: %w", statErr)
	}
	parent := filepath.Dir(finalDirectory)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: create TinyAuth PocketID custody parent: %w", err)
	}
	stage, err := os.MkdirTemp(parent, tinyAuthPocketIDStagingPrefix+"*")
	if err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: create TinyAuth PocketID transaction: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Chmod(stage, 0o700); err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: restrict TinyAuth PocketID transaction: %w", err)
	}
	if err := writePrivateRuntimeFile(filepath.Join(stage, tinyAuthPocketIDEnvRelPath), env); err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: persist private TinyAuth PocketID environment: %w", err)
	}
	if err := writePrivateRuntimeFile(filepath.Join(stage, tinyAuthPocketIDRecordRelPath), raw); err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: persist TinyAuth PocketID binding: %w", err)
	}
	if err := os.Rename(stage, finalDirectory); err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: atomically install TinyAuth PocketID custody: %w", err)
	}
	return LoadBasementTinyAuthPocketIDBinding(workspaceRoot)
}

// DiscardBasementTinyAuthPocketIDBinding removes the recorded TinyAuth client
// custody, including the private environment carrying its secret. The secret is
// only meaningful to the PocketID instance that issued it, so once that client
// is gone the custody is unusable and must be rebuilt from a fresh registration.
func DiscardBasementTinyAuthPocketIDBinding(workspaceRoot string) error {
	directory, err := confinedCustodyPath(workspaceRoot, tinyAuthPocketIDBindingRelDir)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(directory); err != nil {
		return fmt.Errorf("localevidence: discard stale TinyAuth PocketID custody: %w", err)
	}
	return nil
}

func LoadBasementTinyAuthPocketIDBinding(workspaceRoot string) (TinyAuthPocketIDBinding, error) {
	directory, err := confinedCustodyPath(workspaceRoot, tinyAuthPocketIDBindingRelDir)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	recordPath := filepath.Join(directory, tinyAuthPocketIDRecordRelPath)
	envPath := filepath.Join(directory, tinyAuthPocketIDEnvRelPath)
	record, err := loadBasementTinyAuthPocketIDBinding(workspaceRoot, recordPath, envPath)
	if err != nil {
		return TinyAuthPocketIDBinding{}, refuseForeignTinyAuthFiles(workspaceRoot, err, directory, recordPath, envPath)
	}
	return record, nil
}

func loadBasementTinyAuthPocketIDBinding(workspaceRoot, recordPath, envPath string) (TinyAuthPocketIDBinding, error) {
	raw, err := os.ReadFile(recordPath) //nolint:gosec // fixed custody path
	if errors.Is(err, os.ErrNotExist) {
		return TinyAuthPocketIDBinding{}, ErrTinyAuthPocketIDBindingMissing
	}
	if err != nil {
		return TinyAuthPocketIDBinding{}, fmt.Errorf("localevidence: read TinyAuth PocketID binding: %w", err)
	}
	address, err := LocalIdentityRuntimeAddress(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	if tinyAuthRecordOfAnother(raw, owner) {
		return TinyAuthPocketIDBinding{}, errors.New("localevidence: TinyAuth PocketID binding belongs to another owner or to a joined server")
	}
	var record TinyAuthPocketIDBinding
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return TinyAuthPocketIDBinding{}, tinyAuthCustodyDamage("localevidence: TinyAuth PocketID binding is malformed")
	}
	canonical, err := json.MarshalIndent(record, "", "  ")
	if err != nil || !bytes.Equal(raw, canonical) {
		return TinyAuthPocketIDBinding{}, tinyAuthCustodyDamage("localevidence: TinyAuth PocketID binding is not canonical")
	}
	record.GroupIDs = normalizeTinyAuthGroupIDs(record.GroupIDs)
	if record.APIVersion != TinyAuthPocketIDBindingAPIVersion ||
		record.Kind != "TinyAuthPocketIDBinding" ||
		record.OwnerRef != owner.OwnerRef || record.KeyID != owner.KeyID ||
		record.ClientID != TinyAuthPocketIDClientID ||
		record.CallbackURL != TinyAuthPocketIDCallbackURL(address) ||
		len(record.GroupIDs) != 3 || record.BoundAt.IsZero() ||
		record.BoundAt.Location() != time.UTC {
		return TinyAuthPocketIDBinding{}, tinyAuthCustodyDamage("localevidence: TinyAuth PocketID binding is not bound to established custody")
	}
	signature, err := base64.RawStdEncoding.Strict().DecodeString(record.Signature)
	signingBytes, signingErr := tinyAuthPocketIDSigningBytes(record)
	if err != nil || signingErr != nil || len(signature) != ed25519.SignatureSize ||
		!ed25519.Verify(key.Public(), signingBytes, signature) {
		return TinyAuthPocketIDBinding{}, tinyAuthCustodyDamage("localevidence: TinyAuth PocketID binding signature does not verify")
	}
	const damage = tinyAuthCustodyDamage("localevidence: private TinyAuth PocketID environment does not verify")
	env, err := readTinyAuthEnvironment(envPath, damage)
	if err != nil {
		return TinyAuthPocketIDBinding{}, err
	}
	if record.EnvMAC != basementRuntimeFileMAC(key, tinyAuthPocketIDEnvRelPath, env) ||
		!validTinyAuthPocketIDEnvironment(env, address, owner.PocketID.Email, record.ClientID) {
		return TinyAuthPocketIDBinding{}, damage
	}
	if requirePrivateRuntimeFile(recordPath) != nil || requirePrivateRuntimeFile(envPath) != nil {
		return TinyAuthPocketIDBinding{}, ErrTinyAuthCustodyNotPrivate
	}
	return record, nil
}

func normalizeTinyAuthGroupIDs(input []string) []string {
	result := make([]string, 0, len(input))
	for _, value := range input {
		if value = strings.TrimSpace(value); value != "" && !strings.ContainsAny(value, "/?#\\\x00") {
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return slices.Compact(result)
}

func renderTinyAuthPocketIDEnvironment(address IdentityRuntimeAddress, email, clientID, clientSecret string) []byte {
	_ = email // PocketID group restriction replaces the email whitelist.
	return []byte(strings.Join([]string{
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID=" + clientID,
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET=" + clientSecret,
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_AUTHURL=" + address.PocketIDOrigin() + "/authorize",
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_TOKENURL=http://pocketid:1411/api/oidc/token",
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_USERINFOURL=http://pocketid:1411/api/oidc/userinfo",
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL=" + TinyAuthPocketIDCallbackURL(address),
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_SCOPES=openid email profile groups",
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_NAME=Pocket ID",
		// See runtime_custody.go: provider TLS is verified, never skipped.
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_INSECURE=false",
		"TINYAUTH_OAUTH_AUTOREDIRECT=pocketid",
	}, "\n") + "\n")
}

func validTinyAuthPocketIDEnvironment(raw []byte, address IdentityRuntimeAddress, email, clientID string) bool {
	prefix := renderTinyAuthPocketIDEnvironment(address, email, clientID, "")
	secretLine := []byte("TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET=")
	lines := bytes.Split(raw, []byte("\n"))
	if len(lines) != 11 {
		return false
	}
	if !bytes.HasPrefix(lines[1], secretLine) || len(bytes.TrimPrefix(lines[1], secretLine)) < 32 {
		return false
	}
	lines[1] = secretLine
	return bytes.Equal(bytes.Join(lines, []byte("\n")), prefix)
}

func tinyAuthPocketIDSigningBytes(record TinyAuthPocketIDBinding) ([]byte, error) {
	record.Signature = ""
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	return domainDigest(tinyAuthPocketIDBindingDomain, raw), nil
}
