package pocketidruntime

import (
	"context"
	"errors"
	"fmt"
)

// SuspendRestoredAccounts disables every account but the Owner's in a restored
// Pocket ID database that no process has opened yet. The recovery set cannot
// know who was removed after it was written; the Owner re-admits each person
// (`stackkit user activate <username> --owner-approve`), who then signs in with
// the passkey they had.
func SuspendRestoredAccounts(ctx context.Context, directory, ownerSubject string) (returnErr error) {
	if ownerSubject == "" {
		return errors.New("suspend restored accounts: the Owner's Pocket ID subject is unknown")
	}
	db, err := openDatabase(directory)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	var owners int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, ownerSubject).Scan(&owners); err != nil {
		return fmt.Errorf("read the restored Pocket ID accounts: %w", err)
	}
	if owners != 1 {
		return errors.New("the restored Pocket ID database does not hold the Owner's account")
	}
	if _, err := db.ExecContext(ctx, `UPDATE users SET disabled = 1 WHERE id <> ?`, ownerSubject); err != nil {
		return fmt.Errorf("suspend the restored Pocket ID accounts: %w", err)
	}
	return nil
}
