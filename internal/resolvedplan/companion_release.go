package resolvedplan

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Companion databases and caches of a workload stay with the kit, except for
// one owner-approved way: the generic `componentReleases` workload setting, a
// map of component ID to an exact pin {version, ref, digest}. It is admitted
// only for a daemon with the database or cache role whose catalog default is
// one of the official images below; an image an application ships itself
// (Immich's PostgreSQL) moves only with that application. An override stays in
// the default's image repository and variant and names a later exact version. A
// catalog default at or above it supersedes it, as it does for `release`.
//
// The setting selects an image. Moving the data to a new major is the work of
// `stackkit use-cases upgrade --component`, and the Apply guard refuses a
// change that did not go through it.
const ComponentReleasesSetting = "componentReleases"

// CompanionProduct is the database or cache product of an official image.
type CompanionProduct string

const (
	CompanionMariaDB    CompanionProduct = "mariadb"
	CompanionMongoDB    CompanionProduct = "mongodb"
	CompanionMySQL      CompanionProduct = "mysql"
	CompanionPostgreSQL CompanionProduct = "postgresql"
	CompanionRedis      CompanionProduct = "redis"
	CompanionValkey     CompanionProduct = "valkey"
)

// companionRepositories names the product and the length of an exact version of
// every official image a companion may move within.
var companionRepositories = map[string]struct {
	product CompanionProduct
	parts   int
}{
	"docker.io/library/mariadb":  {CompanionMariaDB, 3},
	"docker.io/library/mongo":    {CompanionMongoDB, 3},
	"docker.io/library/mysql":    {CompanionMySQL, 3},
	"docker.io/library/postgres": {CompanionPostgreSQL, 2},
	"docker.io/library/redis":    {CompanionRedis, 3},
	"docker.io/valkey/valkey":    {CompanionValkey, 3},
}

const (
	postgresDataTarget   = "/var/lib/postgresql/data"
	postgresVolumeTarget = "/var/lib/postgresql"
	// postgresVersionedLayout is the first major whose official image keeps its
	// data in <major>/docker below the volume instead of in the volume itself.
	postgresVersionedLayout = 18
)

var companionComponentPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// CompanionReleaseOverride is one entry of the `componentReleases` setting.
type CompanionReleaseOverride struct {
	Version, Ref, Digest string
}

// Setting returns the exact StackSpec value of the override.
func (o CompanionReleaseOverride) Setting() map[string]any {
	return map[string]any{"version": o.Version, "ref": o.Ref, "digest": o.Digest}
}

// DecodeComponentReleasesSetting reads the exact `componentReleases` value.
func DecodeComponentReleasesSetting(raw any) (map[string]CompanionReleaseOverride, bool) {
	value, ok := raw.(map[string]any)
	if !ok || len(value) == 0 {
		return nil, false
	}
	overrides := make(map[string]CompanionReleaseOverride, len(value))
	for component, rawOverride := range value {
		entry, ok := rawOverride.(map[string]any)
		if !ok || len(entry) != 3 || !companionComponentPattern.MatchString(component) {
			return nil, false
		}
		version, versionOK := entry["version"].(string)
		ref, refOK := entry["ref"].(string)
		digest, digestOK := entry["digest"].(string)
		if !versionOK || !refOK || !digestOK {
			return nil, false
		}
		overrides[component] = CompanionReleaseOverride{Version: version, Ref: ref, Digest: digest}
	}
	return overrides, true
}

// CompanionImageProduct reports the product of an official database or cache
// image reference with an exact tag.
func CompanionImageProduct(ref string) (CompanionProduct, bool) {
	repository, ok := imageRepository(ref)
	if !ok {
		return "", false
	}
	official, ok := companionRepositories[repository]
	return official.product, ok
}

// CompanionVersion is the numeric core and the variant suffix of an official
// image tag. A floating tag ("18", "9-alpine") has fewer than three numbers;
// the missing ones count as zero.
type CompanionVersion struct {
	Core   []int
	Suffix string
}

var companionTagPattern = regexp.MustCompile(`^(\d{1,4})(?:\.(\d{1,4}))?(?:\.(\d{1,4}))?(-[a-z0-9][a-z0-9.-]{0,62})?$`)

// ParseCompanionVersion reads an official image tag.
func ParseCompanionVersion(tag string) (CompanionVersion, bool) {
	match := companionTagPattern.FindStringSubmatch(tag)
	if match == nil || componentPreReleaseMarker.MatchString(match[4]) {
		return CompanionVersion{}, false
	}
	version := CompanionVersion{Suffix: match[4]}
	for _, part := range match[1:4] {
		if part == "" {
			break
		}
		value, err := strconv.Atoi(part)
		if err != nil {
			return CompanionVersion{}, false
		}
		version.Core = append(version.Core, value)
	}
	return version, true
}

// Part returns one number of the version, zero where the tag names none.
func (v CompanionVersion) Part(index int) int {
	if index < len(v.Core) {
		return v.Core[index]
	}
	return 0
}

// CompanionReleaseLater orders two official image tags; comparable is false
// unless both have the same variant suffix.
func CompanionReleaseLater(candidate, current string) (later, comparable bool) {
	a, aOK := ParseCompanionVersion(candidate)
	b, bOK := ParseCompanionVersion(current)
	if !aOK || !bOK || a.Suffix != b.Suffix {
		return false, false
	}
	for index := range 3 {
		if a.Part(index) != b.Part(index) {
			return a.Part(index) > b.Part(index), true
		}
	}
	return false, true
}

// EvaluateCompanionRelease checks one override against the catalog's default
// image of that component and reports whether its pin or the default runs.
func EvaluateCompanionRelease(defaultRef string, override CompanionReleaseOverride) (ComponentReleaseState, error) {
	repository, ok := imageRepository(defaultRef)
	official, admitted := companionRepositories[repository]
	if !ok || !admitted {
		return "", fmt.Errorf("the default image %q is no official database or cache image", defaultRef)
	}
	version, ok := ParseCompanionVersion(override.Version)
	if !ok || len(version.Core) != official.parts {
		return "", fmt.Errorf("release %q is not an exact stable %s version", override.Version, official.product)
	}
	if override.Ref != repository+":"+override.Version {
		return "", fmt.Errorf("release ref %q is not %s:%s", override.Ref, repository, override.Version)
	}
	if !validSHA256Digest(override.Digest) {
		return "", fmt.Errorf("release digest %q is not a lowercase sha256 OCI digest", override.Digest)
	}
	later, comparable := CompanionReleaseLater(override.Version, componentImageRelease(defaultRef))
	if !comparable {
		return "", fmt.Errorf("release %s is not the image variant of the default %s", override.Version, componentImageRelease(defaultRef))
	}
	if !later {
		return ComponentReleaseSuperseded, nil
	}
	return ComponentReleaseApplied, nil
}

// CompanionVolumeTarget returns where the data volume of a companion mounts
// for the image that runs. The official PostgreSQL image from 18 on keeps its
// data in <major>/docker below /var/lib/postgresql and refuses a volume at the
// earlier /var/lib/postgresql/data, so that one declared target follows the
// image. Every other target stays as declared.
func CompanionVolumeTarget(ref, target string) string {
	if product, ok := CompanionImageProduct(ref); !ok || product != CompanionPostgreSQL || target != postgresDataTarget {
		return target
	}
	version, ok := ParseCompanionVersion(componentImageRelease(ref))
	if !ok || version.Part(0) < postgresVersionedLayout {
		return target
	}
	return postgresVolumeTarget
}

// CompanionReleaseAdmitted reports whether a catalog runtime component is one
// `componentReleases` may move: a running database or cache beside the entry
// component whose default is an official image.
func CompanionReleaseAdmitted(entry bool, role, lifecycle, defaultRef string) bool {
	_, official := CompanionImageProduct(defaultRef)
	return official && !entry && lifecycle == "daemon" && (role == "database" || role == "cache")
}

func companionReleaseAdmitted(component map[string]any, entryRef string) (string, bool) {
	image, _ := component["image"].(map[string]any)
	ref, _ := image["ref"].(string)
	role, _ := component["role"].(string)
	lifecycle, _ := component["lifecycle"].(string)
	return ref, CompanionReleaseAdmitted(component["id"] == entryRef, role, lifecycle, ref)
}

// CatalogCompanionRelease is one movable companion of a catalog module.
type CatalogCompanionRelease struct {
	ComponentID string
	Image       ComponentReleaseImage
}

// CatalogCompanionReleases lists the companions of a catalog module that
// `componentReleases` may move, in component ID order.
func CatalogCompanionReleases(catalog Catalog, moduleRef string) []CatalogCompanionRelease {
	var companions []CatalogCompanionRelease
	for _, module := range catalog.Modules {
		metadata, _ := module["metadata"].(map[string]any)
		if metadata["id"] != moduleRef {
			continue
		}
		runtime, _ := module["runtime"].(map[string]any)
		entryRef, _ := runtime["entryComponentRef"].(string)
		components, _ := runtime["components"].([]any)
		for _, raw := range components {
			component, _ := raw.(map[string]any)
			if _, admitted := companionReleaseAdmitted(component, entryRef); !admitted || entryRef == "" {
				continue
			}
			id, _ := component["id"].(string)
			image, _ := component["image"].(map[string]any)
			companions = append(companions, CatalogCompanionRelease{ComponentID: id, Image: catalogReleaseImage(image)})
		}
	}
	sort.Slice(companions, func(i, j int) bool { return companions[i].ComponentID < companions[j].ComponentID })
	return companions
}

// CheckComponentReleases validates a `componentReleases` value against the
// companions of its catalog module.
func CheckComponentReleases(companions []CatalogCompanionRelease, raw any) error {
	overrides, ok := DecodeComponentReleasesSetting(raw)
	if !ok {
		return fmt.Errorf("requires component IDs with exactly {version, ref, digest}")
	}
	for _, component := range sortedCompanionIDs(overrides) {
		found := false
		for _, companion := range companions {
			if companion.ComponentID != component {
				continue
			}
			found = true
			if _, err := EvaluateCompanionRelease(companion.Image.Ref, overrides[component]); err != nil {
				return fmt.Errorf("%s: %w", component, err)
			}
		}
		if !found {
			return fmt.Errorf("%s is no companion database or cache with an official image", component)
		}
	}
	return nil
}

func sortedCompanionIDs(overrides map[string]CompanionReleaseOverride) []string {
	ids := make([]string, 0, len(overrides))
	for id := range overrides {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func intentComponentReleases(moduleID string, rawIntent any) (map[string]CompanionReleaseOverride, error) {
	intent, _ := rawIntent.(map[string]any)
	settings, _ := intent["settings"].(map[string]any)
	raw, present := settings[ComponentReleasesSetting]
	if !present {
		return nil, nil
	}
	overrides, ok := DecodeComponentReleasesSetting(raw)
	if !ok {
		return nil, fail(ErrInvalidInput, "catalog.modules."+moduleID+".settings."+ComponentReleasesSetting, "requires component IDs with exactly {version, ref, digest}")
	}
	return overrides, nil
}

// applyComponentReleases replaces the image of every companion with an applied
// override, and the mount of its data volume where that image keeps its data
// elsewhere.
func applyComponentReleases(moduleID string, overrides map[string]CompanionReleaseOverride, runtime map[string]any) error {
	if len(overrides) == 0 {
		return nil
	}
	path := "catalog.modules." + moduleID + ".runtime.components"
	entryRef, _ := runtime["entryComponentRef"].(string)
	if entryRef == "" {
		return fail(ErrInvalidInput, path, "a module without an entry component moves no companion")
	}
	components, _ := runtime["components"].([]any)
	byID := make(map[string]map[string]any, len(components))
	for _, raw := range components {
		component, _ := raw.(map[string]any)
		id, _ := component["id"].(string)
		byID[id] = component
	}
	for _, id := range sortedCompanionIDs(overrides) {
		component, found := byID[id]
		if !found {
			return fail(ErrInvalidInput, path, "component %q does not exist", id)
		}
		defaultRef, admitted := companionReleaseAdmitted(component, entryRef)
		if !admitted {
			return fail(ErrInvalidInput, path+"."+id, "only a companion database or cache with an official image takes its own release")
		}
		override := overrides[id]
		state, err := EvaluateCompanionRelease(defaultRef, override)
		if err != nil {
			return fail(ErrInvalidInput, path+"."+id, "%v", err)
		}
		if state != ComponentReleaseApplied {
			continue
		}
		component["image"] = map[string]any{"ref": override.Ref, "digest": override.Digest}
		volumes, _ := component["volumes"].([]any)
		for _, rawVolume := range volumes {
			volume, _ := rawVolume.(map[string]any)
			if target, ok := volume["target"].(string); ok {
				volume["target"] = CompanionVolumeTarget(override.Ref, strings.TrimSuffix(target, "/"))
			}
		}
	}
	return nil
}
