package commands

import (
	"context"
	"errors"
	"net/http"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// Files owner setup and household provisioning share this closed credential
// document. Reading it never changes or reissues the existing owner password.
type filesOwnerCredentials struct {
	Email                       string `json:"email"`
	Password                    string `json:"password"`
	Language                    string `json:"language"`
	AllowFirstOwnerRegistration bool   `json:"allowFirstOwnerRegistration"`
}

func readFilesOwnerCredentials(workspace, path string) (filesOwnerCredentials, error) {
	var credentials filesOwnerCredentials
	if err := readNativeSetupCredentialJSON(workspace, path, &credentials); err != nil {
		return filesOwnerCredentials{}, err
	}
	return credentials, nil
}

// keepFilesOwnerSignIn gives the Access Gate the owner's Files account, so the
// owner's own signed-in browser opens Files without a second sign-in.
func keepFilesOwnerSignIn(workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, credentials filesOwnerCredentials) error {
	owner, err := localevidence.LoadOwnerRuntimeBinding(workspace)
	if err != nil {
		return err
	}
	return keepFilesSignIn(workspace, deployment, owner.PocketIDSubject, credentials.Email, credentials.Password)
}

func keepFilesSignIn(workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, subject, email, password string) error {
	address, err := nativehost.StandaloneComposeCoreAddress(deployment)
	if err != nil {
		return err
	}
	return localevidence.SaveApplicationAccount(workspace, accessgatetable.CloudreveSignIn, subject, localevidence.ApplicationAccount{
		Address: address, Email: email, Password: password,
	})
}

// refreshFilesOwnerSignIn gives the Gate the owner account of a Files that is
// already set up. The kept account stays as long as Cloudreve takes it: the
// owner may have changed the password and run setup with another file. Nothing
// is kept that Cloudreve does not take.
func refreshFilesOwnerSignIn(ctx context.Context, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, credentials filesOwnerCredentials) error {
	owner, err := localevidence.LoadOwnerRuntimeBinding(workspace)
	if err != nil {
		return err
	}
	if _, err := nativehost.StandaloneComposeCoreAddress(deployment); err != nil {
		return err
	}
	kept, keptErr := localevidence.LoadApplicationAccount(workspace, accessgatetable.CloudreveSignIn, owner.PocketIDSubject)
	return nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, workspace, deployment, func(client *http.Client, baseURL string) error {
		takes := func(email, password string) bool {
			_, session, apiErr := appsetup.CloudreveLogin(ctx, client, baseURL, email, password)
			if apiErr != nil {
				return false
			}
			_ = appsetup.LogoutCloudreveSession(ctx, client, baseURL, session.Token.RefreshToken)
			return true
		}
		if keptErr == nil && takes(kept.Email, kept.Password) {
			return keepFilesSignIn(workspace, deployment, owner.PocketIDSubject, kept.Email, kept.Password)
		}
		if !takes(credentials.Email, credentials.Password) {
			return errors.New("Cloudreve does not take the kept owner password; run `stackkit setup files` with the current one")
		}
		return keepFilesSignIn(workspace, deployment, owner.PocketIDSubject, credentials.Email, credentials.Password)
	})
}
