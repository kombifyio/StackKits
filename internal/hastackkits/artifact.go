// Package hastackkits carries the small integration StackKits adds to the Home
// Assistant it manages: it keeps the home's router trusted, gives voice devices
// a reachable address for their audio, shows the home's theme until somebody
// chooses one, identifies the installation and verifies its local native backup
// before the home graph changes.
package hastackkits

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
)

// TargetDirectory is where Home Assistant loads the integration from.
const TargetDirectory = "/config/custom_components/stackkits"

//go:embed all:component
var component embed.FS

// Files returns the container-visible files by their path below
// TargetDirectory, with one digest over all of them.
func Files() (map[string][]byte, string, error) {
	files := map[string][]byte{}
	digest := sha256.New()
	for _, name := range []string{"__init__.py", "backup.py", "manifest.json"} {
		body, err := component.ReadFile("component/" + name)
		if err != nil {
			return nil, "", fmt.Errorf("read the StackKits integration for Home Assistant: %w", err)
		}
		files[name] = body
		fmt.Fprintf(digest, "%s\x00%x\x00", name, sha256.Sum256(body))
	}
	return files, "sha256:" + hex.EncodeToString(digest.Sum(nil)), nil
}
