package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

// The identity workspace of a core that is its own Authority (the Basement
// core and the standalone Cloud core) holds verification custody only
// (homelab identity target §4, §9; StackKits enpy). Apply prepares what the
// core mounts (internal/architecturev2renderer): the verification custody
// directory (read-write: device registry, device issuer, Home trust, sessions,
// app passes), the public Authority record (read-only) and the directory of
// the host-side identity signer's socket, and runs that signer as a systemd
// service with the Owner custody, the step-ca root and the Pocket ID admin
// key, which never enter the container. The joined Cloud core and a Fleet
// member are no Authority: Apply prepares none of this there.
const (
	coreIdentitySignerUnit       = "stackkit-identity-signer.service"
	coreIdentitySignerSystemdDir = "/etc/systemd/system"
	// CoreIdentitySignerSocketDir is below the workspace; the core mounts it
	// read-only at /run/stackkit-identity-signer.
	CoreIdentitySignerSocketDir  = ".stackkit/identity-signer"
	coreIdentitySignerSocketName = "signer.sock"
)

// prepareCoreIdentityCustody creates the directories the Basement core mounts
// and writes the public Authority record, then installs and starts the
// host-side signer. An Authority without its signer fails Apply: its LAN
// enrollment listener would have no certificate, device recovery would be
// gone and the Home trust would lapse within a day.
func prepareCoreIdentityCustody(workspaceRoot string) error {
	// lan-tls/live holds the LAN-name certificate once `stackkit reach
	// lan-certificate issue` obtained it; the core mounts it read-only.
	// public-tls/live holds the public-names certificate of a public identity
	// origin (`stackkit reach public-certificate issue`); the router mounts it.
	if err := createCoreIdentityDirectories(workspaceRoot, ".stackkit/custody/lan-tls/live", localevidence.PublicRouterCertificateRelDir); err != nil {
		return err
	}
	if _, err := localevidence.WriteHomeAuthorityPublic(workspaceRoot, time.Now()); err != nil {
		if errors.Is(err, localevidence.ErrOwnerCustodyMissing) {
			// A Fleet member is no Authority: no signer, no Authority record.
			return handCoreCustodyToWorkspaceOwner(workspaceRoot)
		}
		return fmt.Errorf("write the public Authority record the core verifies against: %w", err)
	}
	return startCoreIdentitySigner(workspaceRoot)
}

// prepareCloudCoreIdentityCustody is the same preparation for the standalone
// Cloud core, which is its own Authority. A server without Owner custody (a
// Fleet member) is refused before anything is created. The Hub LAN credential
// is minted because the Hub listener does not start without one; no Cloud
// router presents it, so the Hub's LAN-only routes stay closed there. A
// server an earlier release started has no Hub listener; the changed Compose
// project recreates it, so it needs no separate recreate.
func prepareCloudCoreIdentityCustody(workspaceRoot string) error {
	if _, err := localevidence.LoadOwnerCustody(workspaceRoot); err != nil {
		return fmt.Errorf("a standalone Cloud home is its own Authority and needs its Owner custody: %w", err)
	}
	if err := createCoreIdentityDirectories(workspaceRoot); err != nil {
		return err
	}
	if _, err := localevidence.WriteHomeAuthorityPublic(workspaceRoot, time.Now()); err != nil {
		return fmt.Errorf("write the public Authority record the core verifies against: %w", err)
	}
	if _, _, err := localevidence.EnsureHomeHubLANCredential(workspaceRoot); err != nil {
		return fmt.Errorf("mint the Hub listener credential: %w", err)
	}
	return startCoreIdentitySigner(workspaceRoot)
}

func createCoreIdentityDirectories(workspaceRoot string, additional ...string) error {
	for _, directory := range append([]string{".stackkit/own-applications", ".stackkit/custody/home-verifier", localevidence.HomeAuthorityCustodyRelDir, CoreIdentitySignerSocketDir}, additional...) {
		if err := os.MkdirAll(filepath.Join(workspaceRoot, filepath.FromSlash(directory)), 0o700); err != nil {
			return fmt.Errorf("create %s for the core: %w", directory, err)
		}
	}
	return nil
}

func startCoreIdentitySigner(workspaceRoot string) error {
	if err := handCoreCustodyToWorkspaceOwner(workspaceRoot); err != nil {
		return err
	}
	if err := ensureCoreIdentitySigner(workspaceRoot); err != nil {
		return fmt.Errorf("start the host-side identity signer (stackkit-identity-signer.service), which holds the Authority's Owner custody for the core: %w; run stackkit apply as root on a systemd host", err)
	}
	return nil
}

// handCoreCustodyToWorkspaceOwner runs before the signer starts and before
// Compose resolves the server account (StackKitServerOwner): everything the
// signer and the core's stackkit-server read belongs to the workspace owner,
// the account the installer hands the workspace back to after a sudo Apply.
func handCoreCustodyToWorkspaceOwner(workspaceRoot string) error {
	if err := localevidence.HandCoreCustodyToWorkspaceOwner(workspaceRoot,
		".stackkit/custody", CoreIdentitySignerSocketDir, ".stackkit/own-applications", ".stackkit/evidence",
		".stackkit/runtime/basement-core/router-tls", "deploy/.stackkit"); err != nil {
		return fmt.Errorf("give the core custody to the workspace owner: %w", err)
	}
	if err := localevidence.HandWorkspaceFileToOwner(workspaceRoot, "stack-spec.yaml"); err != nil {
		return fmt.Errorf("give the homelab's description to the workspace owner: %w", err)
	}
	return nil
}

// coreIdentitySignerBinary is the signer's own copy of the stackkit release:
// root-owned, so no account that could write the CLI Apply ran from can
// replace what the service runs with the Owner custody.
const coreIdentitySignerBinary = "/usr/local/lib/stackkit/stackkit-identity-signer"

// ensureCoreIdentitySigner installs the signer's binary and systemd unit
// (only what changed) and keeps it enabled and running as the account that
// owns the custody and runs the core server; every Apply restarts it, so a
// new release replaces the running signer.
func ensureCoreIdentitySigner(workspaceRoot string) error {
	if runtime.GOOS != "linux" {
		return errors.New("the signer is a systemd service on Linux")
	}
	if os.Geteuid() != 0 {
		return actionableerror.WithDiagnostic(
			"root_required",
			errors.New("linux apply requires root for stackkit-identity-signer"),
		)
	}
	if info, err := os.Stat("/run/systemd/system"); err != nil || !info.IsDir() {
		return errors.New("systemd is not the running init")
	}
	source, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(source); resolveErr == nil {
		source = resolved
	}
	if strings.HasSuffix(source, ".test") {
		return errors.New("a test binary never becomes a system service")
	}
	root, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return err
	}
	uid, gid, err := localevidence.StackKitServerOwner(root)
	if err != nil {
		return err
	}
	if strings.ContainsAny(root, " \t\n\"'%$\\") {
		return errors.New("the workspace path holds characters a systemd unit cannot carry; move it to a plain path")
	}
	if err := installCoreIdentitySignerBinary(source); err != nil {
		return err
	}
	socket := filepath.Join(root, filepath.FromSlash(CoreIdentitySignerSocketDir), coreIdentitySignerSocketName)
	unit := "[Unit]\nDescription=StackKits identity signer: the Authority's Owner custody for its core\n" +
		"After=network-online.target docker.service\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nUser=" + strconv.Itoa(uid) + "\nGroup=" + strconv.Itoa(gid) + "\nWorkingDirectory=" + root + "\n" + runtimeprofile.UnitEnvironment() +
		"ExecStart=" + coreIdentitySignerBinary + " --chdir " + root + " device signer --socket " + socket + " --peer-uid " + strconv.Itoa(uid) + "\n" +
		"Restart=always\nRestartSec=5\nUMask=0077\nNoNewPrivileges=true\nPrivateTmp=true\nProtectSystem=full\n\n" +
		"[Install]\nWantedBy=multi-user.target\n"
	path := filepath.Join(coreIdentitySignerSystemdDir, coreIdentitySignerUnit)
	changed := true
	if current, readErr := os.ReadFile(path); readErr == nil && string(current) == unit { //nolint:gosec // fixed systemd unit path
		changed = false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if changed {
		if err := os.WriteFile(path, []byte(unit), 0o644); err != nil { //nolint:gosec // a systemd unit is world-readable
			return err
		}
		if err := runSystemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if err := runSystemctl(ctx, "enable", coreIdentitySignerUnit); err != nil {
		return err
	}
	if err := runSystemctl(ctx, "restart", coreIdentitySignerUnit); err != nil {
		return err
	}
	return runSystemctl(ctx, "is-active", "--quiet", coreIdentitySignerUnit)
}

func ownedCoreIdentitySignerUnit(workspaceRoot string) (string, bool, error) {
	if runtime.GOOS != "linux" {
		return "", false, nil
	}
	root, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", false, err
	}
	evalRoot := ""
	if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		evalRoot = resolved
	}
	unitPath := filepath.Join(coreIdentitySignerSystemdDir, coreIdentitySignerUnit)
	unitBytes, readErr := os.ReadFile(unitPath) //nolint:gosec // fixed systemd unit path
	if errors.Is(readErr, os.ErrNotExist) {
		return unitPath, false, nil
	}
	if readErr != nil {
		return "", false, readErr
	}
	unitText := string(unitBytes)
	ownsUnit := strings.Contains(unitText, "WorkingDirectory="+root+"\n") ||
		(evalRoot != "" && strings.Contains(unitText, "WorkingDirectory="+evalRoot+"\n"))
	return unitPath, ownsUnit, nil
}

// CheckRemoveCoreIdentitySignerAccess verifies before destructive teardown
// whether this process can remove an existing workspace-owned host identity
// signer unit. It returns nil on non-Linux hosts or when no owned unit exists.
func CheckRemoveCoreIdentitySignerAccess(workspaceRoot string) error {
	_, owned, err := ownedCoreIdentitySignerUnit(workspaceRoot)
	if err != nil || !owned {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("removing stackkit-identity-signer.service requires root; rerun with sudo")
	}
	return nil
}

// RemoveCoreIdentitySigner stops, disables, and deletes the workspace-owned
// host identity signer systemd unit (and optionally removes the root-owned
// signer binary on whole-deployment removal). If the unit is absent or belongs
// to a different workspace, it leaves it untouched and returns nil.
func RemoveCoreIdentitySigner(ctx context.Context, workspaceRoot string, removeBinary bool) error {
	unitPath, owned, err := ownedCoreIdentitySignerUnit(workspaceRoot)
	if err != nil {
		return err
	}
	if !owned {
		if unitPath != "" && removeBinary && os.Geteuid() == 0 {
			if _, statErr := os.Stat(unitPath); errors.Is(statErr, os.ErrNotExist) {
				_ = os.Remove(coreIdentitySignerBinary)
				_ = os.Remove(filepath.Dir(coreIdentitySignerBinary))
			}
		}
		return nil
	}
	if os.Geteuid() != 0 {
		return errors.New("removing stackkit-identity-signer.service requires root; rerun with sudo")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if disableErr := runSystemctl(opCtx, "disable", "--now", coreIdentitySignerUnit); disableErr != nil {
		if activeErr := runSystemctl(opCtx, "is-active", "--quiet", coreIdentitySignerUnit); activeErr == nil {
			return fmt.Errorf("disable %s: %w", coreIdentitySignerUnit, disableErr)
		}
	}
	if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", unitPath, err)
	}
	if err := runSystemctl(opCtx, "daemon-reload"); err != nil {
		return err
	}
	if activeErr := runSystemctl(opCtx, "is-active", "--quiet", coreIdentitySignerUnit); activeErr == nil {
		return fmt.Errorf("%s remained active after removal", coreIdentitySignerUnit)
	}
	if removeBinary {
		if err := os.Remove(coreIdentitySignerBinary); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", coreIdentitySignerBinary, err)
		}
		_ = os.Remove(filepath.Dir(coreIdentitySignerBinary))
	}
	return nil
}

// installCoreIdentitySignerBinary copies the running release into the
// root-owned signer path (0755 under a root-owned 0755 directory), replacing
// it atomically when its content changed.
func installCoreIdentitySignerBinary(source string) error {
	directory := filepath.Dir(coreIdentitySignerBinary)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	if err := os.Chown(directory, 0, 0); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0o755); err != nil { //nolint:gosec // a root-owned program directory
		return err
	}
	want, err := os.ReadFile(source) //nolint:gosec // the running stackkit release
	if err != nil {
		return err
	}
	if current, readErr := os.ReadFile(coreIdentitySignerBinary); readErr == nil && bytes.Equal(current, want) {
		return nil
	}
	temporary, err := os.CreateTemp(directory, ".stackkit-identity-signer-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	if _, err := temporary.Write(want); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chown(temporary.Name(), 0, 0); err != nil {
		return err
	}
	if err := os.Chmod(temporary.Name(), 0o755); err != nil { //nolint:gosec // an executable program
		return err
	}
	return os.Rename(temporary.Name(), coreIdentitySignerBinary)
}

func runSystemctl(ctx context.Context, args ...string) error {
	output, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput() //nolint:gosec // fixed program, fixed arguments
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}
