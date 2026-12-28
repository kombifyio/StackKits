package ntfy_live

import (
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// Keep the product version independent of the registry's optional v prefix.
_ntfyImageTag: foundation.ArchitectureV2ModuleImages[AppModuleV3.moduleRef][AppModuleV3.entryComponent].release & =~"^v?[0-9]"
_ntfyRelease:  strings.TrimPrefix(_ntfyImageTag, "v")
