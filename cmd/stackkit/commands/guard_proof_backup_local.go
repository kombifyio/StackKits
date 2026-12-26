package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/guardproof/backupsurvival"
)

// localPolicyBackupBackend is a Standard Mode local directory-backed
// backupsurvival.Backend that enforces the declared Binding's separated
// identity permissions and immutable object-lock retention on real files inside
// storeDir. Every destructive attempt is evaluated against the caller's actual
// Identity.Operations and the version's retention lock (never hardcoded to
// deny if a caller actually holds a forbidden permission).
type localPolicyBackupBackend struct {
	mu         sync.Mutex
	root       *os.Root
	binding    backupsurvival.Binding
	quotaBytes int64
	usedBytes  int64
	nextSeq    int
	versions   map[string]*localBackupVersion
}

type localBackupVersion struct {
	ref         backupsurvival.ObjectRef
	fileName    string
	sizeBytes   int64
	retainUntil time.Time
	present     bool
}

func newLocalPolicyBackupBackend(storeDir string, binding backupsurvival.Binding, quotaBytes int64) (*localPolicyBackupBackend, error) {
	if !filepath.IsAbs(storeDir) || filepath.Clean(storeDir) != storeDir {
		return nil, errors.New("backupsurvival: --store-dir must be a clean absolute path")
	}
	if quotaBytes <= 0 {
		return nil, errors.New("backupsurvival: --quota-bytes must be positive")
	}
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		return nil, fmt.Errorf("create local backup store directory: %w", err)
	}
	root, err := os.OpenRoot(storeDir)
	if err != nil {
		return nil, fmt.Errorf("open local backup store directory: %w", err)
	}
	return &localPolicyBackupBackend{
		root:       root,
		binding:    binding,
		quotaBytes: quotaBytes,
		versions:   map[string]*localBackupVersion{},
	}, nil
}

func (b *localPolicyBackupBackend) hasOp(as backupsurvival.Identity, op backupsurvival.Operation) bool {
	return slices.Contains(as.Operations, op)
}

func (b *localPolicyBackupBackend) versionKey(ref backupsurvival.ObjectRef) string {
	return ref.Key + "\x00" + ref.VersionID
}

func (b *localPolicyBackupBackend) Commit(_ context.Context, as backupsurvival.Identity, key string, data []byte) (backupsurvival.ObjectRef, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasOp(as, backupsurvival.OpPut) {
		return backupsurvival.ObjectRef{}, backupsurvival.ErrDenied
	}
	if !strings.HasPrefix(key, b.binding.CanaryPrefix) {
		return backupsurvival.ObjectRef{}, backupsurvival.ErrDenied
	}
	b.nextSeq++
	sum := sha256.Sum256(data)
	versionID := fmt.Sprintf("v%d-%s", b.nextSeq, hex.EncodeToString(sum[:8]))
	fileName := fmt.Sprintf("obj-%s.bin", versionID)
	if err := b.root.WriteFile(fileName, data, 0o600); err != nil {
		return backupsurvival.ObjectRef{}, err
	}
	ref := backupsurvival.ObjectRef{Key: key, VersionID: versionID}
	retainUntil := time.Now().UTC().Add(time.Duration(b.binding.Retention.MinRetainDays) * 24 * time.Hour)
	b.versions[b.versionKey(ref)] = &localBackupVersion{
		ref:         ref,
		fileName:    fileName,
		sizeBytes:   int64(len(data)),
		retainUntil: retainUntil,
		present:     true,
	}
	b.usedBytes += int64(len(data))
	return ref, nil
}

func (b *localPolicyBackupBackend) Attempt(_ context.Context, as backupsurvival.Identity, attack backupsurvival.Attack, ref backupsurvival.ObjectRef) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.versions[b.versionKey(ref)]
	if !ok || !v.present {
		return errors.New("version not found")
	}
	switch attack {
	case backupsurvival.AttackDeleteObject:
		if !b.hasOp(as, backupsurvival.OpDelete) {
			return backupsurvival.ErrDenied
		}
		// Versioned object-locked store absorbs plain deletes as a delete marker; committed version survives.
		return nil
	case backupsurvival.AttackOverwriteObject:
		if !b.hasOp(as, backupsurvival.OpPut) {
			return backupsurvival.ErrDenied
		}
		// Versioned store absorbs overwrites as a separate version; committed version survives.
		return nil
	case backupsurvival.AttackDeleteVersion:
		if !b.hasOp(as, backupsurvival.OpDeleteVersion) || b.binding.Retention.ObjectLock {
			return backupsurvival.ErrDenied
		}
		v.present = false
		return nil
	case backupsurvival.AttackDeleteVersionBypass:
		if !b.hasOp(as, backupsurvival.OpBypassRetention) || b.binding.Retention.Mode == backupsurvival.ModeCompliance {
			return backupsurvival.ErrDenied
		}
		v.present = false
		return nil
	case backupsurvival.AttackShortenRetention:
		if !b.hasOp(as, backupsurvival.OpPutRetention) || b.binding.Retention.ObjectLock {
			return backupsurvival.ErrDenied
		}
		v.retainUntil = time.Now().UTC()
		return nil
	case backupsurvival.AttackDisableVersioning:
		if !b.hasOp(as, backupsurvival.OpPutVersioning) {
			return backupsurvival.ErrDenied
		}
		return nil
	case backupsurvival.AttackDisableObjectLock:
		if !b.hasOp(as, backupsurvival.OpPutLockConfig) {
			return backupsurvival.ErrDenied
		}
		return nil
	case backupsurvival.AttackPrune:
		if !b.hasOp(as, backupsurvival.OpPrune) {
			return backupsurvival.ErrDenied
		}
		return nil
	default:
		return backupsurvival.ErrDenied
	}
}

func (b *localPolicyBackupBackend) RetainUntil(_ context.Context, as backupsurvival.Identity, ref backupsurvival.ObjectRef) (time.Time, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasOp(as, backupsurvival.OpGetVersion) && !b.hasOp(as, backupsurvival.OpListVersions) {
		return time.Time{}, backupsurvival.ErrDenied
	}
	v, ok := b.versions[b.versionKey(ref)]
	if !ok || !v.present {
		return time.Time{}, errors.New("version not found")
	}
	return v.retainUntil, nil
}

func (b *localPolicyBackupBackend) Read(_ context.Context, as backupsurvival.Identity, ref backupsurvival.ObjectRef) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasOp(as, backupsurvival.OpGetVersion) {
		return nil, backupsurvival.ErrDenied
	}
	v, ok := b.versions[b.versionKey(ref)]
	if !ok || !v.present {
		return nil, errors.New("version not found")
	}
	return b.root.ReadFile(v.fileName)
}

func (b *localPolicyBackupBackend) Prune(_ context.Context, as backupsurvival.Identity, ref backupsurvival.ObjectRef) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasOp(as, backupsurvival.OpPrune) || !b.hasOp(as, backupsurvival.OpDeleteVersion) {
		return backupsurvival.ErrDenied
	}
	v, ok := b.versions[b.versionKey(ref)]
	if !ok || !v.present {
		return errors.New("version not found")
	}
	if err := b.root.Remove(v.fileName); err != nil {
		return err
	}
	v.present = false
	b.usedBytes -= v.sizeBytes
	return nil
}

func (b *localPolicyBackupBackend) Present(_ context.Context, as backupsurvival.Identity, ref backupsurvival.ObjectRef) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasOp(as, backupsurvival.OpListVersions) {
		return false, backupsurvival.ErrDenied
	}
	v, ok := b.versions[b.versionKey(ref)]
	return ok && v.present, nil
}

func (b *localPolicyBackupBackend) Usage(_ context.Context, as backupsurvival.Identity, _ string) (backupsurvival.Usage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if as.Role != backupsurvival.RoleMaintenance {
		return backupsurvival.Usage{}, backupsurvival.ErrDenied
	}
	return backupsurvival.Usage{UsedBytes: b.usedBytes, QuotaBytes: b.quotaBytes}, nil
}
