package nativehost

import (
	"errors"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const immichIssuedSlot = "immich-api-key"

// ImmichAddOnCredentialRef accepts only the slot of the exact admitted add-on.
// In particular, Power Tools must never replace its shared database credential.
func ImmichAddOnCredentialRef(d SelectedPaaSWorkloadDeployment) (string, error) {
	if !generationartifact.ImmichAddOnUsesIssuedCredential(d.ModuleRef) {
		return "", errors.New("the Immich add-on API key belongs only to the Immich kiosk and power tools add-ons")
	}
	if _, err := architecturev2renderer.ParseWorkloadBundleByModule(d.ModuleRef, d.Bundle); err != nil {
		return "", err
	}
	b, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(d.Bundle)
	if err != nil {
		return "", err
	}
	if b.ModuleRef != d.ModuleRef || b.WorkloadRef != d.WorkloadRef || b.InstanceRef != d.InstanceRef ||
		b.NodeRef != d.NodeRef || b.SiteRef != d.SiteRef || b.Release != d.Release {
		return "", errors.New("the Immich add-on credential does not belong to this deployment")
	}
	ref := strings.TrimSpace(b.SecretRefs[immichIssuedSlot])
	if ref == "" {
		return "", errors.New("the Immich add-on declares no API key slot")
	}
	for slot, other := range b.SecretRefs {
		if slot != immichIssuedSlot && strings.TrimSpace(other) == ref {
			return "", errors.New("the Immich add-on needs a dedicated API key slot")
		}
	}
	return ref, nil
}

func ImmichAddOnCredential(workspace string, d SelectedPaaSWorkloadDeployment) (localevidence.IssuedSecretSlot, error) {
	ref, err := ImmichAddOnCredentialRef(d)
	if err != nil {
		return localevidence.IssuedSecretSlot{}, err
	}
	return localevidence.OpenIssuedSecretSlot(workspace, ref, localevidence.IssuedSecretTarget{
		Module: d.ModuleRef, Workload: d.WorkloadRef, Instance: d.InstanceRef, Site: d.SiteRef,
		Node: d.NodeRef, Adapter: d.RuntimeAdapter.ID, Slot: immichIssuedSlot,
	})
}
