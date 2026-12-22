package nativehost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lancert"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// The Hub listener (stackkit-server :8084) is reachable from every peer of the
// core network and from the host, so the Hub trusts a LAN listener claim only
// together with the per-install Hub LAN credential (identity.homeHubLANGated).
// The core router presents it through a file-provider headers middleware that
// only its LAN-gated Hub router names (architecturev2renderer
// HubLANListenerMiddleware). The middleware lives in the router's private
// policy directory (router-tls, 0700, file 0600), which the router already
// watches; the value never reaches a Compose file, a label, the process
// environment, a log or a receipt (StackKits platform-c0udeo).
const hubLANListenerMaxFileSize = 4 << 10

// prepareCoreHubLANListener mints the credential once and writes the router
// middleware that presents it. A credential minted for an already running
// core records the pending server recreate in runtimeDir
// (stackKitServerRecreateMarker), so an Apply that fails before the recreate
// still recreates the server on its retry.
func prepareCoreHubLANListener(workspaceRoot, runtimeDir string) (recreate bool, err error) {
	credential, minted, err := localevidence.EnsureHomeHubLANCredential(workspaceRoot)
	if err != nil {
		return false, err
	}
	// Only a server an earlier Apply started needs the recreate; compose.yaml
	// is rewritten after this step, so it exists here only from that Apply.
	if _, statErr := os.Lstat(filepath.Join(runtimeDir, "compose.yaml")); minted && statErr == nil {
		if err := os.WriteFile(filepath.Join(runtimeDir, stackKitServerRecreateMarker), nil, 0o600); err != nil {
			return false, fmt.Errorf("record the pending stackkit-server recreate: %w", err)
		}
	}
	dir := filepath.Join(workspaceRoot, filepath.FromSlash(localevidence.HomeHubLANRouterPolicyRelDir))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return false, fmt.Errorf("create the router policy directory: %w", err)
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, errors.New("the router policy directory is not a plain directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return false, fmt.Errorf("restrict the router policy directory: %w", err)
	}
	content := hubLANListenerRouterPolicy(credential)
	path := filepath.Join(dir, localevidence.HomeHubLANRouterPolicyFile)
	if current, readErr := readRouterPolicyFile(dir, localevidence.HomeHubLANRouterPolicyFile); readErr == nil && bytes.Equal(current, content) {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0o600 {
			return minted, nil
		}
	}
	uid, gid := -1, -1
	if os.Geteuid() == 0 {
		if owner, ownerGID, ownerErr := localevidence.StackKitServerOwner(workspaceRoot); ownerErr == nil {
			uid, gid = owner, ownerGID
		}
	}
	if err := lancert.WriteConfined(dir, localevidence.HomeHubLANRouterPolicyFile, content, 0o600, uid, gid); err != nil {
		return false, fmt.Errorf("write the router Hub LAN listener middleware: %w", err)
	}
	return minted, nil
}

// hubLANListenerRouterPolicy sets the credential header on the request,
// replacing any client copy. strconv.Quote keeps the YAML scalar exact.
func hubLANListenerRouterPolicy(credential []byte) []byte {
	return []byte("# Written by stackkit apply. The core router's LAN-gated Hub router presents\n" +
		"# this credential to the Hub listener; nothing else holds it.\n" +
		"http:\n  middlewares:\n    " + architecturev2renderer.HubLANListenerMiddleware + ":\n      headers:\n        customRequestHeaders:\n          " +
		identity.HomeHubLANCredentialHeader + ": " + strconv.Quote(string(credential)) + "\n")
}

func readRouterPolicyFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, hubLANListenerMaxFileSize))
}
