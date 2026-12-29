// Package kombifynotify is the node-side custody of the opt-in "kombify
// notify" integration of Smart Home.
//
// StackKits is the node's custody holder. When the owner turns on the
// kombify-notify workload setting, Apply creates two files next to the access
// manifest, in <workspace>/.stackkit/kombify-notify/:
//
//   - token holds the bearer secret that Home Assistant presents to the local
//     Homelab agent. Apply replaces a pre-isolation token once and then keeps it.
//   - listen holds the single host:port the agent must bind. It is the
//     gateway address of the Docker network Home Assistant is attached to, so
//     the container can reach it and nothing else can.
//
// StackKits writes both files. The agent observes changes and rebinds.
// Home Assistant receives its header as an owner-only file outside /config.
// No plan, receipt, state file, log or command line carries it.
package kombifynotify

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	// Port is the node-local port the Homelab agent binds.
	Port = 18741
	// DirectoryRelPath is the custody directory beside .stackkit/access.json.
	DirectoryRelPath = ".stackkit/kombify-notify"
	// TokenFile and ListenFile are the two files the agent reads.
	TokenFile  = "token"
	ListenFile = "listen"

	// Unmarked values may still be in the native backups of earlier homes.
	tokenPrefix = "v2."
	tokenBytes  = 32
	// tokenLength is the unpadded base64url length of tokenBytes.
	tokenLength = 43
)

// ErrCustodyMissing means the owner enabled the integration but Apply has not
// created its token yet. Inspection never creates it.
var ErrCustodyMissing = errors.New("kombify notify token custody is missing")

var errExposed = errors.New("kombify notify credential is not owner-only; apply Smart Home to replace it")

func tokenRelPath() string  { return DirectoryRelPath + "/" + TokenFile }
func listenRelPath() string { return DirectoryRelPath + "/" + ListenFile }

// ListenAddress renders the exact host:port line the agent binds.
func ListenAddress(gateway netip.Addr) (string, error) {
	if err := ValidateGateway(gateway); err != nil {
		return "", err
	}
	return netip.AddrPortFrom(gateway, Port).String(), nil
}

// ValidateGateway admits only a private IPv4 address of a container bridge.
// A public, loopback, link-local or unspecified address would either expose
// the agent or be unreachable from a bridged container.
func ValidateGateway(gateway netip.Addr) error {
	if !gateway.IsValid() || !gateway.Is4() || !gateway.IsPrivate() || gateway.IsLoopback() || gateway.IsUnspecified() {
		return errors.New("kombify notify listens only on the private gateway address of the Home Assistant container network")
	}
	return nil
}

// Ensure creates the credential at first Apply. The first Apply after
// moving the header out of /config also invalidates the previous credential.
// The listener watches its existing file and reloads the new value.
func Ensure(workspace string, gateway netip.Addr) (string, error) {
	listen, err := ListenAddress(gateway)
	if err != nil {
		return "", err
	}
	return update(workspace, listen, "")
}

// Disable revokes the listener credential on a Smart Home Apply without
// notifications. In particular, copies in older archives must stop working
// even in homes that left notifications off during the upgrade.
func Disable(workspace string) error {
	_, err := update(workspace, "", "")
	return err
}

// RevokeRemoved disables the listener only for the credential mounted
// in the workload just observed absent. A later Apply owns its replacement.
func RevokeRemoved(workspace string, header []byte) error {
	if len(header) == 0 {
		return errors.New("missing Smart Home notification header for removal")
	}
	_, err := update(workspace, "", string(header))
	return err
}

func update(workspace, listen, removedHeader string) (string, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	if listen == "" {
		if _, err := view.Lstat(DirectoryRelPath); errors.Is(err, fs.ErrNotExist) {
			return "", nil
		} else if err != nil {
			return "", err
		}
	}
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Close() }()
	if listen != "" {
		if err := tx.MkdirAll(DirectoryRelPath, 0o700); err != nil {
			return "", fmt.Errorf("create kombify notify custody directory: %w", err)
		}
	}
	lock, err := tx.TryAcquireOutputLock(DirectoryRelPath)
	if err != nil {
		return "", fmt.Errorf("lock kombify notify custody: %w", err)
	}
	defer func() { _ = lock.Release() }()
	if listen == "" {
		if removedHeader != "" {
			current, err := readToken(view)
			if err != nil && !errors.Is(err, ErrCustodyMissing) {
				return "", err
			}
			if err == nil && HomeAssistantAuthorizationYAML(current) != removedHeader {
				return "", errors.New("Smart Home notification credential changed during removal")
			}
		}
		// The listener stops on a missing credential. Remove it first and
		// leave unrelated entries, including the owner's files, alone.
		for _, path := range []string{tokenRelPath(), listenRelPath()} {
			info, err := view.Lstat(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			if err := tx.RemoveRegularFile(path, info); err != nil {
				return "", fmt.Errorf("revoke kombify notify: %w", err)
			}
		}
		return "", root.VerifyPathIdentity()
	}
	info, err := view.Lstat(DirectoryRelPath)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return "", errors.New("restrict the kombify notify custody directory to the owner (0700) and apply Smart Home again")
	}
	token, err := readToken(view)
	if errors.Is(err, ErrCustodyMissing) || errors.Is(err, errExposed) || (err == nil && !strings.HasPrefix(token, tokenPrefix)) {
		token, err = issueToken(view)
	}
	if err != nil {
		return "", err
	}
	if err := writeInstalled(view, listenRelPath(), []byte(listen+"\n")); err != nil {
		return "", fmt.Errorf("publish kombify notify listen address: %w", err)
	}
	return token, root.VerifyPathIdentity()
}

// Load reads the existing token without creating anything.
func Load(workspace string) (string, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	return readToken(view)
}

func issueToken(view confinedfs.View) (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", fmt.Errorf("generate kombify notify token: %w", err)
	}
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)
	if err := writeInstalled(view, tokenRelPath(), []byte(token+"\n")); err != nil {
		return "", fmt.Errorf("persist kombify notify token: %w", err)
	}
	return token, nil
}

func readToken(view confinedfs.View) (string, error) {
	file, err := view.Open(tokenRelPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrCustodyMissing
		}
		return "", fmt.Errorf("open kombify notify token: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect kombify notify token: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, 257))
	if err != nil {
		return "", fmt.Errorf("read kombify notify token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if len(raw) > 256 || !validToken(token) {
		// An unreadable value is never replaced silently: the owner decides
		// whether to delete it and let Apply issue a new one.
		return "", errors.New("kombify notify token is malformed; remove the file to issue a new one on the next Apply")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errExposed
	}
	return token, nil
}

func validToken(token string) bool {
	token = strings.TrimPrefix(token, tokenPrefix)
	if len(token) != tokenLength {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(decoded) == tokenBytes
}

func writeInstalled(view confinedfs.View, relative string, data []byte) error {
	result, err := view.WriteAtomic0600(relative, data)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("file was not durably installed")
	}
	return nil
}
