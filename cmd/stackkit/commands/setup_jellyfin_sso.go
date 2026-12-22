package commands

import (
	"context"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"net/http"
)

func configureJellyfinSSO(ctx context.Context, client *http.Client, baseURL, workspace string, observed *appsetup.JellyfinOwnerResult) error {
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspace)
	if err != nil {
		return err
	}
	signIn, err := localowner.ResolveApplicationSignIn(workspace, "media")
	if err != nil {
		return err
	}
	secret, err := localevidence.ResolveLocalSecretMaterial(workspace, localowner.ApplicationOIDCClientSecretRef("media"))
	if err != nil {
		return err
	}
	defer clear(secret)
	return observed.EnsureSSO(ctx, client, baseURL, appsetup.JellyfinSSORequest{Issuer: signIn.Issuer, ClientID: signIn.ClientID, ClientSecret: string(secret), OwnerSubject: binding.PocketIDSubject})
}
