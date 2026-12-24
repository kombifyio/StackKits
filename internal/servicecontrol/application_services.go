package servicecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/dataprofilev1"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// applicationComposeAdapter controls one selected application workload that
// the standalone-compose runtime adapter materialized under
// .stackkit/runtime/applications/stackkit-<workload>-<node>.
const applicationComposeAdapter = "application-compose"

const standaloneComposeRuntimeAdapter = "standalone-compose"

// servicePlanProjection is the bounded ResolvedPlan view service control
// needs: declared core controls plus the selected application workloads.
type servicePlanProjection struct {
	PlanHash    string `json:"planHash"`
	DataProfile string `json:"dataProfile"`
	Modules     []struct {
		ID              string              `json:"id"`
		ServiceControls []serviceDefinition `json:"serviceControls"`
		Runtime         struct {
			Components []struct {
				ID               string `json:"id"`
				Lifecycle        string `json:"lifecycle"`
				EnabledBySetting string `json:"enabledBySetting"`
			} `json:"components"`
		} `json:"runtime"`
		RenderUnits []struct {
			Values map[string]json.RawMessage `json:"values"`
		} `json:"renderUnits"`
	} `json:"modules"`
	Workloads []struct {
		ID          string   `json:"id"`
		SiteRefs    []string `json:"siteRefs"`
		NodeRefs    []string `json:"nodeRefs"`
		Alternative struct {
			ModuleRef string `json:"moduleRef"`
			Route     struct {
				ServiceRef string `json:"serviceRef"`
			} `json:"route"`
			Runtime struct {
				Adapter struct {
					ID string `json:"id"`
				} `json:"adapter"`
			} `json:"runtime"`
		} `json:"alternative"`
	} `json:"workloads"`
}

// applicationServiceControls derives one owner-controllable service per
// selected standalone-compose application workload, keyed by the workload
// (for example "ai"). The service covers every daemon component of the
// workload's CUE runtime graph, so stopping it quiesces all writers of the
// workload's volumes. Workload services are never critical control-plane
// services. A key or endpoint already declared by a module keeps its declared
// control.
func (p servicePlanProjection) applicationServiceControls(declared []serviceDefinition) []serviceDefinition {
	taken := map[string]struct{}{}
	for _, definition := range declared {
		taken["key\x00"+definition.Key] = struct{}{}
		taken["ref\x00"+definition.ServiceRef] = struct{}{}
	}
	result := make([]serviceDefinition, 0)
	for _, workload := range p.Workloads {
		adapterID := workload.Alternative.Runtime.Adapter.ID
		if (adapterID != standaloneComposeRuntimeAdapter && adapterID != "coolify") || len(workload.NodeRefs) != 1 {
			continue
		}
		serviceRef := workload.Alternative.Route.ServiceRef
		if serviceRef == "" {
			serviceRef = workload.ID
		}
		if _, exists := taken["key\x00"+workload.ID]; exists {
			continue
		}
		if _, exists := taken["ref\x00"+serviceRef]; exists {
			continue
		}
		components := []string{}
		for _, module := range p.Modules {
			if module.ID != workload.Alternative.ModuleRef {
				continue
			}
			for _, component := range module.Runtime.Components {
				if component.Lifecycle != "daemon" {
					continue
				}
				if component.EnabledBySetting == engine.HomeAssistantLANDiscoverySettingRef {
					if len(workload.SiteRefs) != 1 || !homeAssistantLANHelperRuns(module.RenderUnits, workload.SiteRefs[0], p.DataProfile) {
						continue
					}
				} else if component.EnabledBySetting != "" && !moduleSettingOn(module.RenderUnits, component.EnabledBySetting) {
					continue
				}
				components = append(components, component.ID)
			}
		}
		if len(components) == 0 {
			continue
		}
		taken["key\x00"+workload.ID] = struct{}{}
		taken["ref\x00"+serviceRef] = struct{}{}
		controlAdapter := applicationComposeAdapter
		if adapterID == "coolify" {
			controlAdapter = adapterID
		}
		actions := []string{ActionLogs, ActionRestart, ActionStart, ActionStop}
		result = append(result, serviceDefinition{
			ModuleID: workload.Alternative.ModuleRef,
			Key:      workload.ID, ServiceRef: serviceRef, Adapter: controlAdapter,
			RuntimeRef: workload.ID + "-" + workload.NodeRefs[0], ComponentRefs: components,
			AllowedActions: actions,
		})
	}
	return result
}

// homeAssistantLANHelperRuns reads the one optional component that is on while
// nobody set its switch, by the rule its renderer applies.
func homeAssistantLANHelperRuns(units []struct {
	Values map[string]json.RawMessage `json:"values"`
}, siteRef, dataProfile string) bool {
	set := false
	var route struct {
		CoreModuleRef string `json:"coreModuleRef"`
	}
	for _, unit := range units {
		if _, present := unit.Values[engine.HomeAssistantLANDiscoverySettingRef]; present {
			set = true
		}
		if raw, routed := unit.Values["delivery-route"]; routed && json.Unmarshal(raw, &route) != nil {
			return false
		}
	}
	return resolvedplan.HomeAssistantLANHelperRuns(set, moduleSettingOn(units, engine.HomeAssistantLANDiscoverySettingRef),
		route.CoreModuleRef, siteRef, dataProfile == dataprofile.FullLocal)
}

// moduleSettingOn reports whether the owner turned the setting on. It says
// nothing about a switch nobody set.
func moduleSettingOn(units []struct {
	Values map[string]json.RawMessage `json:"values"`
}, setting string) bool {
	for _, unit := range units {
		raw, set := unit.Values[setting]
		if !set {
			continue
		}
		var on bool
		if json.Unmarshal(raw, &on) == nil && on {
			return true
		}
		if setting == engine.HomeAssistantHomeKitSettingRef {
			var ip string
			if json.Unmarshal(raw, &ip) == nil && engine.ValidHomeKitLANIP(ip) {
				return true
			}
		}
	}
	return false
}

func applicationComposeDirectory(workspace, runtimeRef string) string {
	return filepath.Join(workspace, ".stackkit", "runtime", "applications", "stackkit-"+runtimeRef)
}

func applicationComposePath(workspace, runtimeRef string) string {
	return filepath.Join(applicationComposeDirectory(workspace, runtimeRef), "compose.yaml")
}

// runApplicationCompose runs one bounded Compose command against the
// adapter-owned application project, with the project's own env file.
func runApplicationCompose(ctx context.Context, request runtimeCommandRequest) (runtimeCommandOutput, error) {
	directory, workspace, err := applicationComposeBounds(request)
	if err != nil {
		return runtimeCommandOutput{}, err
	}
	if err := deploymentcontract.RequireComposeWorkloadOwner(workspace, filepath.Base(directory)); err != nil {
		return runtimeCommandOutput{}, &Error{ReasonCode: "workload_manager_conflict", Message: err.Error()}
	}
	return runBoundedCompose(ctx, request, directory, "stackkit-"+request.RuntimeRef)
}

// applicationComposeBounds proves the request names the adapter-owned
// application directory and returns that directory and its workspace.
func applicationComposeBounds(request runtimeCommandRequest) (directory, workspace string, err error) {
	directory = filepath.Dir(request.ComposePath)
	if filepath.Base(request.ComposePath) != "compose.yaml" || filepath.Base(directory) != "stackkit-"+request.RuntimeRef ||
		filepath.Base(filepath.Dir(directory)) != "applications" {
		return "", "", errors.New("service control rejected an unbounded application runtime")
	}
	return directory, filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(directory)))), nil
}

// runBoundedCompose runs one finite Compose command on the named project with
// the application directory's env file and recipe.
func runBoundedCompose(ctx context.Context, request runtimeCommandRequest, directory, project string) (runtimeCommandOutput, error) {
	prefix := []string{"compose", "--project-name", project, "--env-file", filepath.Join(directory, ".env"), "-f", request.ComposePath}
	command := exec.CommandContext(ctx, "docker", append(prefix, request.Args...)...) //nolint:gosec // finite arguments validated by the caller
	command.Dir = directory
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	output, err := command.CombinedOutput()
	if err != nil {
		return runtimeCommandOutput{}, fmt.Errorf("docker compose: %s", logging.RedactText(string(output)))
	}
	return runtimeCommandOutput{Bytes: output}, nil
}
