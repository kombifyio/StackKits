// Package includedcopy is the node's side of the off-site copy that comes with
// a plan. The provider of the store keeps its only credential. This server
// holds a capability for its own store: with it the provider's authority reads
// the plan's grant, reserves the bytes of every object against the allowance of
// the whole account and signs one write of exactly that size. The encrypted
// bytes go straight to the store.
package includedcopy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/hostdrive"
)

const (
	purposeMaintenance = "maintenance"

	reasonHeader        = "X-Kombify-Error-Reason"
	reasonAllowanceUsed = "remote_copy_cap_exceeded"
	// clockDrift is how far the clocks of this server and the authority may
	// differ. The authority alone judges times that decide something.
	clockDrift = 2 * time.Minute

	callTimeout = time.Minute
	// writeTimeout stays below the time the authority goes on counting a write
	// that nobody has settled.
	writeTimeout = 30 * time.Minute
	// Another home of the account holds the scope for one object at a time.
	busyWait  = 10 * time.Minute
	busyPause = 2 * time.Second

	answerLimit = 64 << 10
)

// ErrMissing reports that the store has no such object.
var ErrMissing = errors.New("the off-site store holds no such object")

// Access is what the provider delivers instead of a store credential.
type Access struct {
	// Authority is the HTTPS address that knows this store.
	Authority string `json:"authority"`
	// Scope names the allowance the store counts against. It is opaque here.
	Scope string `json:"scope"`
}

// Validate accepts only an authority this server can reach confidentially.
func (a Access) Validate() error {
	address, err := url.Parse(a.Authority)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil || address.Fragment != "" || strings.TrimSpace(a.Scope) == "" {
		return errors.New("the authority of the included copy needs an HTTPS address and a scope")
	}
	return nil
}

// Client speaks for one attached store. A run uses one client, so an object that
// was refused is known to all of it.
type Client struct {
	access     Access
	capability string
	target     hostdrive.OffsiteTarget
	http       *http.Client

	// writing serializes the objects of this server; the authority serializes
	// the homes of the account.
	writing sync.Mutex
	current *lease

	refusal sync.Mutex
	refused error
}

// New returns the client for target. The capability stays in this process.
func New(access Access, capability string, target hostdrive.OffsiteTarget) (*Client, error) {
	if err := access.Validate(); err != nil {
		return nil, err
	}
	if capability == "" || strings.ContainsAny(capability, "\r\n") {
		return nil, errors.New("the included copy has no capability")
	}
	return &Client{access: access, capability: capability, target: target,
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Offsite is the grant and quota authority of a run.
func (c *Client) Offsite() hostdrive.IncludedOffsite {
	return hostdrive.IncludedOffsite{Target: c.target, Scope: c.access.Scope, Resolve: c.resolve, Storage: quota{client: c}, Refused: c.Refused}
}

// From returns the client behind the authority a run is bound to, or nil.
func From(m hostdrive.IncludedOffsite) *Client {
	bound, _ := m.Storage.(quota)
	return bound.client
}

func (c *Client) maintenance() hostdrive.IncludedOffsite {
	m := c.Offsite()
	m.Storage, m.Maintenance = quota{client: c, purpose: purposeMaintenance}, true
	return m
}

// Refused returns why the first object of this run was not admitted, or nil.
func (c *Client) Refused() error {
	c.refusal.Lock()
	defer c.refusal.Unlock()
	return c.refused
}

func (c *Client) refuse(err error) {
	c.refusal.Lock()
	defer c.refusal.Unlock()
	if c.refused == nil {
		c.refused = err
	}
}

// request is one question to the authority. The object name and the size are all
// it learns about what is stored.
type request struct {
	Op                    string            `json:"op"`
	Scope                 string            `json:"scope"`
	BackupTargetRef       string            `json:"backup_target_ref,omitempty"`
	CustodyAttestationRef string            `json:"custody_attestation_ref,omitempty"`
	Lease                 string            `json:"lease,omitempty"`
	Release               bool              `json:"release,omitempty"`
	Purpose               string            `json:"purpose,omitempty"`
	Method                string            `json:"method,omitempty"`
	Object                string            `json:"object,omitempty"`
	Bytes                 int64             `json:"bytes,omitempty"`
	Query                 map[string]string `json:"query,omitempty"`
}

type answer struct {
	Lease            string                 `json:"lease"`
	Grant            hostdrive.OffsiteGrant `json:"grant"`
	StoredBytes      int64                  `json:"stored_bytes"`
	MeasuredAt       time.Time              `json:"measured_at"`
	BoundEnforced    bool                   `json:"bound_enforced"`
	MaintenanceBytes int64                  `json:"maintenance_bytes"`
	URL              string                 `json:"url"`
}

func (a answer) measurement() hostdrive.OffsiteMeasurement {
	measured := a.MeasuredAt
	if now := time.Now(); measured.After(now) && measured.Sub(now) < clockDrift {
		measured = now
	}
	return hostdrive.OffsiteMeasurement{StoredBytes: a.StoredBytes, MeasuredAt: measured, BoundEnforced: a.BoundEnforced,
		MaintenanceReserved: a.MaintenanceBytes > 0, MaintenanceBytes: a.MaintenanceBytes}
}

var (
	errBusy   = errors.New("another home of the account writes right now")
	errAbsent = errors.New("the authority of the included copy did not answer")
)

// ask puts one question. Every question may be put twice, so a short absence of
// the authority, such as its next release, does not end a copy.
func (c *Client) ask(ctx context.Context, question request) (answer, error) {
	question.Scope = c.access.Scope
	body, err := json.Marshal(question)
	if err != nil {
		return answer{}, err
	}
	known, err := c.askOnce(ctx, body)
	for pause := time.Second; errors.Is(err, errAbsent) && pause <= 32*time.Second; pause *= 2 {
		select {
		case <-ctx.Done():
			return answer{}, err
		case <-time.After(pause):
		}
		known, err = c.askOnce(ctx, body)
	}
	return known, err
}

func (c *Client) askOnce(ctx context.Context, body []byte) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, c.access.Authority, bytes.NewReader(body))
	if err != nil {
		return answer{}, errors.New("the authority of the included copy has no usable address")
	}
	call.Header.Set("Content-Type", "application/json")
	call.Header.Set("Authorization", "Bearer "+c.capability)
	response, err := c.http.Do(call)
	if err != nil {
		return answer{}, errAbsent
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return answer{}, errAbsent
	case http.StatusLocked:
		return answer{}, errBusy
	default:
		if response.Header.Get(reasonHeader) == reasonAllowanceUsed {
			return answer{}, hostdrive.ErrOffsiteLimit
		}
		return answer{}, fmt.Errorf("the authority of the included copy refused (HTTP %d)", response.StatusCode)
	}
	var known struct {
		Data answer `json:"data"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, answerLimit))
	if err != nil || json.Unmarshal(raw, &known) != nil {
		return answer{}, errors.New("the answer of the included copy's authority is not valid")
	}
	return known.Data, nil
}

// quota is hostdrive's storage-side fence. The authority keeps the reservations,
// so a server that dies with one never frees it.
type quota struct {
	client  *Client
	purpose string
}

type lease struct {
	client  *Client
	purpose string
	known   answer
	fresh   bool
	wrote   bool
	done    bool
}

// Lock refuses a target other than the attached one.
func (q quota) Lock(ctx context.Context, target hostdrive.OffsiteTarget, scope string) (hostdrive.OffsiteLease, error) {
	c := q.client
	if target != c.target || scope != c.access.Scope {
		return nil, hostdrive.ErrOffsiteUnverified
	}
	c.writing.Lock()
	question := request{Op: "lock", BackupTargetRef: target.BackupTargetRef, CustodyAttestationRef: target.CustodyAttestationRef}
	known, err := c.ask(ctx, question)
	for deadline := time.Now().Add(busyWait); errors.Is(err, errBusy) && time.Now().Before(deadline); known, err = c.ask(ctx, question) {
		select {
		case <-ctx.Done():
			c.writing.Unlock()
			return nil, ctx.Err()
		case <-time.After(busyPause):
		}
	}
	if err != nil || known.Lease == "" {
		c.writing.Unlock()
		return nil, errors.Join(hostdrive.ErrOffsiteUnverified, err)
	}
	held := &lease{client: c, purpose: q.purpose, known: known, fresh: true}
	c.current = held
	return held, nil
}

// resolve returns the grant the authority read for the lease this run holds.
func (c *Client) resolve(_ context.Context, target hostdrive.OffsiteTarget, scope string) (hostdrive.OffsiteGrant, error) {
	if c.current == nil || target != c.target || scope != c.access.Scope {
		return hostdrive.OffsiteGrant{}, hostdrive.ErrOffsiteUnverified
	}
	return c.current.known.Grant, nil
}

// Reconcile uses the measurement that came with the lease once. After a write it
// has the authority settle that write and gives the lease back.
func (l *lease) Reconcile(ctx context.Context) (hostdrive.OffsiteMeasurement, error) {
	if l.fresh {
		l.fresh = false
		return l.known.measurement(), nil
	}
	known, err := l.client.ask(ctx, request{Op: "settle", Lease: l.known.Lease, Release: l.wrote})
	if err != nil {
		return hostdrive.OffsiteMeasurement{}, err
	}
	l.done = l.wrote
	return known.measurement(), nil
}

func (l *lease) Reserve(ctx context.Context, object string, upperBound, _ int64) (func(context.Context, []byte) error, error) {
	// The authority admits against its own grant, not against what this server
	// says the limit is.
	known, err := l.client.ask(ctx, request{Op: "reserve", Lease: l.known.Lease, Object: object, Bytes: upperBound, Purpose: l.purpose})
	if err != nil {
		return nil, err
	}
	l.wrote = true
	return func(ctx context.Context, body []byte) error { return l.client.put(ctx, known.URL, body) }, nil
}

func (l *lease) Release() {
	defer l.client.writing.Unlock()
	l.client.current = nil
	if l.done {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = l.client.ask(ctx, request{Op: "release", Lease: l.known.Lease}) // an unreleased lease ends by itself
}

func (c *Client) put(ctx context.Context, signed string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	call, err := storeRequest(ctx, http.MethodPut, signed, body)
	if err != nil {
		return err
	}
	response, err := c.http.Do(call)
	if err != nil {
		return errors.New("the off-site store did not accept the object")
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, answerLimit))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the off-site store refused the object (HTTP %d)", response.StatusCode)
	}
	return nil
}

func storeRequest(ctx context.Context, method, signed string, body []byte) (*http.Request, error) {
	address, err := url.Parse(signed)
	if err != nil || address.Scheme != "https" || address.Host == "" {
		return nil, errors.New("the authority of the included copy signed no usable store address")
	}
	var content io.Reader
	if body != nil {
		content = bytes.NewReader(body)
	}
	call, err := http.NewRequestWithContext(ctx, method, signed, content)
	if err != nil {
		return nil, errors.New("the authority of the included copy signed no usable store address")
	}
	return call, nil
}

// read opens one signed read of the store. The caller closes the body.
func (c *Client) read(ctx context.Context, method, object string, query map[string]string, header http.Header) (*http.Response, error) {
	known, err := c.ask(ctx, request{Op: "read", Method: method, Object: object, Query: query})
	if err != nil {
		return nil, err
	}
	if method == methodList {
		method = http.MethodGet
	}
	call, err := storeRequest(ctx, method, known.URL, nil)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Range", "If-Match", "If-None-Match"} {
		if value := header.Get(name); value != "" {
			call.Header.Set(name, value)
		}
	}
	return c.http.Do(call)
}

func (c *Client) remove(ctx context.Context, object string) error {
	_, err := c.ask(ctx, request{Op: "delete", Object: object})
	return err
}

// Get reads one object next to the copies, or returns ErrMissing.
func (c *Client) Get(ctx context.Context, object string, maxBytes int64) ([]byte, error) {
	response, err := c.read(ctx, http.MethodGet, object, nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrMissing
	default:
		return nil, fmt.Errorf("the off-site store refused to read the object (HTTP %d)", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil || int64(len(body)) > maxBytes {
		return nil, errors.New("the object could not be read completely")
	}
	return body, nil
}

// PutRecovery stores the small, already sealed objects the owner opens the
// copies with. They have a room of their own: neither a full allowance nor a
// paused plan may keep the owner from the copies that are there.
func (c *Client) PutRecovery(ctx context.Context, object string, body []byte) error {
	known, err := c.ask(ctx, request{Op: "recovery", Object: object, Bytes: int64(len(body))})
	if err != nil {
		return err
	}
	return c.put(ctx, known.URL, body)
}
