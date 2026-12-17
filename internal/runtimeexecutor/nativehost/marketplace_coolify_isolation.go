package nativehost

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"gopkg.in/yaml.v3"
)

// ResolveMarketplaceTrustBoundary evaluates the ADR-0054 §3 host trust posture
// for a MarketplaceCoolifyDocument. When TrustBoundary is omitted on existing
// single-node Basement/Cloud documents, it defaults to single-node-trusted-owner
// (preserving backwards compatibility with existing installs). When explicitly
// declared, every invariant is enforced fail-closed via coolify.EvaluateTrustBoundary.
func ResolveMarketplaceTrustBoundary(d architecturev2renderer.MarketplaceCoolifyDocument) (coolify.TrustPosture, error) {
	if d.TrustBoundary == nil {
		return coolify.EvaluateTrustBoundary(coolify.TrustBoundaryConfig{
			Mode:                           coolify.TrustModeSingleNodeTrustedOwner,
			CoreHostSSHAccess:              true,
			TrustedOwnerDisclosureAccepted: true,
			DisclosureVersion:              coolify.TrustedOwnerDisclosureVersion,
		})
	}
	return coolify.EvaluateTrustBoundary(coolify.TrustBoundaryConfig{
		Mode:                           coolify.TrustMode(strings.TrimSpace(d.TrustBoundary.Mode)),
		ExtensionVMMeshIP:              d.TrustBoundary.ExtensionVMMeshIP,
		ExtensionVMProxyPort:           d.TrustBoundary.ExtensionVMProxyPort,
		CoreHostSSHAccess:              d.TrustBoundary.CoreHostSSHAccess,
		TrustedOwnerDisclosureAccepted: d.TrustBoundary.TrustedOwnerDisclosureAccepted,
		DisclosureVersion:              d.TrustBoundary.DisclosureVersion,
	})
}

// ValidateMarketplaceTrustTransition prevents silent trust-boundary downgrades,
// in-place conversion of established single-node installations (including
// legacy custody records predating the trustMode field), or private mesh
// listener drift across repeated applies on the same node custody.
func ValidateMarketplaceTrustTransition(existingMode, existingPrivateListener string, established bool, target coolify.TrustPosture) error {
	prevMode := strings.TrimSpace(existingMode)
	prevListener := strings.TrimSpace(existingPrivateListener)
	if prevMode == "" && established {
		// Pre-trustMode established installations ran single-node with own-host SSH.
		prevMode = string(coolify.TrustModeSingleNodeTrustedOwner)
	}
	if prevMode == string(coolify.TrustModeIsolatedExtensionVM) {
		if target.Mode != coolify.TrustModeIsolatedExtensionVM {
			return errors.New("Marketplace refuses to downgrade an isolated-extension-vm installation to single-node-trusted-owner; perform an explicit migration")
		}
		if prevListener != "" && prevListener != target.PrivateListenerAddr {
			return fmt.Errorf("Marketplace isolated-extension-vm private listener drifted from %q to %q; preserve node custody or migrate explicitly", prevListener, target.PrivateListenerAddr)
		}
	}
	if prevMode == string(coolify.TrustModeSingleNodeTrustedOwner) && target.Mode == coolify.TrustModeIsolatedExtensionVM {
		return errors.New("Marketplace refuses to convert an in-place single-node-trusted-owner installation into isolated-extension-vm; provision a dedicated Extension VM")
	}
	return nil
}

// MarketplaceComposeRenderInput supplies the secret-free inputs needed to
// render and guard-check the Coolify Marketplace Compose document for either
// single-node-trusted-owner or isolated-extension-vm mode.
type MarketplaceComposeRenderInput struct {
	OwnerRef         string
	NodeRef          string
	DatabasePassword string
	RedisPassword    string
	CoreNetwork      string
	ExtraHosts       []string
	ScrubberBinary   string
	Document         architecturev2renderer.MarketplaceCoolifyDocument
	Posture          coolify.TrustPosture
}

// BuildMarketplaceComposeDocument renders the Coolify Compose YAML for the
// evaluated ADR-0054 §3 trust posture and validates it fail-closed against
// coolify.ValidateProxyComposeWithOptions (zero host ports 80/443, zero
// network_mode: host, zero ACME/TLS flags, allowlisting only ./coolify.env).
//
// In isolated-extension-vm mode:
//   - Coolify's HTTP transport (through coolify-cookie-scrubber) binds strictly to
//     Posture.PrivateListenerAddr (private RFC1918/CGNAT/ULA mesh IP + non-80/443
//     port), never 0.0.0.0 and never host ports 80/443.
//   - Kit-core external Docker network is NOT attached when CoreNetwork is empty
//     (dedicated Extension VM with no local Kit-Traefik container).
//   - Core-host SSH is never configured by the executor (Posture.CoreHostSSHAllowed == false).
func BuildMarketplaceComposeDocument(in MarketplaceComposeRenderInput) ([]byte, error) {
	if in.Posture.Mode != coolify.TrustModeSingleNodeTrustedOwner && in.Posture.Mode != coolify.TrustModeIsolatedExtensionVM {
		return nil, fmt.Errorf("Marketplace compose render: unsupported trust mode %q", in.Posture.Mode)
	}
	isolated := in.Posture.Mode == coolify.TrustModeIsolatedExtensionVM
	if strings.TrimSpace(in.ScrubberBinary) == "" {
		return nil, errors.New("Marketplace compose render: install stackkit-server for the required coolify-cookie-scrubber")
	}
	if isolated {
		if strings.TrimSpace(in.Posture.PrivateListenerAddr) == "" {
			return nil, errors.New("Marketplace compose render: isolated-extension-vm requires a validated private listener address")
		}
	} else if strings.TrimSpace(in.CoreNetwork) == "" {
		return nil, errors.New("Marketplace compose render: single-node mode requires the local kit-core network")
	}

	services := map[string]any{}
	for _, c := range in.Document.Components {
		entry := map[string]any{
			"image":     c.ImageRef + "@" + c.ImageDigest,
			"restart":   "unless-stopped",
			"mem_limit": c.MemoryLimit,
			"networks":  []string{"marketplace"},
			"labels": map[string]string{
				"stackkit.owner.ref":      in.OwnerRef,
				"stackkit.owner.node":     in.NodeRef,
				"stackkit.owner.workload": "marketplace",
				"stackkit.trust.mode":     string(in.Posture.Mode),
				"traefik.enable":          "false",
			},
		}
		switch c.ID {
		case "coolify":
			entry["env_file"] = []string{"./coolify.env"}
			entry["ports"] = []string{"127.0.0.1::8080"}
			entry["extra_hosts"] = in.ExtraHosts
			entry["volumes"] = []string{
				"./coolify.env:/var/www/html/.env:ro",
				"./ca-bundle.crt:/etc/ssl/certs/stackkit-ca-bundle.crt:ro",
				"./php-trust.ini:/usr/local/etc/php/conf.d/zzzz-stackkit-trust.ini:ro",
				"marketplace-ssh:/var/www/html/storage/app/ssh",
				"marketplace-applications:/var/www/html/storage/app/applications",
				"marketplace-databases:/var/www/html/storage/app/databases",
				"marketplace-services:/var/www/html/storage/app/services",
				"marketplace-backups:/var/www/html/storage/app/backups",
				"marketplace-images:/var/www/html/storage/app/images",
			}
			coolifyNets := []string{"marketplace", "coolify-edge"}
			if !isolated && in.Document.KitRef != "basement-kit" {
				coolifyNets = append(coolifyNets, "kit-core")
			}
			entry["networks"] = coolifyNets
			entry["depends_on"] = map[string]any{
				"postgres": map[string]string{"condition": "service_healthy"},
				"redis":    map[string]string{"condition": "service_healthy"},
			}
			entry["healthcheck"] = map[string]any{
				"test":         []string{"CMD-SHELL", "curl --fail http://127.0.0.1:8080/api/health && curl --fail http://127.0.0.1:6001/up"},
				"interval":     "5s",
				"start_period": "60s",
				"retries":      36,
				"timeout":      "3s",
			}
		case "postgres":
			entry["environment"] = map[string]string{
				"POSTGRES_USER":     "coolify",
				"POSTGRES_PASSWORD": in.DatabasePassword,
				"POSTGRES_DB":       "coolify",
			}
			entry["volumes"] = []string{"marketplace-postgres:/var/lib/postgresql/data"}
			entry["healthcheck"] = map[string]any{
				"test":     []string{"CMD", "pg_isready", "-U", "coolify", "-d", "coolify"},
				"interval": "5s",
				"retries":  20,
				"timeout":  "3s",
			}
		case "redis":
			entry["environment"] = map[string]string{
				"REDIS_PASSWORD": in.RedisPassword,
			}
			entry["command"] = []string{"sh", "-c", "exec redis-server --save 20 1 --loglevel warning --requirepass \"$$REDIS_PASSWORD\""}
			entry["volumes"] = []string{"marketplace-redis:/data"}
			entry["healthcheck"] = map[string]any{
				"test":     []string{"CMD-SHELL", "REDISCLI_AUTH=\"$$REDIS_PASSWORD\" redis-cli ping | grep -q PONG"},
				"interval": "5s",
				"retries":  20,
				"timeout":  "3s",
			}
		}
		services[c.ID] = entry
	}

	networks := map[string]any{
		"marketplace": map[string]any{},
	}
	if !isolated {
		networks["kit-core"] = map[string]any{"external": true, "name": in.CoreNetwork}
	}
	networks["coolify-edge"] = map[string]any{}
	scrubberLabels := map[string]string{
		"stackkit.owner.ref":      in.OwnerRef,
		"stackkit.owner.node":     in.NodeRef,
		"stackkit.owner.workload": "marketplace",
		"stackkit.trust.mode":     string(in.Posture.Mode),
		"traefik.enable":          "false",
	}
	scrubberNets := []string{"coolify-edge"}
	if !isolated {
		scrubberNets = []string{"kit-core", "coolify-edge"}
		if in.Document.Route.ID != "" {
			scrubberRoute := in.Document.Route
			scrubberRoute.TargetPort = 8089
			scrubberLabels = standaloneComposeRouteLabels(scrubberRoute, false)
			scrubberLabels["stackkit.owner.ref"] = in.OwnerRef
			scrubberLabels["stackkit.owner.node"] = in.NodeRef
			scrubberLabels["stackkit.owner.workload"] = "marketplace"
			scrubberLabels["stackkit.trust.mode"] = string(in.Posture.Mode)
			scrubberLabels["traefik.docker.network"] = in.CoreNetwork
		}
	}
	scrubberSvc := map[string]any{
		"image":        "docker.io/library/alpine:3.24@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6",
		"restart":      "unless-stopped",
		"mem_limit":    "128m",
		"user":         "65532:65532",
		"read_only":    true,
		"cap_drop":     []string{"ALL"},
		"security_opt": []string{"no-new-privileges:true"},
		"networks":     scrubberNets,
		"volumes":      []string{in.ScrubberBinary + ":/usr/local/bin/stackkit-server:ro"},
		"command": []string{
			"/usr/local/bin/stackkit-server",
			"--mode=cookie-scrubber",
			"--scrubber-listen=0.0.0.0:8089",
			"--scrubber-upstream=http://coolify:8080",
			"--scrubber-tinyauth-cookies=tinyauth,tinyauth_session",
		},
		"depends_on": map[string]any{"coolify": map[string]string{"condition": "service_healthy"}},
		"healthcheck": map[string]any{
			"test":         []string{"CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8089/.well-known/stackkit/cookie-scrubber/healthz"},
			"interval":     "5s",
			"timeout":      "3s",
			"retries":      12,
			"start_period": "5s",
		},
		"labels": scrubberLabels,
	}
	if isolated {
		scrubberSvc["ports"] = []string{in.Posture.PrivateListenerAddr + ":8089"}
	}
	services["coolify-cookie-scrubber"] = scrubberSvc

	volumes := map[string]any{}
	for _, name := range []string{
		"marketplace-postgres",
		"marketplace-redis",
		"marketplace-ssh",
		"marketplace-applications",
		"marketplace-databases",
		"marketplace-services",
		"marketplace-backups",
		"marketplace-images",
	} {
		volumes[name] = map[string]any{}
	}

	raw, err := yaml.Marshal(map[string]any{
		"name":     marketplaceProject,
		"services": services,
		"volumes":  volumes,
		"networks": networks,
	})
	if err != nil {
		return nil, err
	}
	if err := coolify.ValidateProxyComposeWithOptions(raw, coolify.ProxyValidationOptions{
		VerifiedEnvFiles: map[string]bool{"./coolify.env": true},
	}); err != nil {
		return nil, fmt.Errorf("Marketplace compose failed ADR-0054 Option-A proxy guard: %w", err)
	}
	return raw, nil
}
