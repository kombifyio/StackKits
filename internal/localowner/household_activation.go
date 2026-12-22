package localowner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/passkeylink"
)

// householdActivationRecord keeps the last enrollment link of one member, so
// a new link can retire it. Pocket ID has no call that lists or revokes them.
type householdActivationRecord struct {
	Subject string `json:"subject"`
	Token   string `json:"token"`
}

func householdActivationPath(subject string) string {
	key := sha256.Sum256([]byte(subject))
	return householdCustodyDir + "/household-activation-" + hex.EncodeToString(key[:]) + ".json"
}

// issueHouseholdActivation mints the enrollment link of a household member.
// Only the newest link works: the one before it may have reached the wrong
// person, and Pocket ID would accept it until its lifetime ends.
func (s *Service) issueHouseholdActivation(ctx context.Context, client pocketIDOwnerClient, subject string) (string, error) {
	if err := s.retireHouseholdActivation(ctx, client, subject); err != nil {
		return "", err
	}
	token, err := passkeylink.Issue(ctx, s.workspaceRoot, client, subject, ownerEnrollmentTTL)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", errors.New("localowner: household enrollment creation failed")
	}
	raw, err := json.Marshal(householdActivationRecord{Subject: subject, Token: token})
	if err != nil {
		return "", err
	}
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return "", err
	}
	name := householdActivationPath(subject)
	_, err = view.WriteAtomic0600(name, raw)
	if err == nil {
		// Root writes this record under Guard or sudo. The owner's account
		// reads it when it issues the next link.
		err = localevidence.HandCustodyFileToOwner(filepath.Join(s.workspaceRoot, filepath.FromSlash(name)))
	}
	if err != nil {
		// An unrecorded link could not be retired later, so nobody gets it.
		_ = client.RetireOneTimeAccessToken(ctx, token)
		return "", errors.New("localowner: household enrollment link could not be recorded")
	}
	return token, nil
}

func (s *Service) retireHouseholdActivation(ctx context.Context, client pocketIDOwnerClient, subject string) error {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(householdActivationPath(subject), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var previous householdActivationRecord
	if json.Unmarshal(raw, &previous) != nil || previous.Subject != subject {
		return nil // No link of this member in it; the new one replaces the record.
	}
	if err := client.RetireOneTimeAccessToken(ctx, previous.Token); err != nil {
		return errors.New("localowner: the previous household link could not be retired; retry")
	}
	return nil
}

// forgetHouseholdActivation drops the record of a removed member. Deleting the
// account already ended the link.
func (s *Service) forgetHouseholdActivation(subject string) {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return
	}
	defer tx.Close()
	name := householdActivationPath(subject)
	if info, err := tx.Lstat(name); err == nil && info.Mode().IsRegular() {
		_ = tx.RemoveRegularFile(name, info)
	}
}
