package pocketidruntime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// SuspendRestoredAccounts disables every account but the Owner's in a restored
// Pocket ID database that no process has opened yet. The recovery set cannot
// know who was removed after it was written; the Owner re-admits each person
// (`stackkit user activate <username> --owner-approve`), who then signs in with
// the passkey they had. It returns the usernames it suspended.
func SuspendRestoredAccounts(ctx context.Context, directory, ownerSubject string) (suspended []string, returnErr error) {
	if ownerSubject == "" {
		return nil, errors.New("suspend restored accounts: the Owner's Pocket ID subject is unknown")
	}
	// SQLite writes beside the database. A restored copy comes from a place that
	// nobody has to trust, so none of those files may be a link out of the volume.
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		info, err := os.Lstat(filepath.Join(directory, databaseFile+suffix))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.Join(errors.New("the restored Pocket ID database has a side file that is not a plain file"), err)
		}
	}
	db, err := openDatabase(directory)
	if err != nil {
		return nil, err
	}
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	var owners int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, ownerSubject).Scan(&owners); err != nil {
		return nil, fmt.Errorf("read the restored Pocket ID accounts: %w", err)
	}
	if owners != 1 {
		return nil, errors.New("the restored Pocket ID database does not hold the Owner's account")
	}
	rows, err := db.QueryContext(ctx, `UPDATE users SET disabled = 1 WHERE id <> ? AND NOT disabled RETURNING username`, ownerSubject)
	if err != nil {
		return nil, fmt.Errorf("suspend the restored Pocket ID accounts: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, rows.Close()) }()
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, fmt.Errorf("suspend the restored Pocket ID accounts: %w", err)
		}
		suspended = append(suspended, username)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("suspend the restored Pocket ID accounts: %w", err)
	}
	slices.Sort(suspended)
	return suspended, nil
}
