package upgradelifecycle

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
)

func copyWorkspace(source, target string, maxFiles int, maxBytes int64) error {
	sourceInfo, err := os.Lstat(source)
	if err != nil || !sourceInfo.IsDir() || sourceInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("workspace must be a real directory")
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return err
	}
	count := 0
	var total int64
	return filepath.Walk(source, func(current string, info os.FileInfo, walkErr error) error {
		// The network watcher and the backup schedule keep running and remove
		// their lock and temporary files while the copy walks past them. Such a
		// file is simply no longer part of the workspace.
		if errors.Is(walkErr, os.ErrNotExist) && current != source {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, current)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		portable := filepath.ToSlash(relative)
		// Native OpenTofu downloads providers beneath this cache. Target
		// generation initializes its own cache; retain configuration, state and
		// dependency locks outside it, without following provider symlinks.
		if strings.HasPrefix(portable, ".stackkit/runtime/") && path.Base(portable) == ".terraform" &&
			path.Base(path.Dir(portable)) == opentofu.RootDirName {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Target generation needs the same verified Owner custody to sign its
		// shadow artifacts. Prior mutation and upgrade journals, as well as the
		// live host identity-signer socket, are bound to the source workspace
		// and must not be replayed in this disposable root.
		if portable == ".git" || strings.HasPrefix(portable, ".git/") ||
			portable == ".stackkit/releases" || strings.HasPrefix(portable, ".stackkit/releases/") ||
			portable == ".stackkit/"+providerMirrorsDir || strings.HasPrefix(portable, ".stackkit/"+providerMirrorsDir+"/") ||
			portable == ".stackkit/logs" || strings.HasPrefix(portable, ".stackkit/logs/") ||
			portable == ".stackkit/evidence" || strings.HasPrefix(portable, ".stackkit/evidence/") ||
			portable == ".stackkit/upgrades" || strings.HasPrefix(portable, ".stackkit/upgrades/") ||
			portable == ".stackkit/lifecycle-mutations" || strings.HasPrefix(portable, ".stackkit/lifecycle-mutations/") ||
			portable == nativehost.CoreIdentitySignerSocketDir || strings.HasPrefix(portable, nativehost.CoreIdentitySignerSocketDir+"/") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("workspace path %q is a symlink", portable)
		}
		destination := filepath.Join(target, relative)
		if info.IsDir() {
			return os.Mkdir(destination, 0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("workspace path %q is not a regular file", portable)
		}
		input, err := os.Open(current) // #nosec G122 -- the opened file is compared with the Lstat result of this walk entry (os.SameFile) before any byte is copied
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		count++
		total += info.Size()
		if count > maxFiles || info.Size() < 0 || total > maxBytes {
			_ = input.Close()
			return fmt.Errorf("workspace exceeds inspection limits (%d files, %d bytes)", maxFiles, maxBytes)
		}
		if opened, statErr := input.Stat(); statErr != nil || !os.SameFile(info, opened) {
			_ = input.Close()
			return fmt.Errorf("workspace path %q changed while it was copied", portable)
		}
		output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			_ = input.Close()
			return err
		}
		written, copyErr := io.Copy(output, input)
		inputCloseErr := input.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if inputCloseErr != nil {
			return inputCloseErr
		}
		if closeErr != nil {
			return closeErr
		}
		if written != info.Size() {
			return fmt.Errorf("workspace file %q changed while copying", portable)
		}
		return nil
	})
}
