package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func prepareBundleOutput(outFlag string) (outRoot, parent, base, staging string, err error) {
	outRoot, err = filepath.Abs(outFlag)
	if err != nil {
		return "", "", "", "", err
	}
	parent, base, err = guardedOutput(outRoot)
	if err != nil {
		return "", "", "", "", err
	}
	if err = os.MkdirAll(parent, 0o755); err != nil {
		return "", "", "", "", err
	}
	staging, err = os.MkdirTemp(parent, "."+base+"-staging-")
	return outRoot, parent, base, staging, err
}

func writeGeneratedJSON(root *os.Root, relativePath string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeCanonicalJSON(root, relativePath, data)
}

func writeCanonicalJSON(root *os.Root, relativePath string, data []byte) error {
	var compact any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&compact); err != nil {
		return err
	}
	pretty, err := json.MarshalIndent(compact, "", "  ")
	if err != nil {
		return err
	}
	return writeGenerated(root, relativePath, append(pretty, '\n'))
}

func writeGenerated(root *os.Root, relativePath string, data []byte) error {
	if root == nil {
		return fmt.Errorf("generated output root is required")
	}
	if err := validateRelativeSourcePath(relativePath); err != nil {
		return fmt.Errorf("generated output path: %w", err)
	}
	clean := filepath.Clean(filepath.FromSlash(relativePath))
	if parent := filepath.Dir(clean); parent != "." {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create generated output parent for %s: %w", relativePath, err)
		}
	}
	file, err := root.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create generated output %s: %w", relativePath, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
	}()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("write generated output %s: %w", relativePath, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync generated output %s: %w", relativePath, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close generated output %s: %w", relativePath, err)
	}
	closed = true
	return nil
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func guardedOutput(outRoot string) (string, string, error) {
	clean := filepath.Clean(outRoot)
	if clean == "" || clean == "." || filepath.Dir(clean) == clean {
		return "", "", fmt.Errorf("unsafe bundle output path %q", outRoot)
	}
	parent, base := filepath.Dir(clean), filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "", "", fmt.Errorf("unsafe bundle output directory %q", outRoot)
	}
	if base != "authority_bundle" && base != "contract_fixture_bundle" {
		return "", "", fmt.Errorf("bundle output directory must be named authority_bundle or contract_fixture_bundle, got %q", base)
	}
	return parent, base, nil
}

func replaceGeneratedDirectory(staging, outRoot, parent, base string) error {
	if filepath.Dir(filepath.Clean(staging)) != parent || filepath.Dir(filepath.Clean(outRoot)) != parent {
		return fmt.Errorf("refusing to replace output outside guarded parent %s", parent)
	}
	if _, err := os.Lstat(outRoot); os.IsNotExist(err) {
		return os.Rename(staging, outRoot)
	} else if err != nil {
		return err
	}
	// Readers may hold an embedded bundle open on Windows. An identical
	// generation needs no replacement; retain its complete verified tree.
	if same, err := generatedDirectoriesEqual(staging, outRoot); err != nil {
		return err
	} else if same {
		return removeGuardedTree(staging, parent, "."+base+"-staging-")
	}

	backup, err := os.MkdirTemp(parent, "."+base+"-previous-")
	if err != nil {
		return err
	}
	if err := os.Remove(backup); err != nil {
		return err
	}
	if err := os.Rename(outRoot, backup); err != nil {
		return err
	}
	if err := os.Rename(staging, outRoot); err != nil {
		if rollbackErr := os.Rename(backup, outRoot); rollbackErr != nil {
			return fmt.Errorf("install generated bundle: %v; rollback failed: %w", err, rollbackErr)
		}
		return err
	}
	if err := removeGuardedTree(backup, parent, "."+base+"-previous-"); err != nil {
		return fmt.Errorf("remove previous generated bundle: %w", err)
	}
	return nil
}

func generatedDirectoriesEqual(left, right string) (bool, error) {
	for _, root := range []string{left, right} {
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false, err
		}
	}
	l, err := os.ReadDir(left)
	if err != nil {
		return false, err
	}
	r, err := os.ReadDir(right)
	if err != nil || len(l) != len(r) {
		return false, err
	}
	for i, entry := range l {
		other := r[i]
		if entry.Name() != other.Name() || entry.Type() != other.Type() {
			return false, nil
		}
		lp, rp := filepath.Join(left, entry.Name()), filepath.Join(right, other.Name())
		if entry.IsDir() {
			if same, err := generatedDirectoriesEqual(lp, rp); err != nil || !same {
				return false, err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			return false, nil
		}
		a, err := os.ReadFile(lp)
		if err != nil {
			return false, err
		}
		b, err := os.ReadFile(rp)
		if err != nil || !bytes.Equal(a, b) {
			return false, err
		}
	}
	return true, nil
}

func removeGuardedTree(target, parent, requiredPrefix string) error {
	cleanTarget, cleanParent := filepath.Clean(target), filepath.Clean(parent)
	if target == "" || cleanTarget == "." || filepath.Dir(cleanTarget) != cleanParent ||
		!strings.HasPrefix(filepath.Base(cleanTarget), requiredPrefix) {
		return fmt.Errorf("refusing unsafe recursive removal %q", target)
	}
	return os.RemoveAll(cleanTarget)
}
