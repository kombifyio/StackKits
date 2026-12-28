package stackblueprint

import (
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	publicationSchema    = "foundation/blueprint_publication.cue"
	publicationAPI       = "stackkit.blueprint-publication/v1"
	indexAPI             = "stackkit.blueprint-index/v1"
	trustPolicy          = "stackkit.blueprint-trust/v1"
	maxIndexLifetime     = 7 * 24 * time.Hour
	maxIssueSkew         = time.Minute
	publicationListed    = "listed"
	publicationRevoked   = "revoked"
	publicationWithdrawn = "withdrawn"
)

// Publication identifies a single release of a configuration. Its publisher
// is an attribution vouched for by the curator who signs the index.
type Publication struct {
	APIVersion      string `json:"apiVersion"`
	Publisher       string `json:"publisher"`
	ID              string `json:"id"`
	Version         string `json:"version"`
	License         string `json:"license"`
	BlueprintDigest string `json:"blueprintDigest"`
	ForkOf          string `json:"forkOf,omitempty"`
}

func (p Publication) name() string { return p.Publisher + "/" + p.ID + "@" + p.Version }

// Publish prepares a canonical record for review. Only the curator can
// include that record in the index. This operation never signs or uploads.
func (p *Previewer) Publish(document Blueprint, publisher, id, version, license, parent string) ([]byte, error) {
	if err := p.admitPublication(document); err != nil {
		return nil, err
	}
	source, err := sourceRef(document)
	if err != nil {
		return nil, err
	}
	record := Publication{APIVersion: publicationAPI, Publisher: publisher, ID: id, Version: version, License: license, BlueprintDigest: source.Digest, ForkOf: parent}
	data, err := resolvedplan.CanonicalJSON(record)
	if err != nil {
		return nil, err
	}
	if err := parseDocument(data, publicationSchema, "BlueprintPublication", &Publication{}); err != nil {
		return nil, err
	}
	if parent != "" {
		gallery, err := Gallery()
		if err != nil {
			return nil, err
		}
		previous, err := gallery.lookup(parent)
		if err != nil {
			return nil, err
		}
		if previous.Status != publicationListed {
			return nil, fmt.Errorf("cannot fork a %s publication", previous.Status)
		}
		if err := record.checkParent(previous.Publication); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// A public version cannot smuggle new catalog facts or turn a recorded
// interest into an installable workload.
func (p *Previewer) admitPublication(document Blueprint) error {
	// A release may explicitly admit earlier catalogs without translating
	// the document. Anything requiring an edit needs its own fresh export.
	steps, known := p.migrationsFrom(document.CatalogDigest)
	if !known {
		return errors.New("this release has no migration from the source catalog")
	}
	for _, step := range steps {
		if len(step.Rename)+len(step.Split)+len(step.Retire) != 0 {
			return errors.New("export the migrated configuration before publishing it")
		}
	}
	data, err := resolvedplan.CanonicalJSON(document)
	if err != nil {
		return err
	}
	if _, err := Parse(data); err != nil {
		return errors.New("publication requires a valid portable blueprint")
	}
	c := compilation{Previewer: p, input: PreviewInput{Blueprint: document}}
	if err := c.admitCatalogFacts(); err != nil {
		return err
	}
	if c.blocked() {
		return errors.New("a publication must use only choices from the released catalog")
	}
	if !installableChoices(document) {
		return errors.New("select at least one released application and no recorded interests")
	}
	return nil
}

func installableChoices(document Blueprint) bool {
	selected := false
	for _, group := range document.Groups {
		for _, w := range group.Workloads {
			if w.Choice == nil {
				continue
			}
			if w.Alternatives[w.Choice.Alternative].Realization != "install" {
				return false
			}
			selected = true
		}
	}
	return selected
}

func (p Publication) checkParent(parent Publication) error {
	if parent.Publisher == p.Publisher && parent.ID == p.ID {
		return errors.New("a fork needs its own publisher or configuration ID")
	}
	if parent.License == "CC-BY-SA-4.0" && p.License != parent.License {
		return errors.New("a share-alike fork must retain the parent license")
	}
	if parent.License != "CC0-1.0" && p.License == "CC0-1.0" {
		return errors.New("a fork cannot discard its parent's attribution requirements")
	}
	return nil
}

type indexEntry struct {
	Publication Publication `json:"publication"`
	State       string      `json:"state"`
}

type blueprintIndex struct {
	APIVersion string       `json:"apiVersion"`
	Sequence   int64        `json:"sequence"`
	IssuedAt   string       `json:"issuedAt"`
	ExpiresAt  string       `json:"expiresAt"`
	Entries    []indexEntry `json:"entries"`
}

type signedIndex struct {
	Index     blueprintIndex `json:"index"`
	Signature string         `json:"signature"`
}

// Provenance is the stable part of a public approval. Trust age and the
// current index are inspected again on every use, never frozen in a receipt.
type Provenance struct {
	Policy      string      `json:"policy"`
	Curator     string      `json:"curator"`
	Digest      string      `json:"digest"`
	Publication Publication `json:"publication"`
}

type Listing struct {
	Provenance
	State  string `json:"state"`
	Status string `json:"status"`
}

type Trust struct {
	Sequence   int64  `json:"sequence"`
	IssuedAt   string `json:"issuedAt"`
	ExpiresAt  string `json:"expiresAt"`
	AgeSeconds int64  `json:"ageSeconds"`
	Fresh      bool   `json:"fresh"`
	ClockAhead bool   `json:"clockAhead,omitempty"`
}

type GalleryIndex struct {
	Trust
	Entries []Listing `json:"entries"`
}

type PublicationReview struct {
	Trust
	Listing
	Ancestors []Publication `json:"ancestors,omitempty"`
}

var errPublicationAbsent = errors.New("publication absent from the trusted index")

func (g GalleryIndex) lookup(digest string) (*PublicationReview, error) {
	// Each ancestor precedes its child. Resolve the chain in one backwards
	// pass without duplicating it in every listing or accepting external URLs.
	var review *PublicationReview
	for i := len(g.Entries) - 1; i >= 0; i-- {
		item := g.Entries[i]
		if item.Digest != digest {
			continue
		}
		if review == nil {
			review = &PublicationReview{Trust: g.Trust, Listing: item}
		} else {
			review.Ancestors = append(review.Ancestors, item.Publication)
		}
		digest = item.Publication.ForkOf
		if digest == "" {
			return review, nil
		}
	}
	return nil, errPublicationAbsent
}

// Entries retain their positions and identity, including tombstones. A
// parent must already exist, keeping ancestry acyclic and bounded.
func (idx blueprintIndex) gallery(curator string, now time.Time) (GalleryIndex, error) {
	var result GalleryIndex
	issued, err := time.Parse(time.RFC3339, idx.IssuedAt)
	if err != nil || issued.UTC().Format(time.RFC3339) != idx.IssuedAt {
		return result, errors.New("invalid blueprint index issue time")
	}
	expires, err := time.Parse(time.RFC3339, idx.ExpiresAt)
	if err != nil || expires.UTC().Format(time.RFC3339) != idx.ExpiresAt || !expires.After(issued) || expires.Sub(issued) > maxIndexLifetime {
		return result, errors.New("invalid blueprint index lifetime")
	}
	// A corrected local clock can put a previously accepted issue time in
	// the future. Preserve its signed history but grant no fresh public use.
	ahead := issued.After(now.Add(maxIssueSkew))
	result.Trust = Trust{Sequence: idx.Sequence, IssuedAt: idx.IssuedAt, ExpiresAt: idx.ExpiresAt,
		AgeSeconds: max(0, int64(now.Sub(issued)/time.Second)), Fresh: !ahead && now.Before(expires), ClockAhead: ahead}
	result.Entries = make([]Listing, 0, len(idx.Entries))
	children := map[string][]string{}
	var queue []string
	names := map[string]bool{}
	parents := map[string]Publication{}
	for _, e := range idx.Entries {
		pub := e.Publication
		if names[pub.name()] {
			return result, errors.New("duplicate blueprint publication version")
		}
		names[pub.name()] = true
		digest, err := resolvedplan.CanonicalSHA256(pub)
		if err != nil {
			return result, err
		}
		item := Listing{Provenance: Provenance{Policy: trustPolicy, Curator: curator, Digest: digest, Publication: pub}, State: e.State, Status: e.State}
		if pub.ForkOf != "" {
			ancestor, ok := parents[pub.ForkOf]
			if !ok {
				return result, errors.New("unknown or forward blueprint parent")
			}
			if err := pub.checkParent(ancestor); err != nil {
				return result, err
			}
			children[ancestor.BlueprintDigest] = append(children[ancestor.BlueprintDigest], pub.BlueprintDigest)
		}
		if e.State == publicationRevoked {
			queue = append(queue, pub.BlueprintDigest)
		}
		parents[digest] = pub
		result.Entries = append(result.Entries, item)
	}
	// A republished copy of a revoked fork can appear before that fork.
	// Follow content digests to a fixed point, including cycles of aliases.
	denied := map[string]bool{}
	for len(queue) > 0 {
		digest := queue[0]
		queue = queue[1:]
		if !denied[digest] {
			denied[digest] = true
			queue = append(queue, children[digest]...)
		}
	}
	for i := range result.Entries {
		item := &result.Entries[i]
		if denied[item.Publication.BlueprintDigest] {
			item.Status = publicationRevoked
		} else if !result.Fresh && item.Status == publicationListed {
			item.Status = "stale"
		}
	}
	return result, nil
}

func (next blueprintIndex) follows(old blueprintIndex, prior Trust) error {
	if next.Sequence < old.Sequence || (!prior.ClockAhead && next.IssuedAt < old.IssuedAt) || len(next.Entries) < len(old.Entries) {
		return errors.New("blueprint index would roll back history")
	}
	if next.Sequence == old.Sequence {
		a, err := resolvedplan.CanonicalSHA256(next)
		if err != nil {
			return err
		}
		b, err := resolvedplan.CanonicalSHA256(old)
		if err != nil {
			return err
		}
		if a != b {
			return errors.New("same blueprint index sequence has different contents")
		}
		return nil
	}
	for i, prev := range old.Entries {
		entry := next.Entries[i]
		if entry.Publication != prev.Publication {
			return fmt.Errorf("cannot rewrite publication %s", prev.Publication.name())
		}
		if prev.State == publicationRevoked && entry.State != publicationRevoked || prev.State == publicationWithdrawn && entry.State == publicationListed {
			return fmt.Errorf("cannot restore %s publication %s", prev.State, prev.Publication.name())
		}
	}
	return nil
}
