// Package mereach is the homelab side of kombify Me's reach API (Gateway
// services/me/docs/API.md "Homelab reach: tunnel mode and DNS-01"): the
// homelab's own Me registration enables tunnel mode for its base, receives the
// connector token sealed to its local custody, and publishes DNS-01 values and
// the LAN name's private address for the LAN-name certificate (homelab
// identity target §5, §8, §14 decisions 3 and 4). It holds the Me registration key in Owner custody and never prints,
// logs or returns it.
package mereach

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/hostcustody"
)

var (
	// Zone is the shared managed parent domain of every homelab base, loaded
	// from foundation/architecture_v2.cue (#ManagedAddressParentDomainV1) via
	// foundation/managed_domains.go.
	Zone = foundation.ManagedAddressParentDomain
	// SignInParentDomain is the dedicated managed sign-in parent domain, loaded
	// from foundation/architecture_v2.cue (#ManagedSignInParentDomainV1) via
	// foundation/managed_domains.go.
	SignInParentDomain = foundation.ManagedSignInParentDomain
	// DefaultAPI is Me's pinned public API root, loaded from
	// foundation/architecture_v2.cue (#KombifyMeAPIBaseV1) independently of Zone.
	DefaultAPI = foundation.KombifyMeAPIBase
)

const (
	// RemoteListenerIngress is the only ingress tunnel mode may carry: the
	// Access Gate's remote entrypoint on the connector network.
	RemoteListenerIngress = "http://stackkit-remote-listener.internal:8000"

	registrationAPIVersion = "stackkit.kombify-me-registration/v1"
	custodyDirName         = "kombify-me"
	registrationName       = "registration.json"
	enrollmentKeyName      = "enrollment-ed25519.key"
	// accountEnrollmentKeyName holds the key of an enrollment that a signed-in
	// person confirms. It is a file of its own, so that the way by mail neither
	// replaces nor deletes the only key that can release such an enrollment.
	accountEnrollmentKeyName = "account-enrollment-ed25519.key"
	maxResponseBytes         = 256 << 10

	// StatusActive identifies a verified Me registration with an allocated base.
	StatusActive = "active"
	// StatusPendingVerification identifies a Me registration whose verification
	// email has not been clicked yet.
	StatusPendingVerification = "pending_verification"
)

var (
	baseLabel         = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	apiKey            = regexp.MustCompile(`^kbi_[A-Za-z0-9_-]{16,128}$`)
	deviceFingerprint = regexp.MustCompile(`^[a-f0-9]{12}$`)
	publicKeyB64URL   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	signatureB64URL   = regexp.MustCompile(`^[A-Za-z0-9_-]{86}$`)
	challengeNonceHex = regexp.MustCompile(`^[a-f0-9]{64}$`)
	// ErrNoRegistration reports a homelab without a Me registration in custody.
	ErrNoRegistration = errors.New("mereach: no Me registration in custody; run 'stackkit reach registration enroll' or 'stackkit reach registration set'")
	// ErrRegistrationPending reports a saved Me registration awaiting email verification.
	ErrRegistrationPending = errors.New("mereach: Me registration is awaiting email verification")
)

// BaseOf returns the Me base of a homelab domain <base>.kombify.me.
func BaseOf(domain string) (string, bool) {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	base, ok := strings.CutSuffix(domain, "."+Zone)
	if !ok || !baseLabel.MatchString(base) {
		return "", false
	}
	return base, true
}

// Registration is the homelab's own Me registration: its base, its Ed25519
// proof-of-possession enrollment metadata, and the registration key Me
// answered once. Pre-migration legacy registrations (without EnrollmentID /
// PublicKey) continue to load unchanged. While awaiting email verification,
// Base may be empty and Status is StatusPendingVerification; LoadRegistration
// refuses pending entries fail-closed until verified and allocated.
type Registration struct {
	APIVersion        string `json:"apiVersion"`
	Base              string `json:"base,omitempty"`
	API               string `json:"api"`
	APIKey            string `json:"apiKey"`
	UserID            string `json:"userId,omitempty"`
	EnrollmentID      string `json:"enrollmentId,omitempty"`
	PublicKey         string `json:"publicKey,omitempty"`
	KeyLabel          string `json:"keyLabel,omitempty"`
	DeviceFingerprint string `json:"deviceFingerprint,omitempty"`
	Email             string `json:"email,omitempty"`
	HomelabName       string `json:"homelabName,omitempty"`
	Status            string `json:"status,omitempty"`
}

func custodyDir(workspace string) string {
	return filepath.Join(workspace, ".stackkit", "custody", custodyDirName)
}

func enrollmentKeyPath(workspace string) string {
	return filepath.Join(custodyDir(workspace), enrollmentKeyName)
}

func accountEnrollmentKeyPath(workspace string) string {
	return filepath.Join(custodyDir(workspace), accountEnrollmentKeyName)
}

func saveEnrollmentPrivateKey(workspace string, privateKey ed25519.PrivateKey) error {
	return savePrivateKeyFile(enrollmentKeyPath(workspace), privateKey)
}

func savePrivateKeyFile(path string, privateKey ed25519.PrivateKey) error {
	if len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("mereach: invalid Ed25519 enrollment private key")
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return fmt.Errorf("mereach: marshal Ed25519 enrollment key: %w", err)
	}
	block := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: pkcs8,
	})
	return writePrivate(path, block)
}

func loadEnrollmentPrivateKey(workspace string) (ed25519.PrivateKey, error) {
	return loadPrivateKeyFile(enrollmentKeyPath(workspace))
}

func loadPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- a fixed name in this homelab's own custody.
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("mereach: enrollment key in custody is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("mereach: parse enrollment key in custody: %w", err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("mereach: enrollment key in custody is not Ed25519")
	}
	return key, nil
}

func removeEnrollmentPrivateKey(workspace string) error {
	return removePrivateKeyFile(enrollmentKeyPath(workspace))
}

func removePrivateKeyFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SaveRegistration stores a verified, base-bound registration 0600 in Owner custody.
func SaveRegistration(workspace string, registration Registration) error {
	if !baseLabel.MatchString(registration.Base) || !apiKey.MatchString(registration.APIKey) {
		return errors.New("mereach: the registration needs a base label and a kbi_ registration key")
	}
	if err := validAPI(registration.API); err != nil {
		return err
	}
	registration.APIVersion = registrationAPIVersion
	if registration.Status == "" {
		registration.Status = StatusActive
	}
	if registration.Status != StatusActive {
		return errors.New("mereach: SaveRegistration requires an active registration")
	}
	raw, err := json.Marshal(registration)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(custodyDir(workspace), registrationName), raw)
}

// SavePendingRegistration stores a pending verification registration 0600 in
// Owner custody so resume continues with the one-time API key and Ed25519
// custody key after the person clicks the emailed verification link.
func SavePendingRegistration(workspace string, registration Registration) error {
	if !apiKey.MatchString(registration.APIKey) {
		return errors.New("mereach: a pending registration needs a kbi_ key")
	}
	if !publicKeyB64URL.MatchString(registration.PublicKey) && !deviceFingerprint.MatchString(registration.DeviceFingerprint) {
		return errors.New("mereach: a pending registration needs an Ed25519 public key (or legacy device fingerprint)")
	}
	if strings.TrimSpace(registration.Email) == "" {
		return errors.New("mereach: a pending registration needs the owner email address")
	}
	if err := validAPI(registration.API); err != nil {
		return err
	}
	if registration.Base != "" && !baseLabel.MatchString(registration.Base) {
		return errors.New("mereach: invalid base label on pending registration")
	}
	registration.APIVersion = registrationAPIVersion
	registration.Status = StatusPendingVerification
	raw, err := json.Marshal(registration)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(custodyDir(workspace), registrationName), raw)
}

// LoadStoredRegistration reads either a pending or an active registration from
// Owner custody without assuming verification is complete.
func LoadStoredRegistration(workspace string) (Registration, error) {
	raw, err := os.ReadFile(filepath.Join(custodyDir(workspace), registrationName))
	if errors.Is(err, os.ErrNotExist) {
		return Registration{}, ErrNoRegistration
	}
	if err != nil {
		return Registration{}, err
	}
	var registration Registration
	if json.Unmarshal(raw, &registration) != nil || registration.APIVersion != registrationAPIVersion ||
		!apiKey.MatchString(registration.APIKey) || validAPI(registration.API) != nil {
		return Registration{}, errors.New("mereach: the Me registration in custody is invalid")
	}
	switch registration.Status {
	case "", StatusActive:
		if !baseLabel.MatchString(registration.Base) {
			return Registration{}, errors.New("mereach: the Me registration in custody is invalid")
		}
		registration.Status = StatusActive
	case StatusPendingVerification:
		if registration.Base != "" && !baseLabel.MatchString(registration.Base) {
			return Registration{}, errors.New("mereach: the pending Me registration in custody is invalid")
		}
		if registration.PublicKey != "" && !publicKeyB64URL.MatchString(registration.PublicKey) {
			return Registration{}, errors.New("mereach: the pending Me registration public key is invalid")
		}
		if registration.DeviceFingerprint != "" && !deviceFingerprint.MatchString(registration.DeviceFingerprint) {
			return Registration{}, errors.New("mereach: the pending Me registration fingerprint is invalid")
		}
	default:
		return Registration{}, errors.New("mereach: the Me registration in custody has an unknown status")
	}
	return registration, nil
}

// LoadRegistration reads an active, base-bound registration from Owner custody.
// Pending registrations fail closed with ErrRegistrationPending.
func LoadRegistration(workspace string) (Registration, error) {
	registration, err := LoadStoredRegistration(workspace)
	if err != nil {
		return Registration{}, err
	}
	if registration.Status != StatusActive || !baseLabel.MatchString(registration.Base) {
		return Registration{}, ErrRegistrationPending
	}
	return registration, nil
}

// RemoveRegistration deletes the registration and its Ed25519 enrollment
// custody key together from Owner custody.
func RemoveRegistration(workspace string) error {
	regErr := os.Remove(filepath.Join(custodyDir(workspace), registrationName))
	if errors.Is(regErr, os.ErrNotExist) {
		regErr = nil
	}
	keyErr := removeEnrollmentPrivateKey(workspace)
	if regErr != nil {
		return regErr
	}
	return keyErr
}

// validAPI pins Me calls to DefaultAPI (from foundation/architecture_v2.cue)
// or a loopback address for local development Workers and tests. Arbitrary
// remote hosts are rejected fail-closed so enrollment and keys cannot be
// diverted.
func validAPI(raw string) error {
	normalized := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return errors.New("mereach: the Me API must be an absolute URL without query, fragment or credentials")
	}
	if strings.EqualFold(normalized, strings.TrimRight(DefaultAPI, "/")) {
		return nil
	}
	if address, err := netip.ParseAddr(parsed.Hostname()); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && address.IsLoopback() {
		return nil
	}
	return fmt.Errorf("mereach: the Me API must be %s (loopback only for local development Workers)", DefaultAPI)
}

// Client calls Me with the homelab's own registration key.
type Client struct {
	Registration Registration
	HTTP         *http.Client
}

// UserGuidance is the structured user guidance object carried by Gateway
// protected-route denial envelopes (protected-route-denial.ts).
type UserGuidance struct {
	Title     string   `json:"title,omitempty"`
	Body      string   `json:"body,omitempty"`
	NextSteps []string `json:"next_steps,omitempty"`
}

// APIError is Me's or Gateway's error answer.
type APIError struct {
	Status       int
	Code         string        `json:"error_code"`
	Reason       string        `json:"reason,omitempty"`
	ReasonCode   string        `json:"reason_code,omitempty"`
	Message      string        `json:"error"`
	Detail       string        `json:"detail,omitempty"`
	UserGuidance *UserGuidance `json:"user_guidance,omitempty"`
	Retryable    bool          `json:"retryable"`
	DecodeErr    error         `json:"-"`
}

func parseAPIError(status int, raw []byte) *APIError {
	apiErr := &APIError{Status: status}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		apiErr.Message = http.StatusText(status)
		return apiErr
	}
	if err := json.Unmarshal(trimmed, apiErr); err != nil {
		apiErr.DecodeErr = err
		apiErr.Message = fmt.Sprintf("unreadable error response (%s)", http.StatusText(status))
		return apiErr
	}
	if strings.TrimSpace(apiErr.Code) == "" && strings.TrimSpace(apiErr.ReasonCode) != "" {
		apiErr.Code = strings.TrimSpace(apiErr.ReasonCode)
	}
	return apiErr
}

// IsPlanEntitlementRefusal reports Gateway's me_ingress_plan_required denial.
func (e *APIError) IsPlanEntitlementRefusal() bool {
	if e == nil {
		return false
	}
	for _, field := range []string{e.Code, e.ReasonCode, e.Reason} {
		if strings.EqualFold(strings.TrimSpace(field), "me_ingress_plan_required") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(e.Message), "me_ingress_plan_required") ||
		strings.Contains(strings.ToLower(e.Detail), "me_ingress_plan_required")
}

// PlanEntitlementGuidance returns Gateway's own user_guidance (title, body,
// next_steps) without inventing alternate policy wording.
func (e *APIError) PlanEntitlementGuidance() string {
	if e == nil {
		return ""
	}
	if e.UserGuidance != nil {
		var parts []string
		if title := strings.TrimSpace(e.UserGuidance.Title); title != "" {
			parts = append(parts, title)
		}
		if body := strings.TrimSpace(e.UserGuidance.Body); body != "" {
			parts = append(parts, body)
		}
		for _, step := range e.UserGuidance.NextSteps {
			if trimmed := strings.TrimSpace(step); trimmed != "" {
				parts = append(parts, "- "+trimmed)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	for _, part := range []string{strings.TrimSpace(e.Detail), strings.TrimSpace(e.Message)} {
		if part != "" {
			return part
		}
	}
	return e.Error()
}

// IsQuotaExceeded reports Me's 429 quota/cap refusal (distinct from rate limits).
func (e *APIError) IsQuotaExceeded() bool {
	if e == nil || e.Status != http.StatusTooManyRequests {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(e.Code), "quota_exceeded") || strings.EqualFold(strings.TrimSpace(e.ReasonCode), "quota_exceeded") {
		return true
	}
	msg := strings.ToLower(e.Message)
	return strings.Contains(msg, "limit reached") || strings.Contains(msg, "quota")
}

func (e *APIError) Error() string {
	code := strings.TrimSpace(e.Code)
	msg := strings.TrimSpace(e.Message)
	if e.DecodeErr != nil {
		return fmt.Sprintf("kombify Me answered %d: %s", e.Status, msg)
	}
	if code == "" {
		return fmt.Sprintf("kombify Me answered %d: %s", e.Status, msg)
	}
	return fmt.Sprintf("kombify Me answered %d %s: %s", e.Status, code, msg)
}

// DNSRecord is one record of the tunnel view.
type DNSRecord struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Content string `json:"content,omitempty"`
	Proxied bool   `json:"proxied,omitempty"`
	State   string `json:"state,omitempty"`
}

// TunnelView is Me's Cloudflare read-back of a base's tunnel mode. It never
// carries a token.
type TunnelView struct {
	Base           string      `json:"base"`
	Enabled        bool        `json:"enabled"`
	TunnelID       string      `json:"tunnel_id"`
	TunnelName     string      `json:"tunnel_name"`
	TunnelStatus   string      `json:"tunnel_status"`
	Hostnames      []string    `json:"hostnames"`
	IngressService string      `json:"ingress_service"`
	IngressCurrent bool        `json:"ingress_current"`
	DNSRecords     []DNSRecord `json:"dns_records"`
	Custody        string      `json:"custody,omitempty"`
	Tunnel         string      `json:"tunnel,omitempty"`
}

type sealedDelivery struct {
	Format    string `json:"format"`
	Custody   string `json:"custody"`
	KID       string `json:"kid"`
	JWE       string `json:"jwe"`
	ExpiresAt int64  `json:"expires_at"`
}

func (c Client) do(ctx context.Context, method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = raw
	}
	client := c.HTTP
	if client == nil {
		// Never follow a redirect: it would carry the registration key to
		// another host.
		client = &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	endpoint := strings.TrimSuffix(c.Registration.API, "/") + "/subdomains/reach/" + url.PathEscape(c.Registration.Base) + path
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * 3 * time.Second):
			}
		}
		request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		request.Header.Set("X-Kombify-API-Key", c.Registration.APIKey)
		if payload != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err != nil {
			last = fmt.Errorf("kombify Me is unreachable: %w", err)
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
		_ = response.Body.Close()
		if readErr != nil {
			last = readErr
			continue
		}
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(raw, out); err != nil {
				return errors.New("mereach: Me answered an unreadable body")
			}
			return nil
		}
		apiErr := parseAPIError(response.StatusCode, raw)
		if !apiErr.Retryable {
			return apiErr
		}
		last = apiErr
	}
	return last
}

// EnableTunnel enables or repairs tunnel mode for the base. It answers no
// token. The node refuses a tunnel whose ingress is not the remote listener.
func (c Client) EnableTunnel(ctx context.Context) (TunnelView, error) {
	var view TunnelView
	if err := c.do(ctx, http.MethodPut, "/tunnel", map[string]any{}, &view); err != nil {
		return TunnelView{}, err
	}
	if err := c.checkView(view); err != nil {
		return TunnelView{}, err
	}
	return view, nil
}

// Tunnel reads the base's tunnel mode back from Cloudflare through Me.
func (c Client) Tunnel(ctx context.Context) (TunnelView, error) {
	var view TunnelView
	err := c.do(ctx, http.MethodGet, "/tunnel", nil, &view)
	return view, err
}

// DeliverToken rotates the tunnel secret and receives the new connector token
// sealed to a fresh key of this node's local custody, which opens it. The
// caller owns and clears the token.
func (c Client) DeliverToken(ctx context.Context, now func() time.Time) (TunnelView, []byte, error) {
	recipient, err := hostcustody.NewLocalCustodyRecipient("urn:stackkit:kombify-me:"+c.Registration.Base, "remote-reach-connector", now())
	if err != nil {
		return TunnelView{}, nil, err
	}
	defer recipient.Close()
	var answer struct {
		TunnelView
		TokenRotated bool           `json:"token_rotated"`
		Delivery     sealedDelivery `json:"delivery"`
	}
	if err := c.do(ctx, http.MethodPost, "/tunnel/token", map[string]any{"recipient": recipient.Recipient}, &answer); err != nil {
		return TunnelView{}, nil, err
	}
	if answer.Delivery.Format != hostcustody.WalletTransportFormat || answer.Delivery.Custody != "local" ||
		answer.Delivery.KID != recipient.Recipient.KID || answer.Custody != "local" || !answer.TokenRotated {
		return TunnelView{}, nil, errors.New("mereach: the token delivery is not sealed to this node's local custody")
	}
	if err := c.checkView(answer.TunnelView); err != nil {
		return TunnelView{}, nil, err
	}
	token, err := recipient.Open(answer.Delivery.JWE, now())
	if err != nil {
		return TunnelView{}, nil, err
	}
	return answer.TunnelView, token, nil
}

// DisableTunnel removes the base's tunnel and its DNS record; Me reads both
// back absent before it answers.
func (c Client) DisableTunnel(ctx context.Context) (TunnelView, error) {
	var receipt TunnelView
	if err := c.do(ctx, http.MethodDelete, "/tunnel", nil, &receipt); err != nil {
		return TunnelView{}, err
	}
	if receipt.Tunnel != "absent" || receipt.Enabled {
		return TunnelView{}, errors.New("mereach: Me did not confirm the tunnel absent")
	}
	for _, record := range receipt.DNSRecords {
		if record.State != "absent" {
			return TunnelView{}, fmt.Errorf("mereach: Me did not confirm %s absent", record.Name)
		}
	}
	return receipt, nil
}

// LANAddressRecord is Me's Cloudflare read-back of the base's LAN address
// record lan.<base>.kombify.me. Proxied is a pointer so that an answer without
// it never reads as DNS-only.
type LANAddressRecord struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Address string `json:"address"`
	Proxied *bool  `json:"proxied"`
	TTL     int    `json:"ttl"`
	Created bool   `json:"created"`
}

// ErrLANAddressReadBack reports a Me answer that does not read back the LAN
// address record as it was sent.
var ErrLANAddressReadBack = errors.New("mereach: kombify Me's read-back of the LAN address record differs from what was sent")

// LANName is the LAN name of this registration's base.
func (c Client) LANName() string { return "lan." + c.Registration.Base + "." + Zone }

// SetLANAddress publishes the node's private address as the one DNS-only A or
// AAAA record of name, which must be this base's LAN name, and checks Me's
// read-back: the same name, DNS-only and the same address. A Me refusal is an
// *APIError naming Me's answer code; Me itself admits only private addresses
// and only for the caller's own base.
func (c Client) SetLANAddress(ctx context.Context, name string, address netip.Addr) error {
	if !strings.EqualFold(name, c.LANName()) {
		return fmt.Errorf("mereach: %s is not the LAN name of this registration's base %s.%s", name, c.Registration.Base, Zone)
	}
	if !address.IsValid() || !address.IsPrivate() || address.Is4In6() || address.Zone() != "" {
		return fmt.Errorf("mereach: %s is not a private address (RFC 1918 or IPv6 ULA); it never leaves this node", address)
	}
	var record LANAddressRecord
	if err := c.do(ctx, http.MethodPut, "/lan-address", map[string]string{"address": address.String()}, &record); err != nil {
		return err
	}
	want := "A"
	if address.Is6() {
		want = "AAAA"
	}
	answered, err := netip.ParseAddr(record.Address)
	if !strings.EqualFold(record.Name, c.LANName()) || record.Type != want || record.Proxied == nil || *record.Proxied ||
		err != nil || answered != address {
		return ErrLANAddressReadBack
	}
	return nil
}

// RemoveLANAddress removes the base's LAN address record; Me proves it absent.
func (c Client) RemoveLANAddress(ctx context.Context) error {
	var receipt struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if err := c.do(ctx, http.MethodDelete, "/lan-address", map[string]any{}, &receipt); err != nil {
		return err
	}
	if !strings.EqualFold(receipt.Name, c.LANName()) || receipt.State != "absent" {
		return fmt.Errorf("mereach: Me did not confirm %s absent", c.LANName())
	}
	return nil
}

// SetServerAddresses declares every name directly under this registration's
// base that the homelab's Cloud server answers itself, each with that server's
// public IPv4 address: Me publishes one DNS-only A record per name beside the
// wildcard that leads to this node, and removes every other one. It checks Me's
// read-back.
func (c Client) SetServerAddresses(ctx context.Context, addresses map[string]netip.Addr) error {
	suffix, body := "."+c.Registration.Base+"."+Zone, make(map[string]string, len(addresses))
	for name, address := range addresses {
		label, ok := strings.CutSuffix(name, suffix)
		if !ok || label == "" || strings.Contains(label, ".") {
			return fmt.Errorf("mereach: %s is not a name directly under %s", name, strings.TrimPrefix(suffix, "."))
		}
		body[label] = address.String()
	}
	var answer struct {
		Records []LANAddressRecord `json:"records"`
	}
	if err := c.do(ctx, http.MethodPut, "/server-addresses", map[string]any{"addresses": body}, &answer); err != nil {
		return err
	}
	if len(answer.Records) != len(addresses) {
		return ErrServerAddressReadBack
	}
	for _, record := range answer.Records {
		if address, ok := addresses[record.Name]; !ok || record.Type != "A" || record.Address != address.String() ||
			record.Proxied == nil || *record.Proxied {
			return ErrServerAddressReadBack
		}
	}
	return nil
}

// ErrServerAddressReadBack reports a Me answer that does not read back the
// Cloud server's names as they were sent.
var ErrServerAddressReadBack = errors.New("mereach: kombify Me's read-back of the Cloud server's names differs from what was sent")

// SetChallenge publishes one DNS-01 value for a name under the base.
func (c Client) SetChallenge(ctx context.Context, identifier, value string) error {
	return c.do(ctx, http.MethodPut, "/acme-challenges", map[string]string{"identifier": identifier, "value": value}, nil)
}

// RemoveChallenge removes one DNS-01 value; Me proves it absent.
func (c Client) RemoveChallenge(ctx context.Context, identifier, value string) error {
	return c.do(ctx, http.MethodDelete, "/acme-challenges", map[string]string{"identifier": identifier, "value": value}, nil)
}

func (c Client) checkView(view TunnelView) error {
	if view.Base != c.Registration.Base || view.IngressService != RemoteListenerIngress || !view.IngressCurrent {
		return errors.New("mereach: Me's tunnel does not lead exactly to this base's remote listener")
	}
	return nil
}

func writePrivate(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".kombify-me-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err = temp.Chmod(0o600); err == nil {
		_, err = temp.Write(raw)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// EgressAddresses asks the existing Me origin for the public IPv4 address(es)
// it observes for this installation. Server contract: GET
// /subdomains/reach/:base/egress-addresses, authenticated like the other reach
// routes, answers {"addresses":["<caller IPv4>"]}. It must use the trusted edge
// connection address, never caller-provided headers. A missing route refuses
// the optional outbound grant; there is no third-party discovery fallback.
func (c Client) EgressAddresses(ctx context.Context) ([]string, error) {
	var answer struct {
		Addresses []string `json:"addresses"`
	}
	err := c.do(ctx, http.MethodGet, "/egress-addresses", nil, &answer)
	return answer.Addresses, err
}
