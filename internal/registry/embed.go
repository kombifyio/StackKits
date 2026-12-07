package registry

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

// embeddedSnapshotJSON holds the baked-in registry snapshot. The file is
// refreshed from the Git/CUE tree with `stackkit registry bake-from-cue`.
// The file MUST
// exist for the package to compile -- a minimal placeholder is checked in.
//
//go:embed data/registry_snapshot.json
var embeddedSnapshotJSON []byte

var (
	embeddedSnapshotOnce  sync.Once
	embeddedSnapshotCache Snapshot
	embeddedSnapshotErr   error
)

// EmbeddedSnapshot returns a deep-cloned copy of the cached baked-in
// snapshot. The returned value is safe to mutate by the caller.
func EmbeddedSnapshot() (Snapshot, error) {
	embeddedSnapshotOnce.Do(func() {
		var snap Snapshot
		if err := json.Unmarshal(embeddedSnapshotJSON, &snap); err != nil {
			embeddedSnapshotErr = fmt.Errorf("decode embedded registry snapshot: %w", err)
			return
		}
		if snap.SchemaVersion != SnapshotVersion {
			embeddedSnapshotErr = fmt.Errorf(
				"embedded registry snapshot schema version mismatch: got %d, expected %d -- rebuild with `stackkit registry bake-from-cue`",
				snap.SchemaVersion, SnapshotVersion,
			)
			return
		}
		embeddedSnapshotCache = activeProductSnapshot(snap)
	})
	if embeddedSnapshotErr != nil {
		return Snapshot{}, embeddedSnapshotErr
	}
	return cloneSnapshot(embeddedSnapshotCache), nil
}

func cloneAppVendor(v *AppVendor) *AppVendor {
	if v == nil {
		return nil
	}
	cp := *v
	cp.Support = slices.Clone(v.Support)
	return &cp
}

func cloneSnapshot(src Snapshot) Snapshot {
	dst := src
	if src.Tools != nil {
		dst.Tools = make([]Tool, len(src.Tools))
		for i, t := range src.Tools {
			t.Tags = slices.Clone(t.Tags)
			dst.Tools[i] = t
		}
	}
	if src.Services != nil {
		dst.Services = make([]Service, len(src.Services))
		for i, s := range src.Services {
			s.Alternatives = slices.Clone(s.Alternatives)
			s.LegacyAliases = slices.Clone(s.LegacyAliases)
			s.Clients = slices.Clone(s.Clients)
			s.Vendor = cloneAppVendor(s.Vendor)
			dst.Services[i] = s
		}
	}
	if src.Applications != nil {
		dst.Applications = make([]Application, len(src.Applications))
		for i, a := range src.Applications {
			a.Clients = slices.Clone(a.Clients)
			a.Vendor = cloneAppVendor(a.Vendor)
			dst.Applications[i] = a
		}
	}
	if src.Modules != nil {
		dst.Modules = make([]Module, len(src.Modules))
		for i, m := range src.Modules {
			m.SupportedContexts = slices.Clone(m.SupportedContexts)
			dst.Modules[i] = m
		}
	}
	if src.StackKits != nil {
		dst.StackKits = make([]StackKit, len(src.StackKits))
		for i, k := range src.StackKits {
			k.Layers = slices.Clone(k.Layers)
			k.Modules = slices.Clone(k.Modules)
			if k.ServiceSelections != nil {
				sels := make([]StackKitServiceSelection, len(k.ServiceSelections))
				for j, sel := range k.ServiceSelections {
					sel.AlternativeModuleSlugs = slices.Clone(sel.AlternativeModuleSlugs)
					sels[j] = sel
				}
				k.ServiceSelections = sels
			}
			k.SpecProfiles = slices.Clone(k.SpecProfiles)
			if k.ToolConfigs != nil {
				cfgs := make([]StackKitToolConfig, len(k.ToolConfigs))
				for j, cfg := range k.ToolConfigs {
					cfg.Config = bytes.Clone(cfg.Config)
					cfgs[j] = cfg
				}
				k.ToolConfigs = cfgs
			}
			dst.StackKits[i] = k
		}
	}
	dst.ServiceGroups = slices.Clone(src.ServiceGroups)
	if src.ToolDefaultConfigs != nil {
		dst.ToolDefaultConfigs = make([]ToolDefaultConfig, len(src.ToolDefaultConfigs))
		for i, cfg := range src.ToolDefaultConfigs {
			cfg.Config = bytes.Clone(cfg.Config)
			dst.ToolDefaultConfigs[i] = cfg
		}
	}
	return dst
}

// EmbeddedSnapshotBytes returns the raw JSON bytes of the baked-in
// snapshot. Useful for `registry info` which prints them verbatim.
func EmbeddedSnapshotBytes() []byte {
	out := make([]byte, len(embeddedSnapshotJSON))
	copy(out, embeddedSnapshotJSON)
	return out
}
