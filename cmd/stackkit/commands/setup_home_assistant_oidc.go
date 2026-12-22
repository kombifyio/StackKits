package commands

import (
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

func homeAssistantOIDCOwnerCustody(workspace string) (appsetup.HomeAssistantOIDCBinding, error) {
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspace)
	if err != nil {
		return appsetup.HomeAssistantOIDCBinding{}, err
	}
	signIn, err := localowner.ApplicationSignInIssuer(workspace)
	if err != nil {
		return appsetup.HomeAssistantOIDCBinding{}, err
	}
	return appsetup.HomeAssistantOIDCBinding{Issuer: signIn.Issuer, Subject: binding.PocketIDSubject}, nil
}
