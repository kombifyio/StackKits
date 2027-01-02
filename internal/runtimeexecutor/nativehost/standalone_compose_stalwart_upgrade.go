package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"gopkg.in/yaml.v3"
)

const (
	stalwartMajorMigrationUnqualified  = "stalwart_major_migration_unqualified"
	stalwartExistingDataVersionUnknown = "stalwart_existing_data_version_unknown"

	stalwartImagePrefix   = "docker.io/stalwartlabs/stalwart:"
	stalwartService       = "stalwart"
	stalwartDataVolume    = "stalwart-data"
	stalwartDataTarget    = "/var/lib/stalwart"
	stalwartProjectPrefix = "stackkit-mail-server-"
)

// StalwartApplySafetyError is the actionable refusal emitted before Apply can
// mutate identity custody, runtime files, or containers of a Mail workload.
// Stalwart 1.x stops when it finds a store created before 1.0. The copy into a
// new empty store is stalwart-migrate, which this hold does not run.
type StalwartApplySafetyError struct {
	reason string
}

func (e *StalwartApplySafetyError) Error() string {
	if e != nil && e.reason == stalwartMajorMigrationUnqualified {
		return "Stalwart Apply refused an unqualified major-version transition"
	}
	return "Stalwart Apply cannot establish the existing data version"
}

// ActionableError projects the stable recovery contract used by CLI and MCP
// machine output without exposing Docker output or runtime file contents.
func (e *StalwartApplySafetyError) ActionableError() actionableerror.Contract {
	reason := stalwartExistingDataVersionUnknown
	message := "StackKits found existing Stalwart data but cannot prove its governed runtime version."
	guidance := []string{
		"Restore the matching StackKits workspace and runtime custody for this Mail installation, then retry.",
		"If the data belongs to a backup, use the full stopped restore flow with its matching runtime version.",
	}
	if e != nil && e.reason == stalwartMajorMigrationUnqualified {
		reason = stalwartMajorMigrationUnqualified
		message = "StackKits blocked a Stalwart major-version transition before changing identity, runtime files, or containers. The existing Mail runtime keeps its current version."
		guidance = []string{
			"Keep the current Stalwart runtime. Version 1.x cannot open a store created before 1.0.",
			"Copy that store with stalwart-migrate 1.2.0 or later into a new empty directory. Stop the old server only for the final copy. The tool never writes the source.",
			"Do not point the v1.4.0 image at /var/lib/stalwart of a 0.16 home.",
		}
	}
	return actionableerror.New("stackkit_command_denied", reason, message, guidance, false)
}

func stalwartSafetyError(reason string) error {
	return &StalwartApplySafetyError{reason: reason}
}

// requireStalwartApplySafety admits a fresh install or a same-major reapply.
// Existing data with missing custody and every major transition fail closed. A
// restored home brings the Compose file and so the version of its data.
func (o *osStandaloneComposeWorkloadOperations) requireStalwartApplySafety(
	ctx context.Context,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) error {
	if bundle.ModuleRef != standaloneComposeMailNodeModuleRef {
		return nil
	}
	target, ok := standaloneComposeComponent(bundle.Components, bundle.EntryComponent)
	if !ok || target.ID != stalwartService {
		return stalwartSafetyError(stalwartExistingDataVersionUnknown)
	}
	targetMajor, err := stalwartImageMajor(target.ImageRef)
	if err != nil {
		return stalwartSafetyError(stalwartExistingDataVersionUnknown)
	}
	project := "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
	if !validStalwartProject(project) {
		return stalwartSafetyError(stalwartExistingDataVersionUnknown)
	}
	directory := filepath.Join(o.workspaceRoot, ".stackkit", "runtime", "applications", project)
	currentImage, persisted, err := readPersistedStalwartRuntime(directory, project)
	if err != nil {
		return stalwartSafetyError(stalwartExistingDataVersionUnknown)
	}
	if persisted {
		verify := o.verifyPersistedStalwartRuntime
		if standaloneComposeRuntimeRestored(directory) {
			verify = o.verifyRestoredStalwartRuntime
		}
		if err := verify(ctx, directory, project, currentImage); err != nil {
			return stalwartSafetyError(stalwartExistingDataVersionUnknown)
		}
		currentMajor, err := stalwartImageMajor(currentImage)
		if err != nil {
			return stalwartSafetyError(stalwartExistingDataVersionUnknown)
		}
		if currentMajor != targetMajor {
			return stalwartSafetyError(stalwartMajorMigrationUnqualified)
		}
		return nil
	}

	present, err := o.discoverUncustodiedStalwart(ctx, project)
	if err != nil || present {
		return stalwartSafetyError(stalwartExistingDataVersionUnknown)
	}
	return nil
}

func readPersistedStalwartRuntime(directory, project string) (string, bool, error) {
	info, err := os.Lstat(directory)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", false, errors.New("Stalwart runtime custody is unavailable")
	}
	if standaloneComposeRuntimeCustodyAbsent(directory) {
		return "", false, nil
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Close() }()
	compose, composeInfo, err := tx.ReadStableBounded("compose.yaml", standaloneComposeOutputMax)
	if err != nil || composeInfo == nil || !composeInfo.Mode().IsRegular() || composeInfo.Mode()&os.ModeSymlink != 0 {
		return "", false, errors.New("Stalwart Compose custody is unavailable")
	}
	if !standaloneComposeRuntimeRestored(directory) {
		_, envInfo, err := tx.ReadStableBounded(standaloneComposeEnvFile, standaloneComposeOutputMax)
		if err != nil || envInfo == nil || !envInfo.Mode().IsRegular() || envInfo.Mode()&os.ModeSymlink != 0 {
			return "", false, errors.New("the Stalwart environment custody is unavailable")
		}
	}
	var document standaloneComposeDocument
	decoder := yaml.NewDecoder(bytes.NewReader(compose))
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); err != nil || document.Name != project || len(document.Services) != 1 {
		return "", false, errors.New("Stalwart Compose custody differs from its project identity")
	}
	service, ok := document.Services[stalwartService]
	if !ok || !stalwartServiceMountsData(service.Volumes) {
		return "", false, errors.New("Stalwart Compose custody lacks its data store")
	}
	if _, ok := document.Volumes[stalwartDataVolume]; !ok {
		return "", false, errors.New("Stalwart Compose custody lacks its data volume")
	}
	if _, err := stalwartImageMajor(service.Image); err != nil {
		return "", false, err
	}
	return service.Image, true, nil
}

func stalwartServiceMountsData(volumes []any) bool {
	for _, raw := range volumes {
		switch mount := raw.(type) {
		case string:
			parts := strings.Split(mount, ":")
			if len(parts) >= 2 && parts[0] == stalwartDataVolume && parts[1] == stalwartDataTarget {
				return true
			}
		case map[string]any:
			if mount["type"] == "volume" && mount["source"] == stalwartDataVolume && mount["target"] == stalwartDataTarget {
				return true
			}
		}
	}
	return false
}

func (o *osStandaloneComposeWorkloadOperations) verifyPersistedStalwartRuntime(
	ctx context.Context,
	directory, project, image string,
) error {
	probe := standaloneComposeProject{name: project, directory: directory}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(probe, "ps"), directory)
	if err != nil {
		return err
	}
	statuses, err := parseStandaloneComposeStatusesAllowingEmpty(raw)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		// Persisted runtime authority still proves this is existing data; an
		// absent stopped container must never turn it into a fresh install.
		return nil
	}
	status, ok := statuses[stalwartService]
	if !ok || len(statuses) != 1 || status.Image != image {
		return errors.New("Stalwart container differs from persisted runtime custody")
	}
	labels := standaloneComposeCSVMap(status.Labels)
	if labels["com.docker.compose.project"] != project || labels["com.docker.compose.service"] != stalwartService {
		return errors.New("Stalwart container labels differ from persisted runtime custody")
	}
	return nil
}

// verifyRestoredStalwartRuntime admits the restored Compose file as the version
// of the data only while no Stalwart of the project exists here.
func (o *osStandaloneComposeWorkloadOperations) verifyRestoredStalwartRuntime(ctx context.Context, _, project, _ string) error {
	raw, err := o.runner.Run(ctx, stalwartContainerDiscoveryArgs(project), o.workspaceRoot)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		return errors.New("a Stalwart server ran here without its environment custody")
	}
	return nil
}

func (o *osStandaloneComposeWorkloadOperations) discoverUncustodiedStalwart(ctx context.Context, project string) (bool, error) {
	raw, err := o.runner.Run(ctx, stalwartContainerDiscoveryArgs(project), o.workspaceRoot)
	if err != nil {
		return false, err
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := validateStalwartContainerDiscovery(raw, project); err != nil {
			return false, err
		}
		return true, nil
	}
	raw, err = o.runner.Run(ctx, stalwartVolumeDiscoveryArgs(project), o.workspaceRoot)
	if err != nil {
		return false, err
	}
	return validateStalwartVolumeDiscovery(raw, project)
}

func stalwartContainerDiscoveryArgs(project string) []string {
	return []string{
		"container", "ls", "--all",
		"--filter", "label=com.docker.compose.project=" + project,
		"--filter", "label=com.docker.compose.service=" + stalwartService,
		"--format", "{{json .}}",
	}
}

func stalwartVolumeDiscoveryArgs(project string) []string {
	return []string{
		"volume", "ls", "--filter", "name=^" + project + "_" + stalwartDataVolume + "$", "--format", "{{.Name}}",
	}
}

func validStalwartDiscoveryQuery(args []string) bool {
	if len(args) == 9 && args[0] == "container" && args[1] == "ls" && args[2] == "--all" &&
		args[3] == "--filter" && strings.HasPrefix(args[4], "label=com.docker.compose.project=") &&
		args[5] == "--filter" && args[6] == "label=com.docker.compose.service="+stalwartService &&
		args[7] == "--format" && args[8] == "{{json .}}" {
		project := strings.TrimPrefix(args[4], "label=com.docker.compose.project=")
		return validStalwartProject(project)
	}
	if len(args) == 6 && args[0] == "volume" && args[1] == "ls" && args[2] == "--filter" &&
		strings.HasPrefix(args[3], "name=^") && strings.HasSuffix(args[3], "_"+stalwartDataVolume+"$") &&
		args[4] == "--format" && args[5] == "{{.Name}}" {
		project := strings.TrimSuffix(strings.TrimPrefix(args[3], "name=^"), "_"+stalwartDataVolume+"$")
		return validStalwartProject(project)
	}
	return false
}

func validStalwartProject(project string) bool {
	if !strings.HasPrefix(project, stalwartProjectPrefix) || len(project) > 128 {
		return false
	}
	for _, value := range project {
		if (value < 'a' || value > 'z') && (value < '0' || value > '9') && value != '-' {
			return false
		}
	}
	return true
}

func validateStalwartContainerDiscovery(raw []byte, project string) error {
	lines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	if len(lines) != 1 {
		return errors.New("Stalwart discovery returned multiple containers")
	}
	var result struct {
		ID     string `json:"ID"`
		Image  string `json:"Image"`
		Labels string `json:"Labels"`
	}
	if err := json.Unmarshal(lines[0], &result); err != nil || strings.TrimSpace(result.ID) == "" {
		return errors.New("Stalwart container discovery is malformed")
	}
	if _, err := stalwartImageMajor(result.Image); err != nil {
		return errors.New("Stalwart container image is not governed")
	}
	labels := standaloneComposeCSVMap(result.Labels)
	if labels["com.docker.compose.project"] != project || labels["com.docker.compose.service"] != stalwartService {
		return errors.New("Stalwart container discovery labels differ")
	}
	return nil
}

func validateStalwartVolumeDiscovery(raw []byte, project string) (bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return false, nil
	}
	if strings.ContainsAny(trimmed, "\r\n") || trimmed != project+"_"+stalwartDataVolume {
		return false, errors.New("Stalwart data volume discovery is malformed")
	}
	return true, nil
}

// stalwartImageMajor reads the major release of a governed Stalwart image
// reference, docker.io/stalwartlabs/stalwart:vMAJOR.MINOR.PATCH[@digest].
// Major 0 is the v0.16 line and is a real governed release.
func stalwartImageMajor(image string) (int, error) {
	if !strings.HasPrefix(image, stalwartImagePrefix) {
		return 0, errors.New("Stalwart image repository is not governed")
	}
	version := strings.TrimPrefix(image, stalwartImagePrefix)
	if tag, _, found := strings.Cut(version, "@"); found {
		version = tag
	}
	numeric, ok := strings.CutPrefix(version, "v")
	if !ok {
		return 0, fmt.Errorf("Stalwart image tag %q has no governed release version", version)
	}
	majorText, rest, found := strings.Cut(numeric, ".")
	if !found || majorText == "" || rest == "" {
		return 0, fmt.Errorf("Stalwart image tag %q has no governed major version", version)
	}
	for _, value := range numeric {
		if (value < '0' || value > '9') && value != '.' {
			return 0, fmt.Errorf("Stalwart image tag %q is not numeric", version)
		}
	}
	major, err := strconv.Atoi(majorText)
	if err != nil || major < 0 {
		return 0, fmt.Errorf("Stalwart image tag %q has no governed major version", version)
	}
	return major, nil
}
