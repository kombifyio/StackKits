package tofu

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// ManifestSatisfiesRoot verifies that an authenticated release provider
// manifest supplies every provider declared in config (main.tf) and matches
// every provider version and current-platform hash locked in lock
// (.terraform.lock.hcl, when non-empty).
func ManifestSatisfiesRoot(config, lock, manifestBytes []byte) error {
	manifest, err := decodeProviderManifestStructure(manifestBytes)
	if err != nil {
		return err
	}
	if _, err := providerLockForConfiguration(config, manifest); err != nil {
		return err
	}
	if len(lock) == 0 {
		return nil
	}
	file, diagnostics := hclsyntax.ParseConfig(lock, ".terraform.lock.hcl", hcl.InitialPos)
	if diagnostics.HasErrors() {
		return fmt.Errorf("%w: root lock file is invalid HCL", ErrProviderClosureInvalid)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return fmt.Errorf("%w: root lock file has no HCL body", ErrProviderClosureInvalid)
	}
	bySource := make(map[string]providerManifestEntry, len(manifest.Providers))
	for _, provider := range manifest.Providers {
		bySource[provider.Source] = provider
	}
	for _, block := range body.Blocks {
		if block.Type != "provider" || len(block.Labels) != 1 {
			continue
		}
		provider, known := bySource[block.Labels[0]]
		if !known {
			return fmt.Errorf("%w: locked provider %s is absent from manifest", ErrProviderClosureInvalid, block.Labels[0])
		}
		versionAttr, hasVersion := block.Body.Attributes["version"]
		if !hasVersion {
			return fmt.Errorf("%w: locked provider %s has no version", ErrProviderClosureInvalid, provider.Source)
		}
		versionVal, diags := versionAttr.Expr.Value(nil)
		if diags.HasErrors() || !versionVal.IsKnown() || versionVal.IsNull() || versionVal.Type() != cty.String || versionVal.AsString() != provider.Version {
			return fmt.Errorf("%w: locked provider %s version differs from manifest %s", ErrProviderClosureInvalid, provider.Source, provider.Version)
		}
		if hashesAttr, hasHashes := block.Body.Attributes["hashes"]; hasHashes {
			hashesVal, hDiags := hashesAttr.Expr.Value(nil)
			if hDiags.HasErrors() || !hashesVal.IsKnown() || hashesVal.IsNull() || !hashesVal.CanIterateElements() {
				return fmt.Errorf("%w: locked provider %s hashes are invalid", ErrProviderClosureInvalid, provider.Source)
			}
			var lockedHashes []string
			for it := hashesVal.ElementIterator(); it.Next(); {
				_, elem := it.Element()
				if elem.IsKnown() && !elem.IsNull() && elem.Type() == cty.String {
					lockedHashes = append(lockedHashes, elem.AsString())
				}
			}
			if len(lockedHashes) > 0 {
				platform, ok := providerPlatform(manifest, provider.Source, runtime.GOOS, runtime.GOARCH)
				if !ok || (!slices.Contains(lockedHashes, platform.H1) && !slices.Contains(lockedHashes, platform.ZH)) {
					return fmt.Errorf("%w: locked provider %s hashes do not match %s_%s package in manifest", ErrProviderClosureInvalid, provider.Source, runtime.GOOS, runtime.GOARCH)
				}
			}
		}
	}
	return nil
}

// providerLockForConfiguration uses HCL provider declarations, not text
// matches: comments and resource values cannot add a provider to a root lock.
func providerLockForConfiguration(config []byte, manifest providerManifest) ([]byte, error) {
	file, diagnostics := hclsyntax.ParseConfig(config, "main.tf", hcl.InitialPos)
	if diagnostics.HasErrors() {
		return nil, fmt.Errorf("%w: root configuration is invalid HCL", ErrProviderClosureInvalid)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("%w: root has no HCL body", ErrProviderClosureInvalid)
	}
	bySource := make(map[string]providerManifestEntry, len(manifest.Providers))
	for _, provider := range manifest.Providers {
		bySource[provider.Source] = provider
	}
	selected := make(map[string]bool)
	for _, block := range body.Blocks {
		if block.Type != "terraform" {
			continue
		}
		for _, nested := range block.Body.Blocks {
			if nested.Type != "required_providers" {
				continue
			}
			for name, attribute := range nested.Body.Attributes {
				value, diagnostics := attribute.Expr.Value(nil)
				if diagnostics.HasErrors() || !value.IsKnown() || value.IsNull() || !value.Type().IsObjectType() {
					return nil, fmt.Errorf("%w: provider %s has no static declaration", ErrProviderClosureInvalid, name)
				}
				fields := value.AsValueMap()
				sourceValue, sourceOK := fields["source"]
				versionValue, versionOK := fields["version"]
				if !sourceOK || !versionOK || sourceValue.Type() != cty.String || versionValue.Type() != cty.String ||
					!sourceValue.IsKnown() || sourceValue.IsNull() || !versionValue.IsKnown() || versionValue.IsNull() {
					return nil, fmt.Errorf("%w: provider %s requires a static source and exact version", ErrProviderClosureInvalid, name)
				}
				source := sourceValue.AsString()
				if strings.Count(source, "/") == 1 {
					source = ProviderRegistryHost + "/" + source
				}
				provider, known := bySource[source]
				if !known || (versionValue.AsString() != provider.Version && versionValue.AsString() != "= "+provider.Version) || selected[source] {
					return nil, fmt.Errorf("%w: provider %s is absent, unpinned or repeated", ErrProviderClosureInvalid, name)
				}
				selected[source] = true
			}
		}
	}
	if len(selected) == 0 {
		return []byte(emptyProviderLock), nil
	}
	filtered := providerManifest{SchemaVersion: manifest.SchemaVersion}
	for _, provider := range manifest.Providers {
		if selected[provider.Source] {
			filtered.Providers = append(filtered.Providers, provider)
		}
	}
	return renderProviderLock(filtered), nil
}
