package localevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	basementLANRebindJournalPath = ".stackkit/custody/basement-lan-rebind.json"
	basementLANRebindBackupDir   = ".stackkit/custody/backups"
)

type lanRebindJournal struct {
	From      string                         `json:"from"`
	To        string                         `json:"to"`
	Files     map[string]domainMigrationFile `json:"files"`
	Signature OwnerPolicyStateSignature      `json:"signature"`
}

// RebindBasementLANAddress re-issues the LAN resolver record of an established
// Basement runtime custody for a new site address, for a server that was moved
// to another network. Only the A record, its file MAC and the signed manifest
// change: users, secrets, certificate authorities and volumes stay as issued.
//
// The previous record and manifest are kept below .stackkit/custody/backups,
// and a signed private journal makes a partial write replayable, exactly as
// MigrateBasementRuntimeDomain does for the domain. The caller holds the
// lifecycle mutation session. changed is false when the record already holds
// address.
func RebindBasementLANAddress(workspaceRoot string, address netip.Addr) (previous netip.Addr, changed bool, err error) {
	address = address.Unmap()
	_, err = withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, view confinedfs.View) (bool, error) {
		// A rebind that was broken off is finished first. It may name another
		// address than this one.
		if BasementLANRebindOpen(workspaceRoot) {
			changed = true
			if err := finishOpenBasementLANRebind(workspaceRoot, tx, view); err != nil {
				return false, err
			}
		}
		journal, recorded, prepared, prepareErr := prepareBasementLANRebind(workspaceRoot, tx, view, address)
		previous = recorded
		if prepareErr != nil || !prepared {
			return false, prepareErr
		}
		raw, marshalErr := json.Marshal(journal)
		if marshalErr != nil {
			return false, marshalErr
		}
		if _, writeErr := view.WriteAtomic0600(basementLANRebindJournalPath, raw); writeErr != nil {
			return false, writeErr
		}
		if _, syncErr := tx.SyncDirectory(".stackkit/custody"); syncErr != nil {
			return false, syncErr
		}
		changed = true
		return false, finishBasementLANRebind(workspaceRoot, tx, view, journal)
	})
	return previous, changed, err
}

// ErrBasementLANRebindOpen says that the signing of the name service's address
// was broken off. Until it is finished its record is neither the old nor the new
// one.
var ErrBasementLANRebindOpen = errors.New("the signing of this server's address for the name service of this homelab was broken off and is not finished; finish it with: stackkit network rebind --yes")

// errBasementRuntimeInputAbsent is a runtime custody that never had this input.
var errBasementRuntimeInputAbsent = errors.New("localevidence: runtime input is absent from verified custody")

// BasementLANRebindOpen reports a rebind that was broken off before its end, or
// whose journal cannot be looked at.
func BasementLANRebindOpen(workspaceRoot string) bool {
	path, err := confinedCustodyPath(workspaceRoot, basementLANRebindJournalPath)
	if err != nil {
		return false
	}
	_, err = os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// FinishBasementLANRebind finishes a rebind that was broken off, for the address
// it was begun for. The caller holds the lifecycle mutation session.
func FinishBasementLANRebind(workspaceRoot string) error {
	if !BasementLANRebindOpen(workspaceRoot) {
		return nil
	}
	_, err := withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, view confinedfs.View) (bool, error) {
		return false, finishOpenBasementLANRebind(workspaceRoot, tx, view)
	})
	return err
}

// finishOpenBasementLANRebind finishes a broken-off signing from its journal. A
// journal that is damaged, or whose files were signed again since, cannot do
// that; then the signed files themselves decide.
func finishOpenBasementLANRebind(root string, tx *confinedfs.Transaction, view confinedfs.View) error {
	journal, err := loadBasementLANRebind(root, tx)
	if err == nil {
		err = finishBasementLANRebind(root, tx, view, journal)
	}
	if err == nil {
		return nil
	}
	if settleErr := settleDamagedLANRebind(root, tx, view); settleErr != nil {
		return errors.Join(err, settleErr)
	}
	return nil
}

// settleDamagedLANRebind leaves the record and the manifest signed and matching
// each other without the journal, and keeps that journal beside the backups. Two
// files that verify stand as they are. Otherwise the newest backup, which every
// signing writes before its journal, takes their place if it verifies with all
// other files. If neither does, both files and the journal stay. Which address
// the record names then is for the caller to compare; nothing is assumed here.
func settleDamagedLANRebind(root string, tx *confinedfs.Transaction, view confinedfs.View) error {
	aside := basementLANRebindBackupDir + "/lan-rebind-damaged-" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
	if err := tx.MkdirAll(aside, 0o700); err != nil {
		return err
	}
	if _, err := LoadBasementRuntimeCustody(root); err != nil {
		if err := restoreLANRebindBackup(root, tx, view, aside); err != nil {
			return fmt.Errorf("localevidence: the record of the name service and its manifest do not match, and the saved copies cannot replace them: %w", err)
		}
	}
	moved, err := tx.RenameHeld(basementLANRebindJournalPath, aside+"/journal.json")
	if err != nil {
		return err
	}
	if !moved {
		return errors.New("localevidence: the damaged journal of the LAN address rebind could not be set aside")
	}
	_, err = tx.SyncDirectory(".stackkit/custody")
	return err
}

func restoreLANRebindBackup(root string, tx *confinedfs.Transaction, view confinedfs.View, aside string) error {
	entries, err := tx.Walk(basementLANRebindBackupDir)
	if err != nil {
		return err
	}
	newest := ""
	for _, entry := range entries {
		// The names end in a nanosecond count of equal length.
		stamp, ok := strings.CutPrefix(entry.Path, basementLANRebindBackupDir+"/lan-rebind-")
		if ok && entry.Info.IsDir() && strings.Trim(stamp, "0123456789") == "" && entry.Path > newest {
			newest = entry.Path
		}
	}
	if newest == "" {
		return errors.New("there is no saved copy")
	}
	files := []struct{ saved, path string }{
		{"a-records.conf", basementRuntimeCustodyRelDir + "/" + lanDNSRecordsPath},
		{"manifest.json", basementRuntimeCustodyRelDir + "/" + basementRuntimeManifestRelPath},
	}
	before, saved := make([][]byte, len(files)), make([][]byte, len(files))
	for i, file := range files {
		if saved[i], _, err = tx.ReadStableBounded(newest+"/"+file.saved, 1<<20); err != nil {
			return err
		}
		if before[i], _, err = tx.ReadStableBounded(file.path, 1<<20); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if before[i] != nil {
			if _, err := view.WriteAtomic0600(aside+"/"+file.saved, before[i]); err != nil {
				return err
			}
		}
	}
	for i, file := range files {
		if _, err := view.WriteAtomic0600(file.path, saved[i]); err != nil {
			return err
		}
	}
	if _, err := LoadBasementRuntimeCustody(root); err != nil {
		for i, file := range files {
			if before[i] != nil {
				if _, writeErr := view.WriteAtomic0600(file.path, before[i]); writeErr != nil {
					err = errors.Join(err, writeErr)
				}
			}
		}
		return err
	}
	return nil
}

// BasementLANRecord returns the address the name service of this home is signed
// for, or "" when the home has no such record. A broken-off signing and a record
// that cannot be read are errors, never a missing record.
func BasementLANRecord(workspaceRoot string) (string, error) {
	if BasementLANRebindOpen(workspaceRoot) {
		return "", ErrBasementLANRebindOpen
	}
	address, err := BasementLANDNSResolverAddress(workspaceRoot)
	switch {
	case errors.Is(err, errBasementRuntimeInputAbsent):
		return "", nil
	case errors.Is(err, ErrBasementRuntimeCustodyMissing):
		path, pathErr := confinedCustodyPath(workspaceRoot, basementRuntimeCustodyRelDir+"/"+lanDNSRecordsPath)
		if pathErr != nil {
			return "", pathErr
		}
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return "", nil
		}
	}
	return address, err
}

func finishBasementLANRebind(root string, tx *confinedfs.Transaction, view confinedfs.View, journal lanRebindJournal) error {
	if err := applyBasementLANRebind(root, tx, view, journal); err != nil {
		return err
	}
	info, err := tx.Lstat(basementLANRebindJournalPath)
	if err != nil {
		return err
	}
	if err := tx.RemoveRegularFile(basementLANRebindJournalPath, info); err != nil {
		return err
	}
	_, err = tx.SyncDirectory(".stackkit/custody")
	return err
}

func prepareBasementLANRebind(root string, tx *confinedfs.Transaction, view confinedfs.View, address netip.Addr) (lanRebindJournal, netip.Addr, bool, error) {
	journal := lanRebindJournal{Files: map[string]domainMigrationFile{}}
	custody, err := LoadBasementRuntimeCustody(root)
	if err != nil {
		return journal, netip.Addr{}, false, err
	}
	key, err := LoadOwnerKey(root)
	if err != nil {
		return journal, netip.Addr{}, false, err
	}
	recordPath := basementRuntimeCustodyRelDir + "/" + lanDNSRecordsPath
	before, _, err := tx.ReadStableBounded(recordPath, 1<<20)
	if err != nil {
		return journal, netip.Addr{}, false, err
	}
	previous, err := parseLANDNSRecords(custody.Domain, before)
	if err != nil {
		return journal, netip.Addr{}, false, err
	}
	if previous == address {
		return journal, previous, false, nil
	}
	after, err := buildLANDNSRecords(custody.Domain, address, lanDNSOptions(before))
	if err != nil {
		return journal, previous, false, err
	}
	macFound := false
	for i, file := range custody.Files {
		if file.Path != lanDNSRecordsPath {
			continue
		}
		if basementRuntimeFileMAC(key, file.Path, before) != file.MAC {
			return journal, previous, false, errors.New("localevidence: LAN resolver input changed while preparing the rebind")
		}
		custody.Files[i].MAC = basementRuntimeFileMAC(key, file.Path, after)
		macFound = true
	}
	if !macFound {
		return journal, previous, false, errors.New("localevidence: LAN resolver input is absent from verified custody")
	}
	manifestPath := basementRuntimeCustodyRelDir + "/" + basementRuntimeManifestRelPath
	manifestBefore, _, err := tx.ReadStableBounded(manifestPath, 1<<20)
	if err != nil {
		return journal, previous, false, err
	}
	custody.Signature = ""
	signing, err := basementRuntimeSigningBytes(custody)
	if err != nil {
		return journal, previous, false, err
	}
	custody.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signing))
	manifestAfter, err := json.MarshalIndent(custody, "", "  ")
	if err != nil {
		return journal, previous, false, err
	}
	journal.From, journal.To = previous.String(), address.String()
	journal.Files[recordPath] = domainMigrationFile{Before: before, After: after}
	journal.Files[manifestPath] = domainMigrationFile{Before: manifestBefore, After: manifestAfter}

	// Keep the previous generation for rollback before anything is replaced.
	backup := basementLANRebindBackupDir + "/lan-rebind-" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
	if err := tx.MkdirAll(backup, 0o700); err != nil {
		return journal, previous, false, err
	}
	if _, err := view.WriteAtomic0600(backup+"/a-records.conf", before); err != nil {
		return journal, previous, false, err
	}
	if _, err := view.WriteAtomic0600(backup+"/manifest.json", manifestBefore); err != nil {
		return journal, previous, false, err
	}

	signingJournal, err := json.Marshal(journal)
	if err != nil {
		return journal, previous, false, err
	}
	journal.Signature, err = SignOwnerPolicyState(root, signingJournal)
	return journal, previous, err == nil, err
}

func loadBasementLANRebind(root string, tx *confinedfs.Transaction) (lanRebindJournal, error) {
	var journal lanRebindJournal
	raw, _, err := tx.ReadStableBounded(basementLANRebindJournalPath, 8<<20)
	if err != nil {
		return journal, err
	}
	if err := json.Unmarshal(raw, &journal); err != nil {
		return journal, err
	}
	signature := journal.Signature
	journal.Signature = OwnerPolicyStateSignature{}
	signing, err := json.Marshal(journal)
	journal.Signature = signature
	if err != nil {
		return journal, err
	}
	if err := VerifyOwnerPolicyState(root, signing, signature); err != nil {
		return journal, err
	}
	return journal, nil
}

func applyBasementLANRebind(root string, tx *confinedfs.Transaction, view confinedfs.View, journal lanRebindJournal) error {
	paths := make([]string, 0, len(journal.Files))
	for path, file := range journal.Files {
		current, _, err := tx.ReadStableBounded(path, 1<<20)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, file.Before) && !bytes.Equal(current, file.After) {
			return errors.New("localevidence: custody changed outside the LAN address rebind")
		}
		paths = append(paths, path)
	}
	// Record first, manifest last: a crash between them replays from the journal.
	sort.Strings(paths)
	for _, relative := range paths {
		file := journal.Files[relative]
		if bytes.Equal(file.Before, file.After) {
			continue
		}
		if err := tx.VerifyPathIdentity(); err != nil {
			return err
		}
		if _, err := view.WriteAtomic0600(relative, file.After); err != nil {
			return err
		}
	}
	if _, err := LoadBasementRuntimeCustody(root); err != nil {
		return fmt.Errorf("localevidence: custody does not verify after the LAN address rebind: %w", err)
	}
	return nil
}
