package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// SelectedPaaSApplication names one closed application workload realized
// through the shared selected-PaaS seam. Each value is backed by the existing
// renderer parser for that workload; request data can never select it.
type SelectedPaaSApplication string

const (
	SelectedPaaSApplicationWiki              SelectedPaaSApplication = "wiki"
	SelectedPaaSApplicationAdguardHome       SelectedPaaSApplication = "adguard-home"
	SelectedPaaSApplicationNtfyLive          SelectedPaaSApplication = "ntfy-live"
	SelectedPaaSApplicationN8n               SelectedPaaSApplication = "n8n"
	SelectedPaaSApplicationActivepieces      SelectedPaaSApplication = "activepieces"
	SelectedPaaSApplicationWorkbenchHost     SelectedPaaSApplication = "workbench-host"
	SelectedPaaSApplicationOpenCode          SelectedPaaSApplication = "opencode"
	SelectedPaaSApplicationWoodpecker        SelectedPaaSApplication = "woodpecker"
	SelectedPaaSApplicationForgejoRunner     SelectedPaaSApplication = "forgejo-runner"
	SelectedPaaSApplicationRedroid           SelectedPaaSApplication = "redroid"
	SelectedPaaSApplicationDockurWindows     SelectedPaaSApplication = "dockur-windows"
	SelectedPaaSApplicationBrowserless       SelectedPaaSApplication = "browserless"
	SelectedPaaSApplicationOpencloud         SelectedPaaSApplication = "opencloud"
	SelectedPaaSApplicationGuacamole         SelectedPaaSApplication = "guacamole"
	SelectedPaaSApplicationGitea             SelectedPaaSApplication = "gitea"
	SelectedPaaSApplicationForgejo           SelectedPaaSApplication = "forgejo"
	SelectedPaaSApplicationEmby              SelectedPaaSApplication = "emby"
	SelectedPaaSApplicationPassbolt          SelectedPaaSApplication = "passbolt"
	SelectedPaaSApplicationNextcloud         SelectedPaaSApplication = "nextcloud"
	SelectedPaaSApplicationEntePhotos        SelectedPaaSApplication = "ente-photos"
	SelectedPaaSApplicationNavidrome         SelectedPaaSApplication = "navidrome"
	SelectedPaaSApplicationAudiobookshelf    SelectedPaaSApplication = "audiobookshelf"
	SelectedPaaSApplicationEsphome           SelectedPaaSApplication = "esphome"
	SelectedPaaSApplicationEurooffice        SelectedPaaSApplication = "euro-office"
	SelectedPaaSApplicationMosquitto         SelectedPaaSApplication = "mosquitto"
	SelectedPaaSApplicationZigbee2mqtt       SelectedPaaSApplication = "zigbee2mqtt"
	SelectedPaaSApplicationImmichPublicProxy SelectedPaaSApplication = "immich-public-proxy"
	SelectedPaaSApplicationImmichKiosk       SelectedPaaSApplication = "immich-kiosk"
	SelectedPaaSApplicationComfyUI           SelectedPaaSApplication = "comfyui"
	SelectedPaaSApplicationOpenHands         SelectedPaaSApplication = "openhands"
	SelectedPaaSApplicationPaperclip         SelectedPaaSApplication = "paperclip"
	SelectedPaaSApplicationHermes            SelectedPaaSApplication = "hermes"
	SelectedPaaSApplicationSpeechKit         SelectedPaaSApplication = "speechkit"
	SelectedPaaSApplicationImmichPowerTools  SelectedPaaSApplication = "immich-power-tools"
	SelectedPaaSApplicationSearxng           SelectedPaaSApplication = "searxng"
	SelectedPaaSApplicationTika              SelectedPaaSApplication = "tika"
	SelectedPaaSApplicationDocling           SelectedPaaSApplication = "docling"
	SelectedPaaSApplicationLitellm           SelectedPaaSApplication = "litellm"
	SelectedPaaSApplicationQdrant            SelectedPaaSApplication = "qdrant"
	SelectedPaaSApplicationPaperless         SelectedPaaSApplication = "paperless-ngx"
	SelectedPaaSApplicationPterodactyl       SelectedPaaSApplication = "pterodactyl"
	SelectedPaaSApplicationCalagopus         SelectedPaaSApplication = "calagopus"
	SelectedPaaSApplicationPelican           SelectedPaaSApplication = "pelican"
	SelectedPaaSApplicationRoundcube         SelectedPaaSApplication = "roundcube"
	SelectedPaaSApplicationStalwart          SelectedPaaSApplication = "stalwart"
	SelectedPaaSApplicationJellyfin          SelectedPaaSApplication = "jellyfin"
	SelectedPaaSApplicationHomeAssistant     SelectedPaaSApplication = "home-assistant"
	SelectedPaaSApplicationAnythingLLM       SelectedPaaSApplication = "anythingllm"
)

const (
	selectedPaaSApplicationMaxBytes            = 128 << 10
	selectedPaaSApplicationProbeTimeoutSeconds = 10
)

// selectedPaaSApplicationIdentity is the typed parser projection the shared
// executor binds against the authorized runtime target.
type selectedPaaSApplicationIdentity struct {
	workloadRef, moduleRef, siteRef, nodeRef, instanceRef string
}

// selectedPaaSApplicationSpec adapts one existing closed parser. Every field is
// catalog- or renderer-owned; image, release, component graph, and route stay
// with the parser, which pins them to the compiled CUE projection.
type selectedPaaSApplicationSpec struct {
	name             string
	providerRef      string
	moduleRef        string
	unitRef          string
	workloadRef      string
	artifactRef      string
	outputRef        string
	healthRef        string
	expectedStatuses []int
	rendererContract func() architecturev2renderer.RendererContract
	parse            func([]byte) (selectedPaaSApplicationIdentity, error)
	// dockerLifecycleOwner marks a Game platform workload whose render unit
	// is bound to the approved docker-default daemon (ADR-0043, ADR-0048).
	dockerLifecycleOwner bool
	// entryComponent names the routed component when it differs from unitRef.
	entryComponent string
	// healthKind overrides the default "http" module health postcondition (used
	// for unrouted TCP device workloads such as Redroid ADB).
	healthKind string
}

func selectedPaaSApplicationSpecFor(application SelectedPaaSApplication) (selectedPaaSApplicationSpec, bool) {
	switch application {
	case SelectedPaaSApplicationGitea:
		return selectedPaaSApplicationSpec{
			name: "Gitea", providerRef: "stackkits-gitea", moduleRef: "stackkits-gitea-runtime",
			unitRef: "gitea", workloadRef: "dev", artifactRef: "gitea-workload-bundle",
			outputRef: "workloads/gitea/bundle.json", healthRef: "gitea-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.GiteaWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseGiteaWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationForgejo:
		return selectedPaaSApplicationSpec{
			name: "Forgejo", providerRef: "stackkits-forgejo", moduleRef: "stackkits-forgejo-runtime",
			unitRef: "forgejo", workloadRef: "dev", artifactRef: "forgejo-workload-bundle",
			outputRef: "workloads/forgejo/bundle.json", healthRef: "forgejo-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.ForgejoWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseForgejoWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationEmby:
		return selectedPaaSApplicationSpec{
			name: "Emby", providerRef: "stackkits-emby", moduleRef: "stackkits-emby-runtime",
			unitRef: "emby", workloadRef: "media", artifactRef: "emby-workload-bundle",
			outputRef: "workloads/emby/bundle.json", healthRef: "emby-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.EmbyWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseEmbyWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationPassbolt:
		return selectedPaaSApplicationSpec{
			name: "Passbolt", providerRef: "stackkits-passbolt", moduleRef: "stackkits-passbolt-runtime",
			unitRef: "passbolt", workloadRef: "vault", artifactRef: "passbolt-workload-bundle",
			outputRef: "workloads/passbolt/bundle.json", healthRef: "passbolt-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.PassboltWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParsePassboltWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationNextcloud:
		return selectedPaaSApplicationSpec{
			name: "Nextcloud", providerRef: "stackkits-nextcloud", moduleRef: "stackkits-nextcloud-runtime",
			unitRef: "nextcloud", workloadRef: "files", artifactRef: "nextcloud-workload-bundle",
			outputRef: "workloads/nextcloud/bundle.json", healthRef: "nextcloud-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.NextcloudWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseNextcloudWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationEntePhotos:
		return selectedPaaSApplicationSpec{
			name: "Ente Photos", providerRef: "stackkits-ente-photos", moduleRef: "stackkits-ente-photos-runtime",
			unitRef: "ente-gateway", workloadRef: "photos", artifactRef: "ente-photos-workload-bundle",
			outputRef: "workloads/ente-photos/bundle.json", healthRef: "ente-photos-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.EntePhotosWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseEntePhotosWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationNavidrome:
		return selectedPaaSApplicationSpec{
			name: "Navidrome", providerRef: "stackkits-navidrome", moduleRef: "stackkits-navidrome-runtime",
			unitRef: "navidrome", workloadRef: "media-music", artifactRef: "navidrome-workload-bundle",
			outputRef: "workloads/navidrome/bundle.json", healthRef: "navidrome-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.NavidromeWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseNavidromeWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationAudiobookshelf:
		return selectedPaaSApplicationSpec{
			name: "Audiobookshelf", providerRef: "stackkits-audiobookshelf", moduleRef: "stackkits-audiobookshelf-runtime",
			unitRef: "audiobookshelf", workloadRef: "media-audiobooks", artifactRef: "audiobookshelf-workload-bundle",
			outputRef: "workloads/audiobookshelf/bundle.json", healthRef: "audiobookshelf-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.AudiobookshelfWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseAudiobookshelfWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationEsphome:
		return selectedPaaSApplicationSpec{
			name: "Esphome", providerRef: "stackkits-esphome", moduleRef: "stackkits-esphome-runtime",
			unitRef: "esphome", workloadRef: "smart-home-esphome", artifactRef: "esphome-workload-bundle",
			outputRef: "workloads/esphome/bundle.json", healthRef: "esphome-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.EsphomeWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseEsphomeWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationEurooffice:
		return selectedPaaSApplicationSpec{
			name: "Eurooffice", providerRef: "stackkits-euro-office", moduleRef: "stackkits-euro-office-runtime",
			unitRef: "euro-office", workloadRef: "files-office", artifactRef: "euro-office-workload-bundle",
			outputRef: "workloads/euro-office/bundle.json", healthRef: "euro-office-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.EuroofficeWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseEuroofficeWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationMosquitto:
		return selectedPaaSApplicationSpec{
			name: "Mosquitto", providerRef: "stackkits-mosquitto", moduleRef: "stackkits-mosquitto-runtime",
			unitRef: "mosquitto", workloadRef: "smart-home-mqtt", artifactRef: "mosquitto-workload-bundle",
			outputRef: "workloads/mosquitto/bundle.json", healthRef: "mosquitto-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.MosquittoWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseMosquittoWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationZigbee2mqtt:
		return selectedPaaSApplicationSpec{
			name: "Zigbee2mqtt", providerRef: "stackkits-zigbee2mqtt", moduleRef: "stackkits-zigbee2mqtt-runtime",
			unitRef: "zigbee2mqtt", workloadRef: "smart-home-zigbee", artifactRef: "zigbee2mqtt-workload-bundle",
			outputRef: "workloads/zigbee2mqtt/bundle.json", healthRef: "zigbee2mqtt-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.Zigbee2mqttWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseZigbee2mqttWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationImmichPublicProxy:
		return selectedPaaSApplicationSpec{
			name: "ImmichPublicProxy", providerRef: "stackkits-immich-public-proxy", moduleRef: "stackkits-immich-public-proxy-runtime",
			unitRef: "immich-public-proxy", workloadRef: "photos-share", artifactRef: "immich-public-proxy-workload-bundle",
			outputRef: "workloads/immich-public-proxy/bundle.json", healthRef: "immich-public-proxy-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.ImmichPublicProxyWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseImmichPublicProxyWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationComfyUI:
		return selectedPaaSApplicationSpec{
			name: "ComfyUI", providerRef: "stackkits-comfyui", moduleRef: "stackkits-comfyui-runtime",
			unitRef: "comfyui", workloadRef: "ai-image-video", artifactRef: "comfyui-workload-bundle",
			outputRef: "workloads/comfyui/bundle.json", healthRef: "comfyui-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.ComfyUIWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseComfyUIWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationHermes:
		return selectedPaaSApplicationSpec{
			name: "Hermes", providerRef: "stackkits-hermes", moduleRef: "stackkits-hermes-runtime",
			unitRef: "hermes", workloadRef: "ai-assistant", artifactRef: "hermes-workload-bundle",
			outputRef: "workloads/hermes/bundle.json", healthRef: "hermes-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.HermesWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseHermesWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationOpenHands:
		return selectedPaaSApplicationSpec{
			name: "OpenHands", providerRef: "stackkits-openhands", moduleRef: "stackkits-openhands-runtime",
			unitRef: "openhands", workloadRef: "ai-harness", artifactRef: "openhands-workload-bundle",
			outputRef: "workloads/openhands/bundle.json", healthRef: "openhands-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.OpenHandsWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseOpenHandsWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationSpeechKit:
		return selectedPaaSApplicationSpec{
			name: "SpeechKit", providerRef: "stackkits-speechkit", moduleRef: "stackkits-speechkit-runtime",
			unitRef: "speechkit", workloadRef: "ai-speech", artifactRef: "speechkit-workload-bundle",
			outputRef: "workloads/speechkit/bundle.json", healthRef: "speechkit-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.SpeechKitWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseSpeechKitWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationPaperclip:
		return selectedPaaSApplicationSpec{
			name: "Paperclip", providerRef: "stackkits-paperclip", moduleRef: "stackkits-paperclip-runtime",
			unitRef: "paperclip", workloadRef: "ai-control-plane", artifactRef: "paperclip-workload-bundle",
			outputRef: "workloads/paperclip/bundle.json", healthRef: "paperclip-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.PaperclipWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParsePaperclipWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationImmichKiosk:
		return selectedPaaSApplicationSpec{
			name: "ImmichKiosk", providerRef: "stackkits-immich-kiosk", moduleRef: "stackkits-immich-kiosk-runtime",
			unitRef: "immich-kiosk", workloadRef: "photos-kiosk", artifactRef: "immich-kiosk-workload-bundle",
			outputRef: "workloads/immich-kiosk/bundle.json", healthRef: "immich-kiosk-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.ImmichKioskWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseImmichKioskWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationImmichPowerTools:
		return selectedPaaSApplicationSpec{
			name: "ImmichPowerTools", providerRef: "stackkits-immich-power-tools", moduleRef: "stackkits-immich-power-tools-runtime",
			unitRef: "immich-power-tools", workloadRef: "photos-tools", artifactRef: "immich-power-tools-workload-bundle",
			outputRef: "workloads/immich-power-tools/bundle.json", healthRef: "immich-power-tools-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.ImmichPowerToolsWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseImmichPowerToolsWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationSearxng:
		return selectedPaaSApplicationSpec{
			name: "Searxng", providerRef: "stackkits-searxng", moduleRef: "stackkits-searxng-runtime",
			unitRef: "searxng", workloadRef: "ai-search", artifactRef: "searxng-workload-bundle",
			outputRef: "workloads/searxng/bundle.json", healthRef: "searxng-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.SearxngWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseSearxngWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationTika:
		return selectedPaaSApplicationSpec{
			name: "Tika", providerRef: "stackkits-tika", moduleRef: "stackkits-tika-runtime",
			unitRef: "tika", workloadRef: "ai-documents", artifactRef: "tika-workload-bundle",
			outputRef: "workloads/tika/bundle.json", healthRef: "tika-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.TikaWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseTikaWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationDocling:
		return selectedPaaSApplicationSpec{
			name: "Docling", providerRef: "stackkits-docling", moduleRef: "stackkits-docling-runtime",
			unitRef: "docling", workloadRef: "ai-documents", artifactRef: "docling-workload-bundle",
			outputRef: "workloads/docling/bundle.json", healthRef: "docling-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.DoclingWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseDoclingWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationLitellm:
		return selectedPaaSApplicationSpec{
			name: "Litellm", providerRef: "stackkits-litellm", moduleRef: "stackkits-litellm-runtime",
			unitRef: "litellm", workloadRef: "ai-gateway", artifactRef: "litellm-workload-bundle",
			outputRef: "workloads/litellm/bundle.json", healthRef: "litellm-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.LitellmWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseLitellmWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationQdrant:
		return selectedPaaSApplicationSpec{
			name: "Qdrant", providerRef: "stackkits-qdrant", moduleRef: "stackkits-qdrant-runtime",
			unitRef: "qdrant", workloadRef: "ai-vectors", artifactRef: "qdrant-workload-bundle",
			outputRef: "workloads/qdrant/bundle.json", healthRef: "qdrant-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.QdrantWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseQdrantWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationPterodactyl:
		return selectedPaaSApplicationSpec{
			name: "Pterodactyl", providerRef: "stackkits-pterodactyl", moduleRef: "stackkits-pterodactyl-runtime",
			unitRef: "pterodactyl", workloadRef: "game", artifactRef: "pterodactyl-workload-bundle",
			outputRef: "workloads/pterodactyl/bundle.json", healthRef: "pterodactyl-panel-http", expectedStatuses: []int{200},
			dockerLifecycleOwner: true, entryComponent: "panel",
			rendererContract: architecturev2renderer.PterodactylWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParsePterodactylWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	case SelectedPaaSApplicationCalagopus, SelectedPaaSApplicationPelican:
		return gamePlatformApplicationSpec(application), true
	case SelectedPaaSApplicationPaperless:
		return selectedPaaSApplicationSpec{
			name: "Paperless-ngx", providerRef: "stackkits-paperless-ngx", moduleRef: "stackkits-paperless-runtime",
			unitRef: "paperless", workloadRef: "documents", artifactRef: "paperless-workload-bundle",
			outputRef: "workloads/paperless-ngx/bundle.json", healthRef: "paperless-http", expectedStatuses: []int{200, 302},
			rendererContract: architecturev2renderer.PaperlessWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParsePaperlessWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	case SelectedPaaSApplicationAdguardHome:
		return selectedPaaSApplicationSpec{
			name: "AdguardHome", providerRef: "stackkits-adguard-home", moduleRef: "stackkits-adguard-home-runtime",
			unitRef: "adguard-home", workloadRef: "network", artifactRef: "adguard-home-workload-bundle", outputRef: "workloads/adguard-home/bundle.json", healthRef: "adguard-home-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.AdguardHomeWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseAdguardHomeWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationWiki:
		return selectedPaaSApplicationSpec{name: "Wiki", providerRef: "stackkits-wiki", moduleRef: "stackkits-wiki-runtime", unitRef: "wiki", workloadRef: "wiki", artifactRef: "wiki-workload-bundle", outputRef: "workloads/wiki/bundle.json", healthRef: "wiki-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.WikiWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseWikiWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationWorkbenchHost:
		return selectedPaaSApplicationSpec{name: "Workbench host", providerRef: "stackkits-workbench-host", moduleRef: "stackkits-workbench-host-runtime", unitRef: "workbench-host", workloadRef: "dev-workbench", artifactRef: "workbench-host-workload-bundle", outputRef: "workloads/workbench-host/bundle.json", healthRef: "workbench-host-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.WorkbenchHostWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseWorkbenchHostWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationOpenCode:
		return selectedPaaSApplicationSpec{name: "OpenCode", providerRef: "stackkits-opencode", moduleRef: "stackkits-opencode-runtime", unitRef: "opencode", workloadRef: "dev-workbench", artifactRef: "opencode-workload-bundle", outputRef: "workloads/opencode/bundle.json", healthRef: "opencode-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.OpenCodeWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseOpenCodeWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationWoodpecker:
		return selectedPaaSApplicationSpec{name: "Woodpecker CI", providerRef: "stackkits-woodpecker", moduleRef: "stackkits-woodpecker-runtime", unitRef: "woodpecker", entryComponent: "woodpecker-server", workloadRef: "dev-ci", artifactRef: "woodpecker-workload-bundle", outputRef: "workloads/woodpecker/bundle.json", healthRef: "woodpecker-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.WoodpeckerWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseWoodpeckerWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationForgejoRunner:
		return selectedPaaSApplicationSpec{name: "Forgejo Runner", providerRef: "stackkits-forgejo-runner", moduleRef: "stackkits-forgejo-runner-runtime", unitRef: "forgejo-runner", workloadRef: "dev-ci", artifactRef: "forgejo-runner-workload-bundle", outputRef: "workloads/forgejo-runner/bundle.json", healthRef: "forgejo-runner-http", expectedStatuses: []int{200, 404}, rendererContract: architecturev2renderer.ForgejoRunnerWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseForgejoRunnerWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationRedroid:
		return selectedPaaSApplicationSpec{name: "Redroid", providerRef: "stackkits-redroid", moduleRef: "stackkits-redroid-runtime", unitRef: "redroid", workloadRef: "dev-test-devices", artifactRef: "redroid-workload-bundle", outputRef: "workloads/redroid/bundle.json", healthRef: "redroid-adb", healthKind: "tcp", rendererContract: architecturev2renderer.RedroidWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseRedroidWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationDockurWindows:
		return selectedPaaSApplicationSpec{name: "dockur/windows", providerRef: "stackkits-dockur-windows", moduleRef: "stackkits-dockur-windows-runtime", unitRef: "dockur-windows", workloadRef: "dev-test-devices", artifactRef: "dockur-windows-workload-bundle", outputRef: "workloads/dockur-windows/bundle.json", healthRef: "dockur-windows-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.DockurWindowsWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseDockurWindowsWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationBrowserless:
		return selectedPaaSApplicationSpec{name: "Browserless", providerRef: "stackkits-browserless", moduleRef: "stackkits-browserless-runtime", unitRef: "browserless", workloadRef: "dev-browser-testing", artifactRef: "browserless-workload-bundle", outputRef: "workloads/browserless/bundle.json", healthRef: "browserless-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.BrowserlessWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseBrowserlessWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationNtfyLive:
		return selectedPaaSApplicationSpec{name: "ntfy live notifications", providerRef: "stackkits-ntfy-live", moduleRef: "stackkits-ntfy-live-runtime", unitRef: "ntfy-live", workloadRef: "automation-notifications", artifactRef: "ntfy-live-workload-bundle", outputRef: "workloads/ntfy-live/bundle.json", healthRef: "ntfy-live-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.NtfyLiveWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseNtfyLiveWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationN8n:
		return selectedPaaSApplicationSpec{name: "n8n workflows", providerRef: "stackkits-n8n", moduleRef: "stackkits-n8n-runtime", unitRef: "n8n", workloadRef: "automation-workflows", artifactRef: "n8n-workload-bundle", outputRef: "workloads/n8n/bundle.json", healthRef: "n8n-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.N8nWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseN8nWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationActivepieces:
		return selectedPaaSApplicationSpec{name: "Activepieces workflows", providerRef: "stackkits-activepieces", moduleRef: "stackkits-activepieces-runtime", unitRef: "activepieces", workloadRef: "automation-workflows", artifactRef: "activepieces-workload-bundle", outputRef: "workloads/activepieces/bundle.json", healthRef: "activepieces-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.ActivepiecesWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			d, err := architecturev2renderer.ParseActivepiecesWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationOpencloud:
		return selectedPaaSApplicationSpec{name: "Opencloud", providerRef: "stackkits-opencloud", moduleRef: "stackkits-opencloud-runtime", unitRef: "opencloud", workloadRef: "files", artifactRef: "opencloud-workload-bundle", outputRef: "workloads/opencloud/bundle.json", healthRef: "opencloud-http", expectedStatuses: []int{200}, rendererContract: architecturev2renderer.OpencloudWorkloadBundleRendererContract, parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
			descriptor, err := architecturev2renderer.ParseOpencloudWorkloadBundle(content)
			return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
		}}, true
	case SelectedPaaSApplicationGuacamole:
		return selectedPaaSApplicationSpec{
			name: "Guacamole", providerRef: "stackkits-guacamole", moduleRef: "stackkits-guacamole-runtime",
			unitRef: "guacamole", workloadRef: "remote", artifactRef: "guacamole-workload-bundle", outputRef: "workloads/guacamole/bundle.json", healthRef: "guacamole-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.GuacamoleWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseGuacamoleWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationRoundcube:
		return selectedPaaSApplicationSpec{
			name: "Roundcube", providerRef: "stackkits-roundcube", moduleRef: roundcubeWorkloadModuleRef,
			unitRef: "roundcube", workloadRef: "mail", artifactRef: "roundcube-workload-bundle",
			outputRef: "workloads/roundcube/bundle.json", healthRef: "roundcube-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.RoundcubeWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseRoundcubeWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	case SelectedPaaSApplicationStalwart:
		return selectedPaaSApplicationSpec{
			name: "Stalwart", providerRef: "stackkits-stalwart", moduleRef: stalwartWorkloadModuleRef,
			unitRef: "stalwart", workloadRef: "mail-server", artifactRef: "stalwart-workload-bundle",
			outputRef: "workloads/stalwart/bundle.json", healthRef: "stalwart-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.StalwartWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseStalwartWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	case SelectedPaaSApplicationJellyfin:
		return selectedPaaSApplicationSpec{
			name: "Jellyfin", providerRef: "stackkits-jellyfin", moduleRef: jellyfinWorkloadModuleRef,
			unitRef: "jellyfin", workloadRef: "media", artifactRef: "jellyfin-workload-bundle",
			outputRef: "workloads/jellyfin/bundle.json", healthRef: "jellyfin-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.JellyfinWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseJellyfinWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	case SelectedPaaSApplicationAnythingLLM:
		return selectedPaaSApplicationSpec{
			name: "AnythingLLM", providerRef: "stackkits-anythingllm", moduleRef: "stackkits-anythingllm-runtime",
			unitRef: "anythingllm", workloadRef: "ai", artifactRef: "anythingllm-workload-bundle",
			outputRef: "workloads/anythingllm/bundle.json", healthRef: "anythingllm-http", expectedStatuses: []int{200},
			rendererContract: architecturev2renderer.AnythingLLMWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseAnythingLLMWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef, siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef}, err
			},
		}, true
	case SelectedPaaSApplicationHomeAssistant:
		return selectedPaaSApplicationSpec{
			name: "Home Assistant", providerRef: "stackkits-home-assistant", moduleRef: homeAssistantWorkloadModuleRef,
			unitRef: "home-assistant", workloadRef: "smart-home", artifactRef: "home-assistant-workload-bundle",
			outputRef: "workloads/home-assistant/bundle.json", healthRef: "home-assistant-http",
			// Mirrors CUE home-assistant-http: a fresh install redirects / to
			// onboarding (302) until native owner setup; that is reachable, and
			// usability stays with the separate setup evidence.
			expectedStatuses: []int{200, 302},
			rendererContract: architecturev2renderer.HomeAssistantWorkloadBundleRendererContract,
			parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
				descriptor, err := architecturev2renderer.ParseHomeAssistantWorkloadBundle(content)
				return selectedPaaSApplicationIdentity{
					workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
					siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
				}, err
			},
		}, true
	default:
		for _, app := range architecturev2renderer.PrivateServices() {
			if app.Slug != string(application) {
				continue
			}
			contract, err := app.RendererContract()
			if err != nil {
				return selectedPaaSApplicationSpec{}, false
			}
			return selectedPaaSApplicationSpec{
				name: app.Name, providerRef: "stackkits-" + app.Slug, moduleRef: app.ModuleID(),
				unitRef: app.Slug, workloadRef: app.Workload, artifactRef: app.Slug + "-workload-bundle",
				outputRef: "workloads/" + app.Slug + "/bundle.json", healthRef: app.Slug + "-http", expectedStatuses: []int{200},
				rendererContract: func() architecturev2renderer.RendererContract { return contract },
				parse: func(content []byte) (selectedPaaSApplicationIdentity, error) {
					d, err := app.Parse(content)
					return selectedPaaSApplicationIdentity{workloadRef: d.WorkloadRef, moduleRef: d.ModuleRef, siteRef: d.SiteRef, nodeRef: d.NodeRef, instanceRef: d.InstanceRef}, err
				},
			}, true
		}
		spec, ok := internalSelectedPaaSApplications[application]
		return spec, ok
	}
}

// internalSelectedPaaSApplications holds the specs of internal-only
// applications (authority manifest internalSources), keyed by application;
// internalSelectedPaaSModules maps their module refs to the application. The
// private build fills both from files the public export removes.
var (
	internalSelectedPaaSApplications = map[SelectedPaaSApplication]selectedPaaSApplicationSpec{}
	internalSelectedPaaSModules      = map[string]SelectedPaaSApplication{}
)

// SelectedPaaSApplicationRefs is the catalog selector identity of one named
// application, exported so service construction cannot drift from the
// executor's own request contract.
type SelectedPaaSApplicationRefs struct {
	Name        string
	ProviderRef string
	ModuleRef   string
	UnitRef     string
	WorkloadRef string
}

func (application SelectedPaaSApplication) Refs() (SelectedPaaSApplicationRefs, bool) {
	spec, known := selectedPaaSApplicationSpecFor(application)
	if !known {
		return SelectedPaaSApplicationRefs{}, false
	}
	return SelectedPaaSApplicationRefs{
		Name: spec.name, ProviderRef: spec.providerRef, ModuleRef: spec.moduleRef,
		UnitRef: spec.unitRef, WorkloadRef: spec.workloadRef,
	}, true
}

// SelectedPaaSApplicationExecutor realizes one closed application workload
// through the provider-neutral SelectedPaaSWorkloadOperations owner.
type SelectedPaaSApplicationExecutor struct {
	core *selectedPaaSWorkloadExecutor
}

// NewSelectedPaaSApplicationExecutor binds one named application to exact
// channel and catalog authority. An unknown application yields an executor
// that fails closed on every call.
func NewSelectedPaaSApplicationExecutor(
	application SelectedPaaSApplication,
	identity runtimeexecutor.ExecutorIdentity,
	binding LocalTargetBinding,
	authority SelectedPaaSWorkloadAuthority,
	operations SelectedPaaSWorkloadOperations,
) *SelectedPaaSApplicationExecutor {
	spec, known := selectedPaaSApplicationSpecFor(application)
	if !known {
		return &SelectedPaaSApplicationExecutor{}
	}
	return &SelectedPaaSApplicationExecutor{core: newSelectedPaaSWorkloadExecutor(
		spec.name, identity, binding, authority, operations, spec.validate,
	)}
}

func (e *SelectedPaaSApplicationExecutor) Identity() runtimeexecutor.ExecutorIdentity {
	if e == nil || e.core == nil {
		return runtimeexecutor.ExecutorIdentity{}
	}
	return e.core.Identity()
}

func (e *SelectedPaaSApplicationExecutor) Execute(ctx context.Context, request runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	if e == nil || e.core == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("selected-PaaS application executor is not initialized")
	}
	return e.core.Execute(ctx, request)
}

func (spec selectedPaaSApplicationSpec) validate(
	request runtimeexecutor.ExecutionRequest,
	binding LocalTargetBinding,
	authority SelectedPaaSWorkloadAuthority,
) (selectedPaaSValidatedRequest, error) {
	if len(request.RuntimeTargets) != 1 || len(request.HealthTargets) == 0 || len(request.AccessBindings) != 0 {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s selected-PaaS executor requires exactly one runtime, governed health targets, and no access binding", spec.name)
	}
	target := request.RuntimeTargets[0]
	artifact, exists := runtimeExecutorArtifactByID(request.Artifacts, firstRuntimeArtifactRef(target.ArtifactRefs))
	if !exists {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s selected-PaaS workload artifact is absent", spec.name)
	}
	instanceRef := spec.unitRef + "-node-" + binding.NodeRef
	daemonBindings := len(target.DaemonBindings)
	if spec.dockerLifecycleOwner {
		if len(target.DaemonBindings) != 1 {
			return selectedPaaSValidatedRequest{}, fmt.Errorf("%s requires exactly one approved Docker daemon binding", spec.name)
		}
		daemon := target.DaemonBindings[0]
		if daemon.Ref != "docker-default" || daemon.Engine != "docker" || daemon.SocketPath != "/var/run/docker.sock" || daemon.InstanceRef == "" {
			return selectedPaaSValidatedRequest{}, fmt.Errorf("%s daemon binding is not the approved docker-default socket", spec.name)
		}
		instanceRef += "-daemon-" + daemon.InstanceRef
		daemonBindings = 0
	}
	if target.OwnerKind != "module" || target.OwnerRef != spec.moduleRef || target.OwnerContractHash != authority.ModuleContractHash ||
		target.ProviderRef != spec.providerRef || target.ProviderContractHash != authority.ProviderContractHash ||
		target.ModuleRef != spec.moduleRef || target.ModuleContractHash != authority.ModuleContractHash ||
		target.UnitRef != spec.unitRef || target.UnitContractHash != authority.UnitContractHash ||
		target.UnitContractHash != spec.rendererContract().ContractHash ||
		target.RuntimeKind != "container" || target.RuntimeDelivery != "selected-paas" || target.RuntimeEngine != "docker" ||
		target.WorkloadRef != spec.workloadRef || target.InstanceRef != instanceRef ||
		target.ExecutionChannelRef != binding.ExecutionChannelRef ||
		!slices.Equal(target.SiteRefs, []string{binding.SiteRef}) || !slices.Equal(target.NodeRefs, []string{binding.NodeRef}) ||
		daemonBindings != 0 || len(target.AccessCapabilities) != 0 || len(target.AccessBindingRefs) != 0 ||
		len(target.BackupTargetCapabilities) != 0 || len(target.BackupTargetBindingRefs) != 0 ||
		!slices.Equal(target.ArtifactRefs, []string{artifact.ID}) {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("runtime target is not the exact bound %s selected-PaaS contract", spec.name)
	}
	adapterArtifacts, err := validateSelectedPaaSRuntimeAdapter(target.RuntimeAdapter, request.Artifacts, authority.RuntimeAdapter)
	if err != nil {
		return selectedPaaSValidatedRequest{}, err
	}
	if artifact.ID != spec.artifactRef+"-instance-"+instanceRef || artifact.Kind != "native-config" ||
		artifact.Format != "json" || artifact.Mode != "0640" || artifact.OwnerKind != "render-instance" ||
		artifact.OwnerRef != instanceRef || artifact.OwnerContractHash != authority.UnitContractHash ||
		artifact.ProviderRef != spec.providerRef || artifact.ProviderContractHash != authority.ProviderContractHash ||
		artifact.ModuleRef != spec.moduleRef || artifact.ModuleContractHash != authority.ModuleContractHash ||
		artifact.UnitRef != spec.unitRef || artifact.UnitContractHash != authority.UnitContractHash ||
		artifact.InstanceRef != instanceRef || artifact.OutputRef != spec.outputRef ||
		!slices.Equal(artifact.SiteRefs, target.SiteRefs) || !slices.Equal(artifact.NodeRefs, target.NodeRefs) ||
		len(artifact.Content) == 0 || len(artifact.Content) > selectedPaaSApplicationMaxBytes {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("artifact is not the exact target-bound %s workload bundle", spec.name)
	}
	sum := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s artifact digest does not match immutable content", spec.name)
	}
	identity, err := spec.parse(artifact.Content)
	if err != nil {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("validate closed %s workload bundle: %w", spec.name, err)
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(artifact.Content)
	if err != nil {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("validate %s workload delivery envelope: %w", spec.name, err)
	}
	entry, found := standaloneApplicationComponent(bundle.Components, bundle.EntryComponent)
	entryComponent := spec.unitRef
	if spec.entryComponent != "" {
		entryComponent = spec.entryComponent
	}
	expectedEntryHealthKind := "http"
	if spec.healthKind == "tcp" && bundle.Route.ID == "" {
		expectedEntryHealthKind = "command"
	}
	if identity.workloadRef != target.WorkloadRef || identity.moduleRef != target.ModuleRef ||
		identity.siteRef != binding.SiteRef || identity.nodeRef != binding.NodeRef || identity.instanceRef != instanceRef ||
		bundle.WorkloadRef != identity.workloadRef || bundle.ModuleRef != identity.moduleRef ||
		bundle.SiteRef != identity.siteRef || bundle.NodeRef != identity.nodeRef || bundle.InstanceRef != identity.instanceRef ||
		!found || entry.ID != entryComponent || entry.HealthKind != expectedEntryHealthKind ||
		target.ImageRef != entry.ImageRef || target.ImageDigest != entry.ImageDigest {
		return selectedPaaSValidatedRequest{}, fmt.Errorf("%s workload bundle differs from the authorized runtime target", spec.name)
	}
	if err := spec.validateHealth(request.HealthTargets, target, authority, bundle.Route, entry); err != nil {
		return selectedPaaSValidatedRequest{}, err
	}
	deployment := SelectedPaaSWorkloadDeployment{
		WorkloadRef: bundle.WorkloadRef, ModuleRef: bundle.ModuleRef, UnitRef: target.UnitRef,
		Release: bundle.Release, SiteRef: bundle.SiteRef, NodeRef: bundle.NodeRef,
		InstanceRef: bundle.InstanceRef, ExecutionChannelRef: binding.ExecutionChannelRef,
		ArtifactRef: artifact.ID, ArtifactDigest: artifact.Digest, Bundle: append([]byte(nil), artifact.Content...),
		Route:          bundle.Route,
		RuntimeAdapter: *target.RuntimeAdapter, AdapterArtifacts: adapterArtifacts,
	}
	return selectedPaaSValidatedRequest{
		target: target, health: append([]runtimeexecutor.HealthTarget(nil), request.HealthTargets...), deployment: deployment,
		validateObservation: func(observation SelectedPaaSWorkloadObservation) error {
			return ValidateSelectedPaaSWorkloadObservation(deployment, observation)
		},
	}, nil
}

// validateSelectedPaaSApplicationObservation applies the application's own
// closed parser and HTTP status set to a runtime readback.
func validateSelectedPaaSApplicationObservation(
	application SelectedPaaSApplication,
	deployment SelectedPaaSWorkloadDeployment,
	observation SelectedPaaSWorkloadObservation,
) error {
	spec, known := selectedPaaSApplicationSpecFor(application)
	if !known {
		return errors.New("selected-PaaS application has no product-owned observation validator")
	}
	if _, err := spec.parse(deployment.Bundle); err != nil {
		return fmt.Errorf("validate %s workload observation contract: %w", spec.name, err)
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return fmt.Errorf("validate %s workload observation envelope: %w", spec.name, err)
	}
	return validateStandaloneApplicationObservation(observation, deployment, bundle, spec.expectedStatuses)
}

// validateHealth admits exactly the module postcondition and, only for a
// routed bundle, the runtime-owned backend probe of the entry component.
func (spec selectedPaaSApplicationSpec) validateHealth(
	health []runtimeexecutor.HealthTarget,
	target runtimeexecutor.RuntimeTarget,
	authority SelectedPaaSWorkloadAuthority,
	route architecturev2renderer.ApplicationDeliveryRouteDescriptor,
	entry architecturev2renderer.ApplicationDeliveryComponentDescriptor,
) error {
	moduleHealthID := "module-" + spec.moduleRef + "-" + spec.healthRef
	wantHealthKind := spec.healthKind
	if wantHealthKind == "" {
		wantHealthKind = "http"
	}
	moduleHealth := 0
	for _, requirement := range health {
		if requirement.TargetKind == "module" {
			if requirement.RequirementID != moduleHealthID || requirement.RuntimeRequirementID != "" ||
				requirement.SourceRef != spec.healthRef || requirement.ContractHash != authority.HealthContractHash ||
				requirement.Phase != "continuous" || requirement.Kind != wantHealthKind || requirement.TargetRef != spec.moduleRef ||
				requirement.Probe != nil || requirement.RouteRef != "" || requirement.BackendPoolRef != "" ||
				!slices.Equal(requirement.SiteRefs, target.SiteRefs) || !slices.Equal(requirement.NodeRefs, target.NodeRefs) {
				return fmt.Errorf("health target is not the exact %s postcondition", spec.name)
			}
			moduleHealth++
			continue
		}
		probe := requirement.Probe
		if route.ID == "" || requirement.TargetKind != "route" || requirement.RuntimeRequirementID != target.RequirementID ||
			requirement.TargetRef != route.ID || requirement.RouteRef != route.ID ||
			requirement.BackendPoolRef == "" || requirement.BackendPoolRef != route.BackendPoolRef ||
			requirement.SourceRef != moduleHealthID || requirement.Phase != "post-apply" || requirement.Kind != "http" ||
			probe == nil || probe.Protocol != "http" || probe.Port != entry.HealthPort ||
			probe.TimeoutSeconds != selectedPaaSApplicationProbeTimeoutSeconds ||
			probe.Method != "GET" || probe.FollowRedirects || probe.Path != entry.HealthPath ||
			!slices.Equal(probe.ExpectedStatuses, spec.expectedStatuses) ||
			!slices.Equal(requirement.SiteRefs, target.SiteRefs) || !slices.Equal(requirement.NodeRefs, target.NodeRefs) {
			return fmt.Errorf("route health target is not the exact runtime-owned %s backend probe", spec.name)
		}
	}
	if moduleHealth != 1 {
		return fmt.Errorf("%s request requires exactly one module health target", spec.name)
	}
	return nil
}

// gamePlatformApplicationSpec is the executor contract of an ADR-0048 Game
// platform: its Wings owns game containers through the docker-default daemon.
func gamePlatformApplicationSpec(application SelectedPaaSApplication) selectedPaaSApplicationSpec {
	slug := string(application)
	spec := selectedPaaSApplicationSpec{
		providerRef: "stackkits-" + slug, moduleRef: "stackkits-" + slug + "-runtime",
		unitRef: slug, workloadRef: "game", artifactRef: slug + "-workload-bundle",
		outputRef: "workloads/" + slug + "/bundle.json", healthRef: slug + "-panel-http", expectedStatuses: []int{200},
		dockerLifecycleOwner: true, entryComponent: "panel",
	}
	parse := architecturev2renderer.ParseCalagopusWorkloadBundle
	spec.name, spec.rendererContract = "Calagopus", architecturev2renderer.CalagopusWorkloadBundleRendererContract
	if application == SelectedPaaSApplicationPelican {
		parse = architecturev2renderer.ParsePelicanWorkloadBundle
		spec.name, spec.rendererContract = "Pelican", architecturev2renderer.PelicanWorkloadBundleRendererContract
	}
	spec.parse = func(content []byte) (selectedPaaSApplicationIdentity, error) {
		descriptor, err := parse(content)
		return selectedPaaSApplicationIdentity{
			workloadRef: descriptor.WorkloadRef, moduleRef: descriptor.ModuleRef,
			siteRef: descriptor.SiteRef, nodeRef: descriptor.NodeRef, instanceRef: descriptor.InstanceRef,
		}, err
	}
	return spec
}
