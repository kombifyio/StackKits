package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/guardenrollment"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var errPhotoFactsUnavailable = errors.New("the Photos facts access is not available on this server")

// runIdentityPhotoFacts tells the paired host connector where this node's
// Immich listens right now and gives it a key that reads household counts. The
// loopback port changes with every container start, so nothing is written to a
// file. The answer goes to a private pipe and never to a terminal.
func runIdentityPhotoFacts(cmd *cobra.Command, _ []string) error {
	if out, ok := cmd.OutOrStdout().(*os.File); ok && term.IsTerminal(int(out.Fd())) {
		return errPhotoFactsUnavailable
	}
	var request struct {
		ServerID string `json:"serverId"`
	}
	decoder := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.ServerID == "" {
		return errPhotoFactsUnavailable
	}
	root := getWorkDir()
	account, linked := photoFactsAccount(root, request.ServerID)
	if !linked {
		return errPhotoFactsUnavailable
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 12*time.Second)
	defer cancel()
	answer := struct {
		Origin string `json:"origin"`
		Token  string `json:"token"`
	}{}
	err := withAppliedOwnerImmich(ctx, root, func(current *nativeV2AppliedAuthority) bool {
		return current.Lineage.PocketIDSubject == account
	}, func(library appliedOwnerImmich) error {
		key, keyErr := appsetup.EnsurePhotoFactsKey(ctx, library.client, library.origin, library.email, library.password, library.workspace)
		if keyErr != nil {
			return keyErr
		}
		defer clear(key)
		answer.Origin, answer.Token = library.origin, string(key)
		return nil
	})
	if err != nil || ctx.Err() != nil {
		return errPhotoFactsUnavailable
	}
	// The link may have been removed while the key was read.
	if still, linked := photoFactsAccount(root, request.ServerID); !linked || still != account {
		return errPhotoFactsUnavailable
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(answer)
}

// photoFactsAccount names the linked owner's local account while this server
// is linked. The server must be the one asked for, the one the pinned link was
// made for and the one this machine is enrolled as: a restored workspace can
// hold the same link on another machine. Removing the link ends the access.
func photoFactsAccount(root, serverID string) (string, bool) {
	enrollment, err := guardenrollment.Read()
	if err != nil || enrollment.ServerID != serverID {
		return "", false
	}
	link, err := identity.LoadHomeAgentLink(root)
	if err != nil || link.ServerID != serverID || len(link.Subjects) == 0 || link.Subjects[0].Account == "" {
		return "", false
	}
	return link.Subjects[0].Account, true
}
