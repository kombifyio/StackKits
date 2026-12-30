package appsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// tailoringRecordDir lies in the setup custody, which goes along with the
// homelab's own backup: a restored server still knows what StackKits set.
const (
	tailoringRecordDir   = ".stackkit/setup/tailoring"
	tailoringRecordLimit = 1 << 20
)

var tailoringWorkload = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// TailoringRecordFile keeps the record of one workload in the workspace,
// readable only by its owner.
type TailoringRecordFile struct{ Workspace, Workload string }

func (f TailoringRecordFile) open() (*confinedfs.Root, *confinedfs.Transaction, error) {
	if !tailoringWorkload.MatchString(f.Workload) {
		return nil, nil, errors.New("tailoring record needs a workload")
	}
	root, err := confinedfs.Open(filepath.Clean(f.Workspace))
	if err != nil {
		return nil, nil, err
	}
	tx, err := root.BeginTransaction()
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return root, tx, nil
}

// Load returns an empty record when StackKits never set anything here.
func (f TailoringRecordFile) Load() (TailoringRecord, error) {
	record := TailoringRecord{Entries: map[string]TailoringRecordEntry{}}
	root, tx, err := f.open()
	if err != nil {
		return record, err
	}
	defer root.Close()
	defer tx.Close()
	name := tailoringRecordDir + "/" + f.Workload + ".json"
	exists, _, err := tx.Exists(name)
	if err != nil || !exists {
		return record, err
	}
	raw, _, err := tx.ReadStableBounded(name, tailoringRecordLimit)
	if err != nil {
		return record, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil || record.APIVersion != TailoringRecordAPIVersion || record.Key == "" {
		// Without it nobody can tell a person's value from ours.
		return TailoringRecord{}, fmt.Errorf("the record of earlier settings in %s cannot be read; restore it from the backup, or remove it to leave every changed setting to the household", name)
	}
	if record.Entries == nil {
		record.Entries = map[string]TailoringRecordEntry{}
	}
	return record, nil
}

// Save replaces the record.
func (f TailoringRecordFile) Save(record TailoringRecord) error {
	root, tx, err := f.open()
	if err != nil {
		return err
	}
	defer root.Close()
	defer tx.Close()
	if err := tx.MkdirAll(tailoringRecordDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	view, err := root.View(tailoringRecordDir)
	if err != nil {
		return err
	}
	written, err := view.WriteAtomic0600(f.Workload+".json", append(raw, '\n'))
	if err != nil {
		return err
	}
	if !written.Installed || !written.FileSynced {
		return errors.New("the record of the settings was not stored")
	}
	directory := filepath.Join(root.Name(), filepath.FromSlash(tailoringRecordDir))
	if err := backupcustody.ProtectPrivatePath(directory, true); err != nil {
		return err
	}
	return backupcustody.ProtectPrivatePath(filepath.Join(directory, f.Workload+".json"), false)
}
