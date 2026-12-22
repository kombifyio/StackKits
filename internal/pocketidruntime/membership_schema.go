package pocketidruntime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/ncruces/go-sqlite3/driver" // registers the pure-Go "sqlite3" driver
)

const (
	// derivativeV2Migration is the one migration the 2.16.0 membership
	// derivative added on top of upstream 2.16.0, whose own newest migration is
	// upstreamV2Migration. Releases up to v0.65.4 installed that derivative.
	derivativeV2Migration = 20261025060000
	upstreamV2Migration   = 20260916120000
)

const databaseFile = "pocket-id.db"

// openDatabase opens the database of a Pocket ID that is not running. A
// missing one is reported as fs.ErrNotExist.
func openDatabase(directory string) (*sql.DB, error) {
	database := filepath.Join(directory, databaseFile)
	info, err := os.Lstat(database)
	if err != nil {
		return nil, fmt.Errorf("inspect the Pocket ID database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the Pocket ID database is not a regular file")
	}
	db, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String())
	if err != nil {
		return nil, fmt.Errorf("open the Pocket ID database: %w", err)
	}
	return db, nil
}

// releaseUpstreamSchemaVersion lets Pocket ID 3 adopt a database of the 2.16.0
// derivative. Before its own migrations, Pocket ID 3 runs upstream's upgrade
// tool, which refuses a recorded version it does not know, so the provider
// never starts. The derivative's migration only added the membership_clock and
// membership_versions tables; the v3 derivative's own migration keeps both when
// they exist. Recording the upstream version the rest of the schema is at
// therefore loses nothing. The caller has drained every writer. Any other
// database, a new one included, is left alone.
func releaseUpstreamSchemaVersion(ctx context.Context, project string) (returnErr error) {
	raw, err := docker(ctx, "volume", "inspect", "--format", "{{.Mountpoint}}", project+"_pocketid-data")
	if err != nil {
		return err
	}
	db, err := openDatabase(strings.TrimSpace(string(raw)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if errors.Is(err, fs.ErrPermission) {
		return requireNoDerivativeV2(ctx, project)
	}
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('schema_migrations', 'membership_clock', 'membership_versions')`).Scan(&tables); err != nil {
		return fmt.Errorf("read the Pocket ID schema before its upgrade: %w", err)
	}
	if tables != 3 {
		return nil
	}
	if _, err := db.ExecContext(ctx, `UPDATE schema_migrations SET version = ? WHERE version = ? AND NOT dirty`, upstreamV2Migration, derivativeV2Migration); err != nil {
		return fmt.Errorf("prepare the Pocket ID 2 database for the Pocket ID 3 upgrade: %w", err)
	}
	return nil
}

// requireNoDerivativeV2 covers an Apply by an account that may use Docker but
// not read its volumes. SQLite keeps every table definition as plain text, so
// the pinned helper can tell whether this database needs the change above.
func requireNoDerivativeV2(ctx context.Context, project string) error {
	out, err := docker(ctx, "run", "--rm", "--pull=never", "--network=none", "--read-only", "--user=0:0",
		"--cap-drop=ALL", "--cap-add=DAC_OVERRIDE", "--security-opt=no-new-privileges",
		"--mount", "type=volume,source="+project+"_pocketid-data,target=/app/data,volume-nocopy,readonly", OwnershipHelperImage,
		"sh", "-c", "cd /app/data; if grep -qs membership_clock "+databaseFile+"* && ! grep -qs goose_db_version "+databaseFile+"*; then echo v2; fi")
	if err != nil {
		return fmt.Errorf("read the Pocket ID schema before its upgrade: %w", err)
	}
	if strings.TrimSpace(string(out)) != "" {
		return errors.New("the Pocket ID 2 database must be prepared for Pocket ID 3 as root; run this command again with sudo")
	}
	return nil
}
