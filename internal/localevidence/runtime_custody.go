package localevidence

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"go.step.sm/crypto/pemutil"
	"gopkg.in/yaml.v3"
)

const (
	BasementRuntimeCustodyAPIVersion = "stackkit.basement-runtime-custody/v3"
	defaultBasementSessionTTLSeconds = 900
	basementRuntimeCustodyRelDir     = ".stackkit/custody/basement-runtime"
	basementRuntimeManifestRelPath   = "manifest.json"
	maxWorkspaceSignInSpecBytes      = 2 << 20
)

var workspaceSignInSpecCandidates = []string{"stack-spec.yaml", "kombination.yaml", "stack-spec.v2.json"}

var (
	ErrBasementRuntimeCustodyMissing = errors.New("localevidence: no Basement runtime custody")
	basementRuntimeDomainPattern     = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+)$`)
	basementRuntimeFilePaths         = []string{
		"coolify.env",
		"lan-dns/a-records.conf",
		"pocketid.env",
		"step-ca/certs/intermediate_ca.crt",
		"step-ca/certs/root_ca.crt",
		"step-ca/config/ca.json",
		"step-ca/secrets/intermediate_ca_key",
		"step-ca/secrets/password",
		"tinyauth.env",
	}
)

func validBasementRuntimeDomain(domain string) bool {
	return len(domain) <= 253 && basementRuntimeDomainPattern.MatchString(domain)
}

type BasementRuntimeCustodyFile struct {
	Path string `json:"path"`
	MAC  string `json:"mac"`
}

// BasementRuntimeCustody is a signed, secret-free index of the local service
// inputs derived from one established owner. The referenced files remain
// private below .stackkit/custody and are never returned through this API.
type BasementRuntimeCustody struct {
	APIVersion    string                       `json:"apiVersion"`
	Kind          string                       `json:"kind"`
	OwnerRef      string                       `json:"ownerRef"`
	KeyID         string                       `json:"keyId"`
	Domain        string                       `json:"domain"`
	EstablishedAt time.Time                    `json:"establishedAt"`
	Files         []BasementRuntimeCustodyFile `json:"files"`
	Signature     string                       `json:"signature"`
}

// EstablishBasementRuntimeCustody creates the service runtime bundle exactly
// once. A complete bundle is installed by one directory rename; a preexisting
// incomplete or modified bundle is rejected instead of repaired or rotated.
// sessionTTLSeconds selects TinyAuth session expiry; non-positive values use
// the Basement kit human-issuer default (900 in
// basement-kit/stackfile.cue home-human-credential-issuer sessionTTLSeconds).
// The 60..86400 range is owned by foundation/architecture_v2.cue
// sessionTTLSeconds; this default must stay in sync with the CUE authority.
func EstablishBasementRuntimeCustody(workspaceRoot, domain string, sessionTTLSeconds int, dnsOptions ...LANDNSOptions) (BasementRuntimeCustody, error) {
	return establishBasementRuntimeCustody(workspaceRoot, "", domain, sessionTTLSeconds, dnsOptions...)
}

// EstablishBasementRuntimeCustodyForSpec creates the service runtime bundle
// using the explicit StackSpec path (for example stack-spec.v2.json or a
// caller-selected --spec file) to derive the initial sign-in site, failing
// closed if that file is missing, unreadable, or invalid.
func EstablishBasementRuntimeCustodyForSpec(workspaceRoot, specPath, domain string, sessionTTLSeconds int, dnsOptions ...LANDNSOptions) (BasementRuntimeCustody, error) {
	specPath = strings.TrimSpace(specPath)
	if specPath == "" {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody requires a StackSpec path")
	}
	return establishBasementRuntimeCustody(workspaceRoot, specPath, domain, sessionTTLSeconds, dnsOptions...)
}

func establishBasementRuntimeCustody(workspaceRoot, specPath, domain string, sessionTTLSeconds int, dnsOptions ...LANDNSOptions) (BasementRuntimeCustody, error) {
	if sessionTTLSeconds <= 0 {
		sessionTTLSeconds = defaultBasementSessionTTLSeconds
	}
	if sessionTTLSeconds < 60 || sessionTTLSeconds > 86400 {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody requires a session TTL between 60 and 86400 seconds")
	}
	domain = strings.TrimSpace(strings.ToLower(domain))
	if !validBasementRuntimeDomain(domain) {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody requires a canonical domain")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	existing, err := LoadBasementRuntimeCustody(workspaceRoot)
	if err == nil {
		if existing.Domain != domain {
			return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody domain differs from established custody")
		}
		if len(dnsOptions) > 0 {
			if err := VerifyBasementLANDNSPolicy(workspaceRoot, dnsOptions[0]); err != nil {
				if !dnsOptions[0].FullLocal && len(dnsOptions[0].Upstream) > 0 {
					if _, updateErr := InstallBasementLANDNSUpstream(workspaceRoot, dnsOptions[0].Upstream); updateErr != nil {
						return BasementRuntimeCustody{}, fmt.Errorf("%w (migrate upstream forwarders: %w)", err, updateErr)
					}
					if verifyErr := VerifyBasementLANDNSPolicy(workspaceRoot, dnsOptions[0]); verifyErr != nil {
						return BasementRuntimeCustody{}, verifyErr
					}
					return LoadBasementRuntimeCustody(workspaceRoot)
				}
				return BasementRuntimeCustody{}, err
			}
		}
		return existing, nil
	}
	if !errors.Is(err, ErrBasementRuntimeCustodyMissing) {
		return BasementRuntimeCustody{}, err
	}

	finalDirectory, err := confinedCustodyPath(workspaceRoot, basementRuntimeCustodyRelDir)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	if _, statErr := os.Lstat(finalDirectory); statErr == nil {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody exists without a valid signed manifest")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: inspect Basement runtime custody: %w", statErr)
	}
	parent := filepath.Dir(finalDirectory)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: create Basement runtime custody parent: %w", err)
	}
	stage, err := os.MkdirTemp(parent, ".basement-runtime-*")
	if err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: create Basement runtime custody transaction: %w", err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := os.Chmod(stage, 0o700); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: restrict Basement runtime custody transaction: %w", err)
	}

	files, err := buildBasementRuntimeFiles(workspaceRoot, specPath, owner, domain, sessionTTLSeconds, dnsOptions...)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	manifestFiles := make([]BasementRuntimeCustodyFile, 0, len(basementRuntimeFilePaths))
	for _, relative := range basementRuntimeFilePaths {
		content, ok := files[relative]
		if !ok {
			return BasementRuntimeCustody{}, fmt.Errorf("localevidence: internal Basement runtime file %q is missing", relative)
		}
		target := filepath.Join(stage, filepath.FromSlash(relative))
		if err := writePrivateRuntimeFile(target, content); err != nil {
			return BasementRuntimeCustody{}, fmt.Errorf("localevidence: persist Basement runtime file %q: %w", relative, err)
		}
		manifestFiles = append(manifestFiles, BasementRuntimeCustodyFile{
			Path: relative, MAC: basementRuntimeFileMAC(key, relative, content),
		})
	}
	if err := os.MkdirAll(filepath.Join(stage, "step-ca", "db"), 0o700); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: create Basement runtime step-ca database directory: %w", err)
	}

	record := BasementRuntimeCustody{
		APIVersion:    BasementRuntimeCustodyAPIVersion,
		Kind:          "BasementRuntimeCustody",
		OwnerRef:      owner.OwnerRef,
		KeyID:         owner.KeyID,
		Domain:        domain,
		EstablishedAt: time.Now().UTC().Truncate(time.Second),
		Files:         manifestFiles,
	}
	signingBytes, err := basementRuntimeSigningBytes(record)
	if err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: encode Basement runtime custody for signing: %w", err)
	}
	record.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signingBytes))
	manifest, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: encode Basement runtime custody manifest: %w", err)
	}
	if err := writePrivateRuntimeFile(filepath.Join(stage, basementRuntimeManifestRelPath), manifest); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: persist Basement runtime custody manifest: %w", err)
	}
	if err := os.Rename(stage, finalDirectory); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: atomically install Basement runtime custody: %w", err)
	}
	removeStage = false
	return LoadBasementRuntimeCustody(workspaceRoot)
}

// IdentityRuntimeUninitialized distinguishes an empty workspace from a
// partial or damaged installation. A missing manifest alone is insufficient.
func IdentityRuntimeUninitialized(workspaceRoot string) bool {
	for _, dir := range []string{basementRuntimeCustodyRelDir, cloudRuntimeCustodyRelDir} {
		path, err := confinedCustodyPath(workspaceRoot, dir)
		if err != nil {
			return false
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return !JoinedCoreActive(workspaceRoot)
}

// LoadBasementRuntimeCustody verifies the owner signature, the closed file
// inventory, every digest, and the step-ca chain before returning metadata.
func LoadBasementRuntimeCustody(workspaceRoot string) (BasementRuntimeCustody, error) {
	directory, err := confinedCustodyPath(workspaceRoot, basementRuntimeCustodyRelDir)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	manifestPath := filepath.Join(directory, basementRuntimeManifestRelPath)
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // fixed path below explicit workspace
	if errors.Is(err, os.ErrNotExist) {
		return BasementRuntimeCustody{}, ErrBasementRuntimeCustodyMissing
	}
	if err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: read Basement runtime custody manifest: %w", err)
	}
	if err := requirePrivateRuntimeFile(manifestPath); err != nil {
		return BasementRuntimeCustody{}, err
	}
	var record BasementRuntimeCustody
	if err := json.Unmarshal(raw, &record); err != nil {
		return BasementRuntimeCustody{}, fmt.Errorf("localevidence: decode Basement runtime custody manifest: %w", err)
	}
	// Read the exact retired home domain so authenticated existing installations
	// can migrate. Creation still requires the current multi-label policy.
	if record.APIVersion != BasementRuntimeCustodyAPIVersion ||
		record.Kind != "BasementRuntimeCustody" ||
		record.OwnerRef == "" || record.KeyID == "" || (!validBasementRuntimeDomain(record.Domain) && record.Domain != LegacyBasementDomain) || record.EstablishedAt.IsZero() {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody is not a recognised record")
	}
	owner, err := LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return BasementRuntimeCustody{}, err
	}
	if record.OwnerRef != owner.OwnerRef || record.KeyID != owner.KeyID ||
		key.OwnerRef != record.OwnerRef || key.KeyID != record.KeyID {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody is not bound to the established owner")
	}
	signature, err := base64.RawStdEncoding.Strict().DecodeString(record.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody signature is malformed")
	}
	signingBytes, err := basementRuntimeSigningBytes(record)
	if err != nil || !ed25519.Verify(key.Public(), signingBytes, signature) {
		return BasementRuntimeCustody{}, errors.New("localevidence: Basement runtime custody signature does not verify")
	}
	if err := validateBasementRuntimeInventory(directory, record.Files, key); err != nil {
		return BasementRuntimeCustody{}, err
	}
	joined, joinedErr := LoadJoinedCore(workspaceRoot)
	if joinedErr != nil && !errors.Is(joinedErr, ErrJoinedCoreMissing) {
		return BasementRuntimeCustody{}, joinedErr
	}
	var anchor *JoinedCore
	if joinedErr == nil {
		anchor = &joined
	}
	if err := validateBasementStepCA(directory, owner, anchor); err != nil {
		return BasementRuntimeCustody{}, err
	}
	return record, nil
}

// BasementStepCARootCAPEM loads the established step-ca root certificate PEM
// from Basement runtime custody for use as a trust anchor only: TLS client
// verification and enrollment fingerprint display. The private root key never
// leaves custody. It also returns the workspace-relative certificate path for
// user-facing client enrollment guidance.
func BasementStepCARootCAPEM(workspaceRoot string) (certificate []byte, relPath string, err error) {
	raw, _, err := readBasementRuntimeFile(workspaceRoot, "step-ca/certs/root_ca.crt")
	if err != nil {
		return nil, "", err
	}
	if _, err := parseCertificatePEM(string(raw), "step-ca root"); err != nil {
		return nil, "", err
	}
	return raw, filepath.ToSlash(filepath.Join(basementRuntimeCustodyRelDir, "step-ca", "certs", "root_ca.crt")), nil
}

// readBasementRuntimeFile returns only bytes authenticated by the verified
// custody manifest. Recheck the MAC of the bytes actually returned, since a
// file could change after LoadBasementRuntimeCustody verified the inventory.
func readBasementRuntimeFile(workspaceRoot, relative string) ([]byte, BasementRuntimeCustody, error) {
	custody, err := LoadBasementRuntimeCustody(workspaceRoot)
	if err != nil {
		return nil, BasementRuntimeCustody{}, err
	}
	var signedMAC string
	for _, file := range custody.Files {
		if file.Path == relative {
			signedMAC = file.MAC
			break
		}
	}
	if signedMAC == "" {
		return nil, BasementRuntimeCustody{}, errors.New("localevidence: runtime input is absent from verified custody")
	}
	path, err := confinedCustodyPath(workspaceRoot, basementRuntimeCustodyRelDir+"/"+relative)
	if err != nil {
		return nil, BasementRuntimeCustody{}, err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // confined path from the verified closed inventory
	if err != nil {
		return nil, BasementRuntimeCustody{}, fmt.Errorf("localevidence: read verified runtime input: %w", err)
	}
	key, err := LoadOwnerKey(workspaceRoot)
	if err != nil {
		return nil, BasementRuntimeCustody{}, err
	}
	if !hmac.Equal([]byte(signedMAC), []byte(basementRuntimeFileMAC(key, relative, raw))) {
		return nil, BasementRuntimeCustody{}, errors.New("localevidence: runtime input changed after custody verification")
	}
	return raw, custody, nil
}

func buildBasementRuntimeFiles(workspaceRoot, specPath string, owner OwnerCustody, domain string, sessionTTLSeconds int, dnsOptions ...LANDNSOptions) (map[string][]byte, error) {
	rootPrivate, err := loadStepCARootKey(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("localevidence: load established step-ca root key for runtime intermediate: %w", err)
	}
	rootCertificate, err := parseCertificatePEM(owner.StepCARootCertificatePEM, "step-ca root")
	if err != nil {
		return nil, err
	}
	intermediatePrivate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("localevidence: generate step-ca runtime intermediate key: %w", err)
	}
	serial, err := certificateSerial()
	if err != nil {
		return nil, err
	}
	notAfter := time.Now().UTC().AddDate(5, 0, 0)
	if !rootCertificate.NotAfter.After(notAfter) {
		notAfter = rootCertificate.NotAfter
	}
	intermediateTemplate := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "StackKits " + owner.Trust.TrustDomainRef + " Online Intermediate"},
		NotBefore:             time.Now().UTC().Add(-5 * time.Minute),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	intermediateDER, err := x509.CreateCertificate(
		rand.Reader, intermediateTemplate, rootCertificate, intermediatePrivate.Public(), rootPrivate,
	)
	if err != nil {
		return nil, fmt.Errorf("localevidence: issue step-ca runtime intermediate certificate: %w", err)
	}
	password, err := randomRuntimeSecret(32, base64.RawStdEncoding)
	if err != nil {
		return nil, err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(intermediatePrivate)
	if err != nil {
		return nil, fmt.Errorf("localevidence: encode step-ca runtime intermediate key: %w", err)
	}
	encryptedBlock, err := pemutil.EncryptPKCS8PrivateKey(
		rand.Reader, privateDER, []byte(password), x509.PEMCipherAES256,
	)
	if err != nil {
		return nil, fmt.Errorf("localevidence: encrypt step-ca runtime intermediate key: %w", err)
	}
	signInSite, err := readWorkspaceSignInSite(workspaceRoot, specPath, domain)
	if err != nil {
		return nil, err
	}
	environments, err := basementRuntimeEnvironments(owner, IdentityRuntimeAddress{Domain: domain, SignInSite: signInSite}, sessionTTLSeconds)
	if err != nil {
		return nil, err
	}
	workloadProvisioner, err := basementOriginProvisioner(workspaceRoot)
	if err != nil {
		return nil, err
	}
	peerProvisioner, err := basementWorkloadProvisioner(workspaceRoot, basementPeerProvisionerName, "clientAuth")
	if err != nil {
		return nil, err
	}
	config, err := json.MarshalIndent(basementStepCAConfig{
		Root:     "/home/step/certs/root_ca.crt",
		Crt:      "/home/step/certs/intermediate_ca.crt",
		Key:      "/home/step/secrets/intermediate_ca_key",
		Address:  ":9000",
		DNSNames: []string{"step-ca", "localhost", "ca." + domain},
		Logger:   basementStepCALogger{Format: "text"},
		DB:       basementStepCADatabase{Type: "badgerV2", DataSource: "/home/step/db"},
		Authority: basementStepCAAuthority{
			Provisioners: []basementStepCAProvisioner{basementACMEProvisioner(), workloadProvisioner, peerProvisioner},
		},
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("localevidence: encode step-ca runtime config: %w", err)
	}
	siteAddress, err := discoverSiteAddress()
	if err != nil {
		return nil, err
	}
	lanDNSRecords, err := buildLANDNSRecords(domain, siteAddress, dnsOptions...)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		lanDNSRecordsPath:                     lanDNSRecords,
		"step-ca/certs/root_ca.crt":           []byte(owner.StepCARootCertificatePEM),
		"step-ca/certs/intermediate_ca.crt":   []byte(certificatePEM(intermediateDER)),
		"step-ca/config/ca.json":              append(config, '\n'),
		"step-ca/secrets/intermediate_ca_key": pem.EncodeToMemory(encryptedBlock),
		"step-ca/secrets/password":            []byte(password),
	}
	for path, content := range environments {
		files[path] = content
	}
	return files, nil
}

func basementRuntimeEnvironments(owner OwnerCustody, address IdentityRuntimeAddress, sessionTTLSeconds int) (map[string][]byte, error) {
	encryptionKey, err := randomRuntimeSecret(32, base64.StdEncoding)
	if err != nil {
		return nil, err
	}
	staticAPIKey, err := randomRuntimeSecret(32, base64.RawURLEncoding)
	if err != nil {
		return nil, err
	}
	appID, err := randomRuntimeHex(16)
	if err != nil {
		return nil, err
	}
	appKey, err := randomRuntimeSecret(32, base64.StdEncoding)
	if err != nil {
		return nil, err
	}
	tinyAuthBootstrapSecret, err := randomRuntimeSecret(32, base64.RawURLEncoding)
	if err != nil {
		return nil, err
	}
	names := []string{
		"DB_PASSWORD", "REDIS_PASSWORD", "PUSHER_APP_ID", "PUSHER_APP_KEY", "PUSHER_APP_SECRET",
	}
	secrets := make(map[string]string, len(names))
	for _, name := range names {
		value, secretErr := randomRuntimeHex(32)
		if secretErr != nil {
			return nil, secretErr
		}
		secrets[name] = value
	}
	encode := func(lines ...string) []byte {
		return []byte(strings.Join(lines, "\n") + "\n")
	}
	return map[string][]byte{
		"pocketid.env": encode(
			"APP_URL="+address.PocketIDOrigin(),
			"ENCRYPTION_KEY="+encryptionKey,
			"STATIC_API_KEY="+staticAPIKey,
			"TRUST_PROXY=true",
			"VERSION_CHECK_DISABLED=true",
			"ANALYTICS_DISABLED=true",
			// Forbid self-service profile/email edits so a household member
			// cannot adopt an unlinked OIDC relying-party account (such as
			// Immich) by changing their Pocket ID address to its email.
			"ALLOW_OWN_ACCOUNT_EDIT=false",
		),
		"tinyauth.env": encode(
			"TINYAUTH_APPURL="+address.TinyAuthOrigin(),
			"TINYAUTH_AUTH_ACLS_POLICY=deny",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_WHITELIST=/.*/",
			"TINYAUTH_AUTH_SESSIONEXPIRY="+fmt.Sprintf("%d", sessionTTLSeconds),
			// The router serves application routes websecure-only and redirects
			// web to websecure, so the browser session cookie must carry the
			// Secure flag; container-internal service traffic is unaffected.
			"TINYAUTH_AUTH_SECURECOOKIE=true",
			"TINYAUTH_DATABASE_PATH=/data/tinyauth.db",
			"TINYAUTH_LABELPROVIDER=none",
			"TINYAUTH_ANALYTICS_ENABLED=false",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID=stackkit-tinyauth",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET="+tinyAuthBootstrapSecret,
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_AUTHURL="+address.PocketIDOrigin()+"/authorize",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_TOKENURL=http://pocketid:1411/api/oidc/token",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_USERINFOURL=http://pocketid:1411/api/oidc/userinfo",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL="+TinyAuthPocketIDCallbackURL(address),
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_SCOPES=openid email profile groups",
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_NAME=Pocket ID",
			// Provider TLS is verified: server-side provider endpoints are
			// container-local http (no TLS to skip), and the step-ca root is
			// mounted into TinyAuth with SSL_CERT_FILE for any TLS endpoint.
			"TINYAUTH_OAUTH_PROVIDERS_POCKETID_INSECURE=false",
			"TINYAUTH_OAUTH_AUTOREDIRECT=pocketid",
		),
		"coolify.env": encode(
			"APP_ID="+appID,
			"APP_NAME=Coolify",
			"APP_KEY=base64:"+appKey,
			"APP_ENV=production",
			"DB_USERNAME=coolify",
			"DB_PASSWORD="+secrets["DB_PASSWORD"],
			"DB_DATABASE=coolify",
			"DB_HOST=coolify-postgres",
			"POSTGRES_USER=coolify",
			"POSTGRES_PASSWORD="+secrets["DB_PASSWORD"],
			"POSTGRES_DB=coolify",
			"REDIS_PASSWORD="+secrets["REDIS_PASSWORD"],
			"REDIS_HOST=coolify-redis",
			"PUSHER_APP_ID="+secrets["PUSHER_APP_ID"],
			"PUSHER_APP_KEY="+secrets["PUSHER_APP_KEY"],
			"PUSHER_APP_SECRET="+secrets["PUSHER_APP_SECRET"],
			"PUSHER_HOST=coolify-realtime",
			"SOKETI_DEFAULT_APP_ID="+secrets["PUSHER_APP_ID"],
			"SOKETI_DEFAULT_APP_KEY="+secrets["PUSHER_APP_KEY"],
			"SOKETI_DEFAULT_APP_SECRET="+secrets["PUSHER_APP_SECRET"],
			"SOKETI_HOST=0.0.0.0",
			"REGISTRY_URL=ghcr.io",
			"AUTOUPDATE=false",
			"CDN_URL=http://hub/.stackkit/offline/coolify/cdn",
			"VERSIONS_URL=http://hub/.stackkit/offline/coolify/versions.json",
			"UPGRADE_SCRIPT_URL=http://hub/.stackkit/offline/coolify/upgrade.sh",
			"RELEASES_URL=http://hub/.stackkit/offline/coolify/releases.json",
		),
	}, nil
}

// IdentityRuntimeAddress is the public address of the local PocketID and
// TinyAuth pair. A subdomain prefix flattens each core service host to
// <prefix>-<service>.<domain>, exactly as the core Compose routes serve it,
// so identity URLs must follow the prefix instead of the bare domain.
type IdentityRuntimeAddress struct {
	Domain          string
	SubdomainPrefix string
	// SignInSite is the compiled identity.signIn.host of a Basement homelab
	// (platform-ko3uj5 slice 4): the key-bound h<hash>.kombifyid.com site or
	// the expert-override id.<domain>. When set, Pocket ID serves there.
	SignInSite string
}

var identityRuntimePrefixPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// ServiceHost returns the public host of one core service.
func (a IdentityRuntimeAddress) ServiceHost(service string) string {
	if a.SubdomainPrefix == "" {
		return service + "." + a.Domain
	}
	return a.SubdomainPrefix + "-" + service + "." + a.Domain
}

// SignInHost returns the homelab's Pocket ID sign-in host via ResolveIdentityOrigin,
// honoring the flat subdomain prefix layout.
func (a IdentityRuntimeAddress) SignInHost() string {
	if site := strings.TrimSpace(a.SignInSite); site != "" {
		return site
	}
	if a.SubdomainPrefix != "" {
		return a.ServiceHost("id")
	}
	host, _ := resolvedplan.ResolveIdentityOrigin(a.Domain, "")
	return host
}

// OwnSignInHost is the sign-in host when it differs from the identity host
// the domain and prefix alone name, and "" otherwise.
func (a IdentityRuntimeAddress) OwnSignInHost() string {
	host := a.SignInHost()
	if host == (IdentityRuntimeAddress{Domain: a.Domain, SubdomainPrefix: a.SubdomainPrefix}).SignInHost() {
		return ""
	}
	return host
}

// PocketIDOrigin is PocketID's public URL and therefore its OIDC issuer and
// passkey relying-party origin.
func (a IdentityRuntimeAddress) PocketIDOrigin() string {
	return "https://" + a.SignInHost()
}

// TinyAuthOrigin is TinyAuth's public URL.
func (a IdentityRuntimeAddress) TinyAuthOrigin() string {
	return "https://" + a.ServiceHost("auth")
}

// ValidateSessionCookieScope runs before fixing a new identity origin. Me's
// shared parent cannot isolate a session shared by this installation's hosts;
// the edge correctly removes that cross-tenant cookie Domain. An allocated
// install zone or an own domain provides the required private parent scope.
// Loading established custody remains possible for diagnosis and removal.
func (a IdentityRuntimeAddress) ValidateSessionCookieScope() error {
	if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(a.Domain), "."), foundation.ManagedAddressParentDomain) {
		return actionableerror.WithDiagnostic("identity_cookie_scope_requires_install_zone",
			errors.New("identity session requires an installation-owned cookie scope"))
	}
	return nil
}

func (a IdentityRuntimeAddress) valid() bool {
	if !validBasementRuntimeDomain(a.Domain) {
		return false
	}
	if a.SubdomainPrefix == "" {
		return true
	}
	return identityRuntimePrefixPattern.MatchString(a.SubdomainPrefix) &&
		validBasementRuntimeDomain(a.ServiceHost("id")) && validBasementRuntimeDomain(a.ServiceHost("auth"))
}

// LocalIdentityRuntimeAddress returns the address of the one owner-signed
// runtime custody that carries this workspace's PocketID and TinyAuth inputs.
// Basement and Cloud install the same identity pair, each from its own custody.
// The setup file has no say here: identity.signInOrigin may only repeat the
// host this address gives, and Pocket ID serves what its custody names.
func LocalIdentityRuntimeAddress(workspaceRoot string) (IdentityRuntimeAddress, error) {
	address, _, err := localIdentityRuntime(workspaceRoot)
	return address, err
}

func localIdentityRuntime(workspaceRoot string) (address IdentityRuntimeAddress, custodyRelDir string, err error) {
	basement, basementErr := LoadBasementRuntimeCustody(workspaceRoot)
	cloud, cloudErr := LoadCloudRuntimeCustody(workspaceRoot)
	if basementErr != nil && !errors.Is(basementErr, ErrBasementRuntimeCustodyMissing) {
		return IdentityRuntimeAddress{}, "", basementErr
	}
	if cloudErr != nil && !errors.Is(cloudErr, ErrCloudRuntimeCustodyMissing) {
		return IdentityRuntimeAddress{}, "", cloudErr
	}
	switch {
	case basementErr == nil && cloudErr == nil:
		return IdentityRuntimeAddress{}, "", errors.New("localevidence: workspace holds both Basement and Cloud runtime custody")
	case basementErr == nil:
		signInSite, err := servedBasementSignInSite(workspaceRoot, basement.Domain)
		if err != nil {
			return IdentityRuntimeAddress{}, "", err
		}
		return IdentityRuntimeAddress{Domain: basement.Domain, SignInSite: signInSite}, basementRuntimeCustodyRelDir, nil
	case cloudErr == nil:
		return cloud.IdentityAddress(), cloudRuntimeCustodyRelDir, nil
	default:
		return IdentityRuntimeAddress{}, "", basementErr
	}
}

// readWorkspaceSignInSite compiles the sign-in host a new custody is made for
// from the workspace StackSpec (identity.signInOwnerKey or
// signInDomainOverride), the same derivation the plan compiler runs. "" for a
// spec without either. When specPath is explicit it must exist and parse
// cleanly; otherwise stack-spec.yaml, kombination.yaml, then stack-spec.v2.json
// are inspected, failing closed on any unreadable, corrupt, or uncompilable
// spec. An established custody names its address itself; see
// servedBasementSignInSite.
func readWorkspaceSignInSite(workspaceRoot, specPath, domain string) (string, error) {
	if specPath != "" {
		target := specPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(workspaceRoot, target)
		}
		return readSignInSiteFromSpecFile(filepath.Clean(target), domain)
	}
	for _, name := range workspaceSignInSpecCandidates {
		candidate := filepath.Join(workspaceRoot, name)
		_, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("localevidence: inspect %s for sign-in site: %w", name, err)
		}
		return readSignInSiteFromSpecFile(candidate, domain)
	}
	return "", nil
}

func readSignInSiteFromSpecFile(path, domain string) (string, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("localevidence: inspect StackSpec for sign-in site: %w", err)
	}
	if !linfo.Mode().IsRegular() {
		return "", fmt.Errorf("localevidence: StackSpec for sign-in site must be a regular file")
	}
	file, err := os.Open(path) //nolint:gosec // bounded regular-file read of explicit or fixed workspace StackSpec
	if err != nil {
		return "", fmt.Errorf("localevidence: open StackSpec for sign-in site: %w", err)
	}
	defer func() { _ = file.Close() }()
	finfo, err := file.Stat()
	if err != nil || !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		return "", fmt.Errorf("localevidence: StackSpec for sign-in site changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxWorkspaceSignInSpecBytes+1))
	if err != nil {
		return "", fmt.Errorf("localevidence: read StackSpec for sign-in site: %w", err)
	}
	if len(raw) == 0 || len(raw) > maxWorkspaceSignInSpecBytes {
		return "", fmt.Errorf("localevidence: StackSpec for sign-in site must be within %d bytes", maxWorkspaceSignInSpecBytes)
	}
	var spec struct {
		Identity map[string]any `yaml:"identity" json:"identity"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		return "", fmt.Errorf("localevidence: decode StackSpec for sign-in site: %w", err)
	}
	if spec.Identity == nil {
		return "", nil
	}
	signIn, err := resolvedplan.CompileSignInSite(domain, spec.Identity)
	if err != nil {
		return "", fmt.Errorf("localevidence: compile sign-in site from StackSpec: %w", err)
	}
	if signIn == nil {
		return "", nil
	}
	host, _ := signIn["host"].(string)
	if strings.TrimSpace(host) == "" {
		return "", errors.New("localevidence: compiled sign-in site has no host")
	}
	return host, nil
}

// servedBasementSignInSite returns the sign-in host Pocket ID serves, from the
// owner-signed custody it was started with, and "" for id.<domain>. The
// passkeys are bound to that host, so no setup that arrives later moves it,
// neither one without the sign-in key nor one with another homelab's key.
func servedBasementSignInSite(workspaceRoot, domain string) (string, error) {
	raw, _, err := readBasementRuntimeFile(workspaceRoot, "pocketid.env")
	if err != nil {
		return "", err
	}
	return pocketIDSignInSite(raw, domain)
}

// pocketIDSignInSite reads that host from the Pocket ID input for domain.
func pocketIDSignInSite(raw []byte, domain string) (string, error) {
	for _, line := range strings.Split(string(raw), "\n") {
		origin, found := strings.CutPrefix(line, "APP_URL=https://")
		if !found {
			continue
		}
		if origin == (IdentityRuntimeAddress{Domain: domain}).SignInHost() {
			return "", nil
		}
		return origin, nil
	}
	return "", errors.New("localevidence: Basement runtime custody names no Pocket ID address")
}

// ReadBasementRuntimePocketIDAdminKey returns the declarative PocketID
// bootstrap key only after the complete owner-signed runtime custody (Basement
// or Cloud) has been verified. The key is never included in a public record or
// diagnostic.
func ReadBasementRuntimePocketIDAdminKey(workspaceRoot string) (string, error) {
	_, custodyRelDir, err := localIdentityRuntime(workspaceRoot)
	if err != nil {
		return "", err
	}
	directory, err := confinedCustodyPath(workspaceRoot, custodyRelDir)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(directory, "pocketid.env")) //nolint:gosec // fixed verified custody path
	if err != nil {
		return "", errors.New("localevidence: read verified PocketID runtime input")
	}
	values := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		name, value, found := strings.Cut(line, "=")
		if !found || name == "" {
			return "", errors.New("localevidence: verified PocketID runtime input is malformed")
		}
		if _, duplicate := values[name]; duplicate {
			return "", errors.New("localevidence: verified PocketID runtime input contains a duplicate key")
		}
		values[name] = value
	}
	key := values["STATIC_API_KEY"]
	if len(key) < 32 {
		return "", errors.New("localevidence: verified PocketID admin key is malformed")
	}
	return key, nil
}

func randomRuntimeSecret(size int, encoding *base64.Encoding) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("localevidence: generate Basement runtime secret: %w", err)
	}
	return encoding.EncodeToString(raw), nil
}

func randomRuntimeHex(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("localevidence: generate Basement runtime secret: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func basementRuntimeSigningBytes(record BasementRuntimeCustody) ([]byte, error) {
	record.Signature = ""
	return json.Marshal(record)
}

func validateBasementRuntimeInventory(directory string, files []BasementRuntimeCustodyFile, key OwnerKey) error {
	if len(files) != len(basementRuntimeFilePaths) {
		return errors.New("localevidence: Basement runtime custody file inventory is not complete")
	}
	expected := append([]string(nil), basementRuntimeFilePaths...)
	sort.Strings(expected)
	actual := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, file := range files {
		if _, duplicate := seen[file.Path]; duplicate {
			return errors.New("localevidence: Basement runtime custody file inventory contains a duplicate")
		}
		seen[file.Path] = struct{}{}
		actual = append(actual, file.Path)
	}
	sort.Strings(actual)
	if !equalStrings(actual, expected) {
		return errors.New("localevidence: Basement runtime custody file inventory is not the closed expected set")
	}
	for _, file := range files {
		path := filepath.Join(directory, filepath.FromSlash(file.Path))
		relative, err := filepath.Rel(directory, path)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return errors.New("localevidence: Basement runtime custody file path escapes its bundle")
		}
		if err := requirePrivateRuntimeFile(path); err != nil {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // closed signed inventory below explicit workspace
		if err != nil {
			return fmt.Errorf("localevidence: read Basement runtime custody file %q: %w", file.Path, err)
		}
		want := basementRuntimeFileMAC(key, file.Path, raw)
		if !hmac.Equal([]byte(file.MAC), []byte(want)) {
			return fmt.Errorf("localevidence: Basement runtime custody file %q MAC does not match its signed manifest", file.Path)
		}
	}
	return validateBasementRuntimeDiskTree(directory)
}

func basementRuntimeFileMAC(key OwnerKey, path string, content []byte) string {
	authenticator := hmac.New(sha256.New, key.private.Seed())
	_, _ = authenticator.Write([]byte("stackkit.basement-runtime-file/v1\x00"))
	_, _ = authenticator.Write([]byte(path))
	_, _ = authenticator.Write([]byte{0})
	_, _ = authenticator.Write(content)
	return "hmac-sha256:" + hex.EncodeToString(authenticator.Sum(nil))
}

func validateBasementRuntimeDiskTree(directory string) error {
	allowedFiles := map[string]struct{}{basementRuntimeManifestRelPath: {}}
	for _, relative := range basementRuntimeFilePaths {
		allowedFiles[relative] = struct{}{}
	}
	allowedDirectories := map[string]struct{}{
		".": {}, "lan-dns": {}, "step-ca": {}, "step-ca/certs": {},
		"step-ca/config": {}, "step-ca/secrets": {}, "step-ca/db": {},
	}
	return filepath.WalkDir(directory, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("localevidence: inspect Basement runtime custody tree: %w", walkErr)
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return fmt.Errorf("localevidence: resolve Basement runtime custody tree entry: %w", err)
		}
		relative = filepath.ToSlash(relative)
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("localevidence: Basement runtime custody contains a symbolic link")
		}
		if entry.IsDir() {
			if relative == "step-ca/db" {
				return filepath.SkipDir
			}
			if _, ok := allowedDirectories[relative]; !ok {
				return fmt.Errorf("localevidence: Basement runtime custody contains unexpected directory %q", relative)
			}
			return nil
		}
		if _, ok := allowedFiles[relative]; !ok {
			return fmt.Errorf("localevidence: Basement runtime custody contains unexpected file %q", relative)
		}
		return nil
	})
}

// validateBasementStepCA checks the runtime step-ca chain: under this
// server's own root, or, on a joined server, under the Authority root and the
// exact intermediate its Owner-signed joined-core anchor names.
func validateBasementStepCA(directory string, owner OwnerCustody, joined *JoinedCore) error {
	rootPath := filepath.Join(directory, "step-ca", "certs", "root_ca.crt")
	intermediatePath := filepath.Join(directory, "step-ca", "certs", "intermediate_ca.crt")
	rootRaw, err := os.ReadFile(rootPath) //nolint:gosec // closed signed inventory
	if err != nil {
		return err
	}
	underAuthority := joined != nil && bytes.Equal(rootRaw, []byte(joined.AuthorityRootPEM))
	if !bytes.Equal(rootRaw, []byte(owner.StepCARootCertificatePEM)) && !underAuthority {
		return errors.New("localevidence: Basement runtime step-ca root differs from owner custody")
	}
	rootCertificate, err := parseCertificatePEM(string(rootRaw), "runtime step-ca root")
	if err != nil {
		return err
	}
	intermediateRaw, err := os.ReadFile(intermediatePath) //nolint:gosec // closed signed inventory
	if err != nil {
		return err
	}
	intermediateCertificate, err := parseCertificatePEM(string(intermediateRaw), "runtime step-ca intermediate")
	if err != nil {
		return err
	}
	if err := intermediateCertificate.CheckSignatureFrom(rootCertificate); err != nil {
		return fmt.Errorf("localevidence: verify Basement runtime step-ca intermediate: %w", err)
	}
	if underAuthority && !bytes.Equal(intermediateRaw, []byte(joined.IntermediatePEM)) {
		return errors.New("localevidence: Basement runtime step-ca intermediate differs from the joined-core anchor")
	}
	if stepCAKeyFitTrusted.Load() {
		return nil
	}
	password, err := os.ReadFile(filepath.Join(directory, "step-ca", "secrets", "password")) //nolint:gosec // closed signed inventory
	if err != nil {
		return err
	}
	encrypted, err := os.ReadFile(filepath.Join(directory, "step-ca", "secrets", "intermediate_ca_key")) //nolint:gosec // closed signed inventory
	if err != nil {
		return err
	}
	fit := digestStepCAKeyFit(encrypted, password, intermediateRaw)
	if stepCAKeyFit.known(fit) {
		return nil
	}
	parsed, err := pemutil.Parse(encrypted, pemutil.WithPassword(password))
	if err != nil {
		return errors.New("localevidence: Basement runtime step-ca intermediate key cannot be decrypted")
	}
	private, privateOK := parsed.(crypto.Signer)
	if !privateOK {
		return errors.New("localevidence: Basement runtime step-ca intermediate key is not a signer")
	}
	public, publicErr := x509.MarshalPKIXPublicKey(intermediateCertificate.PublicKey)
	privatePublic, privateErr := x509.MarshalPKIXPublicKey(private.Public())
	if publicErr != nil || privateErr != nil || !bytes.Equal(privatePublic, public) {
		return errors.New("localevidence: Basement runtime step-ca intermediate key does not match its certificate")
	}
	stepCAKeyFit.remember(fit)
	return nil
}

// stepCAKeyFit holds the last encrypted key, password and certificate that this
// process found to fit together. Decrypting the key stretches its password on
// purpose, about a tenth of a second and several times that on a small server,
// and the identity signer checks the custody six times every half minute. The
// caller still reads all files and verifies their MACs and the manifest each
// time; only the same bytes are not decrypted again.
var stepCAKeyFit rememberedFit

// stepCAKeyFitTrusted is set by TrustSignedStepCAKeyFit alone.
var stepCAKeyFitTrusted atomic.Bool

// TrustSignedStepCAKeyFit lets this process take the owner's signature for it
// that the step-ca intermediate key fits its certificate, instead of decrypting
// the key once more. Everything else about the custody stays verified: the
// manifest signature, every file's MAC, so also those of the key and its
// password, and the certificate chain. It is for a command that ends after one
// question and never uses that key; no other process may call it.
func TrustSignedStepCAKeyFit() { stepCAKeyFitTrusted.Store(true) }

type rememberedFit struct {
	mu   sync.Mutex
	last [sha256.Size]byte
	set  bool
}

func (f *rememberedFit) known(digest [sha256.Size]byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.set && f.last == digest
}

func (f *rememberedFit) remember(digest [sha256.Size]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last, f.set = digest, true
}

func digestStepCAKeyFit(parts ...[]byte) [sha256.Size]byte {
	hash := sha256.New()
	for _, part := range parts {
		sum := sha256.Sum256(part)
		_, _ = hash.Write(sum[:])
	}
	return [sha256.Size]byte(hash.Sum(nil))
}

func writePrivateRuntimeFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, content, ownerKeyFileMode); err != nil {
		return err
	}
	if err := os.Chmod(path, ownerKeyFileMode); err != nil {
		return err
	}
	return restrictFileToCurrentUser(path)
}

func requirePrivateRuntimeFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("localevidence: inspect Basement runtime custody file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("localevidence: Basement runtime custody contains a non-regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != ownerKeyFileMode {
		return errors.New("localevidence: Basement runtime custody file permissions are not owner-only")
	}
	return nil
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

type basementStepCAConfig struct {
	Root      string                  `json:"root"`
	Crt       string                  `json:"crt"`
	Key       string                  `json:"key"`
	Address   string                  `json:"address"`
	DNSNames  []string                `json:"dnsNames"`
	Logger    basementStepCALogger    `json:"logger"`
	DB        basementStepCADatabase  `json:"db"`
	Authority basementStepCAAuthority `json:"authority"`
}

type basementStepCALogger struct {
	Format string `json:"format"`
}

type basementStepCADatabase struct {
	Type       string `json:"type"`
	DataSource string `json:"dataSource"`
}

type basementStepCAAuthority struct {
	Provisioners []basementStepCAProvisioner `json:"provisioners"`
}

type basementStepCAProvisioner struct {
	Type    string            `json:"type"`
	Name    string            `json:"name"`
	Key     map[string]string `json:"key,omitempty"`
	Claims  map[string]any    `json:"claims,omitempty"`
	Options map[string]any    `json:"options,omitempty"`
}

// The node-local ACME owner and governed ingress agree on one-day leaves.
func basementACMEProvisioner() basementStepCAProvisioner {
	return basementStepCAProvisioner{Type: "ACME", Name: "acme", Claims: map[string]any{"minTLSCertDuration": "5m", "maxTLSCertDuration": "24h", "defaultTLSCertDuration": "24h"}}
}
