package architecturev2

import (
	"encoding/json"
	"fmt"

	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// EmbeddedBlueprintCatalog returns independent copies of the release's use-case
// metadata, plus the exact execution digest of the two catalog documents.
// Technical evidence stays bound to these bytes. The portable identity
// is computed by stackblueprint from the actual exported choices.
func EmbeddedBlueprintCatalog() (string, []usecasecatalog.UseCase, error) {
	digest, picker, err := EmbeddedBlueprintPicker()
	return digest, picker.UseCases, err
}

// BlueprintPicker is the release's profile list and its own application
// vocabulary. A different list or a different catalog changes the digest.
type BlueprintPicker struct {
	UseCases          []usecasecatalog.UseCase          `json:"useCases"`
	BlueprintProfiles []usecasecatalog.BlueprintProfile `json:"blueprintProfiles"`
}

func EmbeddedBlueprintPicker() (string, BlueprintPicker, error) {
	var picker BlueprintPicker
	if _, err := loadEmbeddedAuthority(); err != nil {
		return "", picker, err
	}
	manifest, err := readEmbeddedManifest()
	if err != nil {
		return "", picker, err
	}
	pickerPath := manifest.Documents["computeTierFits"]
	pickerHash := manifest.DocumentHashes[pickerPath]
	catalogHash := manifest.DocumentHashes[manifest.Documents["catalog"]]
	if pickerHash == "" || catalogHash == "" {
		return "", picker, fmt.Errorf("embedded blueprint catalog lacks a document digest")
	}
	data, err := embeddedBundleFS.ReadFile(embeddedProductBundleRoot + "/" + pickerPath)
	if err != nil {
		return "", picker, err
	}
	if err := json.Unmarshal(data, &picker); err != nil {
		return "", picker, err
	}
	return sha256ContentHash([]byte(catalogHash + "\n" + pickerHash + "\n")), picker, nil
}

// EmbeddedCatalogWorkload returns an independent copy of one released workload.
func EmbeddedCatalogWorkload(id string) (map[string]any, error) {
	authority, err := loadEmbeddedAuthority()
	if err != nil {
		return nil, err
	}
	workload, ok := authority.workloadsByID[id]
	if !ok {
		return nil, fmt.Errorf("embedded product authority has no workload %q", id)
	}
	return cloneJSONMap(workload), nil
}
