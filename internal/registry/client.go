package registry

import (
	"context"
	"fmt"

	"github.com/kombifyio/stackkits/internal/productkits"
)

// Client abstracts the public, embedded registry read path.
type Client interface {
	Source() string
	Snapshot(ctx context.Context) (Snapshot, error)

	// Tool / Module / StackKit return the matching entry or
	// ErrNotFound when the slug is unknown to the registry.
	Tool(ctx context.Context, slug string) (Tool, error)
	Module(ctx context.Context, slug string) (Module, error)
	StackKit(ctx context.Context, slug string) (StackKit, error)
}

// ErrNotFound signals an unknown slug. Callers use errors.Is.
var ErrNotFound = fmt.Errorf("registry: not found")

// activeProductSnapshot removes legacy migration-only rows at the client
// boundary. Legacy snapshots may retain such a row during controlled cleanup
// window, but CLI discovery and generated product views must never expose it.
func activeProductSnapshot(snap Snapshot) Snapshot {
	active := make([]StackKit, 0, len(snap.StackKits))
	for _, stackkit := range snap.StackKits {
		if !productkits.IsActive(stackkit.Slug) {
			continue
		}
		active = append(active, stackkit)
	}
	snap.StackKits = active
	return snap
}

// EmbeddedClient serves the baked-in snapshot. It is the OSS default and
// only registry backend linked into public builds.
type EmbeddedClient struct {
	snap Snapshot
	err  error
}
