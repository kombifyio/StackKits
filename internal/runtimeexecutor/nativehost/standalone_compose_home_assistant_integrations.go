package nativehost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
		addServiceConfigDigest(service, digest)
	}
	return nil
}

// addServiceConfigDigest records files the host adds to a service beside its
// module's own. Compose recreates a container only for a changed project file,
// and a file replaced on the host never reaches a running container, so every
// such file belongs into the label.
func addServiceConfigDigest(service *standaloneComposeService, digest string) {
	if service.Labels == nil {
		service.Labels = map[string]string{}
	}
	if existing := service.Labels["io.stackkit.config-digest"]; existing != "" {
		combined := sha256.Sum256([]byte(existing + "\x00" + digest))
		digest = "sha256:" + hex.EncodeToString(combined[:])
	}
	service.Labels["io.stackkit.config-digest"] = digest
}

// mountServiceFiles mounts further files of a service, each by its path in the
// container, and records them in its configuration digest.
func mountServiceFiles(service *standaloneComposeService, configFiles, targets map[string][]byte, shadowed string) error {
	digest := sha256.New()
	for _, target := range slices.Sorted(maps.Keys(targets)) {
		rel := architecturev2renderer.StandaloneComposeConfigRelPath(target)
		if _, exists := configFiles[rel]; exists {
			return errors.New(shadowed)
		}
		configFiles[rel] = targets[target]
		service.Volumes = append(service.Volumes, "./"+rel+":"+target+":ro")
		fmt.Fprintf(digest, "%s\x00%d\x00", target, len(targets[target]))
		_, _ = digest.Write(targets[target])
	}
	addServiceConfigDigest(service, "sha256:"+hex.EncodeToString(digest.Sum(nil)))
	return nil
}
