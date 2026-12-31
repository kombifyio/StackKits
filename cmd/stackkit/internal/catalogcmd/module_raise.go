//go:build publisher

package catalogcmd

// module_raise.go moves every image StackKits installs to its newest version.
// The release feed observes applications; this command changes what is
// installed. It reads the authored image literals themselves, so databases and
// helper containers count too, and nothing can be observed without being
// raised or raised without being installed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/parser"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/spf13/cobra"
)

var (
	moduleRaiseRoot   string
	moduleRaiseReport string
	moduleRaiseSkip   []string
	moduleRaiseCheck  bool
	moduleRaiseReplay string
)

var moduleRaiseCmd = &cobra.Command{
	Use:   "raise",
	Short: "Raise every installed image to its newest version",
	Long: "Read every pinned image of the authored catalog and of the modules, find the newest\n" +
		"stable version on its line in the registry and rewrite tag and digest together. A\n" +
		"moving tag gets its current digest. Images of one publisher that carry the same tag\n" +
		"move together. An image that cannot be read stays as it is and is reported.\n" +
		"Regenerate the derived source afterwards. GITHUB_TOKEN raises the GitHub rate limit.",
	Args: cobra.NoArgs,
	RunE: runModuleRaise,
}

func init() {
	moduleRaiseCmd.Flags().StringVar(&moduleRaiseRoot, "root", ".", "StackKits source root")
	moduleRaiseCmd.Flags().StringVar(&moduleRaiseReport, "report", "", "Write the result of every image to this JSON file")
	moduleRaiseCmd.Flags().StringSliceVar(&moduleRaiseSkip, "skip", nil, "Leave these repositories unchanged, as the report names them")
	moduleRaiseCmd.Flags().BoolVar(&moduleRaiseCheck, "check", false, "Report without writing")
	moduleRaiseCmd.Flags().StringVar(&moduleRaiseReplay, "replay", "", "Apply this earlier report instead of reading the registries")
	moduleCmd.AddCommand(moduleRaiseCmd)
}

// ownImages are built by kombify. A StackKits release moves them, no upstream
// registry does. The images of scripts/release/adopt-*.mjs follow what their
// repository published.
var ownImages = []string{"ghcr.io/kombifyio/", "api.kombify.io/"}

func ownImage(repository string) bool {
	return slices.ContainsFunc(ownImages, func(prefix string) bool { return strings.HasPrefix(repository+"/", prefix) })
}

// heldImages stay on their line for a reason a version number cannot show.
var heldImages = map[string]string{
	"ghcr.io/immich-app/postgres": "Immich names the database image of each of its versions",
}

// minorIsMajor names images whose minor version already breaks its users: a
// data format or a language runtime.
var minorIsMajor = map[string]bool{
	"docker.io/library/mariadb": true, "docker.io/library/mysql": true, "docker.io/library/mongo": true,
	"docker.io/library/python": true, "docker.io/valkey/valkey": true,
}

// assumedStarts names the entrypoint and command StackKits replays itself
// (nativeDockerSpecialReaders). A version that starts differently needs a
// change there first.
var assumedStarts = map[string][]string{
	"ghcr.io/immich-power-tools/immich-power-tools": {"docker-entrypoint.sh", "node", "server.js"},
}

// firstDate is the smallest first number that is a day (yyyymmdd).
const firstDate = 19700101

const skippedReason = "left out of this run"

var commitTag = regexp.MustCompile(`^(git-)?[0-9a-f]{40}$`)

type pinnedImage struct {
	repository, tag, digest string
	files                   []string
	edits                   map[string][]pinEdit
}

type pinEdit struct {
	start, end int
	value      func(tag, digest string) string
}

type raiseResult struct {
	Image string `json:"image"`
	// Group is the first image of those that move together with this one.
	Group string `json:"group,omitempty"`
	From  string `json:"from"`
	// Digest is the installed one, which other sources may repeat.
	Digest string `json:"fromDigest,omitempty"`
	To     string `json:"to,omitempty"`
	// Status is current, raised, held (a named reason keeps it), unordered (its
	// tags carry no order, a person has to look) or unread.
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	NextMajor string `json:"nextMajor,omitempty"`
	// Blocked names a newer version that our own start does not fit.
	Blocked   string `json:"blocked,omitempty"`
	Published string `json:"publishedAt,omitempty"`
	Notes     string `json:"releaseNotesUrl,omitempty"`
}

type raiseReport struct {
	SchemaVersion string        `json:"schemaVersion"`
	ObservedAt    string        `json:"observedAt"`
	Images        []raiseResult `json:"images"`
}

func runModuleRaise(cmd *cobra.Command, _ []string) error {
	root, err := filepath.Abs(moduleRaiseRoot)
	if err != nil {
		return err
	}
	pins, sources, err := authoredImages(root)
	if err != nil {
		return err
	}
	groups := lockstepImages(pins)
	var results [][]raiseResult
	if moduleRaiseReplay != "" {
		results, err = replayedImages(moduleRaiseReplay, groups)
	} else {
		results, err = readImages(cmd.Context(), root, groups)
	}
	if err != nil {
		return err
	}
	report := raiseReport{SchemaVersion: "stackkit.catalog-raise/v1", ObservedAt: time.Now().UTC().Format(time.RFC3339)}
	edits := map[string][]foundationEdit{}
	raised := 0
	for i, group := range groups {
		for j, pin := range group {
			result := results[i][j]
			report.Images = append(report.Images, result)
			if result.Status != "raised" {
				if result.Blocked != "" {
					output.Warning("%s:%s: %s", result.Image, pin.tag, result.Blocked)
				}
				if result.Status == "unread" {
					output.Warning("%s:%s stays: %s", result.Image, pin.tag, result.Reason)
				}
				continue
			}
			raised++
			tag, digest, _ := strings.Cut(result.To, "@")
			output.Info("%s %s -> %s", result.Image, result.From, tag)
			for path, list := range pin.edits {
				for _, edit := range list {
					edits[path] = append(edits[path], foundationEdit{edit.start, edit.end, edit.value(tag, digest)})
				}
			}
		}
	}
	sort.Slice(report.Images, func(i, j int) bool {
		return report.Images[i].Image+report.Images[i].From < report.Images[j].Image+report.Images[j].From
	})
	if moduleRaiseReport != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		// #nosec G306 -- The report names public images only.
		if err := os.WriteFile(moduleRaiseReport, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	if !moduleRaiseCheck {
		for path, list := range edits {
			if err := (imageUpdate{path: path, before: sources[path], after: applyFoundationEdits(sources[path], list)}).publish(); err != nil {
				return err
			}
		}
	}
	output.Success("%d images read, %d newer", len(report.Images), raised)
	return nil
}

// readImages asks the registries for the newest version of every group.
func readImages(ctx context.Context, root string, groups [][]*pinnedImage) ([][]raiseResult, error) {
	targets, err := releaseWatchTargets(filepath.Join(root, "modules"), filepath.Join(root, "internal/architecturev2/authority_bundle/catalog.json"))
	if err != nil {
		return nil, err
	}
	starts, err := catalogStarts(root)
	if err != nil {
		return nil, err
	}
	watched := map[string]releaseWatchTarget{}
	for _, target := range targets {
		repository := displayRepository(target.repository)
		if known, ok := watched[repository]; !ok || known.track != "patch" {
			watched[repository] = target
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([][]raiseResult, len(groups))
	observer := newReleaseObserver()
	work := make(chan int)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				results[i] = observer.newestImages(ctx, groups[i], watched, starts)
			}
		}()
	}
	for i := range groups {
		work <- i
	}
	close(work)
	wg.Wait()

	return results, nil
}

// replayedImages takes the decisions of an earlier report, so that a part of
// them can be applied again without another registry read.
func replayedImages(path string, groups [][]*pinnedImage) ([][]raiseResult, error) {
	// #nosec G304 -- The publisher selects its own report.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var earlier raiseReport
	if err := json.Unmarshal(data, &earlier); err != nil {
		return nil, fmt.Errorf("read --replay: %w", err)
	}
	decided := map[string]raiseResult{}
	for _, result := range earlier.Images {
		decided[result.Image+":"+result.From+"@"+result.Digest] = result
	}
	results := make([][]raiseResult, len(groups))
	for i, group := range groups {
		skipped := slices.ContainsFunc(group, func(pin *pinnedImage) bool { return slices.Contains(moduleRaiseSkip, pin.repository) })
		for _, pin := range group {
			result, ok := decided[pin.repository+":"+pin.tag+"@"+pin.digest]
			if !ok && ownImage(pin.repository) {
				// The driver may have adopted a build of ours after the report was read.
				result, ok = raiseResult{Image: pin.repository, From: pin.tag, Digest: pin.digest, Status: "held", Reason: "a StackKits release moves it"}, true
			}
			if !ok {
				return nil, fmt.Errorf("--replay does not name %s:%s", pin.repository, pin.tag)
			}
			if skipped {
				result.Status, result.To, result.Reason = "held", "", skippedReason
			}
			results[i] = append(results[i], result)
		}
	}
	return results, nil
}

// authoredImages collects every literal image pin by repository, tag and
// digest. Projections of a pin (facts-backed modules) are generated and left out.
func authoredImages(root string) ([]*pinnedImage, map[string][]byte, error) {
	foundation, err := filepath.Glob(filepath.Join(root, "foundation", "architecture_v2_*.cue"))
	if err != nil {
		return nil, nil, err
	}
	modules, err := filepath.Glob(filepath.Join(root, "modules", "*", "module.cue"))
	if err != nil {
		return nil, nil, err
	}
	pins := map[string]*pinnedImage{}
	sources := map[string][]byte{}
	for _, path := range append(foundation, modules...) {
		// #nosec G304 -- Only the catalog and module sources below the selected root.
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		file, err := parser.ParseFile(path, source)
		if err != nil {
			return nil, nil, err
		}
		sources[path] = source
		var failure error
		ast.Walk(file, func(node ast.Node) bool {
			value, ok := node.(*ast.StructLit)
			if !ok || failure != nil {
				return failure == nil
			}
			repository, tag, digest, edits := authoredPin(value)
			if repository == "" {
				return true
			}
			if filepath.Base(path) == "module.cue" {
				service, _ := bumpStringValue(bumpField(value.Elts, "name"))
				owner, err := factsImageOwner(filepath.Dir(path), service)
				if err != nil {
					failure = err
				}
				if owner != nil || err != nil {
					return false
				}
			}
			reference, err := name.NewRepository(repository)
			if err != nil {
				failure = fmt.Errorf("%s: %w", path, err)
				return false
			}
			display := displayRepository(reference)
			key := display + ":" + tag + "@" + digest
			pin := pins[key]
			if pin == nil {
				pin = &pinnedImage{repository: display, tag: tag, digest: digest, edits: map[string][]pinEdit{}}
				pins[key] = pin
			}
			if relative, _ := filepath.Rel(root, path); !slices.Contains(pin.files, relative) {
				pin.files = append(pin.files, relative)
			}
			pin.edits[path] = append(pin.edits[path], edits...)
			return true
		}, nil)
		if failure != nil {
			return nil, nil, failure
		}
	}
	list := make([]*pinnedImage, 0, len(pins))
	for _, pin := range pins {
		list = append(list, pin)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].repository+list[i].tag+list[i].digest < list[j].repository+list[j].tag+list[j].digest
	})
	return list, sources, nil
}

// authoredPin reads the three ways a pin is written: ref with digest,
// repository with tag and digest, and a module's image with "tag@digest". A
// module that names a bare tag gets its digest with the first raise.
func authoredPin(value *ast.StructLit) (string, string, string, []pinEdit) {
	at := func(field string, next func(tag, digest string) string) pinEdit {
		f := bumpField(value.Elts, field)
		return pinEdit{f.Value.Pos().Offset(), f.Value.End().Offset(), next}
	}
	quoted := func(text string) string { return `"` + text + `"` }
	digest, hasDigest := bumpStringValue(bumpField(value.Elts, "digest"))
	if hasDigest && observedImageDigest.MatchString(digest) {
		digestEdit := func() pinEdit {
			return at("digest", func(_, digest string) string { return quoted(digest) })
		}
		if ref, ok := bumpStringValue(bumpField(value.Elts, "ref")); ok {
			colon := strings.LastIndex(ref, ":")
			if colon <= strings.LastIndex(ref, "/") {
				return "", "", "", nil
			}
			repository := ref[:colon]
			return repository, ref[colon+1:], digest, []pinEdit{
				at("ref", func(tag, _ string) string { return quoted(repository + ":" + tag) }), digestEdit(),
			}
		}
		repository, hasRepository := bumpStringValue(bumpField(value.Elts, "repository"))
		tag, hasTag := bumpStringValue(bumpField(value.Elts, "tag"))
		if hasRepository && hasTag {
			return repository, tag, digest, []pinEdit{
				at("tag", func(tag, _ string) string { return quoted(tag) }), digestEdit(),
			}
		}
		return "", "", "", nil
	}
	image, hasImage := bumpStringValue(bumpField(value.Elts, "image"))
	pinned, hasTag := bumpStringValue(bumpField(value.Elts, "tag"))
	tag, digest, bound := strings.Cut(pinned, "@")
	if !hasImage || !hasTag || tag == "" || bound && !observedImageDigest.MatchString(digest) {
		return "", "", "", nil
	}
	return image, tag, digest, []pinEdit{
		at("tag", func(tag, digest string) string { return quoted(tag + "@" + digest) }),
	}
}

// lockstepImages groups the images of one publisher that carry the same
// version today, such as a server and its machine-learning helper.
func lockstepImages(pins []*pinnedImage) [][]*pinnedImage {
	var groups [][]*pinnedImage
	byKey := map[string]int{}
	for _, pin := range pins {
		version, ok := parseReleaseVersion(pin.tag)
		publisher := pin.repository[:strings.LastIndex(pin.repository, "/")]
		if !ok || publisher == "docker.io/library" {
			groups = append(groups, []*pinnedImage{pin})
			continue
		}
		key := fmt.Sprint(publisher, version.core, version.order)
		if i, seen := byKey[key]; seen {
			groups[i] = append(groups[i], pin)
			continue
		}
		byKey[key] = len(groups)
		groups = append(groups, []*pinnedImage{pin})
	}
	return groups
}

type newerImage struct {
	version releaseVersion
	image   releaseFeedCandidate
	tag     string
}

func (o *releaseObserver) newestImages(ctx context.Context, group []*pinnedImage, watched map[string]releaseWatchTarget, starts map[string]string) []raiseResult {
	results := make([]raiseResult, len(group))
	offers := make([][]newerImage, len(group))
	// A helper image has no upstream of its own; the application's applies.
	var watch releaseWatchTarget
	for _, pin := range group {
		if target, ok := watched[pin.repository]; ok {
			watch = target
		}
	}
	for i, pin := range group {
		results[i] = raiseResult{Image: pin.repository, From: pin.tag, Digest: pin.digest, Status: "current"}
		if len(group) > 1 {
			results[i].Group = group[0].repository
		}
		hold := heldImages[pin.repository]
		if slices.Contains(moduleRaiseSkip, pin.repository) {
			hold = skippedReason
		}
		own := ownImage(pin.repository)
		if own {
			hold = "a StackKits release moves it"
		}
		if hold != "" {
			results[i].Status, results[i].Reason = "held", hold
			continue
		}
		found, err := o.newerImages(ctx, pin, watch, starts[pin.repository+":"+pin.tag], &results[i])
		if err != nil {
			results[i].Status, results[i].Reason = "unread", oneLine(err.Error())
			continue
		}
		offers[i] = found
	}
	// The newest version every member of the group has.
	chosen := -1
	for c, offer := range offers[0] {
		if !slices.ContainsFunc(offers[1:], func(other []newerImage) bool {
			return !slices.ContainsFunc(other, func(o newerImage) bool { return compareReleaseVersions(o.version, offer.version) == 0 })
		}) {
			chosen = c
			break
		}
	}
	for i, pin := range group {
		if results[i].Status != "current" || chosen < 0 {
			continue
		}
		for _, offer := range offers[i] {
			if compareReleaseVersions(offer.version, offers[0][chosen].version) != 0 {
				continue
			}
			if offer.tag == pin.tag && offer.image.Digest == pin.digest {
				break
			}
			results[i].Status, results[i].To = "raised", offer.tag+"@"+offer.image.Digest
			results[i].Published, results[i].Notes = offer.image.PublishedAt, offer.image.ReleaseNotesURL
			break
		}
	}
	return results
}

// newerImages lists the image's own tag and every newer stable version on its
// line, newest first, each with all platforms the installed image has.
func (o *releaseObserver) newerImages(ctx context.Context, pin *pinnedImage, watch releaseWatchTarget, start string, result *raiseResult) ([]newerImage, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	repository, err := name.NewRepository(pin.repository)
	if err != nil {
		return nil, err
	}
	puller, err := remote.NewPuller(remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return nil, err
	}
	current, versioned := parseReleaseVersion(pin.tag)
	installed, err := o.readTag(ctx, puller, repository.Tag(pin.tag))
	if isMissing(err) {
		// Upstream removed the installed version: a newer one is due even more.
		installed, err = releaseFeedCandidate{Platforms: pinnedPlatforms(ctx, puller, repository, pin.digest)}, nil
		result.Reason = "the installed tag no longer exists upstream"
	}
	if err != nil {
		return nil, fmt.Errorf("read the installed image: %w", registryError(err))
	}
	// A published release never changes. Only a tag that names a line or an
	// official image rebuilt for its base may point at new bytes.
	if moving := !versioned || len(current.core) < 3 || strings.HasPrefix(pin.repository, "docker.io/library/"); pin.digest != "" && !moving || installed.Digest == "" {
		installed.Digest = pin.digest
	} else if pin.digest != "" && installed.Digest != pin.digest && installed.Platforms["linux/arm64"] == "" {
		if missing := missingPlatform(pinnedPlatforms(ctx, puller, repository, pin.digest), installed.Platforms); missing != "" {
			installed.Digest = pin.digest
			result.Reason = "the rebuilt " + pin.tag + " has no image for " + missing
		}
	}
	if installed.Digest != pin.digest {
		lost, err := lostStart(ctx, repository, pin.digest, installed.Digest, start)
		if err != nil {
			return nil, fmt.Errorf("read the start of the rebuilt image: %w", err)
		}
		if lost != "" {
			installed.Digest = pin.digest
			result.Blocked = fmt.Sprintf("the rebuilt %s no longer has %s, which our start command names", pin.tag, lost)
		}
	}
	offers := []newerImage{{version: current, image: installed, tag: pin.tag}}
	if !versioned {
		if commitTag.MatchString(pin.tag) {
			result.Status, result.Reason = "unordered", "its tags are commits, which carry no order"
		}
		return offers, nil
	}
	track := watch.track
	if track == "" {
		track = "minor"
	}
	if minorIsMajor[pin.repository] {
		track = "patch"
	}
	var releases map[string]githubRelease
	upstream := watch.upstream.GitHubRepo
	if upstream != "" {
		if releases, err = o.githubReleases(ctx, upstream); err != nil && !strings.HasSuffix(err.Error(), "HTTP 404") {
			return nil, fmt.Errorf("read upstream releases: %w", err)
		}
	}
	// Upstream lists its releases: a tag above the installed version that is
	// missing there is a test build or was withdrawn.
	listed := func(tags []string) bool {
		return slices.ContainsFunc(append([]string{pin.tag}, tags...), func(tag string) bool {
			version, ok := parseReleaseVersion(tag)
			if !ok || !sameRaiseLine(current, version) || compareReleaseVersions(version, current) < 0 {
				return false
			}
			_, known := matchGitHubRelease(releases, upstream, tag, version)
			return known
		})
	}
	tags := releaseTags(releases, pin.tag, current)
	onlyListed := listed(tags)
	if !onlyListed || tags == nil {
		if tags, err = puller.List(ctx, repository); err != nil {
			return nil, fmt.Errorf("list tags: %w", registryError(err))
		}
		onlyListed = listed(tags)
	}
	type tagged struct {
		tag     string
		version releaseVersion
	}
	var newer []tagged
	var major tagged
	for _, tag := range tags {
		version, ok := parseReleaseVersion(tag)
		if !ok || !sameRaiseLine(current, version) || compareReleaseVersions(version, current) <= 0 {
			continue
		}
		if withinTrack(current, version, track) {
			newer = append(newer, tagged{tag, version})
		} else if version.core[0] >= firstDate && current.core[0] < firstDate {
			continue // a dated build, not the next major version (kopia 20261230.0.1529)
		} else if release, known := matchGitHubRelease(releases, upstream, tag, version); release.PreRelease || onlyListed && !known {
			continue
		} else if major.tag == "" || compareReleaseVersions(version, major.version) > 0 {
			major = tagged{tag, version}
		}
	}
	if major.tag != "" {
		result.NextMajor = major.tag
	}
	sort.Slice(newer, func(i, j int) bool { return compareReleaseVersions(newer[i].version, newer[j].version) > 0 })
	var found []newerImage
	// A half-published version is not offered; the next older one is.
	waiting := ""
	tries := 0
	for _, item := range newer {
		release, known := matchGitHubRelease(releases, upstream, item.tag, item.version)
		if release.PreRelease && !currentIsPreRelease(releases, upstream, pin.tag, current) || onlyListed && !known {
			continue
		}
		if tries++; tries > 8 {
			break
		}
		candidate, err := o.readTag(ctx, puller, repository.Tag(item.tag))
		if err != nil {
			if !isMissing(err) {
				return nil, fmt.Errorf("resolve %s: %w", item.tag, registryError(err))
			}
			waiting = item.tag + " has no image yet"
			continue
		}
		if missing := missingPlatform(installed.Platforms, candidate.Platforms); missing != "" {
			waiting = fmt.Sprintf("%s has no image for %s", item.tag, missing)
			continue
		}
		if assumed := assumedStarts[pin.repository]; assumed != nil {
			image, err := remote.Image(repository.Digest(candidate.Digest), remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
			if err != nil {
				return nil, fmt.Errorf("read the start of %s: %w", item.tag, registryError(err))
			}
			config, err := image.ConfigFile()
			if err != nil {
				return nil, fmt.Errorf("read the start of %s: %w", item.tag, err)
			}
			if actual := slices.Concat(config.Config.Entrypoint, config.Config.Cmd); !slices.Equal(actual, assumed) {
				return nil, fmt.Errorf("%s starts with %q; its secret reader expects %q", item.tag, actual, assumed)
			}
		}
		lost, err := lostStart(ctx, repository, pin.digest, candidate.Digest, start)
		if err != nil {
			return nil, fmt.Errorf("read the start of %s: %w", item.tag, err)
		}
		if lost != "" {
			if result.Blocked == "" {
				result.Blocked = fmt.Sprintf("%s no longer has %s, which our start command names", item.tag, lost)
			}
			continue
		}
		candidate.ReleaseNotesURL = release.HTMLURL
		if release.PublishedAt != "" {
			candidate.PublishedAt = release.PublishedAt
		}
		found = append(found, newerImage{version: item.version, image: candidate, tag: item.tag})
		// Only images that move together need another version to agree on.
		if len(found) == 3 || result.Group == "" {
			break
		}
	}
	if len(found) == 0 && waiting != "" {
		result.Reason = waiting
	}
	return append(found, offers...), nil
}

var (
	shapeNumber     = regexp.MustCompile(`\d+`)
	shapePreRelease = regexp.MustCompile(`-(alpha|beta|rc|hotfix)\.?#$`)
)

// sameRaiseLine follows a line where the feed ends it: from a pre-release or
// hotfix build to the plain release above it, and to a newer base named in the
// suffix (torch2.13.0, alpine3.22), never to an older one.
func sameRaiseLine(current, version releaseVersion) bool {
	if version.sameLine(current) {
		return true
	}
	if version.prefix != current.prefix || len(version.core) != len(current.core) {
		return false
	}
	if version.shape == shapePreRelease.ReplaceAllString(current.shape, "") {
		return true
	}
	if shapeNumber.ReplaceAllString(version.shape, "0") != shapeNumber.ReplaceAllString(current.shape, "0") {
		return false
	}
	was, is := shapeNumber.FindAllString(current.shape, -1), shapeNumber.FindAllString(version.shape, -1)
	for i := range was {
		if len(is[i]) != len(was[i]) {
			return len(is[i]) > len(was[i])
		}
		if is[i] != was[i] {
			return is[i] > was[i]
		}
	}
	return true
}

// readTag reads digest and platforms of a tag. Docker Hub limits anonymous
// manifest reads to a hundred in six hours, which one run would use up; its
// own API and a HEAD request are not counted.
func (o *releaseObserver) readTag(ctx context.Context, puller *remote.Puller, tag name.Tag) (releaseFeedCandidate, error) {
	if tag.Context().RegistryStr() != name.DefaultRegistry {
		return o.resolveCandidate(ctx, puller, tag, "")
	}
	head, err := puller.Head(ctx, tag)
	if err != nil {
		return releaseFeedCandidate{}, err
	}
	var hub struct {
		Digest      string `json:"digest"`
		LastUpdated string `json:"last_updated"`
		Images      []struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
			Digest       string `json:"digest"`
		} `json:"images"`
	}
	if _, err := o.getJSON(ctx, http.MethodGet, "https://hub.docker.com/v2/repositories/"+tag.Context().RepositoryStr()+"/tags/"+tag.TagStr(), nil, nil, &hub); err != nil {
		return releaseFeedCandidate{}, err
	}
	candidate := releaseFeedCandidate{Digest: head.Digest.String(), Platforms: map[string]string{}, PublishedAt: hub.LastUpdated}
	for _, image := range hub.Images {
		if image.OS == "linux" && image.Architecture != "unknown" {
			candidate.Platforms[platformKey(v1.Platform{OS: image.OS, Architecture: image.Architecture, Variant: image.Variant})] = image.Digest
		}
	}
	if !observedImageDigest.MatchString(candidate.Digest) || len(candidate.Platforms) == 0 {
		return releaseFeedCandidate{}, fmt.Errorf("Docker Hub names no Linux image of %s", tag)
	}
	return candidate, nil
}

// pinnedPlatforms reads what the installed digest runs on. When it is gone too,
// a replacement has to run on both platforms homes have.
func pinnedPlatforms(ctx context.Context, puller *remote.Puller, repository name.Repository, digest string) map[string]string {
	both := map[string]string{"linux/amd64": digest, "linux/arm64": digest}
	if digest == "" {
		return both
	}
	root, err := puller.Get(ctx, repository.Digest(digest))
	if err != nil {
		return both
	}
	if !root.MediaType.IsIndex() {
		return map[string]string{"linux/amd64": digest}
	}
	index, err := root.ImageIndex()
	if err != nil {
		return both
	}
	manifest, err := index.IndexManifest()
	if err != nil {
		return both
	}
	platforms := map[string]string{}
	for _, child := range manifest.Manifests {
		if child.Platform != nil && child.Platform.OS == "linux" {
			platforms[platformKey(*child.Platform)] = child.Digest.String()
		}
	}
	return platforms
}

func isMissing(err error) bool {
	var status *transport.Error
	return errors.As(err, &status) && status.StatusCode == http.StatusNotFound
}

// releaseTags names the image tags of upstream's releases, written like the
// installed one. A registry can hold hundreds of thousands of build tags
// (Immich), the release list is one page. It returns nil when the tag carries
// more than the released version, such as a packaging counter or a commit.
func releaseTags(releases map[string]githubRelease, tag string, current releaseVersion) []string {
	if len(current.order) > 0 || shapeNumber.MatchString(current.shape) || strings.Contains(current.shape, "<hash>") {
		return nil
	}
	written := releaseVersionPattern.FindStringSubmatchIndex(tag)
	suffix := tag[written[len(written)-2]:]
	for _, part := range shapeNumber.FindAllString(strings.TrimSuffix(tag, suffix), -1) {
		if len(part) > 1 && part[0] == '0' {
			return nil // written with leading zeros (6.06), which a number does not keep
		}
	}
	var tags []string
	for name := range releases {
		version, ok := parseReleaseVersion(strings.TrimPrefix(name[strings.LastIndex(name, "@")+1:], "v"))
		if !ok || version.shape != "" || len(version.core) != len(current.core) {
			continue
		}
		parts := make([]string, len(version.core))
		for i, number := range version.core {
			parts[i] = strconv.Itoa(number)
		}
		tags = append(tags, current.prefix+strings.Join(parts, ".")+suffix)
	}
	return tags
}

func currentIsPreRelease(releases map[string]githubRelease, repo, tag string, version releaseVersion) bool {
	release, found := matchGitHubRelease(releases, repo, tag, version)
	return found && release.PreRelease
}

func missingPlatform(installed, candidate map[string]string) string {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		if installed[platform] != "" && candidate[platform] == "" {
			return platform
		}
	}
	return ""
}
