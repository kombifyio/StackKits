package appsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const WikiStarterSetupAction = "wiki-starter-setup"

// WikiStarterInspection reports the current local Wiki state before deciding
// whether to seed the starter example.
type WikiStarterInspection struct {
	Mode       string
	SpaceID    string
	WriterID   string
	Generation int64
	PageCount  int
	NodeCount  int
	NeedsSeed  bool
}

// WikiStarterVerifyRequest holds the owner-custodied read bearer and expected
// starter check parameters for verifying the running Wiki.
type WikiStarterVerifyRequest struct {
	ReadBearer          []byte
	ExpectedStarterSlug string
	ExpectedSearchQuery string
	Seeded              bool
}

// WikiStarterResult is the secret-free outcome of verifying the local Wiki
// reader, search, graph and read-only MCP surface.
type WikiStarterResult struct {
	Mode              string
	SpaceID           string
	Generation        int64
	Seeded            bool
	VerifiedPageSlug  string
	PageCount         int
	SearchHits        int
	GraphEdges        int
	PrivateAuthClosed bool
	MCPVerified       bool
}

// InspectWikiForStarterSeed checks health, status, pages and graph over the
// admitted local HTTP client. NeedsSeed is true only for an untouched empty
// local writer (mode=writer, generation=1, explicit empty pages/nodes/edges
// JSON arrays). Missing or malformed collections fail closed.
func InspectWikiForStarterSeed(ctx context.Context, client *http.Client, baseURL string, readBearer []byte) (WikiStarterInspection, error) {
	base, local, err := prepareWikiSetupClient(client, baseURL, readBearer)
	if err != nil {
		return WikiStarterInspection{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if err := verifyWikiHealth(ctx, local, base); err != nil {
		return WikiStarterInspection{}, err
	}
	status, err := fetchWikiStatus(ctx, local, base, string(readBearer))
	if err != nil {
		return WikiStarterInspection{}, err
	}
	pages, err := fetchWikiPages(ctx, local, base, string(readBearer))
	if err != nil {
		return WikiStarterInspection{}, err
	}
	if pages.Pages == nil {
		return WikiStarterInspection{}, errors.New("Wiki pages response omitted the pages collection")
	}
	graph, err := fetchWikiGraph(ctx, local, base, string(readBearer))
	if err != nil {
		return WikiStarterInspection{}, err
	}
	if graph.Nodes == nil || graph.Edges == nil {
		return WikiStarterInspection{}, errors.New("Wiki graph response omitted nodes or edges collections")
	}
	needsSeed := status.Mode == "writer" &&
		status.Wiki.WriterEpoch == 1 &&
		status.Wiki.Generation == 1 &&
		status.Wiki.WriterID != "" &&
		len(pages.Pages) == 0 &&
		len(graph.Nodes) == 0 &&
		len(graph.Edges) == 0
	return WikiStarterInspection{
		Mode:       status.Mode,
		SpaceID:    status.Wiki.SpaceID,
		WriterID:   status.Wiki.WriterID,
		Generation: status.Wiki.Generation,
		PageCount:  len(pages.Pages),
		NodeCount:  len(graph.Nodes),
		NeedsSeed:  needsSeed,
	}, nil
}

// VerifyWikiStarter proves the local Wiki fails closed without credentials,
// separates read from write authority, serves the private HTML reader, answers
// lexical search and relation graph queries, and serves read-only MCP wiki_read.
func VerifyWikiStarter(ctx context.Context, client *http.Client, baseURL string, req WikiStarterVerifyRequest) (WikiStarterResult, error) {
	base, local, err := prepareWikiSetupClient(client, baseURL, req.ReadBearer)
	if err != nil {
		return WikiStarterResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	token := string(req.ReadBearer)

	// 1. Fail-closed privacy checks without credentials.
	if err := requireWikiUnauthorized(ctx, local, http.MethodGet, base+"/"); err != nil {
		return WikiStarterResult{}, fmt.Errorf("Wiki browser reader must refuse unauthenticated requests: %w", err)
	}
	if err := requireWikiUnauthorized(ctx, local, http.MethodGet, base+"/v1/wiki/pages"); err != nil {
		return WikiStarterResult{}, fmt.Errorf("Wiki pages API must refuse unauthenticated requests: %w", err)
	}
	if err := requireWikiUnauthorized(ctx, local, http.MethodPost, base+"/mcp"); err != nil {
		return WikiStarterResult{}, fmt.Errorf("Wiki MCP must refuse unauthenticated requests: %w", err)
	}

	// 2. Health and authenticated status.
	if err := verifyWikiHealth(ctx, local, base); err != nil {
		return WikiStarterResult{}, err
	}
	status, err := fetchWikiStatus(ctx, local, base, token)
	if err != nil {
		return WikiStarterResult{}, err
	}

	// 3. Read/write authority separation: read bearer must never mutate the Wiki.
	if err := requireWikiReadBearerCannotWrite(ctx, local, base, token, status.Mode); err != nil {
		return WikiStarterResult{}, err
	}

	// 4. Page catalog check.
	pages, err := fetchWikiPages(ctx, local, base, token)
	if err != nil {
		return WikiStarterResult{}, err
	}
	if len(pages.Pages) == 0 {
		return WikiStarterResult{}, errors.New("Wiki has no readable pages to verify")
	}

	targetSlug := req.ExpectedStarterSlug
	targetTitle := ""
	if targetSlug != "" {
		found := false
		for _, p := range pages.Pages {
			if p.Slug == targetSlug {
				found = true
				targetTitle = p.Title
				break
			}
		}
		if !found {
			if req.Seeded {
				return WikiStarterResult{}, fmt.Errorf("seeded Wiki starter page %q is absent from /v1/wiki/pages", targetSlug)
			}
			targetSlug = pages.Pages[0].Slug
			targetTitle = pages.Pages[0].Title
		}
	} else {
		targetSlug = pages.Pages[0].Slug
		targetTitle = pages.Pages[0].Title
	}

	searchQuery := ""
	if req.Seeded && strings.TrimSpace(req.ExpectedSearchQuery) != "" {
		searchQuery = strings.TrimSpace(req.ExpectedSearchQuery)
	} else {
		// Derive the search query from the target page's actual current content so
		// edited or custom Wikis verify cleanly without assuming starter prose.
		pageDetail, err := fetchWikiPage(ctx, local, base, token, targetSlug)
		if err != nil {
			return WikiStarterResult{}, err
		}
		searchQuery = deriveWikiSearchQuery(pageDetail, targetTitle, targetSlug)
	}

	// 5. Private HTML reader (HTTP Basic auth with read bearer as password).
	if err := verifyWikiHTMLReader(ctx, local, base, token, targetSlug, targetTitle, req.Seeded); err != nil {
		return WikiStarterResult{}, err
	}

	// 6. Lexical search check.
	searchResult, err := fetchWikiSearch(ctx, local, base, token, searchQuery)
	if err != nil {
		return WikiStarterResult{}, err
	}
	if len(searchResult.Hits) == 0 {
		return WikiStarterResult{}, fmt.Errorf("Wiki search for %q returned zero hits", searchQuery)
	}

	// 7. Relation graph check.
	graphResult, err := fetchWikiGraph(ctx, local, base, token)
	if err != nil {
		return WikiStarterResult{}, err
	}
	if strings.TrimSpace(graphResult.Text) == "" {
		return WikiStarterResult{}, errors.New("Wiki graph returned empty output")
	}
	if req.Seeded && (graphResult.Format != "mermaid" || len(graphResult.Nodes) < 3 || len(graphResult.Edges) < 2) {
		return WikiStarterResult{}, fmt.Errorf("seeded Wiki graph is incomplete (format=%q nodes=%d edges=%d)", graphResult.Format, len(graphResult.Nodes), len(graphResult.Edges))
	}

	// 8. Browser Origin refusal and read-only MCP wiki_read check (pages, page, search, graph).
	if err := requireWikiMCPOriginRefused(ctx, local, base, token); err != nil {
		return WikiStarterResult{}, err
	}
	if err := verifyWikiMCPRead(ctx, local, base+"/mcp", token, targetSlug, searchQuery); err != nil {
		return WikiStarterResult{}, err
	}

	return WikiStarterResult{
		Mode:              status.Mode,
		SpaceID:           status.Wiki.SpaceID,
		Generation:        status.Wiki.Generation,
		Seeded:            req.Seeded,
		VerifiedPageSlug:  targetSlug,
		PageCount:         len(pages.Pages),
		SearchHits:        len(searchResult.Hits),
		GraphEdges:        len(graphResult.Edges),
		PrivateAuthClosed: true,
		MCPVerified:       true,
	}, nil
}

func prepareWikiSetupClient(client *http.Client, baseURL string, readBearer []byte) (string, *http.Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", nil, errors.New("invalid Wiki application endpoint")
	}
	if client == nil {
		return "", nil, errors.New("Wiki setup requires its admitted application transport")
	}
	if len(strings.TrimSpace(string(readBearer))) < 32 {
		return "", nil, errors.New("Wiki read bearer custody must be at least 32 bytes")
	}
	local := *client
	local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return strings.TrimRight(parsed.String(), "/"), &local, nil
}

func requireWikiUnauthorized(ctx context.Context, client *http.Client, method, endpoint string) error {
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewBufferString(`{}`)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("expected HTTP 401, got %d", resp.StatusCode)
	}
	return nil
}

func requireWikiReadBearerCannotWrite(ctx context.Context, client *http.Client, base, readBearer, mode string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/wiki/refresh", bytes.NewBufferString(`{}`))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+readBearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if mode == "replica" {
		if resp.StatusCode != http.StatusConflict {
			return fmt.Errorf("Wiki replica must refuse writes with HTTP 409, got %d", resp.StatusCode)
		}
		return nil
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("Wiki read bearer must be refused on POST /v1/wiki/refresh with HTTP 401, got %d", resp.StatusCode)
	}
	return nil
}

func requireWikiMCPOriginRefused(ctx context.Context, client *http.Client, base, readBearer string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+readBearer)
	req.Header.Set("Origin", "https://browser.example.invalid")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		return fmt.Errorf("Wiki MCP must refuse browser Origin headers with HTTP 403, got %d", resp.StatusCode)
	}
	return nil
}

func verifyWikiHealth(ctx context.Context, client *http.Client, base string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Wiki health request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Wiki health returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Status string `json:"status"`
		Format string `json:"format"`
		Mode   string `json:"mode"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return fmt.Errorf("decode Wiki health: %w", err)
	}
	if payload.Status != "ok" || payload.Format != "kombify.wiki.v1" {
		return fmt.Errorf("unexpected Wiki health payload (status=%q format=%q)", payload.Status, payload.Format)
	}
	return nil
}

type wikiStatusPayload struct {
	Mode    string `json:"mode"`
	Release string `json:"release"`
	Wiki    struct {
		SpaceID     string `json:"space_id"`
		Generation  int64  `json:"generation"`
		WriterEpoch int64  `json:"writer_epoch"`
		WriterID    string `json:"writer_id"`
	} `json:"wiki"`
}

func fetchWikiStatus(ctx context.Context, client *http.Client, base, readBearer string) (wikiStatusPayload, error) {
	var out wikiStatusPayload
	if err := wikiBearerJSONGet(ctx, client, base+"/v1/wiki/status", readBearer, &out); err != nil {
		return wikiStatusPayload{}, fmt.Errorf("read Wiki status: %w", err)
	}
	if out.Wiki.SpaceID == "" || out.Wiki.Generation < 1 {
		return wikiStatusPayload{}, errors.New("Wiki status reports no initialized wiki file")
	}
	return out, nil
}

type wikiPagesPayload struct {
	SpaceID    string `json:"space_id"`
	Generation int64  `json:"generation"`
	Pages      []struct {
		Slug  string `json:"slug"`
		Title string `json:"title"`
		Kind  string `json:"kind"`
	} `json:"pages"`
}

func fetchWikiPages(ctx context.Context, client *http.Client, base, readBearer string) (wikiPagesPayload, error) {
	var out wikiPagesPayload
	if err := wikiBearerJSONGet(ctx, client, base+"/v1/wiki/pages", readBearer, &out); err != nil {
		return wikiPagesPayload{}, fmt.Errorf("read Wiki pages: %w", err)
	}
	return out, nil
}

type wikiPagePayload struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	Sections []struct {
		Heading string `json:"heading"`
		Body    string `json:"body"`
	} `json:"sections"`
}

func fetchWikiPage(ctx context.Context, client *http.Client, base, readBearer, slug string) (wikiPagePayload, error) {
	var out wikiPagePayload
	if err := wikiBearerJSONGet(ctx, client, base+"/v1/wiki/pages/"+url.PathEscape(slug), readBearer, &out); err != nil {
		return wikiPagePayload{}, fmt.Errorf("read Wiki page %q: %w", slug, err)
	}
	return out, nil
}

func deriveWikiSearchQuery(page wikiPagePayload, fallbackTitle, fallbackSlug string) string {
	for _, sec := range page.Sections {
		if token := firstSearchableWord(sec.Body); token != "" {
			return token
		}
		if token := firstSearchableWord(sec.Heading); token != "" {
			return token
		}
	}
	if token := firstSearchableWord(page.Title); token != "" {
		return token
	}
	if token := firstSearchableWord(fallbackTitle); token != "" {
		return token
	}
	return fallbackSlug
}

func firstSearchableWord(text string) string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, f := range fields {
		if len([]rune(f)) >= 3 {
			return f
		}
	}
	if len(fields) > 0 {
		return fields[0]
	}
	return ""
}

type wikiSearchPayload struct {
	Mode string `json:"mode"`
	Hits []struct {
		Slug    string `json:"slug"`
		Heading string `json:"heading"`
		Snippet string `json:"snippet"`
	} `json:"hits"`
}

func fetchWikiSearch(ctx context.Context, client *http.Client, base, readBearer, query string) (wikiSearchPayload, error) {
	var out wikiSearchPayload
	endpoint := base + "/v1/wiki/search?q=" + url.QueryEscape(query) + "&limit=10"
	if err := wikiBearerJSONGet(ctx, client, endpoint, readBearer, &out); err != nil {
		return wikiSearchPayload{}, fmt.Errorf("search Wiki: %w", err)
	}
	return out, nil
}

type wikiGraphPayload struct {
	Format string `json:"format"`
	Text   string `json:"text"`
	Nodes  []any  `json:"nodes"`
	Edges  []any  `json:"edges"`
}

func fetchWikiGraph(ctx context.Context, client *http.Client, base, readBearer string) (wikiGraphPayload, error) {
	var out wikiGraphPayload
	if err := wikiBearerJSONGet(ctx, client, base+"/v1/wiki/graph", readBearer, &out); err != nil {
		return wikiGraphPayload{}, fmt.Errorf("read Wiki graph: %w", err)
	}
	return out, nil
}

func wikiBearerJSONGet(ctx context.Context, client *http.Client, endpoint, readBearer string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+readBearer)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(target)
}

func verifyWikiHTMLReader(ctx context.Context, client *http.Client, base, readBearer, slug, title string, expectSVG bool) error {
	indexHTML, err := wikiBasicHTMLGet(ctx, client, base+"/", readBearer)
	if err != nil {
		return fmt.Errorf("Wiki HTML reader index failed: %w", err)
	}
	if !strings.Contains(indexHTML, "/pages/"+slug) {
		return fmt.Errorf("Wiki HTML reader index does not link to /pages/%s", slug)
	}
	if expectSVG && !strings.Contains(indexHTML, "<svg") {
		return errors.New("Wiki HTML reader index did not render the relation SVG diagram")
	}
	pageHTML, err := wikiBasicHTMLGet(ctx, client, base+"/pages/"+url.PathEscape(slug), readBearer)
	if err != nil {
		return fmt.Errorf("Wiki HTML reader page %q failed: %w", slug, err)
	}
	if title != "" && !strings.Contains(html.UnescapeString(pageHTML), title) {
		return fmt.Errorf("Wiki HTML reader page %q did not render title %q", slug, title)
	}
	return nil
}

func wikiBasicHTMLGet(ctx context.Context, client *http.Client, endpoint, readBearer string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth("wiki", readBearer)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		return "", fmt.Errorf("unexpected Content-Type %q", ct)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

type wikiSetupMCPTransport struct {
	base     http.RoundTripper
	endpoint string
	bearer   string
}

func (t wikiSetupMCPTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != t.endpoint {
		return nil, errors.New("Wiki MCP destination differs from the admitted endpoint")
	}
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+t.bearer)
	return t.base.RoundTrip(clone)
}

func verifyWikiMCPRead(ctx context.Context, baseClient *http.Client, endpoint, readBearer, slug, searchQuery string) error {
	baseTransport := baseClient.Transport
	if baseTransport == nil {
		baseTransport = &http.Transport{Proxy: nil}
	}
	mcpHTTP := &http.Client{
		Timeout:       20 * time.Second,
		Transport:     wikiSetupMCPTransport{base: baseTransport, endpoint: endpoint, bearer: readBearer},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Wiki MCP redirects are refused") },
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "stackkits-wiki-setup", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: mcpHTTP}, nil)
	if err != nil {
		return fmt.Errorf("connect to local Wiki MCP: %w", err)
	}
	defer session.Close()

	callJSON := func(args map[string]any, dst any) error {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "wiki_read", Arguments: args})
		if err != nil {
			return err
		}
		if res.IsError {
			return errors.New("wiki_read returned an MCP tool error")
		}
		var out strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				out.WriteString(tc.Text)
			}
		}
		if err := json.Unmarshal([]byte(out.String()), dst); err != nil {
			return fmt.Errorf("decode wiki_read response: %w", err)
		}
		return nil
	}

	var mcpPages wikiPagesPayload
	if err := callJSON(map[string]any{"view": "pages"}, &mcpPages); err != nil {
		return fmt.Errorf("Wiki MCP wiki_read(view=pages) failed: %w", err)
	}
	foundSlug := false
	for _, p := range mcpPages.Pages {
		if p.Slug == slug {
			foundSlug = true
			break
		}
	}
	if !foundSlug {
		return fmt.Errorf("Wiki MCP wiki_read(view=pages) did not list %q", slug)
	}

	var mcpPage wikiPagePayload
	if err := callJSON(map[string]any{"view": "page", "pageSlug": slug}, &mcpPage); err != nil {
		return fmt.Errorf("Wiki MCP wiki_read(view=page, pageSlug=%s) failed: %w", slug, err)
	}
	if mcpPage.Slug != slug || len(mcpPage.Sections) == 0 {
		return fmt.Errorf("Wiki MCP wiki_read(view=page, pageSlug=%s) returned incomplete page", slug)
	}

	var mcpSearch wikiSearchPayload
	if err := callJSON(map[string]any{"view": "search", "query": searchQuery}, &mcpSearch); err != nil {
		return fmt.Errorf("Wiki MCP wiki_read(view=search) failed: %w", err)
	}
	if len(mcpSearch.Hits) == 0 {
		return fmt.Errorf("Wiki MCP wiki_read(view=search) returned zero hits for %q", searchQuery)
	}

	var mcpGraph struct {
		Format string `json:"format"`
		Text   string `json:"text"`
	}
	if err := callJSON(map[string]any{"view": "graph"}, &mcpGraph); err != nil {
		return fmt.Errorf("Wiki MCP wiki_read(view=graph) failed: %w", err)
	}
	if strings.TrimSpace(mcpGraph.Format) == "" || strings.TrimSpace(mcpGraph.Text) == "" {
		return errors.New("Wiki MCP wiki_read(view=graph) returned empty graph")
	}
	return nil
}
