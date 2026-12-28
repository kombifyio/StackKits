package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// The release mirror names the newest regular release in latest.json and its
// test evidence in recommended.json, the same documents the installer reads.
// recommended_tag repeats newest_tag once every declared test lane passed on it
// and is null before; any other tag is no evidence for the newest release.
const defaultReleaseMirror = "https://assets.kombify.io/stackkits/releases"

var releaseTagPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

type releaseEvidence struct {
	SchemaVersion  string  `json:"schemaVersion"`
	RecommendedTag *string `json:"recommended_tag"`
	NewestTag      *string `json:"newest_tag"`
}

func releaseMirrorURL(document string) string {
	mirror := strings.TrimRight(strings.TrimSpace(os.Getenv("STACKKIT_RELEASE_MIRROR_URL")), "/")
	if mirror == "" {
		mirror = defaultReleaseMirror
	}
	return mirror + "/" + document
}

func fetchReleaseDocument(url string, target any) error {
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(target)
}

func fetchNewestRelease() (string, error) {
	var latest struct {
		TagName string `json:"tag_name"`
	}
	if err := fetchReleaseDocument(releaseMirrorURL("latest.json"), &latest); err != nil {
		return "", err
	}
	if !releaseTagPattern.MatchString(latest.TagName) {
		return "", fmt.Errorf("invalid release tag %q", latest.TagName)
	}
	return latest.TagName, nil
}

// errReleaseSourcesDisagree means that latest.json names an older release than
// the evidence document, so no release can be called the newest one.
var errReleaseSourcesDisagree = errors.New("the release sources disagree")

// fetchReleaseEvidence reports whether every declared test lane passed on
// newest. An error means that the evidence says nothing about that release.
func fetchReleaseEvidence(newest string) (bool, error) {
	var doc releaseEvidence
	if err := fetchReleaseDocument(releaseMirrorURL("recommended.json"), &doc); err != nil {
		return false, err
	}
	if doc.SchemaVersion != "stackkits.recommended-release/v1" {
		return false, fmt.Errorf("unexpected schema %q", doc.SchemaVersion)
	}
	if doc.NewestTag == nil || !releaseTagPattern.MatchString(*doc.NewestTag) {
		return false, errors.New("it names no newest release")
	}
	if semver.Compare(*doc.NewestTag, newest) > 0 {
		return false, fmt.Errorf("%w: %s and %s", errReleaseSourcesDisagree, newest, *doc.NewestTag)
	}
	if *doc.NewestTag != newest {
		return false, errors.New("it does not cover this release yet")
	}
	return doc.RecommendedTag != nil && *doc.RecommendedTag == newest, nil
}

// installedReleaseTag is the exact release of this build, empty for a
// development build.
func installedReleaseTag() string {
	tag := "v" + strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !releaseTagPattern.MatchString(tag) {
		return ""
	}
	return tag
}

func installedReleaseName() string {
	if tag := installedReleaseTag(); tag != "" {
		return tag
	}
	return fmt.Sprintf("development build (%s)", strings.TrimSpace(version))
}

func printNewestRelease() {
	newest, err := fetchNewestRelease()
	if err != nil {
		fmt.Printf("  Newest release:       %s (%s: %v)\n", yellow("unavailable"), releaseMirrorURL("latest.json"), err)
		return
	}
	passed, err := fetchReleaseEvidence(newest)
	if errors.Is(err, errReleaseSourcesDisagree) {
		fmt.Printf("  Newest release:       %s (%v; try again in a few minutes)\n", yellow("unavailable"), err)
		return
	}
	if newest == installedReleaseTag() {
		fmt.Printf("  Newest release:       %s (installed)\n", green(newest))
	} else {
		fmt.Printf("  Newest release:       %s (installed: %s)\n", newest, installedReleaseName())
	}
	switch {
	case err != nil:
		fmt.Printf("  Release evidence:     %s for %s (%v)\n", yellow("unavailable"), newest, err)
	case passed:
		fmt.Printf("  Release evidence:     %s — every declared test lane passed on %s\n", green("passed"), newest)
	default:
		fmt.Printf("  Release evidence:     %s — not every declared test lane has passed on %s yet\n", yellow("incomplete"), newest)
	}
}
