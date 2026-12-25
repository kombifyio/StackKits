package localevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const basementDomainMigrationPath = ".stackkit/custody/basement-domain-migration.json"

// A Basement identity domain moves from the retired default "home" to
// "lab.home", from a local-only zone to a public name (under kombify.me or an
// own domain), and back. The caller classifies both names and decides which way
// is open; this package only keeps the signed, replayable custody rewrite.
const LegacyBasementDomain = "home"
const MigratedBasementDomain = "lab.home"

// ValidBasementDomainMove reports whether from to is a domain pair the custody
// rewrite supports structurally.
func ValidBasementDomainMove(from, to string) bool {
	if from == to || !validBasementRuntimeDomain(to) || !validBasementRuntimeDomain(from) && from != LegacyBasementDomain {
		return false
	}
	if from == LegacyBasementDomain {
		return to == MigratedBasementDomain
	}
	return true
}

// validBasementDomainJournal also admits the way back of a supported move.
func validBasementDomainJournal(from, to string) bool {
	return ValidBasementDomainMove(from, to) || ValidBasementDomainMove(to, from)
}

type domainMigrationFile struct {
	Before []byte `json:"before"`
	After  []byte `json:"after"`
}

type basementDomainMigration struct {
	From      string                         `json:"from"`
	To        string                         `json:"to"`
	Files     map[string]domainMigrationFile `json:"files"`
	Signature OwnerPolicyStateSignature      `json:"signature"`
}

// MigrateBasementRuntimeDomain moves the runtime inputs from the established
// domain to the given one.
// The caller must hold the lifecycle mutation session and obtain explicit Owner
// approval. It does not alter users, passkeys, secrets, certificate authorities,
// volumes or application data. A signed private journal makes partial writes
// replayable and retains the previous configuration for recovery.
//
// The caller still owns StackSpec migration, PocketID callback convergence and
// rollout. Success here describes only the authenticated local configuration.
func MigrateBasementRuntimeDomain(workspaceRoot, to string) error {
	_, err := withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, view confinedfs.View) (bool, error) {
		journal, err := loadBasementDomainMigration(workspaceRoot, tx)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err == nil {
			// Inputs that still verify for the source domain were changed by this
			// home itself before the move wrote anything: the journal is out of
			// date and the move starts from what is there now.
			custody, loadErr := LoadBasementRuntimeCustody(workspaceRoot)
			if loadErr != nil || custody.Domain != journal.From {
				if err := applyBasementDomainMigration(workspaceRoot, tx, view, journal); err != nil {
					return false, err
				}
			}
			if err := retireBasementDomainMigration(tx); err != nil {
				return false, err
			}
		}
		custody, err := LoadBasementRuntimeCustody(workspaceRoot)
		if err != nil {
			return false, err
		}
		if custody.Domain == to {
			return false, nil
		}
		if !ValidBasementDomainMove(custody.Domain, to) {
			return false, errors.New("localevidence: unsupported domain migration")
		}
		return false, moveBasementRuntimeDomain(workspaceRoot, tx, view, to, false)
	})
	return err
}

// PendingBasementDomainMove reports the domains of a custody rewrite that was
// cut off. It returns os.ErrNotExist when none is pending.
func PendingBasementDomainMove(workspaceRoot string) (from, to string, err error) {
	_, err = withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, _ confinedfs.View) (bool, error) {
		journal, loadErr := loadBasementDomainMigration(workspaceRoot, tx)
		from, to = journal.From, journal.To
		return false, loadErr
	})
	return from, to, err
}

// KeptSignInSite is the sign-in host of its own this home serves, "" for one
// that signs in at id.<domain>. A change of the domain that was cut off leaves
// inputs that do not verify together; its signed journal then names the host,
// which no change moves.
func KeptSignInSite(workspaceRoot string) (string, error) {
	address, err := LocalIdentityRuntimeAddress(workspaceRoot)
	if err == nil {
		return address.SignInSite, nil
	}
	var site string
	if _, journalErr := withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, _ confinedfs.View) (bool, error) {
		journal, loadErr := loadBasementDomainMigration(workspaceRoot, tx)
		if loadErr != nil {
			return false, loadErr
		}
		site, loadErr = pocketIDSignInSite(journal.Files[basementRuntimeCustodyRelDir+"/pocketid.env"].Before, journal.From)
		return false, loadErr
	}); journalErr != nil {
		return "", err
	}
	return site, nil
}

// RevertBasementRuntimeDomain gives up a move that MigrateBasementRuntimeDomain
// started and returns the runtime inputs to the domain they had before. A
// rewrite that was cut off goes back to the exact signed bytes of its journal,
// whatever the files hold now; a rewrite that completed is made again in the
// other direction, with every secret kept. The caller holds the lifecycle lock.
func RevertBasementRuntimeDomain(workspaceRoot, domain string) error {
	_, err := withDomainMigrationLock(workspaceRoot, func(tx *confinedfs.Transaction, view confinedfs.View) (bool, error) {
		journal, err := loadBasementDomainMigration(workspaceRoot, tx)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err == nil {
			custody, loadErr := LoadBasementRuntimeCustody(workspaceRoot)
			if loadErr != nil || custody.Domain != domain || journal.From != domain {
				if err := restoreBasementDomainGeneration(tx, view, journal, domain); err != nil {
					return false, err
				}
			}
			if _, err := LoadBasementRuntimeCustody(workspaceRoot); err != nil {
				return false, err
			}
			if err := retireBasementDomainMigration(tx); err != nil {
				return false, err
			}
		}
		custody, err := LoadBasementRuntimeCustody(workspaceRoot)
		if err != nil {
			return false, err
		}
		if custody.Domain == domain {
			return false, nil
		}
		if !ValidBasementDomainMove(domain, custody.Domain) {
			return false, fmt.Errorf("localevidence: the runtime inputs name %s, which is no move from %s", custody.Domain, domain)
		}
		return false, moveBasementRuntimeDomain(workspaceRoot, tx, view, domain, true)
	})
	return err
}

// restoreBasementDomainGeneration writes the signed generation of a journal
// that names domain.
func restoreBasementDomainGeneration(tx *confinedfs.Transaction, view confinedfs.View, journal basementDomainMigration, domain string) error {
	if journal.From != domain && journal.To != domain {
		return fmt.Errorf("localevidence: the pending domain migration does not know %s", domain)
	}
	paths := make([]string, 0, len(journal.Files))
	for path := range journal.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		file := journal.Files[path]
		want := file.Before
		if journal.To == domain {
			want = file.After
		}
		current, _, err := tx.ReadStableBounded(path, 1<<20)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && bytes.Equal(current, want) {
			continue
		}
		if err != nil || !bytes.Equal(current, file.Before) && !bytes.Equal(current, file.After) {
			slog.Warn("a runtime input that was changed outside the domain change gets its signed content from before back", "file", path)
		}
		if err := tx.VerifyPathIdentity(); err != nil {
			return err
		}
		if _, err := view.WriteAtomic0600(path, want); err != nil {
			return err
		}
	}
	return nil
}

// moveBasementRuntimeDomain journals and applies one complete rewrite.
func moveBasementRuntimeDomain(workspaceRoot string, tx *confinedfs.Transaction, view confinedfs.View, to string, givingUp bool) error {
	journal, err := prepareBasementDomainMigration(workspaceRoot, tx, to, givingUp)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	if _, err := view.WriteAtomic0600(basementDomainMigrationPath, raw); err != nil {
		return err
	}
	if _, err := tx.SyncDirectory(".stackkit/custody"); err != nil {
		return err
	}
	if err := applyBasementDomainMigration(workspaceRoot, tx, view, journal); err != nil {
		return err
	}
	return retireBasementDomainMigration(tx)
}

// retireBasementDomainMigration removes the exact-byte recovery constraints
// once the local bundle verifies. The signed long-lived reenrollment state is
// separate from this journal.
func retireBasementDomainMigration(tx *confinedfs.Transaction) error {
	info, err := tx.Lstat(basementDomainMigrationPath)
	if err != nil {
		return err
	}
	if err := tx.RemoveRegularFile(basementDomainMigrationPath, info); err != nil {
		return err
	}
	_, err = tx.SyncDirectory(".stackkit/custody")
	return err
}

func prepareBasementDomainMigration(root string, tx *confinedfs.Transaction, to string, givingUp bool) (basementDomainMigration, error) {
	custody, err := LoadBasementRuntimeCustody(root)
	if err != nil {
		return basementDomainMigration{}, err
	}
	from := custody.Domain
	journal := basementDomainMigration{From: from, To: to, Files: map[string]domainMigrationFile{}}
	if !validBasementDomainJournal(from, to) {
		return journal, errors.New("localevidence: unsupported domain migration")
	}
	if _, _, err := tx.ReadStableBounded(originUpgradePath, 4<<20); !errors.Is(err, os.ErrNotExist) {
		return journal, errors.New("localevidence: finish the pending origin provisioner transition before domain migration")
	}
	key, err := LoadOwnerKey(root)
	if err != nil {
		return journal, err
	}
	// The names that follow the domain. A sign-in host of its own (the
	// key-bound site) is not one of them: Pocket ID keeps its address, and with
	// it every passkey, device and session stays bound to the same place.
	signInSite, err := servedBasementSignInSite(root, from)
	if err != nil {
		return journal, err
	}
	pocketIDNames, tinyAuthNames := map[string]string{}, map[string]string{
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL": "https://auth." + from + "/api/oauth/callback/pocketid",
	}
	if signInSite == "" {
		pocketIDNames["APP_URL"] = "https://id." + from
		tinyAuthNames["TINYAUTH_OAUTH_PROVIDERS_POCKETID_AUTHURL"] = "https://id." + from + "/authorize"
	}
	add := func(path string, after []byte) error {
		before, _, err := tx.ReadStableBounded(path, 1<<20)
		if err != nil {
			return err
		}
		journal.Files[path] = domainMigrationFile{Before: before, After: after}
		return nil
	}
	for i, file := range custody.Files {
		path := basementRuntimeCustodyRelDir + "/" + file.Path
		before, _, err := tx.ReadStableBounded(path, 1<<20)
		if err != nil || basementRuntimeFileMAC(key, file.Path, before) != file.MAC {
			return journal, errors.New("localevidence: runtime input changed while preparing domain migration")
		}
		after := append([]byte(nil), before...)
		switch file.Path {
		case "pocketid.env":
			after, err = migrateDomainEnvironment(before, from, to, pocketIDNames)
		case "tinyauth.env":
			names := maps.Clone(tinyAuthNames)
			names["TINYAUTH_APPURL"] = "https://auth." + from
			after, err = migrateDomainEnvironment(before, from, to, names)
		case lanDNSRecordsPath:
			address, parseErr := parseLANDNSRecords(from, before)
			if parseErr != nil {
				return journal, parseErr
			}
			options := lanDNSOptions(before)
			// The record of the new domain answers every name under it. The
			// next rollout installs the names it serves beside that one.
			options.SignIn = slices.DeleteFunc(options.SignIn, func(name string) bool {
				return name == to || strings.HasSuffix(name, "."+to)
			})
			options.Cloud = nil // names under the old domain
			after, err = buildLANDNSRecords(to, address, options)
		case originConfigPath:
			var config map[string]json.RawMessage
			if err = json.Unmarshal(before, &config); err == nil {
				var names []string
				err = json.Unmarshal(config["dnsNames"], &names)
				found := false
				for n, name := range names {
					if name == "ca."+from {
						names[n], found = "ca."+to, true
					}
				}
				if err == nil && !found {
					err = errors.New("localevidence: legacy step-ca domain is absent")
				}
				// Replacing the one name keeps every other byte, so the way back
				// ends at exactly the file from before.
				if name := []byte(`"ca.` + from + `"`); err == nil && bytes.Count(before, name) == 1 {
					after = bytes.Replace(before, name, []byte(`"ca.`+to+`"`), 1)
				} else if err == nil {
					config["dnsNames"], err = json.Marshal(names)
					if err == nil {
						after, err = json.MarshalIndent(config, "", "  ")
					}
				}
			}
		}
		if err != nil {
			return journal, err
		}
		// Include unchanged authenticated files so recovery cannot conceal a
		// concurrent change to a service secret or CA key.
		journal.Files[path] = domainMigrationFile{Before: before, After: after}
		custody.Files[i].MAC = basementRuntimeFileMAC(key, file.Path, after)
	}
	custody.Domain, custody.Signature = to, ""
	signing, err := basementRuntimeSigningBytes(custody)
	if err != nil {
		return journal, err
	}
	custody.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signing))
	manifest, err := json.MarshalIndent(custody, "", "  ")
	if err != nil {
		return journal, err
	}
	if err := add(basementRuntimeCustodyRelDir+"/"+basementRuntimeManifestRelPath, manifest); err != nil {
		return journal, err
	}

	// TinyAuth's issued client secret belongs to a second signed bundle. Keep
	// that exact secret and group binding while changing only its origins.
	binding, err := LoadBasementTinyAuthPocketIDBinding(root)
	if err == nil {
		envPath := tinyAuthPocketIDBindingRelDir + "/" + tinyAuthPocketIDEnvRelPath
		env, _, err := tx.ReadStableBounded(envPath, 1<<20)
		if err != nil {
			return journal, err
		}
		env, err = migrateDomainEnvironment(env, from, to, tinyAuthNames)
		if err != nil {
			return journal, err
		}
		binding.CallbackURL = TinyAuthPocketIDCallbackURL(IdentityRuntimeAddress{Domain: to})
		binding.EnvMAC = basementRuntimeFileMAC(key, tinyAuthPocketIDEnvRelPath, env)
		binding.Signature = ""
		signing, err := tinyAuthPocketIDSigningBytes(binding)
		if err != nil {
			return journal, err
		}
		binding.Signature = base64.RawStdEncoding.EncodeToString(ed25519.Sign(key.private, signing))
		raw, err := json.MarshalIndent(binding, "", "  ")
		if err != nil {
			return journal, err
		}
		if err = add(envPath, env); err != nil {
			return journal, err
		}
		if err = add(tinyAuthPocketIDBindingRelDir+"/"+tinyAuthPocketIDRecordRelPath, raw); err != nil {
			return journal, err
		}
	} else if givingUp && !errors.Is(err, ErrTinyAuthPocketIDBindingMissing) {
		// The way back must not depend on it; the next rollout judges and
		// renews a sign-in record that does not verify.
		slog.Warn("the TinyAuth sign-in record does not verify and stays as it is while the domain change is given up", "reason", err)
	} else if !errors.Is(err, ErrTinyAuthPocketIDBindingMissing) {
		return journal, err
	}
	signing, err = json.Marshal(journal)
	if err != nil {
		return journal, err
	}
	journal.Signature, err = SignOwnerPolicyState(root, signing)
	return journal, err
}

func migrateDomainEnvironment(raw []byte, from, to string, expected map[string]string) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		name, value, ok := strings.Cut(line, "=")
		want, selected := expected[name]
		if !ok || !selected {
			continue
		}
		if seen[name] || value != want {
			return nil, fmt.Errorf("localevidence: unexpected legacy domain setting %s", name)
		}
		seen[name] = true
		lines[i] = name + "=" + strings.Replace(value, "."+from, "."+to, 1)
	}
	for name := range expected {
		if !seen[name] {
			return nil, fmt.Errorf("localevidence: legacy domain setting %s is missing", name)
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func loadBasementDomainMigration(root string, tx *confinedfs.Transaction) (basementDomainMigration, error) {
	var journal basementDomainMigration
	raw, _, err := tx.ReadStableBounded(basementDomainMigrationPath, 8<<20)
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
	if !validBasementDomainJournal(journal.From, journal.To) {
		return journal, errors.New("localevidence: unsupported domain migration")
	}
	return journal, nil
}

func applyBasementDomainMigration(root string, tx *confinedfs.Transaction, view confinedfs.View, journal basementDomainMigration) error {
	paths := make([]string, 0, len(journal.Files))
	for path, file := range journal.Files {
		// Every byte must still be one of the signed generations before any
		// replacement. An unrelated mutation is never repaired by this replay.
		current, _, err := tx.ReadStableBounded(path, 1<<20)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, file.Before) && !bytes.Equal(current, file.After) {
			return errors.New("localevidence: custody changed outside the domain migration")
		}
		paths = append(paths, path)
	}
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
		return err
	}
	if _, exists := journal.Files[tinyAuthPocketIDBindingRelDir+"/"+tinyAuthPocketIDRecordRelPath]; exists {
		_, err := LoadBasementTinyAuthPocketIDBinding(root)
		return err
	}
	return nil
}

func withDomainMigrationLock(rootPath string, apply func(*confinedfs.Transaction, confinedfs.View) (bool, error)) (bool, error) {
	root, err := confinedfs.Open(rootPath)
	if err != nil {
		return false, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(basementRuntimeCustodyRelDir)
	if err != nil {
		return false, err
	}
	defer lock.Release()
	view, err := root.View(".")
	if err != nil {
		return false, err
	}
	return apply(tx, view)
}
