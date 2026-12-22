package deploymentcontract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

var (
	hostDeploymentComponentPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	hostDeploymentContainerIDPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hostDeploymentProjectPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,125}$`)
	hostDeploymentLogicalVolumePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// HostDeployment is the node's custody of the platform identity for the same
// generated Compose project. It contains no credential or application data.
type HostDeployment struct {
	APIVersion     string `json:"apiVersion"`
	WorkloadRef    string `json:"workloadRef"`
	InstanceRef    string `json:"instanceRef"`
	ArtifactDigest string `json:"artifactDigest"`
	SiteRef        string `json:"siteRef"`
	NodeRef        string `json:"nodeRef"`
	ServerID       string `json:"serverId"`
	RecipeDigest   string `json:"recipeDigest,omitempty"`
	// ActivationSourceIDs witnesses the runtime before an asynchronous restart.
	// It is present only while that exact Coolify activation is unsettled.
	ActivationSourceIDs map[string]string                        `json:"activationSourceIds,omitempty"`
	Deployment          DeploymentRef                            `json:"deployment"`
	Manager             string                                   `json:"manager,omitempty"`
	PlanBinding         *HostManagerPlanBinding                  `json:"planBinding,omitempty"`
	Signature           *localevidence.OwnerPolicyStateSignature `json:"signature,omitempty"`
}

// HostManagerPlanBinding authorizes control of the exact applied workload. It is signed as part of the existing node custody.
type HostManagerPlanBinding struct {
	SourceDigest        string            `json:"sourceDigest,omitempty"`
	VolumeNames         map[string]string `json:"volumeNames,omitempty"`
	PlanHash            string            `json:"planHash"`
	ApplyResultHash     string            `json:"applyResultHash"`
	ServiceContractHash string            `json:"serviceContractHash"`
	ServiceKey          string            `json:"serviceKey"`
	RuntimeRef          string            `json:"runtimeRef"`
	SourceAdapter       string            `json:"sourceAdapter"`
	ArtifactDigest      string            `json:"artifactDigest"`
}

func HostDeploymentManager(state HostDeployment) string {
	if state.Manager != "" {
		return state.Manager
	}
	return state.Deployment.Platform
}

func RequireHostDeploymentManager(state HostDeployment, manager string) error {
	if HostDeploymentManager(state) != manager {
		return fmt.Errorf("workload manager is %q, not %q", HostDeploymentManager(state), manager)
	}
	return nil
}

const hostDeploymentAPIVersion = "stackkit.platform-host-deployment/v1"
const hostManagerAPIVersion = "stackkit.platform-host-deployment/v2"
const hostDeploymentFile = "platform-deployment.json"

var hostProjectPattern = regexp.MustCompile(`^stackkit-[a-z0-9][a-z0-9-]{0,125}$`)
var hostArtifactDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func ValidHostProject(project string) bool {
	return hostProjectPattern.MatchString(project)
}

func ValidArtifactDigest(digest string) bool {
	return hostArtifactDigestPattern.MatchString(digest)
}

//nolint:gocyclo // Closed contract field validation extracted verbatim from platformdeploy.
func validateHostDeployment(project string, state HostDeployment) error {
	if !ValidHostProject(project) || (state.APIVersion != hostDeploymentAPIVersion && state.APIVersion != hostManagerAPIVersion) ||
		state.WorkloadRef == "" || state.InstanceRef == "" || state.SiteRef == "" || state.NodeRef == "" ||
		project != "stackkit-"+state.WorkloadRef+"-"+state.NodeRef ||
		!ValidArtifactDigest(state.ArtifactDigest) ||
		(state.Deployment.Platform != "coolify" && state.Deployment.Platform != "standalone-compose") ||
		(state.Deployment.Platform != "standalone-compose" && state.ServerID == "") || state.Deployment.AppName != project ||
		state.Deployment.ExternalID == "" || strings.TrimSpace(state.Deployment.ExternalID) != state.Deployment.ExternalID {
		return errors.New("platform deployment custody does not bind the exact node project")
	}
	if state.APIVersion == hostManagerAPIVersion && state.Manager == "" {
		return errors.New("v2 workload manager custody requires its explicit manager")
	}
	if state.Manager != "" && state.Manager != "coolify" && state.Manager != "standalone-compose" {
		return errors.New("workload manager custody names an unsupported manager")
	}
	if state.Deployment.Platform == "coolify" && state.Manager != "coolify" {
		return errors.New("Coolify requires explicit signed workload manager custody")
	}
	if len(state.ActivationSourceIDs) != 0 {
		if state.Deployment.Platform != "coolify" || (state.Deployment.ObservedStatus != "pending-provider-activation" && state.Deployment.ObservedStatus != "uncertain-provider-activation") {
			return errors.New("activation runtime witness requires unsettled Coolify custody")
		}
		for component, id := range state.ActivationSourceIDs {
			if !hostDeploymentComponentPattern.MatchString(component) || (id != "" && !hostDeploymentContainerIDPattern.MatchString(id)) {
				return errors.New("activation runtime witness has an invalid component or container identity")
			}
		}
	}
	if state.Deployment.Platform == "coolify" && !hostDeploymentProjectPattern.MatchString(state.Deployment.ExternalID) {
		return errors.New("Coolify custody has an invalid physical Compose project")
	}
	if b := state.PlanBinding; b != nil {
		if b.SourceAdapter == "coolify" {
			if state.Manager != "coolify" || !ValidArtifactDigest(b.SourceDigest) || len(b.VolumeNames) == 0 {
				return errors.New("Coolify source binding requires its signed data selection")
			}
			for logical, physical := range b.VolumeNames {
				prefix := project + "_"
				if !strings.HasPrefix(logical, prefix) || !hostDeploymentLogicalVolumePattern.MatchString(logical) || (physical != logical && physical != state.Deployment.ExternalID+"_"+strings.TrimPrefix(logical, prefix)) {
					return errors.New("Coolify physical source is outside its exact node project")
				}
			}
		}
		if state.Manager == "" || !ValidArtifactDigest(b.PlanHash) ||
			!ValidArtifactDigest(b.ApplyResultHash) || !ValidArtifactDigest(b.ServiceContractHash) ||
			b.ArtifactDigest != state.ArtifactDigest || b.ServiceKey != state.WorkloadRef || b.RuntimeRef != state.WorkloadRef+"-"+state.NodeRef ||
			(b.SourceAdapter != "application-compose" && b.SourceAdapter != "coolify") {
			return errors.New("manager plan binding differs from the exact applied node workload")
		}
	}
	if state.Deployment.Platform == "standalone-compose" && (state.Manager != "standalone-compose" || state.Deployment.ExternalID != project) {
		return errors.New("Compose custody does not bind its native project identity")
	}
	return nil
}

func SaveOwnerHostDeployment(workspace, project string, state HostDeployment) error {
	state.APIVersion = hostDeploymentAPIVersion
	if state.Manager != "" {
		state.APIVersion = hostManagerAPIVersion
	}
	if err := validateHostDeployment(project, state); err != nil {
		return err
	}
	if state.Manager != "" {
		state.Signature = nil
		canonical, err := json.Marshal(state)
		if err != nil {
			return err
		}
		signature, err := localevidence.SignOwnerPolicyState(workspace, canonical)
		if err != nil {
			return err
		}
		state.Signature = &signature
	}
	directory := filepath.Join(workspace, ".stackkit", "runtime", "applications", project)
	root, err := confinedfs.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(hostDeploymentFile, append(data, '\n'))
	if err == nil && (!result.Installed || !result.FileSynced) {
		return errors.New("platform deployment custody was not durably installed")
	}
	return err
}

func LoadOwnerHostDeployment(workspace, project string) (HostDeployment, error) {
	if !ValidHostProject(project) {
		return HostDeployment{}, errors.New("platform project identity is invalid")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return HostDeployment{}, err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return HostDeployment{}, err
	}
	file, err := view.Open(filepath.ToSlash(filepath.Join(".stackkit", "runtime", "applications", project, hostDeploymentFile)))
	if err != nil {
		return HostDeployment{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return HostDeployment{}, errors.New("platform deployment custody is not private")
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return HostDeployment{}, errors.New("platform deployment custody cannot be read")
	}
	var state HostDeployment
	if err := json.Unmarshal(data, &state); err != nil {
		return state, errors.New("platform deployment custody is invalid")
	}
	if err := validateHostDeployment(project, state); err != nil {
		return state, err
	}
	if state.Manager != "" {
		if state.Signature == nil {
			return state, errors.New("explicit workload manager custody is unsigned")
		}
		signature := *state.Signature
		unsigned := state
		unsigned.Signature = nil
		canonical, err := json.Marshal(unsigned)
		if err != nil {
			return state, err
		}
		if err := localevidence.VerifyOwnerPolicyState(workspace, canonical, signature); err != nil {
			return state, err
		}
	}
	return state, nil
}

// RemoveOwnerHostDeployment retires the exact signed record a completed
// workload removal read; a changed or replaced record is never removed.
func RemoveOwnerHostDeployment(workspace, project string, expected HostDeployment) error {
	current, err := LoadOwnerHostDeployment(workspace, project)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	left, _ := json.Marshal(current)
	right, _ := json.Marshal(expected)
	if !bytes.Equal(left, right) {
		return errors.New("platform deployment custody changed during workload removal")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	relative := filepath.ToSlash(filepath.Join(".stackkit", "runtime", "applications", project, hostDeploymentFile))
	info, err := tx.Lstat(relative)
	if err != nil {
		return err
	}
	if err := tx.RemoveRegularFile(relative, info); err != nil {
		return err
	}
	_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(relative)))
	return err
}

// HasOwnerHostDeployment distinguishes absent native custody from invalid
// custody. Only the former may use a historical deployment-state projection.
func HasOwnerHostDeployment(workspace, project string) (bool, error) {
	_, err := LoadOwnerHostDeployment(workspace, project)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// RequireComposeWorkloadOwner guards every direct Compose mutation, including
// service control under a retained plan. A platform claim is authoritative even
// when that older plan still selects Compose; malformed custody never falls back.
func RequireComposeWorkloadOwner(workspace, project string) error {
	state, err := LoadOwnerHostDeployment(workspace, project)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("workload manager custody cannot be verified: %w", err)
	}
	return RequireHostDeploymentManager(state, "standalone-compose")
}
