package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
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
	current, err := inspectNativeV2AppliedAuthority(ctx, root, "")
	if err != nil || current.Lineage.ApplyResultHash != read.ApplyResultHash || current.Lineage.PocketIDSubject != read.Account {
		return nil, errPhotoAlbumsUnavailable
	}
	deployment, err := nativeAppliedWorkloadDeployment(current, "photos")
	if err != nil || deployment.ModuleRef != "stackkits-immich-runtime" ||
		deployment.RuntimeAdapter.ID != "standalone-compose" || deployment.SiteRef != current.Owner.Binding.SiteRef ||
		deployment.NodeRef != current.Owner.Binding.NodeRef || deployment.ExecutionChannelRef != current.Owner.Binding.ChannelRef {
		return nil, errPhotoAlbumsUnavailable
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return nil, errPhotoAlbumsUnavailable
	}
	setup, ok := appsetup.DescribeNativeAction("immich-owner-bootstrap", adapter)
	if !ok {
		return nil, errPhotoAlbumsUnavailable
	}
	owner, err := localowner.NewService(current.WorkspaceRoot)
	if err != nil {
		return nil, errPhotoAlbumsUnavailable
	}
	binding, err := owner.Verify(ctx)
	if err != nil || binding.OwnerRef != current.OwnerRef || binding.PocketIDSubject != read.Account ||
		localevidence.OwnerRuntimeBindingDigest(binding) != current.Lineage.OwnerBindingDigest {
		return nil, errPhotoAlbumsUnavailable
	}
	var albums []localowner.ImmichAlbum
	err = nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, current.WorkspaceRoot, deployment, func(client *http.Client, origin string) error {
		var credentials struct {
			Email       string `json:"email"`
			Password    string `json:"password"`
			DisplayName string `json:"displayName"`
		}
		if readNativeSetupCredentialJSON(current.WorkspaceRoot, setup.CredentialsFile, &credentials) != nil {
			return errPhotoAlbumsUnavailable
		}
		defer func() { credentials.Password = "" }()
		var readErr error
		albums, readErr = localowner.ReadImmichOwnerAlbums(ctx, client, origin, localowner.ImmichAlbumRead{
			Email: credentials.Email, Password: credentials.Password, PocketIDSubject: read.Account, Release: deployment.Release, Limit: read.Limit,
			Current: func() bool { return ctx.Err() == nil && read.Current(root, time.Now()) },
		})
		return readErr
	})
	if err != nil || albums == nil {
		return nil, errPhotoAlbumsUnavailable
	}
	latest, err := inspectNativeV2AppliedAuthority(ctx, root, "")
	if err != nil || latest.Plan.Binding() != current.Plan.Binding() || latest.Lineage != current.Lineage {
		return nil, errPhotoAlbumsUnavailable
	}
	return albums, nil
}
