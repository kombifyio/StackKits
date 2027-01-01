package ownapplication

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "github.com/ncruces/go-sqlite3/driver" // registers the pure-Go "sqlite3" driver

	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// The second factors of Vaultwarden that matter here: only an authenticator app
// works at another address. A remembered device and the recovery code are no
// factor of their own; types from 1000 on are open challenges.
const (
	vaultFactorAuthenticator = 0
	vaultFactorRemember      = 5
	vaultFactorRecoveryCode  = 8
	vaultFactorChallenges    = 1000
)

// vaultContents is every table that holds something a person put into a vault.
var vaultContents = []string{"ciphers", "folders", "collections", "organizations", "sends", "attachments", "emergency_access"}

// vaultDatabase is what an import has to know of one vault: counts, states and
// setting names. It never carries an address, a hash or a value.
type vaultDatabase struct {
	// files is the checksum of the database files as they were read.
	files                                string
	migrations                           []string
	accounts, organizations, attachments int64
	groups, ssoLinks                     int64
	// empty says that nobody has put anything into the vault yet.
	empty bool

	ownerFound, ownerRegistered, ownerEnabled bool
	// ownerLockedOut: a second factor is on, and none works at a new address.
	ownerLockedOut bool

	configFile bool
	settings   map[string]string // config.json; only names may leave the process
}

// vaultReads is the private folder the databases are copied into for reading.
func vaultReads(workspace string) string {
	return filepath.Join(workspace, filepath.FromSlash(applicationimport.Directory))
}

// clearVaultReads removes what an interrupted read left. The caller holds the
// lifecycle lock.
func clearVaultReads(workspace string) error {
	left, err := filepath.Glob(filepath.Join(vaultReads(workspace), "read-*"))
	for _, directory := range left {
		err = errors.Join(err, os.RemoveAll(directory))
	}
	return err
}

// readVault copies the database of one vault out of its container and reads the
// copy, so neither vault is ever opened or changed here. The copy of a running
// vault can be torn; it is read again, and only a stopped vault decides.
func readVault(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, container observedContainer, owner string) (vaultDatabase, error) {
	for attempt := 1; ; attempt++ {
		database, err := readVaultOnce(ctx, workspace, docker, container.ID, owner)
		if err == nil || !container.State.Running || attempt == 3 || ctx.Err() != nil {
			return database, err
		}
	}
}

func readVaultOnce(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, container, owner string) (_ vaultDatabase, returnErr error) {
	if err := os.MkdirAll(vaultReads(workspace), 0o700); err != nil {
		return vaultDatabase{}, err
	}
	directory, err := os.MkdirTemp(vaultReads(workspace), "read-")
	if err != nil {
		return vaultDatabase{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(directory)) }()
	sum := sha256.New()
	// The write-ahead log follows the database, so it is never older.
	for _, name := range []string{"db.sqlite3", "db.sqlite3-wal"} {
		found, err := docker.CopyOut(ctx, container, "/data/"+name, filepath.Join(directory, name))
		if err != nil {
			return vaultDatabase{}, err
		}
		if !found && name == "db.sqlite3" {
			return vaultDatabase{}, errors.New("there is no SQLite database at /data/db.sqlite3")
		}
		if found {
			if err = addFile(sum, directory, name); err != nil {
				return vaultDatabase{}, err
			}
		}
	}
	database, err := queryVault(ctx, filepath.Join(directory, "db.sqlite3"), owner)
	if err != nil {
		return vaultDatabase{}, err
	}
	database.files = hex.EncodeToString(sum.Sum(nil))
	database.configFile, err = docker.CopyOut(ctx, container, "/data/config.json", filepath.Join(directory, "config.json"))
	if err != nil || !database.configFile {
		return database, err
	}
	database.settings, err = readVaultSettings(filepath.Join(directory, "config.json"))
	return database, err
}

func addFile(sum io.Writer, directory, name string) error {
	path := filepath.Join(directory, name)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("/data/" + name + " is not a regular file")
	}
	file, err := os.Open(path) // #nosec G304 -- a fixed name in the private folder created above.
	if err != nil {
		return err
	}
	defer file.Close()
	_, _ = fmt.Fprintf(sum, "%s %d\n", name, info.Size())
	_, err = io.Copy(sum, file)
	return err
}

func readVaultSettings(path string) (map[string]string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("the settings file /data/config.json cannot be read")
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a fixed name in the private folder created above.
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var values map[string]any
	if json.Unmarshal(raw, &values) != nil {
		return nil, errors.New("the settings file /data/config.json cannot be read")
	}
	settings := make(map[string]string, len(values))
	for name, value := range values {
		if value != nil {
			settings[strings.ToUpper(name)] = fmt.Sprint(value)
		}
	}
	return settings, nil
}

func queryVault(ctx context.Context, path, owner string) (database vaultDatabase, returnErr error) {
	db, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String())
	if err != nil {
		return database, err
	}
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	db.SetMaxOpenConns(1)
	var verdict string
	if err = db.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&verdict); err != nil || verdict != "ok" {
		return database, errors.New("the SQLite integrity check failed")
	}
	if database.migrations, err = vaultColumn(ctx, db, `SELECT version FROM __diesel_schema_migrations ORDER BY version`); err != nil || len(database.migrations) == 0 {
		return database, errors.New("it is not a Vaultwarden database")
	}
	tables, err := vaultColumn(ctx, db, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return database, err
	}
	// Older releases have no table for single sign-on links or groups yet.
	count := func(table string) (rows int64) {
		if err == nil && slices.Contains(tables, table) {
			err = db.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`"`).Scan(&rows)
		}
		return rows
	}
	database.accounts, database.organizations, database.attachments = count("users"), count("organizations"), count("attachments")
	database.groups, database.ssoLinks = count("groups"), count("sso_users")
	database.empty = true
	for _, table := range vaultContents {
		database.empty = database.empty && count(table) == 0
	}
	if err != nil {
		return database, fmt.Errorf("count the contents of the vault: %w", err)
	}
	return database, readVaultOwner(ctx, db, owner, &database)
}

func vaultColumn(ctx context.Context, db *sql.DB, query string) (values []string, err error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// readVaultOwner finds the account with the owner's address and reads whether it
// can be used at another address.
func readVaultOwner(ctx context.Context, db *sql.DB, owner string, database *vaultDatabase) error {
	rows, err := db.QueryContext(ctx, `SELECT uuid, email, enabled, length(password_hash) > 0 FROM users`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var account string
	for rows.Next() {
		var id, address string
		var enabled, registered bool
		if err = rows.Scan(&id, &address, &enabled, &registered); err != nil {
			return err
		}
		if strings.EqualFold(strings.TrimSpace(address), strings.TrimSpace(owner)) {
			if database.ownerFound {
				return errors.New("several accounts carry the owner's address")
			}
			account, database.ownerFound, database.ownerEnabled, database.ownerRegistered = id, true, enabled, registered
		}
	}
	if err = rows.Err(); err != nil || !database.ownerFound {
		return err
	}
	var factors, usable int
	err = db.QueryRowContext(ctx, `SELECT count(*), count(CASE WHEN atype = ? THEN 1 END) FROM twofactor
		WHERE user_uuid = ? AND enabled AND atype < ? AND atype NOT IN (?, ?)`,
		vaultFactorAuthenticator, account, vaultFactorChallenges, vaultFactorRemember, vaultFactorRecoveryCode).Scan(&factors, &usable)
	database.ownerLockedOut = factors > 0 && usable == 0
	return err
}
