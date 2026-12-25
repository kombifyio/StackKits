package nativehost

import (
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/jellyfinsso"
)

func applyJellyfinSSOPlugin(plugin *architecturev2renderer.JellyfinSSOPluginDescriptor, service *standaloneComposeService, configFiles map[string][]byte) error {
	if plugin == nil {
		return nil
	}
	files, err := jellyfinsso.Files(plugin.Version, plugin.SHA256, plugin.SourceURL)
	if err != nil {
		return err
	}
	targets := make(map[string][]byte, len(files))
	for name, body := range files {
		targets[jellyfinsso.TargetDirectory+"/"+name] = body
	}
	return mountServiceFiles(service, configFiles, targets, "Jellyfin SSO assembly shadows another runtime file")
}
