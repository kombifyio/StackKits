package architecturev2renderer

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

// These aliases expose the generated CUE image authority to lifecycle adapters
// for workloads that have not yet migrated off workload_images_gen.go.
const (
	PrivateAIImageRef    = privateAIImageRef
	PrivateAIImageDigest = privateAIImageDigest
	PrivateAIRelease     = privateAIRelease
	OllamaImageRef       = ollamaImageRef
	OllamaImageDigest    = ollamaImageDigest
	OllamaRelease        = ollamaRelease

	HomeAssistantImageRef    = homeAssistantImageRef
	HomeAssistantImageDigest = homeAssistantImageDigest
	HomeAssistantRelease     = homeAssistantRelease
)

// Migrated #AppModuleV3 workloads expose their pinned image and release
// directly from their single-source embedded declaration.
var (
	CloudreveRelease       = appModuleEntryPin(cloudreveWorkloadModuleID).release
	JellyfinImageRef       = appModuleEntryPin(jellyfinWorkloadModuleID).imageRef
	JellyfinImageDigest    = appModuleEntryPin(jellyfinWorkloadModuleID).imageDigest
	JellyfinRelease        = appModuleEntryPin(jellyfinWorkloadModuleID).release
	EmbyImageRef           = appModuleEntryPin(embyWorkloadModuleID).imageRef
	EmbyImageDigest        = appModuleEntryPin(embyWorkloadModuleID).imageDigest
	EmbyRelease            = appModuleEntryPin(embyWorkloadModuleID).release
	VaultwardenImageRef    = appModuleEntryPin(vaultwardenWorkloadModuleID).imageRef
	VaultwardenImageDigest = appModuleEntryPin(vaultwardenWorkloadModuleID).imageDigest
	VaultwardenRelease     = appModuleEntryPin(vaultwardenWorkloadModuleID).release
	GiteaImageRef          = appModuleEntryPin(giteaWorkloadModuleID).imageRef
	GiteaImageDigest       = appModuleEntryPin(giteaWorkloadModuleID).imageDigest
	GiteaRelease           = appModuleEntryPin(giteaWorkloadModuleID).release
)

type appModulePin struct {
	release, imageRef, imageDigest string
}

func appModuleEntryPin(moduleRef string) appModulePin {
	module, ok, err := engine.EmbeddedAppModuleV3(moduleRef)
	if err != nil || !ok {
		panic("architecturev2renderer: missing embedded AppModuleV3 " + moduleRef)
	}
	idx := slices.IndexFunc(module.Components, func(c engine.AppModuleV3Component) bool { return c.ID == module.EntryComponent })
	if idx < 0 {
		panic("architecturev2renderer: missing entry component for " + moduleRef)
	}
	entry := module.Components[idx]
	return appModulePin{release: module.Release, imageRef: entry.Image.Ref, imageDigest: entry.Image.Digest}
}
