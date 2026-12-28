package stackblueprint

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Trust is per operator across homes. Neither a downloaded workspace nor
// an MCP request can choose a signing key or reset the local high-water mark.
const (
	curatorPath = "blueprint-curator.pem"
	indexPath   = "blueprint-index.json"
)

type indexStore struct {
	tx      *confinedfs.Transaction
	view    confinedfs.View
	key     ed25519.PublicKey
	curator string
}

// Writes and public accepts share this lock. Plain reads, including MCP
// previews, never create a directory, lock or cache entry.
func withIndexStore(exclusive bool, run func(indexStore) error) (returnErr error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	path := filepath.Join(config, "stackkit")
	root, err := confinedfs.Open(path)
	if err != nil {
		return fmt.Errorf("open local blueprint trust at %s: %w", path, err)
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, tx.Close()) }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	info, err := tx.Lstat(".")
	if err != nil {
		return err
	}
	if !operatorControls(info) {
		return errors.New("use the operator account that owns the blueprint trust directory and disallow group or other writes")
	}
	data, info, err := tx.ReadStableBounded(curatorPath, 4096)
	if err != nil {
		return fmt.Errorf("read the operator's pinned %s: %w", curatorPath, err)
	}
	if !operatorControls(info) {
		return errors.New("use the account that owns the pinned curator key, remove group and other write permissions and keep a single hard link to the key file")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 || len(block.Headers) != 0 ||
		!bytes.Equal(bytes.TrimSpace(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), bytes.TrimSpace(pem.EncodeToMemory(block))) {
		return errors.New("expected a single Ed25519 public key in the local curator file")
	}
	value, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := value.(ed25519.PublicKey)
	if err != nil || !ok {
		return errors.New("the curator public key must use Ed25519")
	}
	if exclusive {
		lock, err := tx.TryAcquireOutputLock(indexPath)
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			return errors.New("another public import or gallery refresh is in progress. Try again when it finishes")
		}
		if err != nil {
			return fmt.Errorf("acquire blueprint index lock: %w", err)
		}
		defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	}
	return run(indexStore{tx: tx, view: view, key: key, curator: fmt.Sprintf("sha256:%x", sha256.Sum256(block.Bytes))})
}

func (s indexStore) verify(data []byte, now time.Time) (blueprintIndex, GalleryIndex, error) {
	var signed signedIndex
	if err := parseDocument(data, publicationSchema, "SignedBlueprintIndex", &signed); err != nil {
		return blueprintIndex{}, GalleryIndex{}, errors.New("invalid signed blueprint index")
	}
	canonical, err := resolvedplan.CanonicalJSON(signed.Index)
	if err != nil {
		return blueprintIndex{}, GalleryIndex{}, err
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(signed.Signature)
	if err != nil || !ed25519.Verify(s.key, canonical, signature) {
		return blueprintIndex{}, GalleryIndex{}, errors.New("invalid curator signature over the canonical index. Sign the exact bytes emitted by stackkit blueprint curate")
	}
	gallery, err := signed.Index.gallery(s.curator, now)
	return signed.Index, gallery, err
}

var errNoIndex = errors.New("no local blueprint index. Refresh it before importing a public version")

func (s indexStore) read(now time.Time) (blueprintIndex, GalleryIndex, error) {
	data, info, err := s.tx.ReadStableBounded(indexPath, MaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		return blueprintIndex{}, GalleryIndex{}, errNoIndex
	}
	if err != nil {
		return blueprintIndex{}, GalleryIndex{}, err
	}
	if !operatorControls(info) {
		return blueprintIndex{}, GalleryIndex{}, errors.New("unsafe blueprint index. Check ownership, group and other write permissions and that the file has only one hard link")
	}
	return s.verify(data, now)
}

// Gallery returns local listing trust only. Compatibility and approval need
// the exact source document, the local binding and this release's preview.
func Gallery() (result GalleryIndex, err error) {
	err = withIndexStore(false, func(store indexStore) error {
		_, gallery, e := store.read(time.Now())
		result = gallery
		return e
	})
	return result, err
}

// Refresh verifies a complete index and detached signature before one atomic
// replacement. Only the local listing cache is writable here.
func Refresh(index, signature []byte) (result GalleryIndex, err error) {
	if len(signature) != ed25519.SignatureSize {
		return result, errors.New("expected a raw Ed25519 index signature")
	}
	var proposed blueprintIndex
	if err = parseDocument(index, publicationSchema, "BlueprintIndex", &proposed); err != nil {
		return result, errors.New("invalid blueprint index")
	}
	data, err := json.Marshal(signedIndex{Index: proposed, Signature: base64.StdEncoding.EncodeToString(signature)})
	if err != nil {
		return result, err
	}
	err = withIndexStore(true, func(s indexStore) error {
		now := time.Now()
		next, verified, e := s.verify(data, now)
		if e != nil {
			return e
		}
		if verified.ClockAhead {
			return errors.New("blueprint index was issued in the future. Check the local clock")
		}
		if !verified.Fresh {
			return fmt.Errorf("blueprint index expired at %s (age %ds)", verified.ExpiresAt, verified.AgeSeconds)
		}
		old, previous, e := s.read(now)
		switch {
		case e == nil:
			if e = next.follows(old, previous.Trust); e != nil {
				return e
			}
			if next.Sequence == old.Sequence {
				result = verified
				return nil
			}
		case !errors.Is(e, errNoIndex):
			return e
		}
		if _, e = s.view.WriteAtomic0600(indexPath, data); e != nil {
			return e
		}
		result = verified
		return nil
	})
	return result, err
}

// Submission pairs an attribution with the exact portable document a curator
// is reviewing. Neither field is a path, executable artifact or trusted key.
type Submission struct {
	Record    []byte
	Blueprint Blueprint
}

// Curate prepares the next complete index. Only an external curator signs it.
// Unreviewed material does not become trusted by running this command.
func (p *Previewer) Curate(initial bool, records iter.Seq2[Submission, error], withdraw, revoke []string) ([]byte, error) {
	var next blueprintIndex
	err := withIndexStore(false, func(s indexStore) error {
		now := time.Now().UTC().Truncate(time.Second)
		old, previous, err := s.read(now)
		if initial && errors.Is(err, errNoIndex) {
			old = blueprintIndex{APIVersion: indexAPI, Entries: []indexEntry{}}
		} else if err != nil {
			return err
		} else if initial {
			return errors.New("a trusted index already exists")
		}
		issued := now
		if !previous.ClockAhead && old.IssuedAt > now.Format(time.RFC3339) {
			// A small tolerated skew must not produce a backdated successor.
			issued, err = time.Parse(time.RFC3339, old.IssuedAt)
			if err != nil {
				return err
			}
		}
		next = blueprintIndex{APIVersion: indexAPI, Sequence: old.Sequence + 1, IssuedAt: issued.Format(time.RFC3339), ExpiresAt: issued.Add(maxIndexLifetime).Format(time.RFC3339), Entries: append([]indexEntry{}, old.Entries...)}
		changes := map[string]string{}
		for state, refs := range map[string][]string{publicationWithdrawn: withdraw, publicationRevoked: revoke} {
			for _, digest := range refs {
				if changes[digest] != "" {
					return errors.New("duplicate moderation request")
				}
				changes[digest] = state
			}
		}
		for i, entry := range old.Entries {
			digest, err := resolvedplan.CanonicalSHA256(entry.Publication)
			if err != nil {
				return err
			}
			if state := changes[digest]; state != "" {
				next.Entries[i].State = state
				delete(changes, digest)
			}
		}
		if len(changes) != 0 {
			return errors.New("unknown publication to withdraw or revoke")
		}
		// Read one bounded blueprint at a time. Only its small attribution
		// record survives the check.
		for record, readErr := range records {
			if readErr != nil {
				return readErr
			}
			var pub Publication
			if err := parseDocument(record.Record, publicationSchema, "BlueprintPublication", &pub); err != nil {
				return errors.New("invalid publication record")
			}
			if err := p.admitPublication(record.Blueprint); err != nil {
				return err
			}
			source, err := sourceRef(record.Blueprint)
			if err != nil || source.Digest != pub.BlueprintDigest {
				return errors.New("publication and reviewed blueprint differ")
			}
			next.Entries = append(next.Entries, indexEntry{Publication: pub, State: publicationListed})
		}
		if err := next.follows(old, previous.Trust); err != nil {
			return err
		}
		g, err := next.gallery(s.curator, now)
		if err != nil {
			return err
		}
		return g.checkAdditions(len(old.Entries))
	})
	if err != nil {
		return nil, err
	}
	data, err := resolvedplan.CanonicalJSON(next)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes-256 {
		return nil, errors.New("index too large for a signed document")
	}
	if err := parseDocument(data, publicationSchema, "BlueprintIndex", &blueprintIndex{}); err != nil {
		return nil, err
	}
	return data, nil
}

// checkAdditions prevents a new listing from tying independent choices to
// each other's revocation. A signed history may already contain such aliases.
// Keep reading that history and applying every revocation edge in gallery.
func (g GalleryIndex) checkAdditions(first int) error {
	previous := make(map[string]Listing, len(g.Entries))
	parents := make(map[string]map[string]bool)
	for i, entry := range g.Entries {
		pub := entry.Publication
		content := pub.BlueprintDigest
		// gallery already checked that each parent precedes its children.
		parent := previous[pub.ForkOf]
		previous[entry.Digest] = entry
		if i >= first {
			if entry.Status != publicationListed {
				return errors.New("cannot publish revoked choices")
			}
			if pub.ForkOf != "" && parent.Status != publicationListed {
				return errors.New("cannot fork an unavailable version")
			}
		}

		// An unchanged fork adds no dependency between distinct files.
		// For all other listings compare the direct parent file, including
		// the empty digest for independent publications. Identical siblings
		// are safe. Returning to a grandparent's content would add a cycle.
		from := parent.Publication.BlueprintDigest
		if from == content {
			continue
		}
		if parents[content] == nil {
			parents[content] = make(map[string]bool)
		}
		parents[content][from] = true
		if i >= first && len(parents[content]) > 1 {
			return errors.New("this file already has a different publication lineage. Check the original listing and its parent before reusing the file")
		}
	}
	return nil
}
