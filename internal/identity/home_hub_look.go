package identity

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/internal/brandpicture"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// homeHubLook is the Hub shell in the Stack Identity of the household: its
// name, its colour and its logo in place of "Homelab Hub". It is drawn from the
// applied plan, so the next apply at a lower bootstrap level, or without an
// identity, shows the neutral shell again. Like Pocket ID's sign-in page, the
// shell shows the name before anybody signed in.
type homeHubLook struct {
	mu     sync.Mutex
	plan   [sha256.Size]byte
	assets map[string][]byte // the shell files that differ from the neutral ones
}

// asset returns the household's version of one shell file, or raw.
func (l *homeHubLook) asset(root, name string, raw []byte) []byte {
	switch name {
	case "index.html", "app.css", "manifest.webmanifest", "icon-192.png", "icon-512.png":
	default:
		return raw
	}
	encoded, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if err != nil {
		return raw
	}
	digest := sha256.Sum256(encoded)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.assets == nil || l.plan != digest {
		l.plan, l.assets = digest, drawHomeHubLook(encoded)
	}
	if drawn, ok := l.assets[name]; ok {
		return drawn
	}
	return raw
}

// drawHomeHubLook answers no files for a plan without a tailored Stack
// Identity. A file it cannot draw stays the neutral one.
func drawHomeHubLook(encoded []byte) map[string][]byte {
	assets := map[string][]byte{}
	plan, err := resolvedplan.DecodeCanonicalPlan(encoded)
	if err != nil {
		return assets
	}
	if install, _ := plan["install"].(map[string]any); install["bootstrapLevel"] != string(engine.PersonalizationBootstrapTailored) {
		return assets
	}
	brand, err := resolvedplan.ParseBrandProjection(plan)
	if err != nil || brand == nil {
		return assets
	}
	palette, err := brand.Palette()
	if err != nil {
		return assets
	}
	for name, edge := range map[string]int{"icon-192.png": 192, "icon-512.png": 512} {
		if icon, err := brandpicture.Logo(brand, edge); err == nil {
			assets[name] = icon
		}
	}
	shell := func(name string) string {
		raw, _ := homeHubAssets.ReadFile("hub/" + name)
		return string(raw)
	}
	assets["app.css"] = fmt.Appendf(nil, "%s\n:root { --accent: %s; --paper: %s; --on-accent: #ffffff; }\n"+
		"@media (prefers-color-scheme: dark) { :root { --accent: %s; --paper: %s; --card: %s; --on-accent: %s; } }\n",
		shell("app.css"), palette.AccentStrong, palette.GroundLight, palette.AccentSoft, palette.GroundDark, palette.SurfaceDark, palette.GroundDark)

	name, logo := html.EscapeString(brand.DisplayName), ""
	if assets["icon-192.png"] != nil {
		logo = `<img src="/device/icon-192.png" alt="" width="56" height="56">`
	}
	assets["index.html"] = []byte(strings.NewReplacer(
		`<title>Homelab Hub</title>`, `<title>`+name+`</title>`,
		`name="apple-mobile-web-app-title" content="Hub"`, `name="apple-mobile-web-app-title" content="`+name+`"`,
		`name="theme-color" content="#172e30"`, `name="theme-color" content="`+palette.GroundDark+`"`,
		`<header>`, `<header class="household">`+logo,
		`<p class="eyebrow">Homelab</p>`, `<p class="eyebrow">Hub</p>`,
		`<h1>Hub</h1>`, `<h1 dir="auto">`+name+`</h1>`,
	).Replace(shell("index.html")))

	var manifest map[string]any
	if json.Unmarshal([]byte(shell("manifest.webmanifest")), &manifest) == nil {
		manifest["name"], manifest["short_name"] = brand.DisplayName, brand.DisplayName
		manifest["background_color"], manifest["theme_color"] = palette.GroundLight, palette.GroundDark
		if written, err := json.Marshal(manifest); err == nil {
			assets["manifest.webmanifest"] = written
		}
	}
	return assets
}
