package architecturev2renderer

import (
	"fmt"
	"strings"
)

// Historical, read-only identities from the f982ba11cf and 5f5969e7c7
// catalogs. New plans take all profiles from the current module.
func mosquittoRetainedV3Profiles() map[string]string {
	return map[string]string{
		"low":      "sha256:b2d8d8792a23f6448dd45b57bfe59067480077e728628f9c18bd53274716d50c",
		"standard": "sha256:fe394648558b26e33c991e2ec4cc67ac48d88be56fc0f45214b448682ed61091",
		"high":     "sha256:0770965e59dd0cc6f9eae2e8bb631a6cbd5b416acb4ef69d8c29f347aea83f2f",
	}
}

// Retain the exact merged2090 v3 recipe for applied-custody readers.
// The corrected renderer never emits its reservation-derived flow control.
func mosquittoRetainedV3Command(reservedBytes int64) ([]string, error) {
	command, err := pinnedStringListClone(mosquittoV2CommandJSON)
	if err != nil {
		return nil, err
	}
	configuration := fmt.Sprintf("max_queued_bytes %d\\nmax_inflight_bytes %d\\nper_listener_settings true", reservedBytes/4, reservedBytes/16)
	command[2] = strings.Replace(command[2], "per_listener_settings true", configuration, 1)
	return command, nil
}
