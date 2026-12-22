package commands

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/pocketidruntime"
	"github.com/kombifyio/stackkits/pkg/models"
)

// baseKitImages returns the Docker images used by the basement-kit for a given compute tier.
// PaaS runtime images are pre-pulled only when STACKKIT_PLATFORM or
// STACKKIT_PAAS names a platform explicitly: the default core runs without a
// PaaS (ADR-0049), so registry/auth/rate-limit problems of a selected platform
// still fail early in stackkit prepare instead of halfway through apply.
// Empty tier returns ALL images (used for destroy/cleanup), unless an explicit
// installer service profile scopes the prepare pass before a spec exists.
func baseKitImages(tier string) []string {
	adminOnly := strings.EqualFold(strings.TrimSpace(os.Getenv("STACKKIT_SERVICE_PROFILE")), "admin-only")
	platform := selectedPrePullPlatform()

	// Common images across all tiers
	images := []string{
		"ghcr.io/traefik/traefik:v3",
		"ghcr.io/tinyauthapp/tinyauth:v5.1.2",
		"ghcr.io/pocket-id/pocket-id:v3.0.0@sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002",
		"ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091@sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c",
		// PocketID's volume ownership helper and the Core's stackkit-server;
		// Apply runs the helper before the first Compose `up` pulls anything.
		pocketidruntime.OwnershipHelperImage,
		"public.ecr.aws/docker/library/nginx:alpine",
		"ghcr.io/gethomepage/homepage:latest",
		"ghcr.io/tecnativa/docker-socket-proxy:latest",
		"ghcr.io/traefik/whoami:latest",
		"registry.k8s.io/coredns/coredns:v1.11.3",
	}

	if tier == models.ComputeTierLow {
		// Low compute: keep diagnostics and the default identity stack, but skip
		// heavier app images.
		images = append(images,
			"ghcr.io/louislam/uptime-kuma:2.0.2",
			"public.ecr.aws/docker/library/python:3.11-alpine",
		)
		if !adminOnly {
			images = append(images,
				"cloudreve/cloudreve:latest",
			)
		}
	} else if tier == "" && !adminOnly {
		// All images (for destroy/cleanup/recovery)
		images = append(images,
			"public.ecr.aws/docker/library/postgres:16-alpine",
			"public.ecr.aws/docker/library/postgres:15-alpine",
			"public.ecr.aws/docker/library/redis:7-alpine",
			"public.ecr.aws/docker/library/busybox:latest",
			"ghcr.io/coollabsio/coolify-helper:1.0.13",
			"ghcr.io/coollabsio/coolify-realtime:1.0.16",
			"ghcr.io/coollabsio/sentinel:0.0.21",
			"ghcr.io/coollabsio/coolify:4.1.2",
			"smallstep/step-ca:0.30.2",
			"ghcr.io/louislam/uptime-kuma:2.0.2",
			"public.ecr.aws/docker/library/python:3.11-alpine",
			"ghcr.io/dani-garcia/vaultwarden:latest",
			"cloudreve/cloudreve:latest",
			"nextcloud:30-apache",
			"mariadb:11",
			"redis:7-alpine",
			"ghcr.io/immich-app/immich-server:release",
			"ghcr.io/immich-app/immich-machine-learning:release",
			"ghcr.io/immich-app/postgres:16-vectorchord0.3.0-pgvectors0.3.0",
			"ghcr.io/valkey-io/valkey:9",
			"louislam/dockge:1",
		)
	} else {
		// Standard/high: selected platform baseline, monitoring, and default apps.
		if !adminOnly {
			images = append(images,
				"ghcr.io/immich-app/immich-server:release",
				"ghcr.io/immich-app/immich-machine-learning:release",
				"ghcr.io/immich-app/postgres:16-vectorchord0.3.0-pgvectors0.3.0",
				"ghcr.io/valkey-io/valkey:9",
			)
		}
		images = append(images, platformPrePullImages(platform)...)
		images = append(images,
			"ghcr.io/louislam/uptime-kuma:2.0.2",
			"public.ecr.aws/docker/library/python:3.11-alpine",
		)
		if !adminOnly {
			images = append(images,
				"ghcr.io/dani-garcia/vaultwarden:latest",
				"cloudreve/cloudreve:latest",
			)
		}
	}

	if image := strings.TrimSpace(os.Getenv("STACKKIT_SERVER_IMAGE")); image != "" && shouldPrePullImage(image) {
		images = append(images, image)
	}

	images = prioritizePrePullImages(images)
	return images
}

func prioritizePrePullImages(images []string) []string {
	priority := []string{
		"ghcr.io/immich-app/immich-server:release",
		"ghcr.io/immich-app/immich-machine-learning:release",
		"ghcr.io/coollabsio/coolify:4.1.2",
		"ghcr.io/gethomepage/homepage:latest",
		"cloudreve/cloudreve:latest",
		"ghcr.io/dani-garcia/vaultwarden:latest",
		"ghcr.io/louislam/uptime-kuma:2.0.2",
		"ghcr.io/immich-app/postgres:16-vectorchord0.3.0-pgvectors0.3.0",
		"ghcr.io/coollabsio/coolify-helper:1.0.13",
		"ghcr.io/coollabsio/coolify-realtime:1.0.16",
		"ghcr.io/coollabsio/sentinel:0.0.21",
	}
	available := make(map[string]bool, len(images))
	for _, image := range images {
		available[image] = true
	}
	prioritized := make([]string, 0, len(images))
	used := make(map[string]bool, len(images))
	for _, image := range priority {
		if available[image] {
			prioritized = append(prioritized, image)
			used[image] = true
		}
	}
	for _, image := range images {
		if !used[image] {
			prioritized = append(prioritized, image)
		}
	}
	return prioritized
}

func selectedPrePullPlatform() string {
	platform := strings.TrimSpace(os.Getenv("STACKKIT_PLATFORM"))
	if platform == "" {
		platform = strings.TrimSpace(os.Getenv("STACKKIT_PAAS"))
	}
	platform = strings.ToLower(platform)
	switch platform {
	case "coolify":
		return platform
	default:
		return "none"
	}
}

func platformPrePullImages(platform string) []string {
	switch platform {
	case "none":
		return nil
	default:
		return []string{
			"public.ecr.aws/docker/library/postgres:15-alpine",
			"public.ecr.aws/docker/library/redis:7-alpine",
			"public.ecr.aws/docker/library/busybox:latest",
			"ghcr.io/coollabsio/coolify-helper:1.0.13",
			"ghcr.io/coollabsio/coolify-realtime:1.0.16",
			"ghcr.io/coollabsio/sentinel:0.0.21",
			"ghcr.io/coollabsio/coolify:4.1.2",
			"smallstep/step-ca:0.30.2",
		}
	}
}

func shouldPrePullImage(image string) bool {
	image = strings.TrimSpace(image)
	if image == "" {
		return false
	}
	return strings.Contains(image, "/")
}

// testIptablesNAT checks if iptables can access the NAT table.
func testIptablesNAT() bool {
	cmd := exec.Command("iptables", "--wait", "-t", "nat", "-L", "-n")
	return cmd.Run() == nil
}

// detectStorageDriver tests which Docker storage driver the system supports.
func detectStorageDriver() string {
	// Test overlay2: try mounting an overlay filesystem
	testDir, err := os.MkdirTemp("", "stackkit-overlay-test-")
	if err != nil {
		printWarning("Could not create private overlay probe directory: %v", err)
	} else {
		cleanup := true
		defer func() {
			if cleanup {
				if err := os.RemoveAll(testDir); err != nil {
					printWarning("Could not remove overlay probe directory: %v", err)
				}
			}
		}()
		prepared := true
		for _, name := range []string{"lower", "upper", "work", "merged"} {
			if err := os.Mkdir(filepath.Join(testDir, name), 0700); err != nil {
				printWarning("Could not prepare overlay probe: %v", err)
				prepared = false
				break
			}
		}
		if prepared {
			mountCmd := exec.Command("mount", "-t", "overlay", "overlay",
				"-o", fmt.Sprintf("lowerdir=%s/lower,upperdir=%s/upper,workdir=%s/work", testDir, testDir, testDir),
				testDir+"/merged") // #nosec G204 -- Only this process-owned private probe directory supplies the mount paths; no shell is used.
			if mountCmd.Run() == nil {
				if err := exec.Command("umount", testDir+"/merged").Run(); err != nil { // #nosec G204 -- This unmounts only the process-owned probe mount without a shell.
					cleanup = false
					printWarning("Could not unmount overlay probe; retained %s: %v", testDir, err)
				}
				return models.StorageOverlay2
			}
		}
	}

	// overlay2 not supported — try fuse-overlayfs
	if _, err := exec.LookPath("fuse-overlayfs"); err == nil {
		printInfo("overlay2 not available — using fuse-overlayfs")
		return models.StorageFuseOverlay
	}

	// Last resort: vfs (no copy-on-write, uses more disk, but works everywhere)
	printWarning("overlay2 not available — using vfs storage driver (slower, uses more disk)")
	return models.StorageVFS
}

// detectBridgeSupport tests if the kernel allows creating bridge network interfaces.
func detectBridgeSupport() bool {
	testBridge := "sk-br-test"
	createCmd := exec.Command("ip", "link", "add", "name", testBridge, "type", "bridge")
	if err := createCmd.Run(); err != nil {
		printWarning("Bridge networking not available — Docker will use host networking")
		return false
	}
	if err := exec.Command("ip", "link", "delete", testBridge).Run(); err != nil {
		printWarning("Could not remove bridge probe %s: %v", testBridge, err)
	}
	return true
}
