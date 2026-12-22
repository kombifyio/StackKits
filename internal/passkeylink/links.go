// Package passkeylink keeps the list of one-time links that may lead to a new
// passkey: the issuers add to it, the guard of Pocket ID
// (internal/auth/passkeyguard) reads and spends it. It is apart from the guard
// so that the public stackkit CLI can issue links without the server's packages.
package passkeylink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// One-time links that may lead to a new passkey. Pocket ID issues such links
// in several ways, and a stolen session reaches some of them: the admin API,
// an API key, the MCP endpoint, a code mailed to a changed address. Only a
// link this homelab issued itself, or one an administrator made after a
// passkey confirmation, is listed here. Every other link still signs in, but
// registers no passkey.
//
// The list lives in the verification custody, which the host writes and the
// core's stackkit-server reads. An entry is a hash as its file name and holds
// nothing.
const linksDir = ".stackkit/custody/home-verifier/passkey-links"

// linkRetention outlives Pocket ID's longest link (31 days). Pocket ID ends a
// link itself; the entry only has to be there until then.
const linkRetention = 32 * 24 * time.Hour

// Issuer is the part of the Pocket ID client Issue needs.
type Issuer interface {
	CreateOneTimeAccessToken(ctx context.Context, userID string, ttl time.Duration) (string, error)
	RetireOneTimeAccessToken(ctx context.Context, token string) error
}

// Issue creates a one-time link of subject that may register a passkey.
// A link that cannot be listed would sign in without leading to a passkey, so
// it is ended and nobody gets it.
func Issue(ctx context.Context, root string, issuer Issuer, subject string, lifetime time.Duration) (string, error) {
	token, err := issuer.CreateOneTimeAccessToken(ctx, subject, lifetime)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", err
	}
	if err := Allow(root, token); err != nil {
		_ = issuer.RetireOneTimeAccessToken(ctx, token)
		return "", errors.New("passkeylink: the passkey link could not be recorded")
	}
	return token, nil
}

// linkEntry names the entry of token. Pocket ID reads a typed code with these
// letters replaced, so the entry does too.
func linkEntry(token string) string {
	typed := strings.NewReplacer("I", "1", "i", "1", "O", "0", "o", "0").Replace(token)
	digest := sha256.Sum256([]byte(typed))
	return linksDir + "/" + hex.EncodeToString(digest[:])
}

// Allow lists token as a link that may register a passkey.
func Allow(root, token string) error {
	if err := editLinks(root, func(tx *confinedfs.Transaction) error {
		if err := tx.MkdirAll(linksDir, 0o700); err != nil {
			return err
		}
		// An old entry that stays does no harm: Pocket ID ended its link.
		entries, _ := tx.Walk(linksDir)
		for _, entry := range entries {
			if entry.Info.Mode().IsRegular() && time.Since(entry.Info.ModTime()) > linkRetention {
				_ = tx.RemoveRegularFile(entry.Path, entry.Info)
			}
		}
		if known, _, err := tx.Exists(linkEntry(token)); err != nil || known {
			return err
		}
		return tx.WriteFileExclusive(linkEntry(token), nil, 0o600)
	}); err != nil {
		return err
	}
	// Root issues links under Guard or sudo; the core's server reads them as
	// the owner of the workspace.
	return localevidence.HandCoreCustodyToWorkspaceOwner(root, linksDir)
}

// Allowed reports whether token is listed. A list that cannot be read lists
// nothing.
func Allowed(root, token string) bool {
	allowed := false
	_ = editLinks(root, func(tx *confinedfs.Transaction) error {
		info, err := tx.Lstat(linkEntry(token))
		allowed = err == nil && info.Mode().IsRegular()
		return nil
	})
	return allowed
}

// Forget takes token off the list: one link leads to one passkey.
func Forget(root, token string) {
	_ = editLinks(root, func(tx *confinedfs.Transaction) error {
		info, err := tx.Lstat(linkEntry(token))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return tx.RemoveRegularFile(linkEntry(token), info)
	})
}

func editLinks(root string, edit func(*confinedfs.Transaction) error) error {
	files, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = files.Close() }()
	tx, err := files.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	return edit(tx)
}
