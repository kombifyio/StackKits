package nativehost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/hakombify"
	"github.com/kombifyio/stackkits/internal/hastackkits"
)

// applyHomeAssistantIntegrations mounts the vendored kombify integration and
// StackKits' own read-only into the managed Home Assistant. Their digests join
// the config digest, so a changed integration recreates the container and Home
// Assistant loads it.
func applyHomeAssistantIntegrations(moduleRef, componentID string, service *standaloneComposeService, files map[string][]byte) error {
	if moduleRef != homeAssistantWorkloadModuleRef || componentID != "home-assistant" {
		return nil
	}
	for _, integration := range []struct {
		directory string
		files     func() (map[string][]byte, string, error)
	}{
		{hakombify.TargetDirectory, hakombify.Files},
		{hastackkits.TargetDirectory, hastackkits.Files},
	} {
		assets, digest, err := integration.files()
		if err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(assets)) {
			target := integration.directory + "/" + name
			rel := architecturev2renderer.StandaloneComposeConfigRelPath(target)
			if _, exists := files[rel]; exists {
				return errors.New("a Home Assistant integration shadows a governed runtime file")
			}
			files[rel] = assets[name]
			service.Volumes = append(service.Volumes, "./"+rel+":"+target+":ro")
		}
		if existing := service.Labels["io.stackkit.config-digest"]; existing != "" {
			combined := sha256.Sum256([]byte(existing + "\x00" + digest))
			digest = "sha256:" + hex.EncodeToString(combined[:])
		}
		if service.Labels == nil {
			service.Labels = map[string]string{}
		}
		service.Labels["io.stackkit.config-digest"] = digest
	}
	return nil
}
