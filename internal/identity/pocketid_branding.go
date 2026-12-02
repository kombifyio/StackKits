package identity

import (
	"context"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

var ErrPocketIDBrandingAuthorityOnly = errors.New("identity: Pocket ID branding requires the Authority")

type PocketIDBrandingInput struct {
	Workspace      string
	BootstrapLevel engine.PersonalizationBootstrapLevel
	Projection     *resolvedplan.BrandProjection
	Client         *pocketid.Client
}

func brandingClient(input PocketIDBrandingInput) (*pocketid.Client, pocketid.BrandingConfiguration, bool, error) {
	if input.Workspace == "" || homeJoined(input.Workspace) {
		return nil, pocketid.BrandingConfiguration{}, false, ErrPocketIDBrandingAuthorityOnly
	}
	switch input.BootstrapLevel {
	case engine.PersonalizationBootstrapClean, engine.PersonalizationBootstrapIdentity:
		return nil, pocketid.BrandingConfiguration{}, true, nil
	case engine.PersonalizationBootstrapTailored:
	default:
		return nil, pocketid.BrandingConfiguration{}, false, errors.New("identity: invalid bootstrap level")
	}
	owner, err := localevidence.LoadOwnerCustody(input.Workspace)
	if err != nil {
		return nil, pocketid.BrandingConfiguration{}, false, fmt.Errorf("%w: %v", ErrPocketIDBrandingAuthorityOnly, err)
	}
	key, err := localevidence.LoadOwnerKey(input.Workspace)
	if err != nil || key.OwnerRef != owner.OwnerRef || key.KeyID != owner.KeyID {
		return nil, pocketid.BrandingConfiguration{}, false, ErrPocketIDBrandingAuthorityOnly
	}
	if input.Projection == nil || input.Client == nil {
		return nil, pocketid.BrandingConfiguration{}, false, errors.New("identity: branding projection and Pocket ID client are required")
	}
	name, err := resolvedplan.NormalizeBrandText(input.Projection.DisplayName, resolvedplan.BrandDisplayNameMaxRunes)
	if err != nil {
		return nil, pocketid.BrandingConfiguration{}, false, err
	}
	color, err := input.Projection.CSSColor()
	if err != nil {
		return nil, pocketid.BrandingConfiguration{}, false, err
	}
	client := *input.Client
	client.AuthorityLock = localevidence.PocketIDConfigurationLock(input.Workspace)
	return &client, pocketid.BrandingConfiguration{AppName: name, AccentColor: color}, false, nil
}

func ApplyAuthorityPocketIDBranding(ctx context.Context, input PocketIDBrandingInput) error {
	client, branding, skip, err := brandingClient(input)
	if err != nil || skip {
		return err
	}
	return client.ConfigureBranding(ctx, branding)
}

// PocketIDBrandingExecutor adapts Authority-only Pocket ID live branding to
// engine.PersonalizationExecutor. Cleanup intentionally refuses automatic
// revert because Pocket ID branding replacement must be explicit.
type PocketIDBrandingExecutor struct{}

func (PocketIDBrandingExecutor) Apply(ctx context.Context, value any) error {
	input, ok := value.(PocketIDBrandingInput)
	if !ok {
		return errors.New("identity: invalid Pocket ID branding input")
	}
	return ApplyAuthorityPocketIDBranding(ctx, input)
}

func (PocketIDBrandingExecutor) VerifyReadback(ctx context.Context, value any) error {
	input, ok := value.(PocketIDBrandingInput)
	if !ok {
		return errors.New("identity: invalid Pocket ID branding input")
	}
	client, branding, skip, err := brandingClient(input)
	if err != nil || skip {
		return err
	}
	err = client.VerifyBranding(ctx, branding)
	if errors.Is(err, pocketid.ErrBrandingReadbackMismatch) {
		return fmt.Errorf("%w: %w", engine.ErrReadbackMismatch, err)
	}
	return err
}

func (PocketIDBrandingExecutor) Cleanup(context.Context, any) error {
	return errors.New("identity: Pocket ID branding cleanup requires an explicit replacement")
}
