package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

//nolint:gocyclo // Projection is an atomic fail-closed pipeline whose source, namespace, catalog, and definition checks must remain visibly ordered.
func generateBundleProjection(repoRoot, staging string, source sourceManifest, profiles []sourceProfile) (returnErr error) {
	stagingRoot, err := os.OpenRoot(staging)
	if err != nil {
		return fmt.Errorf("open guarded bundle staging root: %w", err)
	}
	defer func() {
		if err := stagingRoot.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close guarded bundle staging root: %w", err)
		}
	}()

	result := manifest{
		SchemaVersion:  bundleSchemaVersion,
		Module:         "github.com/kombifyio/stackkits",
		SourceHashes:   make(map[string]string),
		Documents:      map[string]string{"catalog": "catalog.json"},
		DocumentHashes: make(map[string]string),
		Profiles:       make(map[string]string, len(profiles)),
	}
	result.ProfileScope, err = productProfileScope(source.Profiles, profiles)
	if err != nil {
		return err
	}
	sourceFiles := selectedSourceFiles(source, profiles)
	for _, relativePath := range sourceFiles {
		if err := validateProductBundlePath(relativePath); err != nil {
			return err
		}
		data, err := readCanonicalSource(filepath.Join(repoRoot, filepath.FromSlash(relativePath)))
		if err != nil {
			return err
		}
		if err := rejectProductFixtureNamespace(relativePath, data); err != nil {
			return err
		}
		result.SourceHashes[relativePath] = contentHash(data)
	}

	requests := []cueJSONRequest{{Directory: "foundation", Expression: "ArchitectureV2Catalog"}}
	for _, profile := range profiles {
		requests = append(requests, cueJSONRequest{Directory: profile.Package, Expression: "Definition"})
	}
	requests = append(requests, cueJSONRequest{Directory: "foundation", Expression: "NeutralImageProfiles"})
	documents, err := loadCUEJSONDocuments(repoRoot, requests)
	if err != nil {
		return err
	}
	catalog := documents[0]
	if err := rejectProductFixtureValue("catalog.json", catalog); err != nil {
		return err
	}
	catalogPath := "catalog.json"
	if err := writeCanonicalJSON(stagingRoot, catalogPath, catalog); err != nil {
		return err
	}
	catalogBytes, err := canonicalJSONBytes(catalog)
	if err != nil {
		return fmt.Errorf("encode generated catalog for manifest: %w", err)
	}
	result.DocumentHashes[catalogPath] = contentHash(catalogBytes)
	if _, err := decodeResolvedPlanCatalog(catalog); err != nil {
		return err
	}
	provenanceFindings, err := profileProvenanceFindings(catalog)
	if err != nil {
		return err
	}
	if err := applyProvenanceGate(provenanceFindings, measuredProvenanceEnforced, os.Stderr); err != nil {
		return err
	}
	for index, profile := range profiles {
		document := documents[index+1]
		relativePath := filepath.ToSlash(filepath.Join("definitions", profile.Slug+".json"))
		if err := validateProductBundlePath(relativePath); err != nil {
			return err
		}
		if err := rejectProductFixtureValue(relativePath, document); err != nil {
			return err
		}
		if err := writeCanonicalJSON(stagingRoot, relativePath, document); err != nil {
			return err
		}
		definitionBytes, err := canonicalJSONBytes(document)
		if err != nil {
			return fmt.Errorf("encode generated %s for manifest: %w", relativePath, err)
		}
		result.DocumentHashes[relativePath] = contentHash(definitionBytes)
		result.Profiles[profile.Slug] = relativePath
		if _, err := resolvedplan.DecodeDocument[resolvedplan.KitDefinition](document); err != nil {
			return err
		}
	}
	neutralPath := "neutral-image-profiles.json"
	neutral := documents[len(documents)-1]
	if err := writeCanonicalJSON(stagingRoot, neutralPath, neutral); err != nil {
		return err
	}
	neutralBytes, err := canonicalJSONBytes(neutral)
	if err != nil {
		return err
	}
	result.Documents["neutralImageProfiles"] = neutralPath
	result.DocumentHashes[neutralPath] = contentHash(neutralBytes)
	webMCPDocuments, err := generateWebMCPProjectionDocuments(repoRoot)
	if err != nil {
		return err
	}
	for _, document := range webMCPDocuments {
		if err := validateProductBundlePath(document.Path); err != nil {
			return err
		}
		if err := writeGenerated(stagingRoot, document.Path, document.Data); err != nil {
			return err
		}
		result.Documents[webMCPDocumentKey(document.Path)] = document.Path
		result.DocumentHashes[document.Path] = contentHash(document.Data)
	}
	if err := writeGeneratedJSON(stagingRoot, "manifest.json", result); err != nil {
		return err
	}
	return nil
}

func webMCPDocumentKey(path string) string {
	switch path {
	case computeTierFitsDocumentPath:
		return "computeTierFits"
	case operationsDocumentPath:
		return "operations"
	default:
		return path
	}
}

func generateContractFixtureBundle(repoRoot, staging string, source sourceManifest) (returnErr error) {
	stagingRoot, err := os.OpenRoot(staging)
	if err != nil {
		return fmt.Errorf("open guarded contract fixture bundle staging root: %w", err)
	}
	defer func() {
		if err := stagingRoot.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close guarded contract fixture bundle staging root: %w", err)
		}
	}()

	result := manifest{
		SchemaVersion: bundleSchemaVersion,
		Module:        "github.com/kombifyio/stackkits",
		SourceHashes:  make(map[string]string),
		Documents:     map[string]string{"contractFixtureCatalog": "contract-fixture-catalog.json"},
		Profiles:      map[string]string{"basement-kit": "definitions/basement-kit.json"},
	}
	sourceFiles, err := contractFixtureSourceFiles(source)
	if err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(sourceFiles))
	for _, relativePath := range sourceFiles {
		relativePath = filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath)))
		if _, duplicate := seen[relativePath]; duplicate {
			continue
		}
		seen[relativePath] = struct{}{}
		data, err := readCanonicalSource(filepath.Join(repoRoot, filepath.FromSlash(relativePath)))
		if err != nil {
			return err
		}
		result.SourceHashes[relativePath] = contentHash(data)
	}

	documents, err := loadCUEJSONDocuments(repoRoot, []cueJSONRequest{
		{Directory: "architecture/v2/contractfixture", Expression: "ArchitectureV2ContractFixtureCatalog"},
		{Directory: "architecture/v2/contractfixture", Expression: "ContractFixtureDefinition"},
	})
	if err != nil {
		return err
	}
	catalog := documents[0]
	if err := writeCanonicalJSON(stagingRoot, "contract-fixture-catalog.json", catalog); err != nil {
		return err
	}
	definition := documents[1]
	if err := writeCanonicalJSON(stagingRoot, "definitions/basement-kit.json", definition); err != nil {
		return err
	}
	return writeGeneratedJSON(stagingRoot, "manifest.json", result)
}

func contractFixtureSourceFiles(source sourceManifest) ([]string, error) {
	declaredBase := make(map[string]struct{}, len(source.BaseSources))
	for _, relativePath := range source.BaseSources {
		declaredBase[cleanRelativePath(relativePath)] = struct{}{}
	}
	for _, required := range contractFixtureSourceAllowlist[:5] {
		if _, exists := declaredBase[required]; !exists {
			return nil, fmt.Errorf("authority source manifest omits contract-fixture base dependency %s", required)
		}
	}
	return append([]string(nil), contractFixtureSourceAllowlist...), nil
}

func validateProductBundlePath(relativePath string) error {
	clean := strings.ToLower(cleanRelativePath(relativePath))
	if strings.HasPrefix(clean, "architecture/v2/contractfixture/") ||
		strings.HasSuffix(clean, "/contract-fixture-catalog.json") ||
		clean == "contract-fixture-catalog.json" {
		return fmt.Errorf("product authority cannot include contract-fixture path %s", relativePath)
	}
	return nil
}

func rejectProductFixtureValue(relativePath string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode %s for product namespace validation: %w", relativePath, err)
	}
	return rejectProductFixtureNamespace(relativePath, data)
}

func rejectProductFixtureNamespace(relativePath string, data []byte) error {
	for _, forbidden := range []string{
		"stackkits-contract-fixture/",
		"stackkit-contract-fixture",
		"ArchitectureV2ContractFixtureCatalog",
		"ContractFixtureDefinition",
	} {
		if bytes.Contains(data, []byte(forbidden)) {
			return fmt.Errorf("product authority source %s contains forbidden contract-fixture namespace %q", relativePath, forbidden)
		}
	}
	return nil
}
