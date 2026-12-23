package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer/assets"
)

// Private AI image and video (docs/use-case-expansion/ai-agents.md): ComfyUI
// on the node's GPU, or on the CPU when no accelerator profile is selected. ComfyUI has no sign-in of its own and custom nodes run
// arbitrary Python, so the governed runtime never loads ComfyUI-Manager or
// any custom node, has no paid API nodes unless the owner turns the
// comfyui-api-nodes setting on, and is reached only
// behind the kit's login on a private route. Model weights are never part of
// the bundle: the owner downloads a preset with `stackkit setup`.
const (
	comfyUIWorkloadModuleID = "stackkits-comfyui-runtime"
	comfyUIPort             = 8188
	comfyUICPUFlag          = "--cpu"
	// ComfyUIAPINodesSetting is the owner opt-in for ComfyUI's built-in API
	// nodes (external paid providers through the owner's own Comfy.org
	// account, signed in inside ComfyUI). Off by default; StackKits stores no
	// credential. On removes only comfyUIDisableAPINodesFlag.
	ComfyUIAPINodesSetting     = "comfyui-api-nodes"
	comfyUIDisableAPINodesFlag = "--disable-api-nodes"

	// ComfyUIModelFetchScriptPath is the governed script `stackkit setup
	// ai-image-video` runs through the fixed Compose exec contract to
	// download and verify one model file of an owner-approved preset.
	ComfyUIModelFetchScriptPath = "/opt/ComfyUI/user/stackkit/fetch_model.py"
	// comfyUIWorkflowDir is the default user's workflow directory that the
	// ComfyUI workflow browser lists.
	comfyUIWorkflowDir = "/opt/ComfyUI/user/default/workflows"
)

var (
	comfyUIFetchModelScript = assets.Read("comfyui/fetch_model.py")
)

// comfyUIConfigFiles are the governed read-only files: the reviewed workflow
// templates and the model download script. None carries a secret.
func comfyUIConfigFiles() []selectedPaaSConfigFile {
	files := []selectedPaaSConfigFile{{Path: ComfyUIModelFetchScriptPath, Body: comfyUIFetchModelScript}}
	for _, name := range assets.ComfyUIWorkflows() {
		files = append(files, selectedPaaSConfigFile{Path: comfyUIWorkflowDir + "/" + path.Base(name), Body: assets.Read(name)})
	}
	return files
}

// comfyUIAssetsDigest binds the renderer contract to the exact governed
// files, so any edit to them changes the CUE-declared contract hash.
func comfyUIAssetsDigest() string {
	digest := sha256.New()
	for _, file := range comfyUIConfigFiles() {
		digest.Write([]byte(file.Path + "\x00" + file.Body + "\x00"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func comfyUIWorkloadRendererSchema() string {
	return `stackkit.workload-bundle/v2|ComfyUIWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:comfyui|accelerator:optional-cpu|egress:owner-model-download,optional-api-nodes|optional:api-nodes:comfyui-api-nodes-setting:owner-signed-in-external-providers|volumes:user,input,output,models|custom-nodes:disabled|governed-files:sha256:` +
		comfyUIAssetsDigest() + `|release:` + comfyuiRelease + `|secret-material:not-included|peer:ai/private-ai-internal|stop-signal:SIGINT`
}

// comfyUIComponent is the one governed ComfyUI component without its GPU
// grant. Its volumes follow the catalog's storage allocation: workflows,
// uploads and outputs are backed up; models are re-downloadable.
func comfyUIComponent() (selectedPaaSRuntimeComponent, error) {
	command, err := pinnedStringListClone(comfyuiCommandJSON)
	if err != nil {
		return selectedPaaSRuntimeComponent{}, err
	}
	return selectedPaaSRuntimeComponent{
		ID: "comfyui", Role: "application", Lifecycle: "daemon", Egress: true,
		// python main.py as PID 1 ignores SIGTERM, handles SIGINT as
		// KeyboardInterrupt and shuts down in ~2 s (measured 2026-09-28 on the
		// pinned image).
		StopSignal: "SIGINT",
		Image:      selectedPaaSRuntimeImage{Ref: comfyuiImageRef, Digest: comfyuiImageDigest},
		DependsOn:  []string{}, NetworkRefs: []string{"comfyui-internal"},
		Command: command,
		Volumes: []selectedPaaSRuntimeVolume{
			{ID: "user", Target: "/opt/ComfyUI/user", Class: "persistent", Backup: true},
			{ID: "input", Target: "/opt/ComfyUI/input", Class: "persistent", Backup: true},
			{ID: "output", Target: "/opt/ComfyUI/output", Class: "persistent", Backup: true},
			{ID: "models", Target: "/opt/ComfyUI/models", Class: "persistent"},
		},
		Health:       selectedPaaSRuntimeHealth{Kind: "http", Path: "/system_stats", Port: comfyUIPort},
		Resources:    &selectedPaaSRuntimeLimits{MemoryLimit: "28g", MemoryReservation: "2g"},
		PeerNetworks: []selectedPaaSPeerNetwork{{WorkloadRef: "ai", NetworkRef: "private-ai-internal"}},
	}, nil
}

// validateComfyUIRuntimeComponents admits exactly the governed component as
// the plan declares it: no GPU grant, API nodes disabled, no CPU flag.
func validateComfyUIRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	expected, err := comfyUIComponent()
	if err != nil {
		return wrap(ErrInvalidPlan, path, "decode governed ComfyUI command", err)
	}
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "ComfyUI runtime graph differs from the closed "+comfyuiRelease+" contract")
	}
	actual := components[0]
	if err := validatePeerNetworks(comfyUIWorkloadModuleID, actual, path); err != nil {
		return err
	}
	// The plan orders volumes by its own rule; the set is what is governed.
	byID := func(a, b selectedPaaSRuntimeVolume) int { return strings.Compare(a.ID, b.ID) }
	actual.Volumes = slices.SortedFunc(slices.Values(actual.Volumes), byID)
	expected.Volumes = slices.SortedFunc(slices.Values(expected.Volumes), byID)
	if !reflect.DeepEqual(actual, expected) {
		return fail(ErrInvalidPlan, path, "ComfyUI runtime graph differs from the closed "+comfyuiRelease+" contract")
	}
	return nil
}

// admitComfyUIRuntime admits either the NVIDIA grant or the CPU runtime and
// the owner's API-node choice, and returns the component to its plan form.
func admitComfyUIRuntime(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "ComfyUI runtime graph differs from the closed "+comfyuiRelease+" contract")
	}
	base, err := pinnedStringListClone(comfyuiCommandJSON)
	if err != nil {
		return wrap(ErrInvalidPlan, path, "decode governed ComfyUI command", err)
	}
	component := &components[0]
	grant := component.Accelerator
	if grant != nil && (grant.Vendor != "nvidia" || grant.Access != "cdi" || grant.Profile == "") {
		return fail(ErrInvalidPlan, path+".accelerator", "ComfyUI admits only its NVIDIA accelerator grant or none (CPU)")
	}
	command := base
	if !slices.Contains(component.Command, comfyUIDisableAPINodesFlag) {
		command = slices.DeleteFunc(slices.Clone(command), func(arg string) bool { return arg == comfyUIDisableAPINodesFlag })
	}
	if grant == nil {
		command = append(slices.Clone(command), comfyUICPUFlag)
	}
	if !slices.Equal(component.Command, command) {
		return fail(ErrInvalidPlan, path, "ComfyUI runtime graph differs from the closed "+comfyuiRelease+" contract")
	}
	component.Command, component.Accelerator = base, nil
	return nil
}

func comfyUIWorkload() governedWorkload {
	return governedWorkload{
		kind: "ComfyUIWorkloadBundle", name: "ComfyUI", slug: "comfyui", workloadRef: "ai-image-video",
		release: comfyuiRelease, imageRef: comfyuiImageRef, imageDigest: comfyuiImageDigest, schema: comfyUIWorkloadRendererSchema(),
		endpoint:    governedWorkloadEndpoint{port: comfyUIPort, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		private:     true,
		configFiles: comfyUIConfigFiles,
		inputs:      governedSettingInputs(ComfyUIAPINodesSetting),
		components:  validateComfyUIRuntimeComponents,
		materialize: func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			apiNodes := false
			if raw, set := inputs.settings[ComfyUIAPINodesSetting]; set && json.Unmarshal(raw, &apiNodes) != nil {
				return fail(ErrInvalidPlan, path+".inputs."+ComfyUIAPINodesSetting, "must be a boolean")
			}
			// Without a selected accelerator profile ComfyUI runs on the CPU
			// (owner decision 2026-09-27: the core AI components run on every
			// supported host).
			accelerator, selected := unit.ModuleAccelerator()
			if selected {
				components, err := applyModuleAccelerator(comfyUIWorkloadModuleID, bundle.Components, accelerator, path+".acceleratorProfile")
				if err != nil {
					return err
				}
				bundle.Components = components
			}
			component := &bundle.Components[0]
			if apiNodes {
				component.Command = slices.DeleteFunc(slices.Clone(component.Command), func(arg string) bool { return arg == comfyUIDisableAPINodesFlag })
			}
			if !selected {
				component.Command = append(slices.Clone(component.Command), comfyUICPUFlag)
			}
			rendered := cloneWorkloadComponents(bundle.Components)
			if err := admitComfyUIRuntime(rendered, path+".runtime.components"); err != nil {
				return err
			}
			return validateComfyUIRuntimeComponents(rendered, path+".runtime.components")
		},
		rendered: func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
			return admitComfyUIRuntime(components, path+".components")
		},
	}.closed()
}

func ParseComfyUIWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return comfyUIWorkload().parse(data)
}

func init() { registerGovernedApplication(comfyUIWorkload) }
