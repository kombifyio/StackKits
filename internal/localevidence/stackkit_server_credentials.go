package localevidence

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// The Core stackkit-server credentials live in their own custody directory so
// the owner-signed runtime inventories stay closed. The mcp/ subdirectory is
// the credential store the server reads through STACKKIT_MCP_TOKEN_FILE;
// per-agent credentials can join it without another mount (ADR-0044).
const (
	stackKitServerCustodyRelDir = ".stackkit/custody/stackkit-server"
	stackKitServerMCPDir        = "mcp"
	stackKitServerMCPTokenFile  = "token"
	stackKitServerAPIKeyFile    = "api-key"
	stackKitServerSecretBytes   = 32
)

// StackKitServerCredentials locates the apply-minted credentials. It never
// carries a credential value.
type StackKitServerCredentials struct {
	MCPTokenPath string
	// MCPTokenMinted is true only when this call created the MCP token.
	MCPTokenMinted bool
}

// EnsureStackKitServerCredentials mints the dedicated MCP token and the
// server API key once, each from 32 bytes of crypto/rand, into owner-only
// files. Existing credentials are kept, so a re-apply never rotates them.
func EnsureStackKitServerCredentials(workspaceRoot string) (StackKitServerCredentials, error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return StackKitServerCredentials{}, err
	}
	mcpDirectory := filepath.Join(directory, stackKitServerMCPDir)
	for _, dir := range []string{directory, mcpDirectory} {
		if err := ensurePrivateCustodyDirectory(dir); err != nil {
			return StackKitServerCredentials{}, err
		}
	}
	minted, err := ensureCustodySecretFile(mcpDirectory, stackKitServerMCPTokenFile, func(secret string) []byte {
		return []byte(secret + "\n")
	})
	if err != nil {
		return StackKitServerCredentials{}, fmt.Errorf("localevidence: StackKits MCP token: %w", err)
	}
	// stackkit-server refuses to start without an API key. The key guards its
	// REST API on the internal Core network; the router never publishes it.
	if _, err := ensureCustodySecretFile(directory, stackKitServerAPIKeyFile, func(secret string) []byte {
		return []byte(secret + "\n")
	}); err != nil {
		return StackKitServerCredentials{}, fmt.Errorf("localevidence: stackkit-server API key: %w", err)
	}
	return StackKitServerCredentials{
		MCPTokenPath:   filepath.Join(mcpDirectory, stackKitServerMCPTokenFile),
		MCPTokenMinted: minted,
	}, nil
}

// StackKitServerHubLANCredentialFile is the Basement core's Hub LAN
// credential: the core router presents it only on its LAN-gated Hub router,
// and the Hub's LAN-only routes refuse a request without it (StackKits
// platform-c0udeo). The server reads it through --hub-lan-credential-file.
const StackKitServerHubLANCredentialFile = "hub-lan-credential"

// HomeHubLANRouterPolicyRelDir and HomeHubLANRouterPolicyFile locate the
// router's copy of the credential: the file-provider middleware Apply writes
// into the core router's private policy directory. It is removed together
// with the custody copy.
const (
	HomeHubLANRouterPolicyRelDir = ".stackkit/runtime/basement-core/router-tls"
	HomeHubLANRouterPolicyFile   = "hub-lan-listener.yaml"
)

// EnsureHomeHubLANCredential mints the Hub LAN credential once (32 bytes of
// crypto/rand, base64url) into the owner-only stackkit-server custody and
// returns its value for the router projection. An existing credential is
// kept, so a re-apply never rotates it; minted is true only when this call
// created it.
func EnsureHomeHubLANCredential(workspaceRoot string) (credential []byte, minted bool, err error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return nil, false, err
	}
	if err := ensurePrivateCustodyDirectory(directory); err != nil {
		return nil, false, err
	}
	credential, minted, err = ensureServerReadableSecret(directory, StackKitServerHubLANCredentialFile)
	if err != nil {
		return nil, false, fmt.Errorf("localevidence: Hub LAN credential: %w", err)
	}
	return credential, minted, nil
}

// ensureServerReadableSecret mints a secret once and returns its value.
func ensureServerReadableSecret(directory, name string) (secret []byte, minted bool, err error) {
	minted, err = ensureCustodySecretFile(directory, name, func(secret string) []byte {
		return []byte(secret + "\n")
	})
	if err != nil {
		return nil, false, err
	}
	path := filepath.Join(directory, name)
	// A root Apply on a workspace whose custody belongs to the owner account
	// (the installer hands the workspace back after Apply) would otherwise
	// leave a root-owned file the server, which runs as the custody owner
	// with no capability, cannot read.
	if err := chownToCustodyOwner(directory, path); err != nil {
		return nil, false, err
	}
	if err := requirePrivateRuntimeFile(path); err != nil {
		return nil, false, err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // fixed custody path below the workspace
	if err != nil {
		return nil, false, err
	}
	return []byte(strings.TrimSpace(string(raw))), minted, nil
}

// ApplicationSignInDir is the directory below the stackkit-server custody with
// the passwords the Access Gate presents to applications for a signed-in
// person.
const ApplicationSignInDir = "application-sign-in"

// EnsureApplicationSignIn mints the password of one application once and
// returns it. An existing one is kept, so neither a re-apply nor an upgrade
// signs anybody out.
func EnsureApplicationSignIn(workspaceRoot, name string) (string, error) {
	directory, err := ensureApplicationSignInDirectory(workspaceRoot)
	if err != nil {
		return "", err
	}
	password, _, err := ensureServerReadableSecret(directory, name)
	if err != nil {
		return "", fmt.Errorf("localevidence: application sign-in: %w", err)
	}
	return string(password), nil
}

func ensureApplicationSignInDirectory(workspaceRoot string) (string, error) {
	custody, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(custody, ApplicationSignInDir)
	for _, dir := range []string{custody, directory} {
		if err := ensurePrivateCustodyDirectory(dir); err != nil {
			return "", err
		}
	}
	if err := chownToCustodyOwner(custody, directory); err != nil {
		return "", fmt.Errorf("localevidence: application sign-in: %w", err)
	}
	return directory, nil
}

// LoadApplicationSignIn returns the password Apply minted, or "" before it did.
func LoadApplicationSignIn(workspaceRoot, name string) (string, error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir+"/"+ApplicationSignInDir)
	if err != nil {
		return "", err
	}
	password, err := ReadApplicationSignIn(directory, name)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return password, err
}

// ReadApplicationSignIn reads one application's password from directory. Its
// error never carries the value.
func ReadApplicationSignIn(directory, name string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(directory, name)) //nolint:gosec // a fixed custody directory and a name of the closed sign-in list
	if err != nil {
		return "", fmt.Errorf("localevidence: application sign-in: %w", err)
	}
	password := strings.TrimSpace(string(raw))
	if password == "" {
		return "", errors.New("localevidence: application sign-in: the password file is empty")
	}
	return password, nil
}

// StackKitServerUserEnv names the Compose interpolation that carries the
// credential owner's uid:gid.
const StackKitServerUserEnv = "STACKKIT_SERVER_USER"

// StackKitServerWorkspaceEnv names the Compose interpolation that carries the
// workspace root, from which the Basement core mounts the applied plan and the
// owner runtime binding read-only into the Authority's identity workspace.
const StackKitServerWorkspaceEnv = "STACKKIT_WORKSPACE_DIR"

// StackKitServerComposeEnvironment returns the credential owner and the
// workspace root as Compose interpolation. The server container runs as that uid:gid, so it reads the
// owner-only files without any added capability. Before Apply has minted the
// credentials it returns nothing, and a Compose file that needs the value
// fails closed with guidance.
//
// It also carries the core's identity placement (JoinedCoreComposeEnvironment)
// so every Compose call of the core, Apply and service control alike, starts
// the same service set.
func StackKitServerComposeEnvironment(workspaceRoot string) []string {
	placement := JoinedCoreComposeEnvironment(workspaceRoot)
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return placement
	}
	owner, ok := stackKitServerCredentialOwner(directory)
	if !ok {
		return placement
	}
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return placement
	}
	return append([]string{StackKitServerUserEnv + "=" + owner, StackKitServerWorkspaceEnv + "=" + absolute}, placement...)
}

// StackKitServerOwner is the uid and gid the core's stackkit-server runs as
// (the owner of its credentials, the account that ran Apply and owns the
// custody). The host-side identity signer runs as this account too and
// answers only it (and root).
func StackKitServerOwner(workspaceRoot string) (uid, gid int, err error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return -1, -1, err
	}
	owner, ok := stackKitServerCredentialOwner(directory)
	if !ok {
		return -1, -1, errors.New("localevidence: the stackkit-server credentials are missing; run stackkit apply")
	}
	rawUID, rawGID, _ := strings.Cut(owner, ":")
	uid, uidErr := strconv.Atoi(rawUID)
	gid, gidErr := strconv.Atoi(rawGID)
	if uidErr != nil || gidErr != nil || uid < 0 || gid < 0 {
		return -1, -1, errors.New("localevidence: the stackkit-server credential owner is not a uid:gid")
	}
	return uid, gid, nil
}

// StackKitServerMCPTokenPath returns the MCP token location for owner-facing
// output; it does not read or create the token.
func StackKitServerMCPTokenPath(workspaceRoot string) (string, error) {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, stackKitServerMCPDir, stackKitServerMCPTokenFile), nil
}

// RemoveStackKitServerCredentials deletes the credentials with the runtime
// that used them, so an uninstalled Core leaves no valid MCP credential.
func RemoveStackKitServerCredentials(workspaceRoot string) error {
	directory, err := confinedCustodyPath(workspaceRoot, stackKitServerCustodyRelDir)
	if err != nil {
		return err
	}
	// The router's copy of the Hub LAN credential goes with the custody copy.
	routerPolicy, err := confinedCustodyPath(workspaceRoot, HomeHubLANRouterPolicyRelDir)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(routerPolicy, HomeHubLANRouterPolicyFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("localevidence: remove the router Hub LAN credential: %w", err)
	}
	if info, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("localevidence: inspect stackkit-server custody: %w", err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("localevidence: stackkit-server custody is not a plain directory")
	}
	if err := os.RemoveAll(directory); err != nil {
		return fmt.Errorf("localevidence: remove stackkit-server custody: %w", err)
	}
	return nil
}

// EnsurePrivateCustodyDirectory creates or keeps a workspace custody
// directory as a plain 0700 directory, refusing a symlink or another file in
// its place, before a container bind-mounts it.
func EnsurePrivateCustodyDirectory(workspaceRoot, relative string) error {
	directory, err := confinedCustodyPath(workspaceRoot, relative)
	if err != nil {
		return err
	}
	return ensurePrivateCustodyDirectory(directory)
}

func ensurePrivateCustodyDirectory(directory string) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("localevidence: create %s: %w", filepath.Base(directory), err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("localevidence: inspect %s: %w", filepath.Base(directory), err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("localevidence: %s is not a plain directory", filepath.Base(directory))
	}
	return os.Chmod(directory, 0o700)
}

// ensureCustodySecretFile keeps a valid existing file and otherwise publishes
// a fresh secret without replacing a file that appeared concurrently.
func ensureCustodySecretFile(directory, name string, render func(string) []byte) (bool, error) {
	path := filepath.Join(directory, name)
	if _, err := os.Lstat(path); err == nil {
		if err := requirePrivateRuntimeFile(path); err != nil {
			return false, err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // fixed custody path below the workspace
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(string(raw)) == "" {
			return false, fmt.Errorf("%s is empty; delete it to mint a new credential", path)
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	secret, err := randomRuntimeSecret(stackKitServerSecretBytes, base64.RawURLEncoding)
	if err != nil {
		return false, err
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return false, err
	}
	result, err := view.WriteAtomic0600NoReplace(name, render(secret))
	if err != nil {
		return false, err
	}
	if !result.Installed || !result.FileSynced {
		return false, errors.New("credential write did not prove an installed private file")
	}
	return true, restrictFileToCurrentUser(path)
}
