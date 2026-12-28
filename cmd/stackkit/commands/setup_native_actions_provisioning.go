package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// executeGameServerSetup creates one curated game server through the Panel
// APIs of the installed Game platform with keys derived from owner custody
// (ADR-0043, ADR-0048). The owner's EULA acceptance is part of the private
// input and never assumed.
func executeGameServerSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var credentials struct {
		Profile    string   `json:"profile"`
		Name       string   `json:"name"`
		AcceptEULA bool     `json:"acceptEula"`
		AllowList  []string `json:"allowList"`
		Password   string   `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	keys, err := gameCustodyKeys(workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	panel, err := keys.panel(client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("resolve the workload owner identity: %w", err)
	}
	result, err := panel.CreateGameServer(ctx, appsetup.GameServerRequest{
		Profile: credentials.Profile, Name: credentials.Name, AcceptEULA: credentials.AcceptEULA, AllowList: credentials.AllowList,
		Password: credentials.Password, OwnerEmail: owner.PocketID.Email, ExpectedVersion: release,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Game server %s is ready on port %d/%s; join check: %s", result.Identifier, result.Port, result.Protocol, result.Reachable)
	return nativeOwnerSetupObservation{AccountRef: result.ServerUUID, Initialized: true, AdminLoginVerified: true, OnboardingComplete: true}, nil
}

// executeComfyUIModelDownload downloads one reviewed model preset into the
// ComfyUI models volume after the owner accepted its license, refuses a
// preset the node cannot run (GPU VRAM, or host RAM on the CPU), and verifies that ComfyUI lists every file.
func executeComfyUIModelDownload(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var request struct {
		Preset        string `json:"preset"`
		AcceptLicense string `json:"acceptLicense"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &request); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	preset, err := appsetup.ResolveComfyUIModelPreset(request.Preset, request.AcceptLicense)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	vram, err := appsetup.ComfyUIDeviceVRAMGiB(ctx, client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	ram, err := appsetup.ComfyUIHostRAMGiB(ctx, client, baseURL)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	onCPU, err := appsetup.CheckComfyUIPresetFits(preset, vram, ram)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if onCPU {
		printInfo("ComfyUI runs on the CPU here: %s works, but each run takes much longer than on a GPU.", preset.Template)
	}
	for _, file := range preset.Files {
		printInfo("Downloading %s/%s (%.1f GB, %s license)", file.Folder, file.Name, float64(file.Bytes)/1e9, preset.License)
		if err := nativehost.DownloadStandaloneComposeComfyUIModel(ctx, workspace, deployment, nativehost.ComfyUIModelFile{
			Folder: file.Folder, Name: file.Name, URL: file.URL, SHA256: file.SHA256, Bytes: file.Bytes,
		}); err != nil {
			return nativeOwnerSetupObservation{}, err
		}
	}
	if err := appsetup.VerifyComfyUIModels(ctx, client, baseURL, preset); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Model preset %s is installed; open the %s workflow in ComfyUI.", preset.ID, preset.Template)
	return nativeOwnerSetupObservation{AccountRef: "preset:" + preset.ID, Initialized: true, Preparation: "model-preset-" + preset.ID}, nil
}

// executeOllamaModels lists, pulls or removes models in the node's Ollama
// through the fixed Compose exec contract. A pull is closed to the reviewed
// model table, needs the model's license accepted, fits the disk budget of the
// models volume and streams Ollama's progress; the model must be listed
// afterwards. The result is recorded as the operation (list, pull or remove).
func executeOllamaModels(ctx context.Context, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var request appsetup.OllamaModelsRequest
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &request); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	request, err := appsetup.ValidateOllamaModelsRequest(request)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	host, err := nativehost.NewStandaloneComposeOllama(ctx, workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	var progress io.Writer = os.Stderr
	if quiet || humanOutputSuppressed() {
		progress = io.Discard
	}
	result, err := appsetup.RunOllamaModels(ctx, host, request, progress)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	switch {
	case result.Skipped:
		printInfo("%s is already installed.", result.Model)
	case result.Operation == appsetup.OllamaOperationPull:
		printInfo("%s is installed.", result.Model)
	case result.Operation == appsetup.OllamaOperationRemove:
		printInfo("%s is removed.", result.Model)
	}
	for _, model := range result.Installed {
		printInfo("installed: %s (%.1f GB)", model.Name, float64(model.SizeBytes)/1e9)
	}
	return nativeOwnerSetupObservation{
		AccountRef: "ollama:" + result.Operation, Initialized: true,
		Preparation: applicationlifecycle.OllamaModelsPreparation + result.Operation,
	}, nil
}

func wikiReadBearerRef(raw []byte) (string, error) {
	if _, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-wiki-runtime", raw); err != nil {
		return "", err
	}
	descriptor, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(raw)
	if err != nil {
		return "", err
	}
	readRef := descriptor.SecretRefs["read-bearer"]
	if readRef == "" {
		return "", errors.New("Wiki workload bundle lacks the read-bearer custody reference")
	}
	return readRef, nil
}

// seedEmptyLocalWikiIfNeeded inspects the running Wiki over its admitted
// loopback HTTP boundary and seeds the canonical starter example only when the
// Wiki is an untouched empty local writer (generation 1, zero pages, zero graph
// nodes). Existing or restored Wikis are left untouched.
func seedEmptyLocalWikiIfNeeded(
	ctx context.Context,
	withHTTP func(context.Context, string, nativehost.SelectedPaaSWorkloadDeployment, func(*http.Client, string) error) error,
	workspace string,
	deployment nativehost.SelectedPaaSWorkloadDeployment,
) (bool, error) {
	readRef, err := wikiReadBearerRef(deployment.Bundle)
	if err != nil {
		return false, err
	}
	readBearer, err := localevidence.ResolveLocalSecretMaterial(workspace, readRef)
	if err != nil {
		return false, errors.New("Wiki read-bearer custody is unavailable")
	}
	defer clear(readBearer)

	var inspection appsetup.WikiStarterInspection
	if err := withHTTP(ctx, workspace, deployment, func(client *http.Client, baseURL string) error {
		var inspectErr error
		inspection, inspectErr = appsetup.InspectWikiForStarterSeed(ctx, client, baseURL, readBearer)
		return inspectErr
	}); err != nil {
		return false, err
	}
	if !inspection.NeedsSeed {
		return false, nil
	}
	starterFiles, _, err := appsetup.BuildWikiStarterBundle(
		inspection.SpaceID, inspection.WriterID, deployment.SiteRef, deployment.NodeRef, time.Now().UTC(),
	)
	if err != nil {
		return false, err
	}
	if err := nativehost.SeedStandaloneComposeWikiStarter(
		ctx, workspace, deployment, inspection.SpaceID, inspection.WriterID, starterFiles,
	); err != nil {
		return false, err
	}
	return true, nil
}
