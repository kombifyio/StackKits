package localevidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Owned-zone TinyAuth client custody (platform-ko3uj5 slice 4). Each owned
// zone's TinyAuth signs in with its own Pocket ID client. Its private
// environment file is self-contained (it never shares the primary TinyAuth
// environment) and holds only the client identity, its secret and the session
// expiry; every other TinyAuth setting is in the byte-validated Compose
// artifact. An owner-signed record binds the file by owner-keyed MAC, so a
// tampered or foreign file fails closed. The directory is part of the
// recovery set.
//
// A zone first gets a "pending" environment with a random secret no Pocket ID
// client knows, so its TinyAuth can start before Pocket ID runs but cannot
// sign anyone in. Realization registers the client and binds the issued
// secret ("bound"); restore verification requires "bound".
const (
	tinyAuthZoneCustodyRelDir           = ".stackkit/custody/tinyauth-zones"
	TinyAuthZoneClientBindingAPIVersion = "stackkit.tinyauth-zone-binding/v1"
	tinyAuthZoneBindingDomain           = "stackkit.tinyauth-zone-binding/v1\x00"
	TinyAuthZoneClientPending           = "pending"
	TinyAuthZoneClientBound             = "bound"
)

var (
	tinyAuthZoneFilePattern     = regexp.MustCompile(`^tinyauth-zones/([0-9a-f]{16})\.env$`)
	tinyAuthZoneCallbackPattern = regexp.MustCompile(`^https://auth\.[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+/api/oauth/callback/pocketid$`)
	// ErrTinyAuthZoneClientMissing marks a zone without any custody yet.
	ErrTinyAuthZoneClientMissing = errors.New("localevidence: no owned-zone TinyAuth custody")
)

// TinyAuthZoneClient identifies one owned-zone TinyAuth's Pocket ID client.
type TinyAuthZoneClient struct {
	SecretFile  string
	ClientID    string
	CallbackURL string
}

// TinyAuthZoneClientBinding is the owner-signed, secret-free record of one
// zone's private client environment.
type TinyAuthZoneClientBinding struct {
	APIVersion  string    `json:"apiVersion"`
	Kind        string    `json:"kind"`
	OwnerRef    string    `json:"ownerRef"`
	KeyID       string    `json:"keyId"`
	ClientID    string    `json:"clientId"`
	CallbackURL string    `json:"callbackUrl"`
	State       string    `json:"state"`
	EnvMAC      string    `json:"envMac"`
	BoundAt     time.Time `json:"boundAt"`
	Signature   string    `json:"signature"`
}

func (client TinyAuthZoneClient) paths(workspaceRoot string) (envPath, recordPath, envRel string, err error) {
	match := tinyAuthZoneFilePattern.FindStringSubmatch(client.SecretFile)
	if match == nil || client.ClientID != "stackkit-tinyauth-"+match[1] || !tinyAuthZoneCallbackPattern.MatchString(client.CallbackURL) {
		return "", "", "", errors.New("localevidence: owned-zone TinyAuth client is not governed")
	}
	directory, err := confinedCustodyPath(workspaceRoot, tinyAuthZoneCustodyRelDir)
	if err != nil {
		return "", "", "", err
	}
	return filepath.Join(directory, match[1]+".env"), filepath.Join(directory, match[1]+".json"), client.SecretFile, nil
}

// LoadTinyAuthZoneClientBinding verifies a zone's record and environment and
// returns the record. ErrTinyAuthZoneClientMissing means neither file exists;
// anything else that does not verify fails closed.
func LoadTinyAuthZoneClientBinding(workspaceRoot string, client TinyAuthZoneClient) (TinyAuthZoneClientBinding, error) {
	envPath, recordPath, envRel, err := client.paths(workspaceRoot)
	if err != nil {
		return TinyAuthZoneClientBinding{}, err
	}
	raw, err := os.ReadFile(recordPath) //nolint:gosec // governed custody path
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(envPath); errors.Is(statErr, os.ErrNotExist) {
			return TinyAuthZoneClientBinding{}, ErrTinyAuthZoneClientMissing
		}
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: owned-zone TinyAuth environment has no binding record")
	}
	if err != nil {
		return TinyAuthZoneClientBinding{}, fmt.Errorf("localevidence: read owned-zone TinyAuth binding: %w", err)
	}
	if err := requirePrivateRuntimeFile(recordPath); err != nil {
		return TinyAuthZoneClientBinding{}, err
	}
	var record TinyAuthZoneClientBinding
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: owned-zone TinyAuth binding is malformed")
	}
	if canonical, err := json.MarshalIndent(record, "", "  "); err != nil || !bytes.Equal(raw, canonical) {
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: owned-zone TinyAuth binding is not canonical")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return TinyAuthZoneClientBinding{}, err
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return TinyAuthZoneClientBinding{}, err
	}
	if record.APIVersion != TinyAuthZoneClientBindingAPIVersion || record.Kind != "TinyAuthZoneClientBinding" ||
		record.OwnerRef != owner.OwnerRef || record.KeyID != owner.KeyID ||
		record.ClientID != client.ClientID || record.CallbackURL != client.CallbackURL ||
		(record.State != TinyAuthZoneClientPending && record.State != TinyAuthZoneClientBound) ||
		record.BoundAt.IsZero() || record.BoundAt.Location() != time.UTC {
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: owned-zone TinyAuth binding is not bound to established custody")
	}
	signature, err := base64.RawStdEncoding.Strict().DecodeString(record.Signature)
	signingBytes, signingErr := tinyAuthZoneSigningBytes(record)
	if err != nil || signingErr != nil || len(signature) != ed25519.SignatureSize ||
		!ed25519.Verify(key.Public(), signingBytes, signature) {
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: owned-zone TinyAuth binding signature does not verify")
	}
	env, err := os.ReadFile(envPath) //nolint:gosec // governed custody path
	if err != nil || requirePrivateRuntimeFile(envPath) != nil ||
		record.EnvMAC != basementRuntimeFileMAC(key, envRel, env) || !validTinyAuthZoneEnvironment(env, client) {
		return TinyAuthZoneClientBinding{}, errors.New("localevidence: private owned-zone TinyAuth environment does not verify")
	}
	return record, nil
}

// PrepareTinyAuthZoneClientCustody gives every declared zone without custody
// a pending environment, so its TinyAuth (whose env_file is required) starts
// and refuses every sign-in until realization binds the issued secret.
// Existing custody must verify; it is never overwritten here.
func PrepareTinyAuthZoneClientCustody(workspaceRoot string, clients []TinyAuthZoneClient) error {
	for _, client := range clients {
		_, err := LoadTinyAuthZoneClientBinding(workspaceRoot, client)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrTinyAuthZoneClientMissing) {
			return err
		}
		random := make([]byte, 36)
		if _, err := rand.Read(random); err != nil {
			return fmt.Errorf("localevidence: owned-zone TinyAuth pending secret: %w", err)
		}
		if err := writeTinyAuthZoneClientCustody(workspaceRoot, client, base64.RawURLEncoding.EncodeToString(random), TinyAuthZoneClientPending); err != nil {
			return err
		}
	}
	return nil
}

// BindTinyAuthZoneClientSecret records the secret Pocket ID issued for the
// zone's client.
func BindTinyAuthZoneClientSecret(workspaceRoot string, client TinyAuthZoneClient, secret string) error {
	return writeTinyAuthZoneClientCustody(workspaceRoot, client, strings.TrimSpace(secret), TinyAuthZoneClientBound)
}

func writeTinyAuthZoneClientCustody(workspaceRoot string, client TinyAuthZoneClient, secret, state string) error {
	envPath, recordPath, envRel, err := client.paths(workspaceRoot)
	if err != nil {
		return err
	}
	if len(secret) < 32 || strings.ContainsAny(secret, "\r\n\x00") {
		return errors.New("localevidence: owned-zone TinyAuth client environment is incomplete")
	}
	expiry, err := basementTinyAuthSessionExpiry(workspaceRoot)
	if err != nil {
		return err
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return err
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return err
	}
	env := renderTinyAuthZoneEnvironment(client, secret, expiry)
	record := TinyAuthZoneClientBinding{
		APIVersion: TinyAuthZoneClientBindingAPIVersion, Kind: "TinyAuthZoneClientBinding",
		OwnerRef: owner.OwnerRef, KeyID: owner.KeyID, ClientID: client.ClientID, CallbackURL: client.CallbackURL,
		State: state, EnvMAC: basementRuntimeFileMAC(key, envRel, env), BoundAt: time.Now().UTC().Truncate(time.Second),
	}
	signingBytes, err := tinyAuthZoneSigningBytes(record)
	if err != nil {
		return err
	}
	record.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signingBytes))
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("localevidence: encode owned-zone TinyAuth binding: %w", err)
	}
	// The record is written last: an interrupted write leaves an environment
	// whose MAC no record carries, which fails closed until rewritten here.
	for _, file := range []struct {
		path    string
		content []byte
	}{{envPath, env}, {recordPath, raw}} {
		staged := file.path + ".tmp"
		if err := writePrivateRuntimeFile(staged, file.content); err != nil {
			return fmt.Errorf("localevidence: persist owned-zone TinyAuth custody: %w", err)
		}
		if err := os.Rename(staged, file.path); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("localevidence: install owned-zone TinyAuth custody: %w", err)
		}
	}
	return nil
}

func renderTinyAuthZoneEnvironment(client TinyAuthZoneClient, secret string, expiry int) []byte {
	return []byte(strings.Join([]string{
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID=" + client.ClientID,
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET=" + secret,
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL=" + client.CallbackURL,
		"TINYAUTH_AUTH_SESSIONEXPIRY=" + strconv.Itoa(expiry),
	}, "\n") + "\n")
}

func validTinyAuthZoneEnvironment(raw []byte, client TinyAuthZoneClient) bool {
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 4 {
		return false
	}
	secretPrefix := []byte("TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET=")
	secret := bytes.TrimPrefix(lines[1], secretPrefix)
	expiry, err := strconv.Atoi(string(bytes.TrimPrefix(lines[3], []byte("TINYAUTH_AUTH_SESSIONEXPIRY="))))
	return bytes.HasPrefix(lines[1], secretPrefix) && len(secret) >= 32 &&
		bytes.HasPrefix(lines[3], []byte("TINYAUTH_AUTH_SESSIONEXPIRY=")) && err == nil && expiry >= 60 && expiry <= 86400 &&
		bytes.Equal(raw, renderTinyAuthZoneEnvironment(client, string(secret), expiry))
}

// basementTinyAuthSessionExpiry is the primary TinyAuth's session expiry in
// Basement runtime custody; every zone uses the same expiry. The file is read
// only through the owner-signed runtime manifest and its MAC, so a zone never
// starts from an unverified or missing primary custody.
func basementTinyAuthSessionExpiry(workspaceRoot string) (int, error) {
	raw, _, err := readBasementRuntimeFile(workspaceRoot, "tinyauth.env")
	if err != nil {
		return 0, fmt.Errorf("localevidence: owned-zone TinyAuth requires verified Basement runtime custody: %w", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "TINYAUTH_AUTH_SESSIONEXPIRY="); ok {
			if expiry, err := strconv.Atoi(value); err == nil && expiry >= 60 && expiry <= 86400 {
				return expiry, nil
			}
		}
	}
	return 0, errors.New("localevidence: Basement runtime custody has no TinyAuth session expiry")
}

func tinyAuthZoneSigningBytes(record TinyAuthZoneClientBinding) ([]byte, error) {
	record.Signature = ""
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	return domainDigest(tinyAuthZoneBindingDomain, raw), nil
}
