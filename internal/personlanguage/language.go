// Package personlanguage picks the language a page speaks to a person. It
// stands alone because the public stackkit CLI uses it too, and that CLI must
// not reach the private packages under internal/auth.
package personlanguage

import (
	"slices"
	"strings"
)

// languages are the languages the products have.
var languages = []string{"en", "de", "fr", "es", "ar", "hi", "zh"}

// FromAccept is the first language the browser asks for that the products
// have; browsers list them in the order of preference.
func FromAccept(accept string) string {
	for _, entry := range strings.Split(accept, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(entry), ";")
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if slices.Contains(languages, primary) {
			return primary
		}
	}
	return "en"
}
