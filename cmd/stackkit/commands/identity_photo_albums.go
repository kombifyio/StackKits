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
	var albums []localowner.ImmichAlbum
	err := withAppliedOwnerImmich(ctx, root, func(current *nativeV2AppliedAuthority) bool {
		return current.Lineage.ApplyResultHash == read.ApplyResultHash && current.Lineage.PocketIDSubject == read.Account
	}, func(library appliedOwnerImmich) error {
		var readErr error
		albums, readErr = localowner.ReadImmichOwnerAlbums(ctx, library.client, library.origin, localowner.ImmichAlbumRead{
			Email: library.email, Password: library.password, PocketIDSubject: read.Account, Release: library.release, Limit: read.Limit,
			Current: func() bool { return ctx.Err() == nil && read.Current(root, time.Now()) },
		})
		return readErr
	})
	if err != nil || albums == nil {
		return nil, errPhotoAlbumsUnavailable
	}
	return albums, nil
}

// appliedOwnerImmich is the owner's applied Immich on its verified loopback
// address, for the duration of one call.
type appliedOwnerImmich struct {
	client                                      *http.Client
	workspace, origin, email, password, release string
}

// withAppliedOwnerImmich runs use against the Immich this node's owner applied
// and withholds its result when the installation changed meanwhile.
func withAppliedOwnerImmich(ctx context.Context, root string, admit func(*nativeV2AppliedAuthority) bool, use func(appliedOwnerImmich) error) error {
	current, err := inspectNativeV2AppliedAuthority(ctx, root, "")
	if err != nil || !admit(&current) {
		return errPhotoAlbumsUnavailable
	}
	deployment, err := nativeAppliedWorkloadDeployment(current, "photos")
	if err != nil || deployment.ModuleRef != "stackkits-immich-runtime" ||
		deployment.RuntimeAdapter.ID != "standalone-compose" || deployment.SiteRef != current.Owner.Binding.SiteRef ||
		deployment.NodeRef != current.Owner.Binding.NodeRef || deployment.ExecutionChannelRef != current.Owner.Binding.ChannelRef {
		return errPhotoAlbumsUnavailable
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return errPhotoAlbumsUnavailable
	}
	setup, ok := appsetup.DescribeNativeAction("immich-owner-bootstrap", adapter)
	if !ok {
		return errPhotoAlbumsUnavailable
	}
	owner, err := localowner.NewService(current.WorkspaceRoot)
	if err != nil {
		return errPhotoAlbumsUnavailable
	}
	binding, err := owner.Verify(ctx)
	if err != nil || binding.OwnerRef != current.OwnerRef || binding.PocketIDSubject != current.Lineage.PocketIDSubject ||
		localevidence.OwnerRuntimeBindingDigest(binding) != current.Lineage.OwnerBindingDigest {
		return errPhotoAlbumsUnavailable
	}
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
		return use(appliedOwnerImmich{
			client: client, workspace: current.WorkspaceRoot, origin: origin,
			email: credentials.Email, password: credentials.Password, release: deployment.Release,
		})
	})
	if err != nil {
		return errPhotoAlbumsUnavailable
	}
	latest, err := inspectNativeV2AppliedAuthority(ctx, root, "")
	if err != nil || latest.Plan.Binding() != current.Plan.Binding() || latest.Lineage != current.Lineage {
		return errPhotoAlbumsUnavailable
	}
	return nil
}
