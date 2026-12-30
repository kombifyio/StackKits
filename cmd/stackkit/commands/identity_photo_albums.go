package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/spf13/cobra"
)

var errPhotoAlbumsUnavailable = errors.New("the personal Photos read could not be verified on this server")

// The paired host pipes one signed read to the installed CLI. This command
// takes no login, URL or workload override. No upstream output or diagnostic
// is forwarded to the connector.
func runIdentityPhotoAlbums(cmd *cobra.Command, _ []string) error {
	input, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 8193))
	if err != nil || len(input) > 8192 {
		return errPhotoAlbumsUnavailable
	}
	defer clear(input)
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	var request identity.PhotoAlbumRequest
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		return errPhotoAlbumsUnavailable
	}
	root := getWorkDir()
	now := time.Now()
	read, err := identity.ConsumePhotoAlbumRequest(root, request, now)
	if err != nil {
		return errPhotoAlbumsUnavailable
	}
	// Leave room inside the host's twenty-second deadline for session cleanup.
	deadline := now.Add(14 * time.Second)
	if read.ExpiresAt.Before(deadline) {
		deadline = read.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(cmd.Context(), deadline)
	defer cancel()
	albums, err := readAppliedPhotoAlbums(ctx, root, read)
	if err != nil || ctx.Err() != nil || !read.Current(root, time.Now()) {
		return errPhotoAlbumsUnavailable
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(albums)
}

func readAppliedPhotoAlbums(ctx context.Context, root string, read identity.PhotoAlbumRead) ([]localowner.ImmichAlbum, error) {
	var albums []localowner.ImmichAlbum
	err := withAppliedApp(ctx, root, func(current *nativeV2AppliedAuthority) bool {
		return current.Lineage.ApplyResultHash == read.ApplyResultHash && current.Lineage.PocketIDSubject == read.Account
	}, "photos", "immich", func(app appliedApp) error {
		owner, ownerErr := app.owner()
		if ownerErr != nil {
			return ownerErr
		}
		var readErr error
		albums, readErr = localowner.ReadImmichOwnerAlbums(ctx, app.Client, app.Origin, localowner.ImmichAlbumRead{
			Email: owner.Email, Password: owner.Password, PocketIDSubject: read.Account, Release: app.deployment.Release, Limit: read.Limit,
			Current: func() bool { return ctx.Err() == nil && read.Current(root, time.Now()) },
		})
		return readErr
	})
	if err != nil || albums == nil {
		return nil, errPhotoAlbumsUnavailable
	}
	return albums, nil
}
