package localevidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ApplicationAccount is one person's own account in an application that keeps
// passwords of its own. The Access Gate signs exactly this person in with it.
type ApplicationAccount struct {
	// Address is where the core's network reaches the application.
	Address  string `json:"address"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

var (
	applicationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	// applicationAccountFilePattern reads applicationAccountName back.
	applicationAccountFilePattern = regexp.MustCompile(`^([a-z][a-z0-9-]{0,63})-([0-9a-f]{32})\.json$`)
)

// ApplicationPersonKey names a person's records by a digest of the Pocket ID
// subject.
func ApplicationPersonKey(subject string) string {
	sum := sha256.Sum256([]byte("stackkit-application-person-v1\x00" + subject))
	return hex.EncodeToString(sum[:16])
}

func applicationAccountName(application, subject string) (string, error) {
	if !applicationNamePattern.MatchString(application) || strings.TrimSpace(subject) == "" {
		return "", errors.New("localevidence: application account: the application or the person is not named")
	}
	return application + "-" + ApplicationPersonKey(subject) + ".json", nil
}

// SaveApplicationAccount keeps the account of the person with this Pocket ID
// subject in the stackkit-server custody. An unchanged account is not written.
func SaveApplicationAccount(workspaceRoot, application, subject string, account ApplicationAccount) error {
	name, err := applicationAccountName(application, subject)
	if err != nil {
		return err
	}
	if account.Address == "" || account.Email == "" || account.Password == "" {
		return errors.New("localevidence: application account: the account is incomplete")
	}
	directory, err := ensureApplicationSignInDirectory(workspaceRoot)
	if err != nil {
		return err
	}
	if kept, err := ReadApplicationAccount(directory, application, subject); err == nil && kept == account {
		return nil
	}
	return writeApplicationAccountFile(directory, name, account)
}

func writeApplicationAccountFile(directory, name string, account ApplicationAccount) error {
	// The server runs as the custody owner without any capability, so the file
	// is that account's before it takes its name.
	own := func(temporary string) error { return chownToCustodyOwner(directory, temporary) }
	if err := writePrivateJSONOwned(filepath.Join(directory, name), account, own); err != nil {
		return fmt.Errorf("localevidence: application account: %w", err)
	}
	return nil
}

// MoveApplicationAccounts gives every account kept for application the address
// the caller has verified: another workload manager, or a new service of the
// same one, runs the application under another name. An account at that address
// already is not written, and a damaged one stops no other.
func MoveApplicationAccounts(workspaceRoot, application, address string) error {
	if !applicationNamePattern.MatchString(application) || address == "" {
		return errors.New("localevidence: application account: the application or its address is not named")
	}
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir+"/"+ApplicationSignInDir)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("localevidence: application account: %w", err)
	}
	var failed error
	for _, entry := range entries {
		name := applicationAccountFilePattern.FindStringSubmatch(entry.Name())
		if name == nil || name[1] != application {
			continue
		}
		account, err := readApplicationAccountFile(filepath.Join(directory, entry.Name()))
		if err == nil && account.Address != address {
			account.Address = address
			err = writeApplicationAccountFile(directory, entry.Name(), account)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// LoadApplicationAccount returns the account SaveApplicationAccount kept.
func LoadApplicationAccount(workspaceRoot, application, subject string) (ApplicationAccount, error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir+"/"+ApplicationSignInDir)
	if err != nil {
		return ApplicationAccount{}, err
	}
	return ReadApplicationAccount(directory, application, subject)
}

// ReadApplicationAccount reads one person's account from directory; a person
// without one gets os.ErrNotExist. Its error never carries a value of the file.
func ReadApplicationAccount(directory, application, subject string) (ApplicationAccount, error) {
	name, err := applicationAccountName(application, subject)
	if err != nil {
		return ApplicationAccount{}, err
	}
	return readApplicationAccountFile(filepath.Join(directory, name))
}

func readApplicationAccountFile(path string) (ApplicationAccount, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a fixed custody directory and a name of digits and letters
	if err != nil {
		return ApplicationAccount{}, fmt.Errorf("localevidence: application account: %w", err)
	}
	var account ApplicationAccount
	if json.Unmarshal(raw, &account) != nil || account.Address == "" || account.Email == "" || account.Password == "" {
		return ApplicationAccount{}, errors.New("localevidence: application account: the record is damaged")
	}
	return account, nil
}

// ForgetApplicationAccounts deletes the accounts kept for the gate: those of
// one application, of one person, or of one person in one application. "" stands
// for every application or every person.
func ForgetApplicationAccounts(workspaceRoot, application, subject string) error {
	if application == "" && strings.TrimSpace(subject) == "" {
		return errors.New("localevidence: application account: neither an application nor a person is named")
	}
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir+"/"+ApplicationSignInDir)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("localevidence: application account: %w", err)
	}
	for _, entry := range entries {
		name := applicationAccountFilePattern.FindStringSubmatch(entry.Name())
		if name == nil || (application != "" && name[1] != application) || (subject != "" && name[2] != ApplicationPersonKey(subject)) {
			continue
		}
		if err := os.Remove(filepath.Join(directory, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("localevidence: application account: %w", err)
		}
	}
	return nil
}
