package appsetup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// WikiStarterPageSlug is the entry page slug of the canonical starter example.
	WikiStarterPageSlug = "personal-wiki"
	// WikiStarterSearchQuery is a distinctive lexical search token in the starter bundle.
	WikiStarterSearchQuery = "wiki/state"
)

var (
	wikiStarterIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{2,63}$`)
	wikiStarterAnchorRun   = regexp.MustCompile(`[^a-z0-9]+`)
	wikiStarterHeadingLine = regexp.MustCompile(`^(#{1,6})[ \t]+([^\n\r]+?)(?:[ \t]+#+)?[ \t]*$`)
)

// WikiStarterBundleMeta names the starter pages and search target for verification.
type WikiStarterBundleMeta struct {
	EntrySlug   string
	SearchQuery string
	PageSlugs   []string
}

type wikiStarterPageSpec struct {
	pageID     string
	slug       string
	kind       string
	revisionID string
	title      string
	summary    string
	bodyMD     string
	pageClaims []wikiStarterPageClaim
}

type wikiStarterPageClaim struct {
	anchor  string
	claimID string
}

// BuildWikiStarterBundle constructs a deterministic kombify.wiki.v1 bundle
// containing a synthetic 3-page personal IT starter example (personal-wiki,
// home-server, wiki-backup) with linked entities, active claims, FTS5-searchable
// sections, and a relation graph. It preserves the initialized spaceID and
// writerID so the server retains its identity across restarts.
func BuildWikiStarterBundle(spaceID, writerID, siteRef, nodeRef string, now time.Time) (map[string][]byte, WikiStarterBundleMeta, error) {
	if !wikiStarterIDPattern.MatchString(spaceID) {
		return nil, WikiStarterBundleMeta{}, errors.New("Wiki starter bundle requires a valid space_id")
	}
	if !wikiStarterIDPattern.MatchString(writerID) {
		return nil, WikiStarterBundleMeta{}, errors.New("Wiki starter bundle requires a valid writer_id")
	}
	nodeLabel := strings.TrimSpace(nodeRef)
	if nodeLabel == "" {
		nodeLabel = "main"
	}
	siteLabel := strings.TrimSpace(siteRef)
	if siteLabel == "" {
		siteLabel = "home"
	}
	ts := now.UTC().Truncate(time.Second).Format(time.RFC3339)

	sourceAddress := fmt.Sprintf("stackkits://starter/%s/%s/wiki-example", siteLabel, nodeLabel)
	sourceHash := wikiSHA256String("kombify.wiki.starter.v1|" + siteLabel + "|" + nodeLabel)

	sources := []map[string]any{
		{
			"address":      sourceAddress,
			"area":         "space",
			"content_hash": sourceHash,
			"evidence":     "receipt",
			"kind":         "homelab_receipt",
			"read_at":      ts,
			"source_id":    "src_starter_setup",
		},
	}

	entities := []map[string]any{
		{
			"aliases":   []string{"Primary server", siteLabel},
			"area":      "space",
			"entity_id": "ent_home_server",
			"kind":      "host",
			"name":      nodeLabel,
		},
		{
			"aliases":   []string{"kombify Wiki"},
			"area":      "space",
			"entity_id": "ent_personal_wiki",
			"kind":      "service",
			"name":      "Personal IT Wiki",
		},
		{
			"aliases":   []string{"wiki/state"},
			"area":      "space",
			"entity_id": "ent_wiki_backup",
			"kind":      "other",
			"name":      "Wiki State Backup",
		},
	}
	for _, entity := range entities {
		aliases := entity["aliases"].([]string)
		sort.Strings(aliases)
		dedup := aliases[:0]
		for _, a := range aliases {
			if len(dedup) == 0 || dedup[len(dedup)-1] != a {
				dedup = append(dedup, a)
			}
		}
		entity["aliases"] = dedup
	}

	claims := []map[string]any{
		{
			"area":               "space",
			"claim_id":           "clm_server_hostname",
			"created_at":         ts,
			"created_generation": 1,
			"expired_at":         nil,
			"invalid_at":         nil,
			"literal":            nodeLabel,
			"object_id":          nil,
			"predicate":          "hostname",
			"source_ids":         []string{"src_starter_setup"},
			"state":              "active",
			"statement":          fmt.Sprintf("Server %s has hostname %s.", nodeLabel, nodeLabel),
			"subject_id":         "ent_home_server",
			"valid_at":           ts,
		},
		{
			"area":               "space",
			"claim_id":           "clm_wiki_backs_up_to_state",
			"created_at":         ts,
			"created_generation": 1,
			"expired_at":         nil,
			"invalid_at":         nil,
			"literal":            nil,
			"object_id":          "ent_wiki_backup",
			"predicate":          "backs_up_to",
			"source_ids":         []string{"src_starter_setup"},
			"state":              "active",
			"statement":          "Personal IT Wiki stores its SQLite file on the wiki/state backup volume.",
			"subject_id":         "ent_personal_wiki",
			"valid_at":           ts,
		},
		{
			"area":               "space",
			"claim_id":           "clm_wiki_port",
			"created_at":         ts,
			"created_generation": 1,
			"expired_at":         nil,
			"invalid_at":         nil,
			"literal":            "8484",
			"object_id":          nil,
			"predicate":          "exposes_port",
			"source_ids":         []string{"src_starter_setup"},
			"state":              "active",
			"statement":          "Personal IT Wiki listens internally on HTTP port 8484 behind the private HTTPS route.",
			"subject_id":         "ent_personal_wiki",
			"valid_at":           ts,
		},
		{
			"area":               "space",
			"claim_id":           "clm_wiki_runs_on_server",
			"created_at":         ts,
			"created_generation": 1,
			"expired_at":         nil,
			"invalid_at":         nil,
			"literal":            nil,
			"object_id":          "ent_home_server",
			"predicate":          "runs_on",
			"source_ids":         []string{"src_starter_setup"},
			"state":              "active",
			"statement":          fmt.Sprintf("Personal IT Wiki runs on %s.", nodeLabel),
			"subject_id":         "ent_personal_wiki",
			"valid_at":           ts,
		},
	}

	pageSpecs := []wikiStarterPageSpec{
		{
			pageID:     "pg_home_server",
			slug:       "home-server",
			kind:       "entity",
			revisionID: "rev_home_server_1",
			title:      fmt.Sprintf("Home Server (%s)", nodeLabel),
			summary:    fmt.Sprintf("Starter entry for host %s in site %s.", nodeLabel, siteLabel),
			bodyMD: fmt.Sprintf(
				"This starter entry records host `%s` in site `%s`. Replace or expand it with your own services and disks.\n\n## Services\n\n[Personal IT Wiki](personal-wiki.md) runs on `%s` and stores its SQLite file on [Wiki State Backup](wiki-backup.md).\n",
				nodeLabel, siteLabel, nodeLabel,
			),
			pageClaims: []wikiStarterPageClaim{
				{anchor: "lead", claimID: "clm_server_hostname"},
				{anchor: "services", claimID: "clm_wiki_runs_on_server"},
			},
		},
		{
			pageID:     "pg_personal_wiki",
			slug:       WikiStarterPageSlug,
			kind:       "entity",
			revisionID: "rev_personal_wiki_1",
			title:      "Personal IT Wiki",
			summary:    "Starter entry for the local Personal IT Wiki service, reader and MCP.",
			bodyMD: fmt.Sprintf(
				"Personal IT Wiki is the private IT reference on this server. This starter entry was created during setup so the private reader, search, relation graph and read-only MCP can be verified right away.\n\n## Hosting\n\nPersonal IT Wiki runs on [Home Server](home-server.md) (`%s`) on internal HTTP port `8484` behind the kit's private HTTPS route.\n\n## Backup\n\nThe SQLite database lives at `/var/lib/wiki/wiki.db` on the `wiki/state` persistent volume. See [Wiki State Backup](wiki-backup.md) for restore verification.\n",
				nodeLabel,
			),
			pageClaims: []wikiStarterPageClaim{
				{anchor: "hosting", claimID: "clm_wiki_runs_on_server"},
				{anchor: "hosting", claimID: "clm_wiki_port"},
				{anchor: "backup", claimID: "clm_wiki_backs_up_to_state"},
			},
		},
		{
			pageID:     "pg_wiki_backup",
			slug:       "wiki-backup",
			kind:       "howto",
			revisionID: "rev_wiki_backup_1",
			title:      "Wiki State Backup",
			summary:    "Backup and restore verification notes for the wiki/state volume.",
			bodyMD:     "The [Personal IT Wiki](personal-wiki.md) stores all pages, sections, claims and relations in `/var/lib/wiki/wiki.db` on the `wiki/state` volume.\n\n## Recovery check\n\nSnapshot `wiki/state` with the service stopped, restore it onto a clean test volume and verify that this page and its links reappear with the same generation.\n",
			pageClaims: []wikiStarterPageClaim{
				{anchor: "lead", claimID: "clm_wiki_backs_up_to_state"},
			},
		},
	}

	pages := make([]map[string]any, 0, len(pageSpecs))
	revisions := make([]map[string]any, 0, len(pageSpecs))
	sections := make([]map[string]any, 0, len(pageSpecs)*3)
	pageClaims := make([]map[string]any, 0, 8)
	activations := make([]map[string]any, 0, len(pageSpecs))

	files := map[string][]byte{}
	pageSlugs := make([]string, 0, len(pageSpecs))

	for _, spec := range pageSpecs {
		pageSlugs = append(pageSlugs, spec.slug)
		pages = append(pages, map[string]any{
			"active_revision_id": spec.revisionID,
			"area":               "space",
			"kind":               spec.kind,
			"page_id":            spec.pageID,
			"slug":               spec.slug,
		})
		revisions = append(revisions, map[string]any{
			"base_revision_id": nil,
			"body_md":          spec.bodyMD,
			"content_hash":     wikiSHA256String(spec.bodyMD),
			"generation":       1,
			"number":           1,
			"page_id":          spec.pageID,
			"revision_id":      spec.revisionID,
			"summary":          spec.summary,
			"title":            spec.title,
		})
		activations = append(activations, map[string]any{
			"action":           "write",
			"from_revision_id": nil,
			"generation":       1,
			"page_id":          spec.pageID,
			"to_revision_id":   spec.revisionID,
		})
		for _, sec := range splitWikiStarterSections(spec.bodyMD) {
			sections = append(sections, map[string]any{
				"anchor":       sec.anchor,
				"area":         "space",
				"content_hash": wikiSHA256String(sec.heading + "\n" + sec.body),
				"heading":      sec.heading,
				"level":        sec.level,
				"ordinal":      sec.ordinal,
				"page_id":      spec.pageID,
				"revision_id":  spec.revisionID,
				"section_id":   spec.pageID + "#" + sec.anchor,
			})
		}
		for _, pc := range spec.pageClaims {
			pageClaims = append(pageClaims, map[string]any{
				"anchor":      pc.anchor,
				"claim_id":    pc.claimID,
				"revision_id": spec.revisionID,
			})
		}
		md, err := renderWikiStarterPageMarkdown(spec, []string{sourceAddress}, ts)
		if err != nil {
			return nil, WikiStarterBundleMeta{}, err
		}
		files["pages/"+spec.slug+".md"] = []byte(md)
	}

	claimEvents := make([]map[string]any, 0, len(claims))
	for _, c := range claims {
		claimEvents = append(claimEvents, map[string]any{
			"claim_id":   c["claim_id"],
			"from":       nil,
			"generation": 1,
			"to": map[string]any{
				"expired_at": nil,
				"invalid_at": nil,
				"source_ids": c["source_ids"],
				"state":      "active",
			},
		})
	}

	generations := []map[string]any{
		{
			"author_id":    writerID,
			"author_kind":  "system",
			"created_at":   ts,
			"generation":   1,
			"kind":         "refresh",
			"reverts":      nil,
			"summary":      "Seed starter Personal IT Wiki example",
			"writer_epoch": 1,
		},
	}

	writers := []map[string]any{
		{
			"epoch":           1,
			"from_generation": 1,
			"writer_id":       writerID,
		},
	}

	// Sort each JSONL table by its kombify.wiki.v1 canonical key.
	sort.SliceStable(activations, func(i, j int) bool {
		return activations[i]["page_id"].(string) < activations[j]["page_id"].(string)
	})
	sort.SliceStable(claimEvents, func(i, j int) bool {
		return claimEvents[i]["claim_id"].(string) < claimEvents[j]["claim_id"].(string)
	})
	sort.SliceStable(claims, func(i, j int) bool {
		return claims[i]["claim_id"].(string) < claims[j]["claim_id"].(string)
	})
	sort.SliceStable(entities, func(i, j int) bool {
		return entities[i]["entity_id"].(string) < entities[j]["entity_id"].(string)
	})
	sort.SliceStable(pageClaims, func(i, j int) bool {
		a, b := pageClaims[i], pageClaims[j]
		if a["revision_id"] != b["revision_id"] {
			return a["revision_id"].(string) < b["revision_id"].(string)
		}
		if a["anchor"] != b["anchor"] {
			return a["anchor"].(string) < b["anchor"].(string)
		}
		return a["claim_id"].(string) < b["claim_id"].(string)
	})
	sort.SliceStable(pages, func(i, j int) bool {
		return pages[i]["page_id"].(string) < pages[j]["page_id"].(string)
	})
	sort.SliceStable(revisions, func(i, j int) bool {
		return revisions[i]["revision_id"].(string) < revisions[j]["revision_id"].(string)
	})
	sort.SliceStable(sections, func(i, j int) bool {
		return sections[i]["section_id"].(string) < sections[j]["section_id"].(string)
	})
	sort.SliceStable(sources, func(i, j int) bool {
		return sources[i]["source_id"].(string) < sources[j]["source_id"].(string)
	})

	jsonlTables := map[string][]map[string]any{
		"activations.jsonl":  activations,
		"claim_events.jsonl": claimEvents,
		"claims.jsonl":       claims,
		"entities.jsonl":     entities,
		"generations.jsonl":  generations,
		"page_claims.jsonl":  pageClaims,
		"pages.jsonl":        pages,
		"revisions.jsonl":    revisions,
		"sections.jsonl":     sections,
		"sources.jsonl":      sources,
		"writers.jsonl":      writers,
	}
	for name, rows := range jsonlTables {
		encoded, err := encodeWikiJSONL(rows)
		if err != nil {
			return nil, WikiStarterBundleMeta{}, err
		}
		files[name] = encoded
	}

	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	listed := make([]map[string]any, 0, len(paths))
	for _, p := range paths {
		listed = append(listed, map[string]any{
			"path":   p,
			"sha256": wikiSHA256Bytes(files[p]),
		})
	}
	manifest := map[string]any{
		"files":        listed,
		"format":       "kombify.wiki.v1",
		"generated_at": ts,
		"generation":   1,
		"predicates":   "kombify.wiki.predicates.v1",
		"space_id":     spaceID,
		"writer": map[string]any{
			"epoch":     1,
			"writer_id": writerID,
		},
	}
	unsignedManifest, err := encodeWikiCanonJSON(manifest)
	if err != nil {
		return nil, WikiStarterBundleMeta{}, err
	}
	manifest["checksum"] = wikiSHA256String(unsignedManifest)
	fullManifest, err := encodeWikiCanonJSON(manifest)
	if err != nil {
		return nil, WikiStarterBundleMeta{}, err
	}
	files["manifest.json"] = []byte(fullManifest + "\n")

	sort.Strings(pageSlugs)
	return files, WikiStarterBundleMeta{
		EntrySlug:   WikiStarterPageSlug,
		SearchQuery: WikiStarterSearchQuery,
		PageSlugs:   pageSlugs,
	}, nil
}

type wikiStarterSection struct {
	anchor  string
	heading string
	level   int
	ordinal int
	body    string
}

func splitWikiStarterSections(body string) []wikiStarterSection {
	lines := strings.Split(body, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	type unit struct {
		heading string
		level   int
		lines   []string
	}
	raw := []*unit{{}}
	for _, line := range lines {
		if m := wikiStarterHeadingLine.FindStringSubmatch(line); m != nil && m[2] != "" {
			raw = append(raw, &unit{heading: m[2], level: len(m[1])})
			continue
		}
		raw[len(raw)-1].lines = append(raw[len(raw)-1].lines, line)
	}
	used := map[string]bool{}
	out := make([]wikiStarterSection, 0, len(raw))
	for _, u := range raw {
		start, end := 0, len(u.lines)
		for start < end && strings.TrimSpace(u.lines[start]) == "" {
			start++
		}
		for end > start && strings.TrimSpace(u.lines[end-1]) == "" {
			end--
		}
		text := strings.Join(u.lines[start:end], "\n")
		if u.level == 0 && text == "" {
			continue
		}
		base := "lead"
		if u.level > 0 {
			lower := strings.ToLower(u.heading)
			base = strings.Trim(wikiStarterAnchorRun.ReplaceAllString(lower, "-"), "-")
			if base == "" {
				base = "section"
			}
		}
		anchor := base
		for k := 2; used[anchor]; k++ {
			anchor = fmt.Sprintf("%s-%d", base, k)
		}
		used[anchor] = true
		out = append(out, wikiStarterSection{
			anchor:  anchor,
			heading: u.heading,
			level:   u.level,
			ordinal: len(out),
			body:    text,
		})
	}
	return out
}

func renderWikiStarterPageMarkdown(spec wikiStarterPageSpec, sourceAddresses []string, ts string) (string, error) {
	sorted := append([]string(nil), sourceAddresses...)
	sort.Strings(sorted)
	entries := []struct {
		key   string
		value any
	}{
		{"type", spec.kind},
		{"title", spec.title},
		{"description", spec.summary},
		{"sources", sorted},
		{"generated", ts},
		{"verified", ts},
		{"kombify_page_id", spec.pageID},
		{"kombify_area", "space"},
		{"kombify_revision_id", spec.revisionID},
		{"kombify_revision", 1},
	}
	var b strings.Builder
	b.WriteString("---\n")
	for _, e := range entries {
		encoded, err := encodeWikiCanonJSON(e.value)
		if err != nil {
			return "", err
		}
		b.WriteString(e.key + ": " + encoded + "\n")
	}
	b.WriteString("---\n")
	b.WriteString(spec.bodyMD)
	return b.String(), nil
}

func encodeWikiCanonJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func encodeWikiJSONL(rows []map[string]any) ([]byte, error) {
	var b strings.Builder
	for _, row := range rows {
		line, err := encodeWikiCanonJSON(row)
		if err != nil {
			return nil, err
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

func wikiSHA256String(s string) string {
	return wikiSHA256Bytes([]byte(s))
}

func wikiSHA256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
