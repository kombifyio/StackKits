package homegraph

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
)

// An older CLI must refuse a bound file rather than ignore its installation
// and overwrite its links. Legacy mappings are only proposals for adoption.
const (
	legacyMappingSchema = "kombify.home_graph.mapping.v1"
	MappingSchema       = "kombify.home_graph.mapping.v2"
)

// Mapping ties kombify ids to Home Assistant ids. The node agent persists it;
// it holds no secret.
type Mapping struct {
	Schema string `json:"schema"`
	// Installation names the Home Assistant installation every link below
	// belongs to. Empty in a document written before installations were
	// proven: its links then count for no installation until the person
	// confirms an adoption.
	Installation string `json:"installation,omitempty"`
	// NativeBackupID records the verified manual backup before this
	// installation's first write or its most recent confirmed adoption.
	NativeBackupID string `json:"native_backup_id,omitempty"`
	// LabelID is the Home Assistant id of the label "kombify".
	LabelID string `json:"label_id,omitempty"`
	// Floors, Areas and Devices map a kombify floor, room and device id to the
	// Home Assistant floor_id, area_id and device registry id.
	Floors  map[string]string `json:"floors"`
	Areas   map[string]string `json:"areas"`
	Devices map[string]string `json:"devices"`
	// Created lists the Home Assistant objects kombify created itself
	// ("floor:<id>", "area:<id>"). Only these may ever be removed, and only with
	// the person's confirmation.
	Created map[string]bool `json:"created"`
	// Only the create response proves which incarnation of a reusable
	// area id we own. Never infer this value from an inventory read.
	CreatedAreaAt map[string]float64 `json:"created_area_at,omitempty"`
	// AreaOffers belongs to the last report stored by this node. It keeps
	// native details local and gives a delayed command a bounded lifetime.
	AreaOffers map[string]areaOffer `json:"area_offers,omitempty"`
	// Synced holds the value each synchronized field had after the last
	// successful write or comparison; it tells a change made in kombify from a
	// change made in Home Assistant.
	Synced map[string]string `json:"synced"`
	// SpaceID scopes links to one household. MinRevision also fences delayed
	// commands from before an adoption, even if the person later returns.
	SpaceID        string `json:"space_id,omitempty"`
	MinRevision    int64  `json:"min_revision,omitempty"`
	TargetRequired bool   `json:"target_required,omitempty"`
	// PendingCommit is the last confirmation consumed by this node until
	// Cloud returns its digest. A fresh preview can recover a lost
	// response without admitting the old confirmation or an old sync.
	PendingCommit string `json:"pending_commit,omitempty"`
	// Remember which side lost an object until Cloud commits the plan.
	// A deleted HA slug may have been reassigned during the same apply.
	PendingRemoved map[string]pendingRemoval `json:"pending_removed,omitempty"`
	// New imports are absent from Cloud after a lost response. Other
	// missing ids were deleted in Cloud and still require a decision.
	PendingImports map[string]string `json:"pending_imports,omitempty"`
	// A later match cannot promote an unproven device at MinRevision.
	// An absent or disabled registry device separately loses playback,
	// without losing its confirmed link for room projection.
	LinkHeld  map[string]bool `json:"link_held,omitempty"`
	VoiceHeld map[string]bool `json:"voice_held,omitempty"`
	// Adoption is the adoption state of this Home Assistant; nil when kombify
	// projected onto it without an adoption (a new Home Assistant).
	Adoption *AdoptionRecord `json:"adoption,omitempty"`
}

func (m *Mapping) normalize() {
	m.Schema = MappingSchema
	if m.Installation == "" {
		m.Schema = legacyMappingSchema
	}
	if m.Floors == nil {
		m.Floors = map[string]string{}
	}
	if m.Areas == nil {
		m.Areas = map[string]string{}
	}
	if m.Devices == nil {
		m.Devices = map[string]string{}
	}
	if m.Created == nil {
		m.Created = map[string]bool{}
	}
	if m.CreatedAreaAt == nil {
		m.CreatedAreaAt = map[string]float64{}
	}
	if m.Synced == nil {
		m.Synced = map[string]string{}
	}
}

// Clone returns a deep copy.
func (m Mapping) Clone() Mapping {
	c := m
	c.Floors = cloneMap(m.Floors)
	c.Areas = cloneMap(m.Areas)
	c.Devices = cloneMap(m.Devices)
	c.Synced = cloneMap(m.Synced)
	c.CreatedAreaAt = maps.Clone(m.CreatedAreaAt)
	c.AreaOffers = maps.Clone(m.AreaOffers)
	c.Created = make(map[string]bool, len(m.Created))
	for k, v := range m.Created {
		c.Created[k] = v
	}
	c.PendingRemoved = maps.Clone(m.PendingRemoved)
	c.PendingImports = maps.Clone(m.PendingImports)
	c.VoiceHeld = maps.Clone(m.VoiceHeld)
	c.LinkHeld = maps.Clone(m.LinkHeld)
	if m.Adoption != nil {
		a := *m.Adoption
		c.Adoption = &a
	}
	c.normalize()
	return c
}

func cloneMap(m map[string]string) map[string]string {
	c := make(map[string]string, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

// ParseMapping decodes a stored mapping document.
func ParseMapping(b []byte) (Mapping, error) {
	var m Mapping
	if err := json.Unmarshal(b, &m); err != nil {
		return Mapping{}, fmt.Errorf("homegraph: decode mapping: %w", err)
	}
	switch m.Schema {
	case "", legacyMappingSchema:
		m.Installation = ""
		m.CreatedAreaAt, m.AreaOffers = nil, nil
		m.NativeBackupID = ""
		m.SpaceID, m.MinRevision, m.TargetRequired = "", 0, false
		m.PendingCommit = ""
		m.PendingRemoved = nil
		m.PendingImports = nil
		m.LinkHeld = nil
		m.VoiceHeld = nil
	case MappingSchema:
		if !m.hasScope() {
			return Mapping{}, ErrInstallationUnproven
		}
	default:
		return Mapping{}, fmt.Errorf("homegraph: unknown mapping schema %q", m.Schema)
	}
	m.normalize()
	return m, nil
}

// Marshal encodes the mapping document.
func (m Mapping) Marshal() ([]byte, error) {
	if m.Installation != "" && !m.hasScope() {
		return nil, ErrInstallationUnproven
	}
	m.normalize()
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("homegraph: encode mapping: %w", err)
	}
	return b, nil
}

// MappingStore persists a Mapping as a JSON file (mode 0600, atomic write).
type MappingStore struct{ Path string }

// Load reads the mapping; a missing file yields an empty mapping.
func (s MappingStore) Load() (Mapping, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		var m Mapping
		m.normalize()
		return m, nil
	}
	if err != nil {
		return Mapping{}, fmt.Errorf("homegraph: read mapping: %w", err)
	}
	return ParseMapping(b)
}

// Save writes the mapping atomically: a temporary file in the same directory,
// synced, then renamed over the target.
func (s MappingStore) Save(m Mapping) error {
	b, err := m.Marshal()
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("homegraph: mapping dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".mapping-*.tmp")
	if err != nil {
		return fmt.Errorf("homegraph: mapping temp file: %w", err)
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, fs.ErrPermission) {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("homegraph: mapping chmod: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("homegraph: write mapping: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("homegraph: sync mapping: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("homegraph: close mapping: %w", err)
	}
	if err := os.Rename(name, s.Path); err != nil {
		cleanup()
		return fmt.Errorf("homegraph: replace mapping: %w", err)
	}
	return nil
}
