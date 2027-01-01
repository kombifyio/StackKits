package identity

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// pocketIDBrandingRecord names Pocket ID among the records of what StackKits
// set in an application.
const pocketIDBrandingRecord = "pocket-id"

// PocketIDBranding gives the sign-in page of this homelab the household's name,
// accent, logo and background (engine.PersonalizePocketIDBranding). It writes
// only what Pocket ID shipped with or what it wrote last. What a person chose in
// Pocket ID stays, and so does all of it when somebody had given Pocket ID a
// look before StackKits first came by. Only the Authority has a Pocket ID; on a
// joined server there is nothing to do.
type PocketIDBranding struct {
	Workspace string
	Brand     *resolvedplan.BrandProjection
	// Client is Pocket ID's admin API; without it the local one is used.
	Client *pocketid.Client

	settings []engine.PersonalizedSetting
}

// pocketIDLook is one part of the look.
type pocketIDLook struct {
	id, title string
	current   func(pocketid.BrandingState) []byte
	// want is nil when the identity has nothing for it.
	want []byte
	set  func(context.Context, *pocketid.Client) error
}

// Settings is the receipt of the last run.
func (b *PocketIDBranding) Settings() []engine.PersonalizedSetting { return b.settings }

func (b *PocketIDBranding) Apply(ctx context.Context, _ any) error {
	b.settings = nil
	if homeJoined(b.Workspace) {
		return nil
	}
	client, parts, err := b.prepare()
	if err != nil {
		return err
	}
	before, err := client.Branding(ctx)
	if err != nil {
		return err
	}
	file := appsetup.TailoringRecordFile{Workspace: b.Workspace, Workload: pocketIDBrandingRecord}
	record, err := file.Load()
	if err != nil {
		return err
	}
	if record.Key == "" {
		if !before.Untouched() && !wearsLook(before, parts) {
			for _, part := range parts {
				b.report(part, engine.PersonalizedKept)
			}
			return nil
		}
		if record, err = newPocketIDBrandingRecord(before, parts); err != nil {
			return err
		}
	}
	for _, part := range parts {
		if part.want == nil {
			b.report(part, engine.PersonalizedNoSource)
			continue
		}
		entry, now := record.Entries[part.id], brandingDigest(record, part.id, part.current(before))
		// The logo is three uploads: one that was cut off is completed.
		unfinished := part.id == "logo" && entry.Intent != ""
		switch {
		case now != entry.Set && now != entry.Intent && !unfinished:
			b.report(part, engine.PersonalizedKept)
			continue
		case bytes.Equal(part.current(before), part.want):
			b.report(part, engine.PersonalizedCurrent)
			continue
		}
		// The intent comes first: an interrupted run knows its own value again.
		entry.Set, entry.Intent = now, brandingDigest(record, part.id, part.want)
		record.Entries[part.id] = entry
		if err := file.Save(record); err != nil {
			return err
		}
		if err := part.set(ctx, client); err != nil {
			return err
		}
		entry.Set, entry.Intent = entry.Intent, ""
		record.Entries[part.id] = entry
		if err := file.Save(record); err != nil {
			return err
		}
		b.report(part, engine.PersonalizedSet)
	}
	return nil
}

// VerifyReadback confirms that every part StackKits set is what Pocket ID shows.
func (b *PocketIDBranding) VerifyReadback(ctx context.Context, _ any) error {
	if len(b.settings) == 0 {
		return nil
	}
	client, parts, err := b.prepare()
	if err != nil {
		return err
	}
	after, err := client.Branding(ctx)
	if err != nil {
		return err
	}
	for i, part := range parts {
		if b.settings[i].State == engine.PersonalizedSet && !bytes.Equal(part.current(after), part.want) {
			return fmt.Errorf("%w: Pocket ID does not show the %s it was given", engine.ErrReadbackMismatch, part.title)
		}
	}
	return nil
}

// Cleanup leaves the look in place: another one replaces it, or a person does.
func (*PocketIDBranding) Cleanup(context.Context, any) error {
	return errors.New("identity: the look of Pocket ID stays until another one replaces it")
}

func (b *PocketIDBranding) report(part pocketIDLook, state string) {
	b.settings = append(b.settings, engine.PersonalizedSetting{ID: part.id, Title: part.title, State: state, Fact: engine.HouseholdFactIdentity})
}

func (b *PocketIDBranding) prepare() (*pocketid.Client, []pocketIDLook, error) {
	if b.Brand == nil {
		return nil, nil, errors.New("identity: Pocket ID needs a household identity to show")
	}
	name, err := resolvedplan.NormalizeBrandText(b.Brand.DisplayName, resolvedplan.BrandDisplayNameMaxRunes)
	if err != nil {
		return nil, nil, err
	}
	accent, err := b.Brand.CSSColor()
	if err != nil {
		return nil, nil, err
	}
	logo, err := b.Brand.LogoSVG()
	if err != nil && !errors.Is(err, resolvedplan.ErrNoBrandLogo) {
		return nil, nil, err
	}
	// Pocket ID shows one background in light and in dark mode, in an upright
	// pane next to the sign-in.
	background, err := b.Brand.BackgroundSVG(1200, 1440, false)
	if err != nil {
		return nil, nil, err
	}
	client := b.Client
	if client == nil {
		key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(b.Workspace)
		if err != nil {
			return nil, nil, err
		}
		client = pocketid.NewClient(localowner.PocketIDLocalAPI(), key)
	}
	locked := *client
	locked.AuthorityLock = localevidence.PocketIDConfigurationLock(b.Workspace)
	logos := bytes.Repeat(logo, 3)
	if logo == nil {
		logos = nil
	}
	return &locked, []pocketIDLook{
		{id: "name", title: "Name on the sign-in page", want: []byte(name),
			current: func(state pocketid.BrandingState) []byte { return []byte(state.AppName) },
			set: func(ctx context.Context, client *pocketid.Client) error {
				return client.ConfigureBranding(ctx, pocketid.BrandingConfiguration{AppName: name})
			}},
		{id: "accent", title: "Colour", want: []byte(accent),
			current: func(state pocketid.BrandingState) []byte { return []byte(state.AccentColor) },
			set: func(ctx context.Context, client *pocketid.Client) error {
				return client.ConfigureBranding(ctx, pocketid.BrandingConfiguration{AccentColor: accent})
			}},
		{id: "logo", title: "Logo", want: logos,
			current: func(state pocketid.BrandingState) []byte { return bytes.Join(state.Logo, nil) },
			set:     func(ctx context.Context, client *pocketid.Client) error { return client.ConfigureLogo(ctx, logo) }},
		{id: "background", title: "Background of the sign-in page", want: background,
			current: func(state pocketid.BrandingState) []byte { return state.Background },
			set: func(ctx context.Context, client *pocketid.Client) error {
				return client.ConfigureBackground(ctx, background)
			}},
	}, nil
}

// wearsLook reports whether Pocket ID already shows exactly this look, as it
// does on a server whose record was lost.
func wearsLook(state pocketid.BrandingState, parts []pocketIDLook) bool {
	for _, part := range parts {
		if part.want != nil && !bytes.Equal(part.current(state), part.want) {
			return false
		}
	}
	return true
}

func newPocketIDBrandingRecord(state pocketid.BrandingState, parts []pocketIDLook) (appsetup.TailoringRecord, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return appsetup.TailoringRecord{}, err
	}
	record := appsetup.TailoringRecord{APIVersion: appsetup.TailoringRecordAPIVersion, Key: hex.EncodeToString(key), Entries: map[string]appsetup.TailoringRecordEntry{}}
	for _, part := range parts {
		record.Entries[part.id] = appsetup.TailoringRecordEntry{Set: brandingDigest(record, part.id, part.current(state))}
	}
	return record, nil
}

func brandingDigest(record appsetup.TailoringRecord, id string, value []byte) string {
	mac := hmac.New(sha256.New, []byte(record.Key))
	_, _ = mac.Write(append([]byte(id+"\x00"), value...))
	return hex.EncodeToString(mac.Sum(nil))
}
