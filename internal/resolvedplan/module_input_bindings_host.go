package resolvedplan

import (
	"net/netip"
	pathpkg "path"
)

func projectPublicCloudHostSecurityNetwork(value any, kit map[string]any, path string, alreadyPublic bool) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	if !alreadyPublic {
		input, err = objectField(input, path, "configuration")
		if err != nil {
			return nil, err
		}
	}
	if alreadyPublic && len(input) != 6 {
		return nil, fail(ErrContractConflict, path, "Cloud host-security policy must contain exactly six public fields")
	}
	modeField, subnetField, tlsField := "mode", "transport", "tls"
	if alreadyPublic {
		modeField, subnetField, tlsField = "networkMode", "transportSubnet", "tlsMinVersion"
	}
	mode, err := stringField(input, path, modeField)
	if err != nil {
		return nil, err
	}
	if mode != "public-capable" && mode != "hybrid" {
		return nil, fail(ErrContractConflict, path+"."+modeField, "Cloud host security permits only public-capable or hybrid network mode")
	}
	if kit != nil {
		slug, err := stringField(kit, "resolvedPlan.kit", "slug")
		if err != nil {
			return nil, err
		}
		expected := "public-capable"
		if slug == "modern-homelab" {
			expected = "hybrid"
		} else if slug != "cloud-kit" {
			return nil, fail(ErrContractConflict, "resolvedPlan.kit.slug", "Cloud host-security input is unavailable to kit %q", slug)
		}
		if mode != expected {
			return nil, fail(ErrContractConflict, path+"."+modeField, "kit %s requires network mode %s", slug, expected)
		}
	}
	var subnet, minVersion string
	var ipv6 bool
	if alreadyPublic {
		subnet, err = stringField(input, path, subnetField)
		if err != nil {
			return nil, err
		}
		ipv6Value, exists := input["ipv6"]
		if !exists {
			return nil, fail(ErrContractConflict, path+".ipv6", "expected boolean")
		}
		ipv6, exists = ipv6Value.(bool)
		if !exists {
			return nil, fail(ErrContractConflict, path+".ipv6", "expected boolean")
		}
		minVersion, err = stringField(input, path, tlsField)
		if err != nil {
			return nil, err
		}
	} else {
		transport, err := objectField(input, path, subnetField)
		if err != nil {
			return nil, err
		}
		subnet, err = stringField(transport, path+".transport", "subnet")
		if err != nil {
			return nil, err
		}
		ipv6Value, exists := transport["ipv6"]
		if !exists {
			return nil, fail(ErrContractConflict, path+".transport.ipv6", "expected boolean")
		}
		ipv6, exists = ipv6Value.(bool)
		if !exists {
			return nil, fail(ErrContractConflict, path+".transport.ipv6", "expected boolean")
		}
		tls, err := objectField(input, path, tlsField)
		if err != nil {
			return nil, err
		}
		minVersion, err = stringField(tls, path+".tls", "minVersion")
		if err != nil {
			return nil, err
		}
	}
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || prefix.String() != subnet {
		return nil, fail(ErrContractConflict, path+"."+subnetField, "requires a canonical transport CIDR")
	}
	if minVersion != "TLS1.2" && minVersion != "TLS1.3" {
		return nil, fail(ErrContractConflict, path+"."+tlsField, "requires TLS1.2 or TLS1.3")
	}
	firewall := map[string]any{
		"baseRuleset":                "stackkits-cloud-host-security",
		"publicEdgeDelegationChain":  "stackkits-cloud-public-edge",
		"defaultIngress":             "deny",
		"declaredServiceIngressOnly": true,
	}
	hardening := map[string]any{
		"profile":                  "internet-host-baseline-v1",
		"sshKeyOnly":               true,
		"sshRootLogin":             "disabled",
		"bruteForceProtection":     "enabled",
		"automaticSecurityUpdates": "enabled",
	}
	if alreadyPublic {
		if exact, err := canonicalEqual(input["firewall"], firewall); err != nil {
			return nil, err
		} else if !exact {
			return nil, fail(ErrContractConflict, path+".firewall", "must match the closed Cloud host-security firewall policy")
		}
		if exact, err := canonicalEqual(input["hardening"], hardening); err != nil {
			return nil, err
		} else if !exact {
			return nil, fail(ErrContractConflict, path+".hardening", "must match the closed Cloud host-security hardening policy")
		}
	}
	return map[string]any{
		"networkMode": mode, "transportSubnet": subnet, "ipv6": ipv6, "tlsMinVersion": minVersion,
		"firewall": firewall, "hardening": hardening,
	}, nil
}

func projectPublicLocalBackupRoot(value any, path string, alreadyPublic bool) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	if alreadyPublic && len(input) != 2 {
		return nil, fail(ErrContractConflict, path, "local backup root must contain exactly path and volumeDriver")
	}
	pathField := "backupRoot"
	if alreadyPublic {
		pathField = "path"
	}
	backupRoot, err := stringField(input, path, pathField)
	if err != nil || !pathpkg.IsAbs(backupRoot) || pathpkg.Clean(backupRoot) != backupRoot {
		return nil, fail(ErrContractConflict, path+"."+pathField, "requires a clean absolute backup root")
	}
	driver, err := stringField(input, path, "volumeDriver")
	if err != nil || driver != "local" {
		return nil, fail(ErrContractConflict, path+".volumeDriver", "Home backup target requires local storage")
	}
	return map[string]any{"path": backupRoot, "volumeDriver": driver}, nil
}

func projectPublicHostBootstrapRuntime(value any, path string, alreadyPublic bool) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	if alreadyPublic {
		return exactHostBootstrapRuntime(input, path)
	}
	install, err := objectField(input, path, "install")
	if err != nil {
		return nil, err
	}
	system, err := objectField(input, path, "system")
	if err != nil {
		return nil, err
	}
	container, err := objectField(system, path+".system", "container")
	if err != nil {
		return nil, err
	}
	mode, err := stringField(install, path+".install", "mode")
	if err != nil {
		return nil, err
	}
	runtime, err := stringField(install, path+".install", "runtime")
	if err != nil {
		return nil, err
	}
	engine, err := stringField(container, path+".system.container", "engine")
	if err != nil {
		return nil, err
	}
	rootless, err := boolFieldDefault(container, path+".system.container", "rootless", false)
	if err != nil {
		return nil, err
	}
	dataRoot, err := stringField(container, path+".system.container", "dataRoot")
	if err != nil {
		return nil, err
	}
	return exactHostBootstrapRuntime(map[string]any{
		"installMode": mode, "runtime": runtime, "engine": engine, "rootless": rootless, "dataRoot": dataRoot,
	}, path)
}

func exactHostBootstrapRuntime(input map[string]any, path string) (map[string]any, error) {
	if len(input) != 5 {
		return nil, fail(ErrContractConflict, path, "host bootstrap runtime must contain exactly five public fields")
	}
	result := map[string]any{}
	for field, expected := range map[string]string{"installMode": "bootstrapped", "runtime": "docker", "engine": "docker"} {
		value, err := stringField(input, path, field)
		if err != nil {
			return nil, err
		}
		if value != expected {
			return nil, fail(ErrContractConflict, path+"."+field, "Core host bootstrap requires %q", expected)
		}
		result[field] = value
	}
	if _, present := input["rootless"]; !present {
		return nil, fail(ErrContractConflict, path+".rootless", "host bootstrap runtime requires an explicit rootless boolean")
	}
	rootless, err := boolFieldDefault(input, path, "rootless", false)
	if err != nil {
		return nil, err
	}
	if rootless {
		return nil, fail(ErrContractConflict, path+".rootless", "Core host bootstrap requires a rootful Docker daemon")
	}
	result["rootless"] = false
	dataRoot, err := stringField(input, path, "dataRoot")
	if err != nil || dataRoot != "/var/lib/docker" {
		return nil, fail(ErrContractConflict, path+".dataRoot", "Core host bootstrap v1 requires /var/lib/docker for the governed Core and backup mounts")
	}
	result["dataRoot"] = dataRoot
	return result, nil
}

func projectPublicHostStorageRoots(value any, path string, alreadyPublic bool) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	allowed := map[string]struct{}{"dataRoot": {}, "backupRoot": {}, "stacksRoot": {}, "mediaRoot": {}, "volumeDriver": {}}
	if alreadyPublic {
		for field := range input {
			if _, ok := allowed[field]; !ok {
				return nil, fail(ErrContractConflict, path+"."+field, "field is outside the public host storage projection")
			}
		}
	}
	result := map[string]any{}
	for _, field := range []string{"dataRoot", "backupRoot", "stacksRoot"} {
		item, err := stringField(input, path, field)
		if err != nil || !pathpkg.IsAbs(item) || pathpkg.Clean(item) != item {
			return nil, fail(ErrContractConflict, path+"."+field, "requires an absolute host storage root")
		}
		result[field] = item
	}
	if item, exists := input["mediaRoot"]; exists {
		mediaRoot, ok := item.(string)
		if !ok || !pathpkg.IsAbs(mediaRoot) || pathpkg.Clean(mediaRoot) != mediaRoot {
			return nil, fail(ErrContractConflict, path+".mediaRoot", "requires an absolute host storage root")
		}
		result["mediaRoot"] = mediaRoot
	}
	driver, err := stringField(input, path, "volumeDriver")
	if err != nil || driver != "local" {
		return nil, fail(ErrContractConflict, path+".volumeDriver", "Core host bootstrap requires local storage")
	}
	result["volumeDriver"] = driver
	return result, nil
}
