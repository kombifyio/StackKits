package clientsetup

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"

	"github.com/kombifyio/stackkits/internal/personlanguage"
)

//go:embed setup.html
var page string

//go:embed setup-texts.json
var textsJSON []byte

var (
	setupTemplate = template.Must(template.New("client-setup").Parse(page))
	texts         = parseTexts()
)

func parseTexts() map[string]map[string]string {
	var parsed map[string]map[string]string
	if err := json.Unmarshal(textsJSON, &parsed); err != nil {
		panic("client setup texts: " + err.Error())
	}
	return parsed
}

// setupPage is the profile of a home in the language of the person.
type setupPage struct {
	Profile
	Language string
}

// T is one text of the page with the values of the home in place.
func (p setupPage) T(key string) (template.HTML, error) {
	text, ok := texts[p.Language][key]
	if !ok {
		return "", fmt.Errorf("client setup text %s has no %s", key, p.Language)
	}
	value := func(raw string) string {
		return `<strong dir="ltr">` + template.HTMLEscapeString(raw) + `</strong>`
	}
	// #nosec G203 -- the text and both values are escaped here.
	return template.HTML(strings.NewReplacer(
		"{address}", value(p.Address),
		"{linux}", value(p.LinuxSHA256()),
	).Replace(template.HTMLEscapeString(text))), nil
}

func Render(profile Profile, language string) ([]byte, error) {
	var out bytes.Buffer
	err := setupTemplate.Execute(&out, setupPage{Profile: profile, Language: language})
	return out.Bytes(), err
}

// Handler exposes only public setup material. The router admits LAN sources on
// its web listener; the Host check here confines this exception to the exact
// site address. The Hub host is served only for a request lanGated proves came
// through the router's LAN-gated Hub router (a listener header alone is not
// proof: any peer of the Hub listener can set it). It never dispatches to a Hub
// identity or management route.
func Handler(root string, lanGated func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		profile, err := loadPublic(root)
		if err != nil {
			http.Error(w, "Client trust is unavailable. On the server run: stackkit verify client-trust --export. For a public domain use the printed HTTPS Hub address.", http.StatusServiceUnavailable)
			return
		}
		host := strings.Trim(r.Host, "[]")
		if name, _, err := net.SplitHostPort(r.Host); err == nil {
			host = name
		}
		if host != profile.Address && !(host == "base."+profile.Domain && lanGated != nil && lanGated(r)) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		switch r.URL.Path {
		case Path, Path + "/":
			raw, err := Render(profile, personlanguage.FromAccept(r.Header.Get("Accept-Language")))
			if err != nil {
				http.Error(w, "Cannot render client setup", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Vary", "Accept-Language")
			_, _ = w.Write(raw)
		case Path + "/root.cer":
			block, _ := pem.Decode([]byte(profile.RootPEM))
			w.Header().Set("Content-Type", "application/pkix-cert")
			w.Header().Set("Content-Disposition", `attachment; filename="root.cer"`)
			_, _ = w.Write(block.Bytes)
		case Path + "/enroll-linux.sh":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="enroll-linux.sh"`)
			_, _ = w.Write([]byte(profile.Linux))
		default:
			http.NotFound(w, r)
		}
	})
}
