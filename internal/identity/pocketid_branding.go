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

// pocketIDBranding is the resolved live branding: the app name and accent,
// and the Stack Identity logo (nil when the projection has none).
type pocketIDBranding struct {
	configuration pocketid.BrandingConfiguration
	logo          []byte
}

func brandingClient(input PocketIDBrandingInput) (*pocketid.Client, pocketIDBranding, bool, error) {
	if input.Workspace == "" || homeJoined(input.Workspace) {
		return nil, pocketIDBranding{}, false, ErrPocketIDBrandingAuthorityOnly
	}
	switch input.BootstrapLevel {
	case engine.PersonalizationBootstrapClean, engine.PersonalizationBootstrapIdentity:
		return nil, pocketIDBranding{}, true, nil
	case engine.PersonalizationBootstrapTailored:
	default:
		return nil, pocketIDBranding{}, false, errors.New("identity: invalid bootstrap level")
	}
	owner, err := localevidence.LoadOwnerCustody(input.Workspace)
	if err != nil {
		return nil, pocketIDBranding{}, false, fmt.Errorf("%w: %v", ErrPocketIDBrandingAuthorityOnly, err)
	}
	key, err := localevidence.LoadOwnerKey(input.Workspace)
	if err != nil || key.OwnerRef != owner.OwnerRef || key.KeyID != owner.KeyID {
		return nil, pocketIDBranding{}, false, ErrPocketIDBrandingAuthorityOnly
	}
	if input.Projection == nil || input.Client == nil {
		return nil, pocketIDBranding{}, false, errors.New("identity: branding projection and Pocket ID client are required")
	}
	name, err := resolvedplan.NormalizeBrandText(input.Projection.DisplayName, resolvedplan.BrandDisplayNameMaxRunes)
	if err != nil {
		return nil, pocketIDBranding{}, false, err
	}
	color, err := input.Projection.CSSColor()
	if err != nil {
		return nil, pocketIDBranding{}, false, err
	}
	// A projection without a renderable mark has no logo: Pocket ID keeps
	// whatever logo and favicon it has.
	logo, err := input.Projection.LogoSVG()
	if errors.Is(err, resolvedplan.ErrNoBrandLogo) {
		logo, err = nil, nil
	}
	if err != nil {
		return nil, pocketIDBranding{}, false, err
	}
	client := *input.Client
	client.AuthorityLock = localevidence.PocketIDConfigurationLock(input.Workspace)
	return &client, pocketIDBranding{configuration: pocketid.BrandingConfiguration{AppName: name, AccentColor: color}, logo: logo}, false, nil
}

func ApplyAuthorityPocketIDBranding(ctx context.Context, input PocketIDBrandingInput) error {
	client, branding, skip, err := brandingClient(input)
	if err != nil || skip {
		return err
	}
	if err := client.ConfigureBranding(ctx, branding.configuration); err != nil {
		return err
	}
	if branding.logo == nil {
		return nil
	}
	return client.ConfigureLogo(ctx, branding.logo)
}

// PocketIDBrandingExecutor adapts Authority-only Pocket ID live branding (app
// name, accent and, when the projection has a mark, the Stack Identity logo as
// login logo and favicon) to engine.PersonalizationExecutor. Cleanup intentionally refuses automatic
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
	err = client.VerifyBranding(ctx, branding.configuration)
	if err == nil && branding.logo != nil {
		err = client.VerifyLogo(ctx, branding.logo)
	}
	if errors.Is(err, pocketid.ErrBrandingReadbackMismatch) {
		return fmt.Errorf("%w: %w", engine.ErrReadbackMismatch, err)
	}
	return err
}

func (PocketIDBrandingExecutor) Cleanup(context.Context, any) error {
	return errors.New("identity: Pocket ID branding cleanup requires an explicit replacement")
}
