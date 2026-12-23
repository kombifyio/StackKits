package architecturev2renderer

import (
	"bytes"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

func renderKopiaSourceVolumeBinds(unit RenderUnit, compose []byte) []byte {
	source, err := kopiaSourceForComposeUnit(unit)
	if err != nil {
		return compose
	}
	return injectKopiaSourceVolumeBinds(compose, source)
}

func kopiaSourceForComposeUnit(unit RenderUnit) (localbackuppolicy.Source, error) {
	if emptyJSONObject(unit.ValuesJSON()) {
		source, err := localbackuppolicy.GovernedSourceForCoreModule(unit.ModuleID())
		if err != nil {
			return localbackuppolicy.GovernedSource(), nil
		}
		return source, nil
	}
	var values coreRuntimeValues
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return localbackuppolicy.Source{}, err
	}
	source := values.BackupSource.Source
	if err := localbackuppolicy.ValidateSourceProjection(source); err != nil {
		return localbackuppolicy.Source{}, err
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if hasSite && hasNode {
		source.ManagedVolumeNames = kopiaSourceVolumeNamesForNode(source, siteRef, nodeRef)
	}
	return source, nil
}

// kopiaSourceVolumeNamesForNode keeps the Core volumes and every application
// and Marketplace volume placed on this node, in their order. The source
// projection spans every node of the plan, as the local Kopia policy narrows
// it for its own node: a Modern Home must not mount the volume of an
// application its Cloud server runs. Only a name with no placement on this
// node is dropped, so a name placed here and elsewhere stays. A one-node kit
// keeps every name.
func kopiaSourceVolumeNamesForNode(source localbackuppolicy.Source, siteRef, nodeRef string) []string {
	here, elsewhere := map[string]struct{}{}, map[string]struct{}{}
	place := func(name, site, node string) {
		if site == siteRef && node == nodeRef {
			here[name] = struct{}{}
		} else {
			elsewhere[name] = struct{}{}
		}
	}
	for _, volume := range source.ApplicationVolumes {
		place(volume.VolumeName, volume.SiteRef, volume.NodeRef)
	}
	for _, service := range source.MarketplaceServices {
		place(service.VolumeName, service.SiteRef, service.NodeRef)
	}
	for name := range here {
		delete(elsewhere, name)
	}
	if len(elsewhere) == 0 {
		return source.ManagedVolumeNames
	}
	names := make([]string, 0, len(source.ManagedVolumeNames))
	for _, name := range source.ManagedVolumeNames {
		if _, skip := elsewhere[name]; !skip {
			names = append(names, name)
		}
	}
	return names
}

func kopiaSourceVolumeBind(source localbackuppolicy.Source, volumeName string) string {
	return source.HostPath + "/" + volumeName + "/_data:" + source.ContainerPath + "/" + volumeName + "/_data:ro"
}

func injectKopiaSourceVolumeBinds(compose []byte, source localbackuppolicy.Source) []byte {
	if len(source.ManagedVolumeNames) == 0 {
		return compose
	}
	lines := bytes.Split(compose, []byte("\n"))
	out := make([][]byte, 0, len(lines)+len(source.ManagedVolumeNames))
	replaced := false
	for _, line := range lines {
		text := string(line)
		if isKopiaHostPathBindLine(text, source) {
			if !replaced {
				indent := leadingSpaces(text)
				for _, name := range source.ManagedVolumeNames {
					out = append(out, []byte(indent+"- "+kopiaSourceVolumeBind(source, name)))
				}
				replaced = true
			}
			continue
		}
		if !replaced && strings.Contains(strings.TrimSpace(text), "kopia-repository:") {
			indent := leadingSpaces(text)
			for _, name := range source.ManagedVolumeNames {
				out = append(out, []byte(indent+"- "+kopiaSourceVolumeBind(source, name)))
			}
			replaced = true
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte("\n"))
}

func isKopiaHostPathBindLine(text string, source localbackuppolicy.Source) bool {
	trimmed := strings.TrimSpace(text)
	prefix := "- " + source.HostPath + "/"
	return strings.HasPrefix(trimmed, prefix) &&
		strings.Contains(trimmed, "/_data:"+source.ContainerPath+"/") &&
		strings.HasSuffix(trimmed, "/_data:ro")
}

func extraKopiaSourceVolumeNames(content []byte, core localbackuppolicy.Source) ([]string, bool) {
	coreNames := make(map[string]struct{}, len(core.ManagedVolumeNames))
	for _, name := range core.ManagedVolumeNames {
		coreNames[name] = struct{}{}
	}
	present := map[string]struct{}{}
	var extra []string
	for _, line := range bytes.Split(content, []byte("\n")) {
		text := string(line)
		if !isKopiaHostPathBindLine(text, core) {
			continue
		}
		name, ok := parseKopiaHostPathVolumeName(strings.TrimSpace(text), core)
		if !ok {
			return nil, false
		}
		if _, known := coreNames[name]; known {
			present[name] = struct{}{}
			continue
		}
		if !localbackuppolicy.ValidComposeVolumeName(name) {
			return nil, false
		}
		extra = append(extra, name)
	}
	for _, name := range core.ManagedVolumeNames {
		if _, ok := present[name]; !ok {
			return nil, false
		}
	}
	return extra, true
}

func parseKopiaHostPathVolumeName(trimmed string, source localbackuppolicy.Source) (string, bool) {
	prefix := "- " + source.HostPath + "/"
	suffix := "/_data:" + source.ContainerPath + "/"
	if !strings.HasPrefix(trimmed, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(trimmed, prefix)
	hostEnd := strings.Index(rest, "/_data:")
	if hostEnd <= 0 {
		return "", false
	}
	name := rest[:hostEnd]
	want := prefix + name + suffix + name + "/_data:ro"
	if trimmed != want {
		return "", false
	}
	return name, true
}

func alignKopiaSourceVolumeBinds(content, expected []byte, core localbackuppolicy.Source) []byte {
	extras, ok := extraKopiaSourceVolumeNames(content, core)
	if !ok {
		return nil
	}
	if len(extras) == 0 {
		return expected
	}
	extended := core
	extended.ManagedVolumeNames = append(append([]string{}, core.ManagedVolumeNames...), extras...)
	return injectKopiaSourceVolumeBinds(expected, extended)
}

func leadingSpaces(text string) string {
	return text[:len(text)-len(strings.TrimLeft(text, " \t"))]
}

func validateClosedLocalCoreInputs(unit RenderUnit, path, displayName, moduleID string, includeBackup, requireForwardAuthRoute bool) error {
	if len(unit.SecretInputRefs()) != 0 || !emptyJSONObject(unit.SecretRefsJSON()) {
		return fail(ErrInvalidPlan, path+".inputs", "%s consumes no secret material; Apply supplies local custody out of band", displayName)
	}
	if len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return fail(ErrInvalidPlan, path+".inputs", "%s consumes no caller plan material; backup source is compiler-owned", displayName)
	}
	wantRefs := []string{tinyAuthRouteACLInputRef}
	if includeBackup {
		wantRefs = []string{"backup-source", tinyAuthRouteACLInputRef}
	}
	if !exactStringList(unit.PublicInputRefs(), wantRefs) {
		return fail(ErrInvalidPlan, path+".inputs", "%s requires exact compiler-owned backup and route ACL inputs", displayName)
	}
	if err := validateTinyAuthRouteACLBinding(unit.InputBindingsJSON(), includeBackup, path+".inputBindings"); err != nil {
		return err
	}
	var values coreRuntimeValues
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return wrap(ErrInvalidPlan, path+".values", "decode compiler-owned backup source", err)
	}
	if includeBackup {
		source := values.BackupSource.Source
		if err := localbackuppolicy.ValidateSourceProjection(source); err != nil {
			return wrap(ErrInvalidPlan, path+".values.backup-source", "validate compiler-owned backup source", err)
		}
		if source.CoreModuleRef != "" && source.CoreModuleRef != moduleID {
			return fail(ErrInvalidPlan, path+".values.backup-source.coreModuleRef", "must bind the selected %s runtime", displayName)
		}
	}
	// The joined Cloud core has no TinyAuth. An empty route table is a Cloud
	// server with no application yet, and routes it refuses are judged by the
	// access gate, not by a TinyAuth ACL that requires one forward-auth route.
	if requireForwardAuthRoute {
		if _, err := tinyAuthRouteACLs(unit); err != nil {
			return err
		}
	}
	return nil
}
