//go:build publisher

package catalogcmd

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Databases of the application release feed: the release lines of the database
// and cache products applications run beside their own image, with the newest
// version and the end of support of each line. Homelab compares the version a
// container runs with them and forms its opinion
// (homelab/pkg/appreleases/database.go). A line is an observation; nothing is
// installed from it. The digests are what an approved move to that version
// names, and the node reads them from the registry again before it stops
// anything.
//
// Only the official images are listed: a database image an application ships
// itself (Immich) moves with that application.

// releaseLinesSource answers the release lines of one product as JSON. It is
// public data under the MIT license (github.com/endoflife-date/endoflife.date)
// and the one source that states dates and end of support for every product.
const releaseLinesSource = "https://endoflife.date/api/"

// maxDatabaseLines keeps the feed small: the newest lines, back to those that
// ended some years ago.
const maxDatabaseLines = 32

var databaseProducts = []struct {
	product, name string
	images        []string
	variants      []string
}{
	{"mariadb", "MariaDB", []string{"docker.io/library/mariadb"}, []string{""}},
	{"mongodb", "MongoDB", []string{"docker.io/library/mongo"}, []string{""}},
	{"mysql", "MySQL", []string{"docker.io/library/mysql"}, []string{""}},
	{"postgresql", "PostgreSQL", []string{"docker.io/library/postgres"}, []string{"", "-alpine"}},
	{"redis", "Redis", []string{"docker.io/library/redis"}, []string{"", "-alpine"}},
	{"valkey", "Valkey", []string{"docker.io/valkey/valkey"}, []string{"", "-alpine"}},
}

type releaseFeedDatabase struct {
	Product    string                    `json:"product"`
	Name       string                    `json:"name"`
	Images     []string                  `json:"images"`
	Source     string                    `json:"source"`
	ObservedAt string                    `json:"observedAt"`
	Lines      []releaseFeedDatabaseLine `json:"lines"`
}

type releaseFeedDatabaseLine struct {
	Line              string `json:"line"`
	ReleasedAt        string `json:"releasedAt"`
	Latest            string `json:"latest"`
	LatestPublishedAt string `json:"latestPublishedAt"`
	// SupportedUntil is the end of support; absent while upstream names none.
	SupportedUntil string `json:"supportedUntil,omitempty"`
	// ShortTerm marks a line beside long-term ones of the same product.
	ShortTerm bool `json:"shortTerm,omitempty"`
	// Digests names the multi-platform index digest of the official image of
	// Latest per image variant: "" is the image without a suffix, "-alpine"
	// the Alpine one. A variant the registry did not answer is absent, and
	// nothing may move to it.
	Digests map[string]string `json:"digests,omitempty"`
}

// databases reads every product. A product that cannot be read is left out, so
// Homelab then says nothing about it.
func (o *releaseObserver) databases(ctx context.Context) []releaseFeedDatabase {
	out := make([]releaseFeedDatabase, 0, len(databaseProducts))
	for _, product := range databaseProducts {
		source := releaseLinesSource + product.product + ".json"
		var answer []struct {
			Cycle             string `json:"cycle"`
			ReleaseDate       string `json:"releaseDate"`
			EOL               any    `json:"eol"` // a date, or whether support has ended
			Latest            string `json:"latest"`
			LatestReleaseDate string `json:"latestReleaseDate"`
			LTS               any    `json:"lts"` // a date, or whether the line is long-term
		}
		if _, err := o.getJSON(ctx, http.MethodGet, source, nil, map[string]string{"Accept": "application/json"}, &answer); err != nil {
			output.Warning("release lines of %s left out: %v", product.name, err)
			continue
		}
		longTerm := false
		var lines []releaseFeedDatabaseLine
		for _, item := range answer {
			released, releasedOK := feedDate(item.ReleaseDate)
			latest, latestOK := feedDate(item.LatestReleaseDate)
			_, versioned := parseReleaseVersion(item.Latest)
			if !releasedOK || !latestOK || !versioned || item.Cycle == "" || item.EOL == true {
				continue
			}
			line := releaseFeedDatabaseLine{
				Line: item.Cycle, ReleasedAt: released, Latest: item.Latest, LatestPublishedAt: latest,
				ShortTerm: item.LTS == nil || item.LTS == false,
			}
			longTerm = longTerm || !line.ShortTerm
			if until, dated := item.EOL.(string); dated {
				line.SupportedUntil, _ = feedDate(until)
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			output.Warning("release lines of %s left out: the source names none", product.name)
			continue
		}
		for i := range lines {
			lines[i].ShortTerm = lines[i].ShortTerm && longTerm
		}
		slices.SortStableFunc(lines, func(a, b releaseFeedDatabaseLine) int { return cmp.Compare(b.ReleasedAt, a.ReleasedAt) })
		lines = lines[:min(len(lines), maxDatabaseLines)]
		for i := range lines {
			lines[i].Digests = o.databaseDigests(ctx, product.images[0], lines[i].Latest, product.variants)
		}
		out = append(out, releaseFeedDatabase{
			Product: product.product, Name: product.name, Images: product.images,
			Source: strings.TrimSuffix(source, ".json"), ObservedAt: time.Now().UTC().Format(time.RFC3339),
			Lines: lines,
		})
	}
	return out
}

// databaseDigests reads the index digest of each variant of one version. A
// variant that has no such image or cannot be read is left out with a warning.
func (o *releaseObserver) databaseDigests(ctx context.Context, image, version string, variants []string) map[string]string {
	digests := make(map[string]string, len(variants))
	for _, variant := range variants {
		tag := image + ":" + version + variant
		digest, err := databaseIndexDigest(ctx, tag)
		if err != nil {
			output.Warning("digest of %s left out: %v", tag, registryError(err))
			continue
		}
		digests[variant] = digest
	}
	if len(digests) == 0 {
		return nil
	}
	return digests
}

// databaseIndexDigest asks for the manifest header only: Docker Hub does not
// count it as a pull, and the feed asks for some hundred of them.
func databaseIndexDigest(ctx context.Context, tag string) (string, error) {
	reference, err := name.NewTag(tag, name.StrictValidation)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	descriptor, err := remote.Head(reference, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return "", err
	}
	if !descriptor.MediaType.IsIndex() || descriptor.Digest.Algorithm != "sha256" {
		return "", fmt.Errorf("%s with a %s digest is not a multi-platform index", descriptor.MediaType, descriptor.Digest.Algorithm)
	}
	return descriptor.Digest.String(), nil
}

func feedDate(day string) (string, bool) {
	parsed, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return "", false
	}
	return parsed.UTC().Format(time.RFC3339), true
}
