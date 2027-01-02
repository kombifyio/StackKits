package productkits

import (
	"fmt"
	"slices"
	"strings"
)

// BusinessProfile is the one business composition. It is not a consumer
// product and it is not the preview studio kit. Solo and team are later
// grants on this same profile, not a second kit.
const BusinessProfile = "business"

// BusinessSolo is the retired second-kit idea. It is refused before it ships.
const BusinessSolo = "business-solo-kit"

// BusinessBaseOutcomes stay independent of optional applications.
var BusinessBaseOutcomes = []string{"identity", "files", "office", "operations"}

// BusinessOptionalApps are elective. None of them is part of the base set.
var BusinessOptionalApps = []string{
	"collaboration", "design", "development", "mail", "orders", "paperwork",
	"planning", "records", "support", "time", "vault",
}

// BusinessV2Request is an explicit private admission. An empty audience is
// not the consumer default here.
type BusinessV2Request struct {
	Kit           string
	Audience      string
	People        int
	CatalogDigest string
	Bases         []string
	Options       []string
}

// BusinessV2Selection is the compiler request for one person. Options are
// recorded and are not installed. The foundation is the existing basement
// compiler; this profile is not added to the consumer product list.
type BusinessV2Selection struct {
	Profile       string
	Audience      string
	People        int
	Foundation    string
	CatalogDigest string
	Bases         []string
	Options       []string
	UseCases      []string
	Capabilities  map[string]map[string]string
}

// AdmitBusinessV2 admits one private workplace only when the caller names the
// business profile, the business audience, one person, the signed catalog
// digest, and exactly the four base outcomes. Preview kits and consumer
// products are refused.
func AdmitBusinessV2(req BusinessV2Request, signedDigest string) (BusinessV2Selection, error) {
	kit := strings.TrimSpace(req.Kit)
	switch kit {
	case BusinessStudio, BusinessSolo:
		return BusinessV2Selection{}, fmt.Errorf("%s is a preview and is not admitted; the business profile is %s", kit, BusinessProfile)
	case BusinessProfile:
	default:
		if IsActive(kit) {
			return BusinessV2Selection{}, fmt.Errorf("%s stays on the consumer init path", kit)
		}
		return BusinessV2Selection{}, fmt.Errorf("unsupported business profile %q; the admitted profile is %s", kit, BusinessProfile)
	}
	if strings.TrimSpace(req.Audience) != AudienceBusiness {
		return BusinessV2Selection{}, fmt.Errorf("business admission requires audience %s", AudienceBusiness)
	}
	if req.People != 1 {
		return BusinessV2Selection{}, fmt.Errorf("one-person setup admits one person")
	}
	signed := strings.TrimSpace(signedDigest)
	if !signedCatalogDigest(signed) || signed != strings.TrimSpace(req.CatalogDigest) {
		return BusinessV2Selection{}, fmt.Errorf("business admission requires the signed catalog digest")
	}
	bases, err := exactOutcomes(req.Bases, BusinessBaseOutcomes)
	if err != nil {
		return BusinessV2Selection{}, err
	}
	options, err := optionalApps(req.Options)
	if err != nil {
		return BusinessV2Selection{}, err
	}
	sel := BusinessV2Selection{
		Profile: BusinessProfile, Audience: AudienceBusiness, People: 1,
		Foundation: Basement, CatalogDigest: signed,
		Bases: bases, Options: options,
		UseCases: []string{"files"},
		Capabilities: map[string]map[string]string{
			"files": {"archive": "off", "office": "euro-office", "storage": "nextcloud"},
		},
	}
	return sel, sel.Check()
}

// Check reports whether sel is the admitted one-person compiler request.
func (sel BusinessV2Selection) Check() error {
	if sel.Profile != BusinessProfile || sel.Audience != AudienceBusiness || sel.People != 1 || sel.Foundation != Basement {
		return fmt.Errorf("business selection is not the admitted one-person workplace")
	}
	if !signedCatalogDigest(sel.CatalogDigest) {
		return fmt.Errorf("business admission requires the signed catalog digest")
	}
	bases, err := exactOutcomes(sel.Bases, BusinessBaseOutcomes)
	if err != nil {
		return err
	}
	if !slices.Equal(bases, sel.Bases) {
		return fmt.Errorf("base outcomes must stay %s", strings.Join(BusinessBaseOutcomes, ", "))
	}
	options, err := optionalApps(sel.Options)
	if err != nil {
		return err
	}
	if !slices.Equal(options, sel.Options) {
		return fmt.Errorf("optional apps must stay out of the base outcomes")
	}
	if len(sel.UseCases) != 1 || sel.UseCases[0] != "files" {
		return fmt.Errorf("the one-person workplace selects the files workload only")
	}
	files := sel.Capabilities["files"]
	if len(sel.Capabilities) != 1 || len(files) != 3 ||
		files["storage"] != "nextcloud" || files["office"] != "euro-office" || files["archive"] != "off" {
		return fmt.Errorf("the one-person workplace selects Nextcloud and Euro-Office and leaves the archive off")
	}
	return nil
}

func signedCatalogDigest(value string) bool {
	const prefix = "sha256:"
	if !strings.HasPrefix(value, prefix) || len(value) != len(prefix)+64 {
		return false
	}
	for _, c := range value[len(prefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func exactOutcomes(got, want []string) ([]string, error) {
	if len(got) != len(want) {
		return nil, fmt.Errorf("base outcomes must be %s", strings.Join(want, ", "))
	}
	seen := map[string]bool{}
	for _, value := range got {
		value = strings.TrimSpace(value)
		if !slices.Contains(want, value) || seen[value] {
			return nil, fmt.Errorf("base outcomes must be %s", strings.Join(want, ", "))
		}
		seen[value] = true
	}
	return append([]string(nil), want...), nil
}

func optionalApps(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if slices.Contains(BusinessBaseOutcomes, value) || !slices.Contains(BusinessOptionalApps, value) || seen[value] {
			return nil, fmt.Errorf("optional app %q is not part of the base outcomes and is not an admitted option", value)
		}
		seen[value] = true
		out = append(out, value)
	}
	slices.Sort(out)
	return out, nil
}
