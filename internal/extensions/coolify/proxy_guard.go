package coolify

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Exact pinned Coolify 4.7.5+ runtime and sidecar image coordinates matching
// foundation/architecture_v2_marketplace.cue and core_stackkit_server.go.
const (
	CoolifyPinnedVersion          = "4.7.5"
	CoolifyPinnedImageRef         = "coollabsio/coolify:4.7.5"
	CoolifyPinnedImageDigest      = "sha256:ac2259a438f0221e73eca2838c0c929ff2fd304f8345daabc85c910b6c83d6ee"
	CoolifyPostgresImageRef       = "postgres:15-alpine"
	CoolifyPostgresImageDigest    = "sha256:f7d23353e1b15400d22ebe31189f4d314b87a4c129cc400c8c2d8d4ca127bf81"
	CoolifyRedisImageRef          = "redis:7-alpine"
	CoolifyRedisImageDigest       = "sha256:858f009f9709ce576febc734aa78b8f6d624b82571f9ddb6bda4377c833b3499"
	CookieScrubberBaseImageRef    = "docker.io/library/alpine:3.24"
	CookieScrubberBaseImageDigest = "sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6"
	CoolifyProxyImageRef          = "traefik:v3.6.13"

	NetworkBasementCore           = "basement-core"
	NetworkCoolifyEdge            = "coolify-edge"
	CookieScrubberServiceName     = "coolify-cookie-scrubber"
	CookieScrubberDefaultListen   = ":8085"
	CookieScrubberDefaultUpstream = "http://coolify-proxy:80"
)

var forbiddenACMESubstrings = []string{
	"certificatesresolvers",
	"certresolver",
	"letsencrypt",
	".acme.",
	"_acme_",
	"--acme",
	"acme.email",
	"acme.storage",
	"acme.httpchallenge",
	"acme.tlschallenge",
	"acme.dnschallenge",
	"acme.caserver",
	"configfile",
	"providers.file",
	"providers_file",
}

// ProxyValidationOptions allows an operator/caller to explicitly mark
// independently verified external env_file paths or config/volume mount source
// names/paths.
// Zero-value ProxyValidationOptions fails closed on every non-empty env_file,
// secrets/configs declaration, and Traefik/ACME volume mount.
type ProxyValidationOptions struct {
	VerifiedEnvFiles     map[string]bool
	VerifiedConfigMounts map[string]bool
}

// ValidateProxyCompose parses Coolify's rendered proxy Docker Compose YAML and
// fails closed if ANY service:
//   - binds host port 80 or 443 (short syntax, port ranges, or long syntax),
//   - uses network_mode: host,
//   - enables ACME / certificatesresolvers / Let's Encrypt or external Traefik
//     configfile/file-provider flags, environment variables, or labels, or
//   - references unverified external config/secret sources (env_file, secrets,
//     configs, extends, top-level include, or mounted traefik.yml/traefik.toml/
//     acme/letsencrypt files) unless explicitly empty or verified.
//
// Diagnostic errors NEVER include raw environment variable values or full
// rejected tokens — only service name, field name, and setting/key name.
//
// Kit-Traefik + Access Gate is the sole owner of host ports 80/443 and TLS
// certificates (ADR-0054 §3).
func ValidateProxyCompose(yamlBytes []byte) error {
	return ValidateProxyComposeWithOptions(yamlBytes, ProxyValidationOptions{})
}

// ValidateProxyComposeWithOptions validates a Compose YAML document with
// optional explicitly verified external env_file/config mount allowlists.
func ValidateProxyComposeWithOptions(yamlBytes []byte, opts ProxyValidationOptions) error {
	if len(strings.TrimSpace(string(yamlBytes))) == 0 {
		return errors.New("coolify proxy guard: compose document is empty")
	}
	var doc struct {
		Include  any `yaml:"include"`
		Services map[string]struct {
			NetworkMode string `yaml:"network_mode"`
			Ports       []any  `yaml:"ports"`
			Command     any    `yaml:"command"`
			Entrypoint  any    `yaml:"entrypoint"`
			Environment any    `yaml:"environment"`
			Labels      any    `yaml:"labels"`
			EnvFile     any    `yaml:"env_file"`
			Volumes     []any  `yaml:"volumes"`
			Configs     []any  `yaml:"configs"`
			Secrets     []any  `yaml:"secrets"`
			Extends     any    `yaml:"extends"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(yamlBytes, &doc); err != nil {
		return fmt.Errorf("coolify proxy guard: failed to parse proxy compose YAML: %w", err)
	}
	if hasNonEmptyValue(doc.Include) {
		return errors.New("coolify proxy guard: top-level field \"include\" declares unverified external compose source")
	}
	if len(doc.Services) == 0 {
		return errors.New("coolify proxy guard: compose document defines no services")
	}

	serviceNames := make([]string, 0, len(doc.Services))
	for svcName := range doc.Services {
		serviceNames = append(serviceNames, svcName)
	}
	sort.Strings(serviceNames)

	for _, svcName := range serviceNames {
		svc := doc.Services[svcName]
		if hasNonEmptyValue(svc.Extends) {
			return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external compose inheritance", svcName, "extends")
		}
		mode := strings.ToLower(strings.TrimSpace(svc.NetworkMode))
		if mode == "host" || strings.HasPrefix(mode, "host:") {
			return fmt.Errorf("coolify proxy guard: service %q field %q uses forbidden host network mode", svcName, "network_mode")
		}
		for _, portEntry := range svc.Ports {
			if err := validatePortEntry(svcName, portEntry); err != nil {
				return err
			}
		}
		if err := validateEnvFileField(svcName, svc.EnvFile, opts.VerifiedEnvFiles); err != nil {
			return err
		}
		if len(svc.Secrets) > 0 {
			return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external secret source", svcName, "secrets")
		}
		for _, cfgEntry := range svc.Configs {
			if err := validateConfigEntry(svcName, cfgEntry, opts.VerifiedConfigMounts); err != nil {
				return err
			}
		}
		for _, volEntry := range svc.Volumes {
			if err := validateVolumeEntry(svcName, volEntry, opts.VerifiedConfigMounts); err != nil {
				return err
			}
		}
		if err := validateCommandField(svcName, "command", svc.Command); err != nil {
			return err
		}
		if err := validateCommandField(svcName, "entrypoint", svc.Entrypoint); err != nil {
			return err
		}
		if err := validateKeyValueField(svcName, "environment", svc.Environment); err != nil {
			return err
		}
		if err := validateKeyValueField(svcName, "labels", svc.Labels); err != nil {
			return err
		}
	}
	return nil
}

// ValidateEffectiveProxyDeployment merges baseYAML with one or more Compose
// overlay YAML documents using Docker Compose merge semantics (additive lists
// such as ports, volumes, env_file, configs, secrets unless explicitly reset;
// map merges for environment/labels; inherited scalar/command/entrypoint
// fields unless overridden) and validates the resulting effective deployment
// fail-closed against ValidateProxyCompose.
func ValidateEffectiveProxyDeployment(baseYAML []byte, overlays ...[]byte) error {
	return ValidateEffectiveProxyDeploymentWithOptions(ProxyValidationOptions{}, baseYAML, overlays...)
}

// ValidateEffectiveProxyDeploymentWithOptions merges baseYAML with overlays
// and validates the effective deployment with opts.
func ValidateEffectiveProxyDeploymentWithOptions(opts ProxyValidationOptions, baseYAML []byte, overlays ...[]byte) error {
	merged, err := MergeComposeDocuments(baseYAML, overlays...)
	if err != nil {
		return err
	}
	return ValidateProxyComposeWithOptions(merged, opts)
}

func hasNonEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}
