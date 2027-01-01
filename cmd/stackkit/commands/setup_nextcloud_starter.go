package commands

import (
	"context"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// offerNextcloudStarter gives everybody who signs in to a tailored Nextcloud for
// the first time the logo, wallpapers and letter template of the homelab, next to
// Nextcloud's own examples. Nextcloud makes the account of a person at their first
// sign-in, so the files cannot wait in it.
func offerNextcloudStarter(ctx context.Context, authority nativeV2AppliedAuthority, deployment nativehost.SelectedPaaSWorkloadDeployment) error {
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return err
	}
	// The compiler hands the identity over only at the level tailored.
	if bundle.Settings["stack-identity"] == "" {
		return nil
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(authority.Plan.Canonical())
	if err != nil {
		return err
	}
	facts, err := applicationTailoringFacts(plan)
	if err != nil {
		return err
	}
	content, err := facts.StarterContent(false)
	if err != nil || len(content.Files) == 0 {
		return err
	}
	host, err := nativehost.NewStandaloneComposeNextcloud(ctx, authority.WorkspaceRoot, deployment)
	if err != nil {
		return err
	}
	return host.OfferStarterFolder(ctx, content)
}
