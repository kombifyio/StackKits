package architecturev2

import (
	"fmt"
	"regexp"

	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

// businessLabDomain is the private lab name. A public domain is not admitted
// by this workplace start.
const businessLabDomain = "lab.home"

var businessWorkplaceName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

// MaterializeBusinessWorkplace compiles an admitted one-person workplace with
// the existing basement compiler. The consumer product list is unchanged.
// Nextcloud and Euro-Office are selected together. The archive and every
// optional app stay out of the spec.
func (s *Service) MaterializeBusinessWorkplace(sel productkits.BusinessV2Selection, name string) (StackSpecValidation, error) {
	if err := sel.Check(); err != nil {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	if !businessWorkplaceName.MatchString(name) {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("business workplace name %q is not a private lab name", name), nil)
	}
	if !isCanonicalProductKitProfile(stackspecmigration.KitProfileBasement) || string(stackspecmigration.KitProfileBasement) != sel.Foundation {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "the business workplace compiles only on the existing basement foundation", nil)
	}
	return s.MaterializeInitialStackSpec(stackspecmigration.KitProfileBasement, AuthoringOverrides{
		APIVersion: stackspecmigration.APIVersionV2Alpha2, CatalogDefaults: true,
		Name: name, DomainBase: businessLabDomain, Platform: "standalone-compose",
		UseCases: append([]string(nil), sel.UseCases...),
		UseCaseCapabilities: map[string]map[string]string{
			"files": {
				"archive": sel.Capabilities["files"]["archive"],
				"office":  sel.Capabilities["files"]["office"],
				"storage": sel.Capabilities["files"]["storage"],
			},
		},
	})
}
