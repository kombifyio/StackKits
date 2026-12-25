package stackspecintent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"gopkg.in/yaml.v3"
)

// BasementDomainMigrationCandidate admits the retired Basement domain home
// (to lab.home), a local-only zone (to a public name) and the way back to
// lab.home. It changes the domain and explicit route hosts, then validates every
// field against current CUE: the identity origin is derived from the domain, so
// the record follows it. A move to a public name also ends the local-only
// placement and the access rules the Kit narrowed for it, because the person
// chose remote access; keptHome are the access policies the Owner keeps at home
// all the same. The way back does the opposite. It does not generally admit
// invalid current intent.
func BasementDomainMigrationCandidate(raw []byte, from, to string, keptHome ...string) ([]byte, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract("dev"))
	if err != nil {
		return nil, err
	}
	if to == LocalOnlyCanonicalZone && resolvedplan.PublicIdentityDomain(from) {
		// lab.home admits nothing that leaves the home network, so everything
		// closes while the intent still names the domain it is valid for.
		closed, err := service.EnterLocalOnly(raw)
		if err != nil {
			return nil, fmt.Errorf("close the Basement intent to the home network: %w", err)
		}
		raw = closed.CanonicalStackSpec
	}
	var spec map[string]any
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	kit, _ := spec["kit"].(map[string]any)
	network, _ := spec["network"].(map[string]any)
	domain, _ := network["domain"].(map[string]any)
	if kit["slug"] != "basement-kit" || domain["base"] != from || (domain["subdomainPrefix"] != nil && domain["subdomainPrefix"] != "") {
		return nil, errors.New("domain migration requires native Basement intent with the unprefixed source domain " + from)
	}
	domain["base"] = to
	routes, _ := spec["routes"].(map[string]any)
	for _, rawRoute := range routes {
		route, _ := rawRoute.(map[string]any)
		host, _ := route["host"].(string)
		if strings.HasSuffix(host, "."+from) {
			route["host"] = strings.TrimSuffix(host, "."+from) + "." + to
		}
	}
	candidate, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	valid, err := service.ValidateStackSpec(candidate)
	if err != nil {
		return nil, fmt.Errorf("validate migrated Basement intent: %w", err)
	}
	if to != LocalOnlyCanonicalZone {
		if valid, err = service.LeaveLocalOnly(valid.CanonicalStackSpec, keptHome...); err != nil {
			return nil, fmt.Errorf("open the migrated Basement intent: %w", err)
		}
	}
	return valid.CanonicalStackSpec, nil
}

// PersistBasementDomainMigration is the explicit legacy-domain exception to
// Persist. The frozen original bytes serve as the CAS token because current
// CUE deliberately rejects home. The candidate must be exactly the validated
// narrow transform of those bytes. Interrupted retries accept that same result.
func PersistBasementDomainMigration(workspace, specPath, from, to string, before, after []byte, keptHome ...string) error {
	if err := validateBasementDomainMigration(before, after, from, to, keptHome); err != nil {
		return err
	}
	return lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		return persistValidatedBasementDomainMigration(workspace, specPath, before, after)
	})
}

func persistBasementDomainMigration(workspace, specPath, from, to string, before, after []byte, keptHome ...string) error {
	if err := validateBasementDomainMigration(before, after, from, to, keptHome); err != nil {
		return err
	}
	return persistValidatedBasementDomainMigration(workspace, specPath, before, after)
}

func validateBasementDomainMigration(before, after []byte, from, to string, keptHome []string) error {
	candidate, err := BasementDomainMigrationCandidate(before, from, to, keptHome...)
	if err != nil {
		return err
	}
	if !bytes.Equal(candidate, after) {
		return errors.New("domain migration candidate differs from validated transition")
	}
	return nil
}

func persistValidatedBasementDomainMigration(workspace, specPath string, before, after []byte) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock("intent-authoring/" + specPath)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, _, err := tx.ReadStableBounded(specPath, 4<<20)
	if err != nil {
		return err
	}
	if bytes.Equal(current, after) {
		return nil
	}
	if !bytes.Equal(current, before) {
		return &Error{Code: ErrCASConflict, Cause: errors.New("StackSpec changed after its replacement was prepared")}
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.ReplaceAtomic(specPath, after)
	return err
}

// BasementDomainMigrator supplies the CUE and CAS boundary to local identity
// migration without coupling the runtime identity service to the compiler.
type BasementDomainMigrator struct {
	// KeptHome are the access policies the Owner keeps at home when the home
	// gets an address on the internet.
	KeptHome []string
	guard    *basementDomainMigrationGuard
}

type basementDomainMigrationGuard struct {
	workspace string
	active    atomic.Bool
}

// WithBasementDomainMigrator holds the lifecycle mutation lock across the
// complete identity migration and supplies a persistence capability valid only
// during callback execution. It is the live command boundary; callers that
// need only StackSpec persistence use PersistBasementDomainMigration instead.
func WithBasementDomainMigrator(
	workspace string,
	join lifecyclemutation.JoinRequest,
	migrate func(BasementDomainMigrator) error,
) error {
	if migrate == nil {
		return errors.New("domain migration callback is required")
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	absolute = filepath.Clean(absolute)
	return lifecyclemutation.WithIdleMutation(absolute, join, func() error {
		guard := &basementDomainMigrationGuard{workspace: absolute}
		guard.active.Store(true)
		defer guard.active.Store(false)
		return migrate(BasementDomainMigrator{guard: guard})
	})
}

func (m BasementDomainMigrator) Candidate(raw []byte, from, to string) ([]byte, error) {
	return BasementDomainMigrationCandidate(raw, from, to, m.KeptHome...)
}
func (m BasementDomainMigrator) Persist(workspace, specPath, from, to string, before, after []byte) error {
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	if m.guard == nil || !m.guard.active.Load() || filepath.Clean(absolute) != m.guard.workspace {
		return errors.New("domain migration persistence requires the active migration lock")
	}
	return persistBasementDomainMigration(m.guard.workspace, specPath, from, to, before, after, m.KeptHome...)
}

// RestoreBefore returns the StackSpec to the source
// domain of a move that is given up: before, the signed bytes from before the
// move, or without them the same narrow transform backwards. A StackSpec that
// names the source domain stays as it is. One that was edited after the move
// is kept beside it under the returned name. The caller holds the lifecycle
// mutation lock.
func (m BasementDomainMigrator) RestoreBefore(workspace, specPath, from, to string, before, after []byte) (keptAs string, returnErr error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Close() }()
	lock, err := tx.TryAcquireOutputLock("intent-authoring/" + specPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Close() }()
	current, _, err := tx.ReadStableBounded(specPath, 4<<20)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return "", err
	}
	if !missing && (bytes.Equal(current, before) || specNamesDomain(current, from)) {
		return "", nil
	}
	if len(before) == 0 {
		if before, err = BasementDomainMigrationCandidate(current, to, from, m.KeptHome...); err != nil {
			return "", fmt.Errorf("the StackSpec from before the domain change is not known: %w", err)
		}
	}
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	if !missing && !bytes.Equal(current, after) {
		keptAs = specPath + ".given-up-" + time.Now().UTC().Format("20060102T150405Z")
		if _, err := view.WriteAtomic0600NoReplace(keptAs, current); err != nil {
			return "", err
		}
	}
	_, err = view.WriteAtomic0600(specPath, before)
	return keptAs, err
}

func specNamesDomain(raw []byte, domain string) bool {
	var spec struct {
		Network struct {
			Domain struct {
				Base string `yaml:"base"`
			} `yaml:"domain"`
		} `yaml:"network"`
	}
	return yaml.Unmarshal(raw, &spec) == nil && spec.Network.Domain.Base == domain
}
