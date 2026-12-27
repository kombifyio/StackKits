package architecturev2

import (
	"encoding/json"
	"fmt"

	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// EmbeddedBlueprintCatalog returns independent copies of the release's use-case
// metadata, plus the digest of the two source catalog
// documents. It reads the same verified authority as native authoring.
func EmbeddedBlueprintCatalog() (string, []usecasecatalog.UseCase, error) {
	if _, err := loadEmbeddedAuthority(); err != nil {
		return "", nil, err
	}
	manifest, err := readEmbeddedManifest()
	if err != nil {
		return "", nil, err
	}
	pickerPath := manifest.Documents["computeTierFits"]
	pickerHash := manifest.DocumentHashes[pickerPath]
	catalogHash := manifest.DocumentHashes[manifest.Documents["catalog"]]
	if pickerHash == "" || catalogHash == "" {
		return "", nil, fmt.Errorf("embedded blueprint catalog lacks a document digest")
	}
	data, err := embeddedBundleFS.ReadFile(embeddedProductBundleRoot + "/" + pickerPath)
	if err != nil {
		return "", nil, err
	}
	var picker struct {
		UseCases []usecasecatalog.UseCase `json:"useCases"`
	}
	if err := json.Unmarshal(data, &picker); err != nil {
		return "", nil, err
	}
	return sha256ContentHash([]byte(catalogHash + "\n" + pickerHash + "\n")), picker.UseCases, nil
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
