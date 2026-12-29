package homegraph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	defaultCallTimeout = 30 * time.Second
	maxMessageBytes    = 16 << 20
)

// HAFloor is a Home Assistant floor registry entry.
type HAFloor struct {
	FloorID string   `json:"floor_id"`
	Name    string   `json:"name"`
	Level   *int     `json:"level"`
	Aliases []string `json:"aliases"`
	Icon    *string  `json:"icon"`
}

// HAArea is a Home Assistant area registry entry.
type HAArea struct {
	AreaID  string   `json:"area_id"`
	Name    string   `json:"name"`
	FloorID *string  `json:"floor_id"`
	Labels  []string `json:"labels"`
	Aliases []string `json:"aliases"`
	// Native registry timestamps, in seconds since the Unix epoch. Old
	// entries migrated by Home Assistant can carry a zero creation time.
	CreatedAt           float64 `json:"created_at,omitempty"`
	ModifiedAt          float64 `json:"modified_at,omitempty"`
	HumidityEntityID    *string `json:"humidity_entity_id,omitempty"`
	TemperatureEntityID *string `json:"temperature_entity_id,omitempty"`
}

// HALabel is a Home Assistant label registry entry.
type HALabel struct {
	LabelID string `json:"label_id"`
	Name    string `json:"name"`
}

// HADevice is a Home Assistant device registry entry.
type HADevice struct {
	DisabledBy   *string    `json:"disabled_by,omitempty"`
	ID           string     `json:"id"`
	Name         *string    `json:"name"`
	NameByUser   *string    `json:"name_by_user"`
	AreaID       *string    `json:"area_id"`
	Labels       []string   `json:"labels"`
	Manufacturer *string    `json:"manufacturer"`
	Model        *string    `json:"model"`
	Identifiers  [][]string `json:"identifiers,omitempty"`
	Connections  [][]string `json:"connections,omitempty"`
}

// HAEntity is the subset of a Home Assistant entity registry entry used to
// classify its device for mirroring (HOME-GRAPH-TARGET.md section 6).
type HAEntity struct {
	DisabledBy *string `json:"disabled_by,omitempty"`
	EntityID   string  `json:"entity_id"`
	DeviceID   *string `json:"device_id"`
	AreaID     *string `json:"area_id,omitempty"`
}

// DisplayName is the name the person sees in Home Assistant.
func (d HADevice) DisplayName() string {
	if d.NameByUser != nil && *d.NameByUser != "" {
		return *d.NameByUser
	}
	if d.Name != nil {
		return *d.Name
	}
	return d.ID
}

// HASnapshot is one read of the five registries (floor, area, label, device
// and entity).
type HASnapshot struct {
	// Installation names the Home Assistant the registries were read from, over
	// the same connection; empty when it did not prove one, and then nothing
	// may be written (installation.go). It is part of the adoption plan digest,
	// so a plan confirmed for one installation is stale on another.
	Installation string `json:",omitempty"`

	Floors   []HAFloor
	Areas    []HAArea
	Labels   []HALabel
	Devices  []HADevice
	Entities []HAEntity
}

// Registry is the Home Assistant registry surface the sync needs; *Client
// implements it.
type Registry interface {
	Snapshot(ctx context.Context) (HASnapshot, error)
	NativeBackup(ctx context.Context, installation string) (string, error)
	CreateFloor(ctx context.Context, name string, level int) (HAFloor, error)
	UpdateFloor(ctx context.Context, id string, name *string, level *int) error
	CreateArea(ctx context.Context, name string, floorID *string, labels []string) (HAArea, error)
	UpdateArea(ctx context.Context, id string, set AreaUpdate) error
	AreaUnreferenced(ctx context.Context, id, labelID string) (bool, error)
	DeleteArea(ctx context.Context, id string) error
	CreateLabel(ctx context.Context, name string) (HALabel, error)
	SetDeviceArea(ctx context.Context, deviceID, areaID string) error
}

// AreaUpdate lists the fields of an area update; nil fields stay untouched.
// ClearFloor sets floor_id to null.
type AreaUpdate struct {
	Name       *string
	FloorID    *string
	ClearFloor bool
	Labels     []string
	SetLabels  bool
}

// Client is a Home Assistant WebSocket API client. It serializes calls; it is
// safe for concurrent use. The access token lives only inside the client.
type Client struct {
	backupRequest func(string) (string, error)
	token         string
	mu            sync.Mutex
	conn          *websocket.Conn
	next          int64
}

type haMessage struct {
	ID      int64           `json:"id,omitempty"`
	Type    string          `json:"type"`
	Success *bool           `json:"success,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// commandRefusal is Home Assistant's own answer that it did not run a command;
// the connection stays usable.
type commandRefusal struct{ typ, code, message string }

var errInvalidResult = errors.New("homegraph: invalid Home Assistant result")

func (e *commandRefusal) Error() string {
	return fmt.Sprintf("homegraph: %s failed: %s %s", e.typ, e.code, e.message)
}

// NewClient connects to the Home Assistant WebSocket API at origin (the
// http:// or https:// base URL of the instance) over httpClient and
// authenticates with the access token. The destination is decided by
// httpClient: on a node it is the confined Home Assistant transport, so no
// further address rule applies here. Only the scheme and host are checked.
func NewClient(ctx context.Context, httpClient *http.Client, origin, token string, backupRequest func(string) (string, error)) (*Client, error) {
	if token == "" {
		return nil, errors.New("homegraph: empty Home Assistant token")
	}
	if httpClient == nil {
		return nil, errors.New("homegraph: HTTP client is required")
	}
	wsURL, err := websocketURL(origin)
	if err != nil {
		return nil, err
	}
	c := &Client{token: token, backupRequest: backupRequest}
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPClient: httpClient})
	if err != nil {
		return nil, c.redact(fmt.Errorf("homegraph: connect Home Assistant: %w", err))
	}
	conn.SetReadLimit(maxMessageBytes)
	c.conn = conn
	if err := c.authenticate(ctx); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	return c, nil
}

// websocketURL derives the WebSocket API URL from the instance origin.
func websocketURL(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errors.New("homegraph: invalid Home Assistant origin")
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", errors.New("homegraph: Home Assistant origin must be http:// or https://")
	}
	u.Path, u.RawQuery, u.Fragment = "/api/websocket", "", ""
	return u.String(), nil
}

func (c *Client) authenticate(ctx context.Context) error {
	ctx, cancel := callContext(ctx)
	defer cancel()
	var m haMessage
	if err := wsjson.Read(ctx, c.conn, &m); err != nil {
		return c.redact(fmt.Errorf("homegraph: read auth_required: %w", err))
	}
	if m.Type != "auth_required" {
		return fmt.Errorf("homegraph: unexpected first message %q", m.Type)
	}
	if err := wsjson.Write(ctx, c.conn, map[string]string{"type": "auth", "access_token": c.token}); err != nil {
		return c.redact(fmt.Errorf("homegraph: send auth: %w", err))
	}
	if err := wsjson.Read(ctx, c.conn, &m); err != nil {
		return c.redact(fmt.Errorf("homegraph: read auth result: %w", err))
	}
	switch m.Type {
	case "auth_ok":
		return nil
	case "auth_invalid":
		return errors.New("homegraph: Home Assistant rejected the access token")
	default:
		return fmt.Errorf("homegraph: unexpected auth reply %q", m.Type)
	}
}

// callContext gives one exchange its deadline: the caller's, or the default.
// callContext bounds one call to defaultCallTimeout, or less when the caller
// deadline is sooner: a hung call never holds a whole command budget.
func callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, defaultCallTimeout)
}

// redact removes the token from an error text.
func (c *Client) redact(err error) error {
	if err == nil || c.token == "" || !strings.Contains(err.Error(), c.token) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), c.token, "[redacted]"))
}

// Close closes the connection. It does not wait for an in-flight call, which
// fails instead.
func (c *Client) Close() error { return c.conn.Close(websocket.StatusNormalClosure, "") }

// Call sends one command and decodes its result into out (nil to discard).
func (c *Client) Call(ctx context.Context, typ string, params map[string]any, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := callContext(ctx)
	defer cancel()
	c.next++
	id := c.next
	req := map[string]any{"id": id, "type": typ}
	for k, v := range params {
		req[k] = v
	}
	if err := wsjson.Write(ctx, c.conn, req); err != nil {
		return c.redact(fmt.Errorf("homegraph: send %s: %w", typ, err))
	}
	for {
		var m haMessage
		if err := wsjson.Read(ctx, c.conn, &m); err != nil {
			return c.redact(fmt.Errorf("homegraph: read %s: %w", typ, err))
		}
		if m.ID != id || m.Type != "result" {
			continue
		}
		if m.Success == nil {
			return fmt.Errorf("%w: %s has no success status", errInvalidResult, typ)
		}
		if !*m.Success {
			code, msg := "unknown", ""
			if m.Error != nil {
				code, msg = m.Error.Code, m.Error.Message
			}
			return c.redact(&commandRefusal{typ: typ, code: code, message: msg})
		}
		if out == nil || len(m.Result) == 0 || string(m.Result) == "null" {
			return nil
		}
		if err := json.Unmarshal(m.Result, out); err != nil {
			return fmt.Errorf("%w: decode %s: %w", errInvalidResult, typ, err)
		}
		return nil
	}
}

// installationID is the name of a Home Assistant installation: a digest of its
// instance ID, never the ID itself.
var installationID = regexp.MustCompile(`^home-assistant-[0-9a-f]{32}$`)

// installation asks the StackKits integration in Home Assistant which
// installation this connection reaches. A Home Assistant that does not run the
// integration or an older copy of it refuses the command, and an answer of
// another shape proves nothing; both yield "" and never fail the read.
func (c *Client) installation(ctx context.Context) (string, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "stackkits/installation", nil, &raw)
	var refusal *commandRefusal
	if errors.As(err, &refusal) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var answer struct {
		Installation string `json:"installation"`
	}
	if json.Unmarshal(raw, &answer) != nil || !installationID.MatchString(answer.Installation) {
		return "", nil
	}
	return answer.Installation, nil
}

// A transient refusal, disconnect or pending job retries the same durable
// request. A mismatched receipt or a damaged archive needs investigation.
var (
	ErrBackupPending    = errors.New("homegraph: native Home Assistant backup not ready")
	ErrBackupUnverified = errors.New("homegraph: native Home Assistant backup not verified")
	nativeBackupID      = regexp.MustCompile("^[0-9a-f]{8}$")
	nativeRequestID     = regexp.MustCompile("^[0-9a-f]{32}$")
)

// NativeBackup checks one specific request over the same administrator
// connection as the registries. A slow backup continues inside Core.
func (c *Client) NativeBackup(ctx context.Context, installation string) (string, error) {
	if !installationID.MatchString(installation) {
		return "", ErrInstallationUnproven
	}
	if c.backupRequest == nil {
		return "", ErrBackupUnverified
	}
	request, err := c.backupRequest(installation)
	if err != nil || !nativeRequestID.MatchString(request) {
		return "", ErrBackupUnverified
	}
	var answer map[string]string
	params := map[string]any{"installation": installation, "request": request}
	if err := c.Call(ctx, "stackkits/home_graph_backup", params, &answer); err != nil {
		var refused *commandRefusal
		if errors.Is(err, errInvalidResult) ||
			(errors.As(err, &refused) && refused.code != "backup_pending" && refused.code != "unknown_command") {
			return "", ErrBackupUnverified
		}
		return "", ErrBackupPending
	}
	if len(answer) != 3 || answer["request"] != request || answer["installation"] != installation ||
		!nativeBackupID.MatchString(answer["backup_id"]) {
		return "", ErrBackupUnverified
	}
	return answer["backup_id"], nil
}

func verifiedBackup(ctx context.Context, reg Registry, installation string) (string, error) {
	id, err := reg.NativeBackup(ctx, installation)
	if errors.Is(err, ErrBackupPending) {
		return "", ErrBackupPending
	}
	if err != nil || !nativeBackupID.MatchString(id) {
		return "", ErrBackupUnverified
	}
	return id, nil
}

// Snapshot reads the floor, area, label, device and entity registries and the
// installation they belong to.
func (c *Client) Snapshot(ctx context.Context) (HASnapshot, error) {
	before, err := c.installation(ctx)
	if err != nil {
		return HASnapshot{}, err
	}
	var s HASnapshot
	for _, q := range []struct {
		typ string
		out any
	}{
		{"config/floor_registry/list", &s.Floors},
		{"config/area_registry/list", &s.Areas},
		{"config/label_registry/list", &s.Labels},
		{"config/device_registry/list", &s.Devices},
		{"config/entity_registry/list", &s.Entities},
	} {
		if err := c.Call(ctx, q.typ, nil, q.out); err != nil {
			return HASnapshot{}, err
		}
	}
	installation, err := c.installation(ctx)
	if err != nil {
		return HASnapshot{}, err
	}
	if before != installation {
		return HASnapshot{}, ErrInstallationChanged
	}
	if s.Floors == nil || s.Areas == nil || s.Labels == nil || s.Devices == nil || s.Entities == nil {
		return HASnapshot{}, errors.New("homegraph: incomplete Home Assistant registry response")
	}
	s.Installation = installation
	return s, nil
}

// CreateFloor creates a floor.
func (c *Client) CreateFloor(ctx context.Context, name string, level int) (HAFloor, error) {
	var f HAFloor
	err := c.Call(ctx, "config/floor_registry/create", map[string]any{"name": name, "level": level}, &f)
	return f, err
}

// UpdateFloor renames a floor or changes its level; nil fields stay untouched.
func (c *Client) UpdateFloor(ctx context.Context, id string, name *string, level *int) error {
	p := map[string]any{"floor_id": id}
	if name != nil {
		p["name"] = *name
	}
	if level != nil {
		p["level"] = *level
	}
	return c.Call(ctx, "config/floor_registry/update", p, nil)
}

// CreateArea creates an area.
func (c *Client) CreateArea(ctx context.Context, name string, floorID *string, labels []string) (HAArea, error) {
	p := map[string]any{"name": name}
	if floorID != nil {
		p["floor_id"] = *floorID
	}
	if len(labels) > 0 {
		p["labels"] = labels
	}
	var a HAArea
	err := c.Call(ctx, "config/area_registry/create", p, &a)
	return a, err
}

// UpdateArea updates an area.
func (c *Client) UpdateArea(ctx context.Context, id string, u AreaUpdate) error {
	p := map[string]any{"area_id": id}
	if u.Name != nil {
		p["name"] = *u.Name
	}
	if u.FloorID != nil {
		p["floor_id"] = *u.FloorID
	} else if u.ClearFloor {
		p["floor_id"] = nil
	}
	if u.SetLabels {
		labels := u.Labels
		if labels == nil {
			labels = []string{}
		}
		p["labels"] = labels
	}
	return c.Call(ctx, "config/area_registry/update", p, nil)
}

// AreaUnreferenced checks Home Assistant's related-items index on demand.
// An empty response can also mean the area no longer exists. Require its
// known label, and keep it on errors or any relationship beyond its
// labels and parent floor, including scripts and automations.
func (c *Client) AreaUnreferenced(ctx context.Context, id, labelID string) (bool, error) {
	var related map[string][]string
	if err := c.Call(ctx, "search/related", map[string]any{
		"item_type": "area", "item_id": id,
	}, &related); err != nil {
		var refused *commandRefusal
		if errors.As(err, &refused) || errors.Is(err, errInvalidResult) {
			return false, nil
		}
		return false, err
	}
	for kind, items := range related {
		if items == nil || (kind != "floor" && kind != "label" && len(items) != 0) {
			return false, nil
		}
	}
	return labelID != "" && slices.Contains(related["label"], labelID), nil
}

// DeleteArea removes an area.
func (c *Client) DeleteArea(ctx context.Context, id string) error {
	return c.Call(ctx, "config/area_registry/delete", map[string]any{"area_id": id}, nil)
}

// CreateLabel creates a label.
func (c *Client) CreateLabel(ctx context.Context, name string) (HALabel, error) {
	var l HALabel
	err := c.Call(ctx, "config/label_registry/create", map[string]any{"name": name}, &l)
	return l, err
}

// SetDeviceArea places a device in an area.
func (c *Client) SetDeviceArea(ctx context.Context, deviceID, areaID string) error {
	return c.Call(ctx, "config/device_registry/update", map[string]any{"device_id": deviceID, "area_id": areaID}, nil)
}

var _ Registry = (*Client)(nil)
