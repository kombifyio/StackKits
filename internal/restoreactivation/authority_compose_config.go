package restoreactivation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

func deriveStandaloneComposeRuntimeCustody(
	workspaceRoot string,
	plan recoveryPlanData,
	manifest generationartifact.ArtifactManifest,
	operationID string,
) ([]StandaloneComposeRuntimeCustody, error) {
	if !activationOperationPattern.MatchString(operationID) {
		return nil, errors.New("restoreactivation: operation ID must match [A-Za-z0-9][A-Za-z0-9._-]{0,127}")
	}
	if manifest.Binding != plan.Binding() {
		return nil, errors.New("restoreactivation: generation manifest does not bind the verified plan")
	}
	var planDocument map[string]any
	if err := json.Unmarshal(plan.Canonical(), &planDocument); err != nil {
		return nil, fmt.Errorf("restoreactivation: decode verified plan for runtime custody: %w", err)
	}
	bindings, err := deriveStandaloneComposeApplicationBindings(workspaceRoot, planDocument, operationID)
	if err != nil {
		return nil, err
	}
	custody := make([]StandaloneComposeRuntimeCustody, 0, len(bindings))
	for _, binding := range bindings {
		bundle, configFiles, configErr := bindStandaloneComposeConfigCustody(
			workspaceRoot, planDocument, plan.OutputRoot(), manifest, binding,
		)
		if configErr != nil {
			return nil, fmt.Errorf("restoreactivation: bind standalone Application %q configuration custody: %w", binding.WorkloadRef, configErr)
		}
		bound := binding.Custody
		bound.Bundle = bundle
		bound.ConfigFiles = configFiles
		custody = append(custody, bound)
	}
	return custody, nil
}

func bindStandaloneComposeConfigCustody(
	workspaceRoot string,
	plan map[string]any,
	outputRoot string,
	manifest generationartifact.ArtifactManifest,
	binding standaloneComposeApplicationBinding,
) (StandaloneComposeRuntimeFile, []StandaloneComposeRuntimeFile, error) {
	artifact, err := standaloneComposeBundleArtifact(plan, outputRoot, manifest, binding)
	if err != nil {
		return StandaloneComposeRuntimeFile{}, nil, err
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return StandaloneComposeRuntimeFile{}, nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return StandaloneComposeRuntimeFile{}, nil, err
	}
	defer func() { _ = transaction.Close() }()
	bundleBytes, err := readStandaloneComposeCustodyFile(transaction, artifact.Path, false)
	if err != nil {
		return StandaloneComposeRuntimeFile{}, nil, fmt.Errorf("read generated application bundle %q: %w", artifact.ID, err)
	}
	bundleDigest := sha256.Sum256(bundleBytes)
	if artifact.SHA256 != "sha256:"+hex.EncodeToString(bundleDigest[:]) {
		return StandaloneComposeRuntimeFile{}, nil, fmt.Errorf("generated application bundle %q differs from the generation manifest", artifact.ID)
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(bundleBytes)
	if err != nil {
		return StandaloneComposeRuntimeFile{}, nil, fmt.Errorf("decode generated application bundle %q: %w", artifact.ID, err)
	}
	if bundle.WorkloadRef != binding.WorkloadRef || bundle.ModuleRef != binding.ModuleRef ||
		bundle.SiteRef != binding.SiteRef || bundle.NodeRef != binding.NodeRef {
		return StandaloneComposeRuntimeFile{}, nil, errors.New("generated application bundle does not bind the selected standalone runtime")
	}
	bundleFile := StandaloneComposeRuntimeFile{
		Path: artifact.Path, Mode: artifact.Mode, Data: append([]byte(nil), bundleBytes...),
	}
	files := make([]StandaloneComposeRuntimeFile, 0, len(bundle.ConfigFiles))
	for _, config := range bundle.ConfigFiles {
		relativePath := path.Join(
			".stackkit", "runtime", "applications", binding.Runtime.Project,
			architecturev2renderer.StandaloneComposeConfigRelPath(config.Path),
		)
		data, readErr := readStandaloneComposeCustodyFile(transaction, relativePath, false)
		if readErr != nil {
			return StandaloneComposeRuntimeFile{}, nil, fmt.Errorf("read generated application configuration %q: %w", config.Path, readErr)
		}
		if !bytes.Equal(data, []byte(config.Body)) {
			return StandaloneComposeRuntimeFile{}, nil, fmt.Errorf("application configuration %q differs from the generated workload bundle", config.Path)
		}
		files = append(files, StandaloneComposeRuntimeFile{
			Path: relativePath, Mode: "0600", Data: append([]byte(nil), data...),
		})
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	return bundleFile, files, nil
}

func standaloneComposeBundleArtifact(
	plan map[string]any,
	outputRoot string,
	manifest generationartifact.ArtifactManifest,
	binding standaloneComposeApplicationBinding,
) (generationartifact.RenderedArtifact, error) {
	if outputRoot == "" {
		return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: generation output root is absent")
	}
	if binding.ModuleRef == "" || binding.BundleWorkloadRef == "" || binding.SiteRef == "" || binding.NodeRef == "" {
		return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: standalone Application bundle identity is incomplete")
	}
	modules, err := array(plan, "modules")
	if err != nil {
		return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: plan modules are absent")
	}
	var module map[string]any
	for _, raw := range modules {
		candidate, ok := raw.(map[string]any)
		if ok && text(candidate, "id") == binding.ModuleRef {
			if module != nil {
				return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application module %q is ambiguous", binding.ModuleRef)
			}
			module = candidate
		}
	}
	if module == nil {
		return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application module %q is absent", binding.ModuleRef)
	}
	units, err := array(module, "renderUnits")
	if err != nil {
		return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application module %q render units are absent", binding.ModuleRef)
	}
	wantOutputRef := "workloads/" + binding.BundleWorkloadRef + "/bundle.json"
	var selected *generationartifact.RenderedArtifact
	for _, rawUnit := range units {
		unit, ok := rawUnit.(map[string]any)
		if !ok {
			return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: standalone Application render unit is not an object")
		}
		instances, instanceErr := array(unit, "instances")
		if instanceErr != nil {
			return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application render instances are absent: %w", instanceErr)
		}
		for _, rawInstance := range instances {
			instance, ok := rawInstance.(map[string]any)
			if !ok || text(instance, "siteRef") != binding.SiteRef || text(instance, "nodeRef") != binding.NodeRef {
				continue
			}
			outputs, outputErr := array(instance, "outputs")
			if outputErr != nil {
				return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: standalone Application render outputs are absent")
			}
			for _, rawOutput := range outputs {
				output, ok := rawOutput.(map[string]any)
				if !ok || text(output, "ref") != wantOutputRef {
					continue
				}
				artifactID, artifactPath := text(output, "artifactRef"), text(output, "path")
				if artifactID == "" || artifactPath == "" {
					return generationartifact.RenderedArtifact{}, errors.New("restoreactivation: standalone Application bundle output identity is incomplete")
				}
				var found generationartifact.RenderedArtifact
				for _, candidate := range manifest.Artifacts {
					if candidate.ID == artifactID {
						found = candidate
						break
					}
				}
				expectedArtifactPath := path.Join(outputRoot, artifactPath)
				if found.ID == "" || found.Path != expectedArtifactPath {
					return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application bundle %q is not bound by the generation manifest", artifactID)
				}
				if selected != nil {
					return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application bundle output %q is ambiguous", wantOutputRef)
				}
				copy := found
				selected = &copy
			}
		}
	}
	if selected == nil {
		return generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: standalone Application bundle output %q is absent", wantOutputRef)
	}
	return *selected, nil
}
