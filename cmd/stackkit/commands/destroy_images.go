package commands

import (
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/pocketidruntime"
)

// legacyPurgeImages is the historical cache removal list for explicit
// remove --purge only. No installation or prepare command selects these
// tags. Deriving deletion targets from today's Core catalog would widen
// the removal scope on an older host every time a new image ships.
func legacyPurgeImages() []string {
	adminOnly := strings.EqualFold(strings.TrimSpace(os.Getenv("STACKKIT_SERVICE_PROFILE")), "admin-only")

	images := []string{
		"ghcr.io/traefik/traefik:v3",
		"ghcr.io/tinyauthapp/tinyauth:v5.1.2",
		"ghcr.io/pocket-id/pocket-id:v3.0.0@sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002",
		"ghcr.io/kombifyio/stackkits:pocketid-cas-v0.65.4-g56ab0e9ca31bde6c67d8be0c532cdde6bb111091@sha256:da1b8c356d018139bd0b6ab104e68f2a41d9f9ed64a210b6fd3d419a22715a1c",
		"docker.io/library/alpine:3.24@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6",
		pocketidruntime.OwnershipHelperImage,
		"public.ecr.aws/docker/library/nginx:alpine",
		"ghcr.io/gethomepage/homepage:latest",
		"ghcr.io/tecnativa/docker-socket-proxy:latest",
		"ghcr.io/traefik/whoami:latest",
		"registry.k8s.io/coredns/coredns:v1.11.3",
	}

	if !adminOnly {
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
			"smallstep/step-ca:0.31.0",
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
		images = append(images, legacyPlatformPurgeImages()...)
		images = append(images,
			"ghcr.io/louislam/uptime-kuma:2.0.2",
			"public.ecr.aws/docker/library/python:3.11-alpine",
		)
	}

	if image := strings.TrimSpace(os.Getenv("STACKKIT_SERVER_IMAGE")); strings.Contains(image, "/") {
		images = append(images, image)
	}
	return orderLegacyPurgeImages(images)
}

func orderLegacyPurgeImages(images []string) []string {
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

func legacyPlatformPurgeImages() []string {
	platform := strings.TrimSpace(os.Getenv("STACKKIT_PLATFORM"))
	if platform == "" {
		platform = strings.TrimSpace(os.Getenv("STACKKIT_PAAS"))
	}
	if !strings.EqualFold(platform, "coolify") {
		return nil
	}
	return []string{
		"public.ecr.aws/docker/library/postgres:15-alpine",
		"public.ecr.aws/docker/library/redis:7-alpine",
		"public.ecr.aws/docker/library/busybox:latest",
		"ghcr.io/coollabsio/coolify-helper:1.0.13",
		"ghcr.io/coollabsio/coolify-realtime:1.0.16",
		"ghcr.io/coollabsio/sentinel:0.0.21",
		"ghcr.io/coollabsio/coolify:4.1.2",
		"smallstep/step-ca:0.30.2",
		"smallstep/step-ca:0.31.0",
	}
}
