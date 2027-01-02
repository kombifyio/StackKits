package usecasecatalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// attachSignIns adds to every alternative how a person gets into it. The
// modules' exported declarations are the source (internal/engine/appmodules); an
// alternative without one, such as a platform service, says nothing.
func attachSignIns(root string, source *sourceCatalog) error {
	attach := func(alternatives []AuthoringAlternative) error {
		for index := range alternatives {
			for _, module := range alternatives[index].Modules {
				signIn, err := moduleSignIn(root, module.ID)
				if err != nil {
					return err
				}
				alternatives[index].SignIn = signIn
			}
		}
		return nil
	}
	for _, useCase := range source.UseCases {
		if err := attach(useCase.Alternatives); err != nil {
			return err
		}
		for _, addOn := range useCase.AddOns {
			if err := attach(addOn.Alternatives); err != nil {
				return err
			}
		}
	}
	return nil
}

func moduleSignIn(root, moduleRef string) (*AlternativeSignIn, error) {
	raw, err := os.ReadFile(filepath.Join(root, "internal", "engine", "appmodules", moduleRef+".json")) // #nosec G304 -- A module of this repository's own catalog.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var module struct {
		OwnAccount string `json:"ownAccount"`
		Secrets    map[string]struct {
			Person *struct {
				Use string `json:"use"`
			} `json:"person"`
		} `json:"secrets"`
		Components []struct {
			Traits struct {
				PocketIDClient json.RawMessage `json:"pocketIDClient"`
			} `json:"traits"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &module); err != nil {
		return nil, fmt.Errorf("module %s: %w", moduleRef, err)
	}
	signIn := AlternativeSignIn{OwnAccount: module.OwnAccount}
	for _, component := range module.Components {
		signIn.Passkey = signIn.Passkey || component.Traits.PocketIDClient != nil
	}
	for _, secret := range module.Secrets {
		if secret.Person != nil && !slices.Contains(signIn.Hub, secret.Person.Use) {
			signIn.Hub = append(signIn.Hub, secret.Person.Use)
		}
	}
	slices.Sort(signIn.Hub)
	return &signIn, nil
}
