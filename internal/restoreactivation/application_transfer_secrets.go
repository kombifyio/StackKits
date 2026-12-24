package restoreactivation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

// ApplicationTransferSecretBindings resolves CUE secret slots from verified
// generated bundles. It does not need an already installed application.
func ApplicationTransferSecretBindings(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, selected []string) (map[string]map[string]string, error) {
	bundles, err := plannedApplicationBundles(workspace, plan, manifest)
	if err != nil {
		return nil, err
	}
	all := make(map[string]map[string]string, len(bundles))
	for workload, bundle := range bundles {
		all[workload] = bundle.SecretRefs
	}
	result := map[string]map[string]string{}
	for _, workload := range selected {
		slots, exists := all[workload]
		if !exists {
			return nil, errors.New("selected workload has no native secret-slot bundle")
		}
		for _, ref := range slots {
			for other, otherSlots := range all {
				if other != workload {
					for _, otherRef := range otherSlots {
						if ref == otherRef {
							return nil, errors.New("selected credential is shared with an unrelated workload")
						}
					}
				}
			}
		}
		result[workload] = slots
	}
	return result, nil
}

// RequireApplicationSignInHere refuses a receiving server that is joined to an
// Authority when its plan places an application with its own sign-in on it and
// the Authority has not registered that sign-in: its first Apply could never
// finish. The refusal comes with the admission, while the application still runs
// on the source.
func RequireApplicationSignInHere(workspace, siteRef, nodeRef string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest) error {
	if !localevidence.JoinedCoreActive(workspace) {
		return nil
	}
	bundles, err := NodeApplicationBundles(workspace, siteRef, nodeRef, plan, manifest)
	if err != nil {
		return err
	}
	for _, bundle := range bundles {
		if _, err := localowner.RequireJoinedApplicationSignIn(workspace, bundle); err != nil {
			return err
		}
	}
	return nil
}

// NodeApplicationBundles are the application bundles of the verified generation
// that run on one node, by workload.
func NodeApplicationBundles(workspace, siteRef, nodeRef string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest) ([]architecturev2renderer.ApplicationDeliveryBundleDescriptor, error) {
	all, err := plannedApplicationBundles(workspace, plan, manifest)
	if err != nil {
		return nil, err
	}
	bundles := []architecturev2renderer.ApplicationDeliveryBundleDescriptor{}
	for _, workload := range slices.Sorted(maps.Keys(all)) {
		if bundle := all[workload]; bundle.SiteRef == siteRef && bundle.NodeRef == nodeRef {
			bundles = append(bundles, bundle)
		}
	}
	return bundles, nil
}

// ApplicationMountTargets lists, by workload, every container path the verified
// generation mounts a volume or a host directory on, whether it is backed up or
// not. A workload that also sees a volume at its host path is left out: links
// into that path cannot be told from links into its image.
func ApplicationMountTargets(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest) (map[string][]string, error) {
	bundles, err := plannedApplicationBundles(workspace, plan, manifest)
	if err != nil {
		return nil, err
	}
	targets := make(map[string][]string, len(bundles))
	for workload, bundle := range bundles {
		var mounted []string
		selfPath := false
		for _, component := range bundle.Components {
			for _, volume := range component.Volumes {
				mounted = append(mounted, volume.Target)
				selfPath = selfPath || volume.SelfPath
			}
		}
		if !selfPath {
			targets[workload] = mounted
		}
	}
	return targets, nil
}

func plannedApplicationBundles(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest) (map[string]architecturev2renderer.ApplicationDeliveryBundleDescriptor, error) {
	if manifest.Binding != plan.Binding() {
		return nil, errors.New("secret-slot generation differs from candidate Plan")
	}
	var document map[string]any
	if err := json.Unmarshal(plan.Canonical(), &document); err != nil {
		return nil, err
	}
	workloads, err := array(document, "workloads")
	if err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer tx.Close()
	all := map[string]architecturev2renderer.ApplicationDeliveryBundleDescriptor{}
	for _, raw := range workloads {
		w, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("invalid selected workload")
		}
		alternative, err := object(w, "alternative")
		if err != nil {
			return nil, err
		}
		runtime, e := object(alternative, "runtime")
		if e != nil || text(runtime, "delivery") != "application-adapter" {
			continue
		}
		adapter, e := object(runtime, "adapter")
		if e != nil || text(adapter, "id") != "standalone-compose" {
			continue
		}
		nodes, e := stringArray(w, "nodeRefs")
		if e != nil || len(nodes) != 1 {
			return nil, errors.New("transfer secret slots require exact node placement")
		}
		sites, e := stringArray(w, "siteRefs")
		if e != nil || len(sites) != 1 {
			return nil, errors.New("transfer secret slots require exact site placement")
		}
		binding := standaloneComposeApplicationBinding{WorkloadRef: text(w, "id"), BundleWorkloadRef: text(alternative, "id"), ModuleRef: text(alternative, "moduleRef"), SiteRef: sites[0], NodeRef: nodes[0]}
		artifact, e := standaloneComposeBundleArtifact(document, plan.OutputRoot(), manifest, binding)
		if e != nil {
			return nil, e
		}
		data, _, e := tx.ReadStable(artifact.Path)
		if e != nil {
			return nil, e
		}
		if runtimeFileDigest(data) != artifact.SHA256 {
			return nil, errors.New("transfer secret bundle differs from verified generation")
		}
		bundle, e := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(data)
		if e != nil {
			return nil, e
		}
		if bundle.WorkloadRef != binding.WorkloadRef || bundle.ModuleRef != binding.ModuleRef || bundle.SiteRef != binding.SiteRef || bundle.NodeRef != binding.NodeRef {
			return nil, errors.New("secret-slot bundle differs from selected workload")
		}
		all[binding.WorkloadRef] = bundle
	}
	return all, nil
}

func ReadApplicationTransferSecrets(workspace string, bindings map[string]map[string]string) (map[string]map[string][]byte, error) {
	materials := map[string]map[string][]byte{}
	for workload, slots := range bindings {
		materials[workload] = map[string][]byte{}
		for slot, ref := range slots {
			material, err := localevidence.ResolveLocalSecretMaterial(workspace, ref)
			if err != nil {
				ClearApplicationTransferSecrets(materials)
				return nil, err
			}
			materials[workload][slot] = material
		}
	}
	return materials, nil
}
func ClearApplicationTransferSecrets(materials map[string]map[string][]byte) {
	for _, slots := range materials {
		for _, material := range slots {
			clear(material)
		}
	}
}

// RequireSecretFreeMemberTransfer refuses an application with its own
// credentials on the joined Cloud server: that server holds no application
// secret custody, so such an application runs at home.
func RequireSecretFreeMemberTransfer(bindings map[string]map[string]string) error {
	for _, workload := range slices.Sorted(maps.Keys(bindings)) {
		if len(bindings[workload]) != 0 {
			return fmt.Errorf("application %s holds credentials of its own; the joined Cloud server keeps no application secrets, so it stays on Home", workload)
		}
	}
	return nil
}

func VerifyApplicationTransferSecretCustody(workspace string, t backuplifecycle.ApplicationTransfer, bindings map[string]map[string]string) error {
	member, err := localevidence.IsFleetMember(workspace)
	if err != nil {
		return err
	}
	if member {
		// Nothing was adopted here, so there is nothing to compare; the signed
		// preparation record still proves transfer-prepare ran before Apply.
		if len(bindings) != len(t.SecretDigests) {
			return errors.New("destination secret-slot closure differs from source")
		}
		for workload := range bindings {
			if digests, ok := t.SecretDigests[workload]; !ok || len(digests) != 0 {
				return errors.New("destination secret-slot closure differs from source")
			}
		}
		return RequireSecretFreeMemberTransfer(bindings)
	}
	key, err := localevidence.ResolveLocalSecretMaterial(workspace, backuplifecycle.ApplicationTransferCommitmentKeyRef(t.ID))
	if err != nil {
		return err
	}
	defer clear(key)
	if len(bindings) != len(t.SecretDigests) {
		return errors.New("destination secret-slot closure differs from source")
	}
	for workload, slots := range bindings {
		digests, ok := t.SecretDigests[workload]
		if !ok || len(digests) != len(slots) {
			return errors.New("destination secret-slot closure differs from source")
		}
		for slot, ref := range slots {
			material, err := localevidence.ResolveLocalSecretMaterial(workspace, ref)
			if err != nil {
				return err
			}
			commitment := backuplifecycle.ApplicationTransferSecretCommitment(key, workload, slot, material)
			clear(material)
			if commitment != digests[slot] {
				return errors.New("destination application secrets have not been adopted through transfer-prepare before Apply")
			}
		}
	}
	return nil
}

func RequireApplicationTransferTargetAbsent(ctx context.Context, workspace string, policy localbackuppolicy.Policy, workloads []string, closure ...[]localbackuppolicy.ApplicationRuntime) error {
	return requireApplicationTransferTargetAbsent(ctx, workspace, policy, workloads, false, nil, closure...)
}

// SetAsideApplicationTransferTargetNeverStarted accepts a receiving application
// whose first Apply stopped before Docker owned anything for it: no container,
// network, volume or manager custody. Only its rendered runtime directory is
// left. It moves to .stackkit/runtime/aborted-transfers, so that the source can
// resume and a later transfer can prepare this server again.
func SetAsideApplicationTransferTargetNeverStarted(ctx context.Context, workspace, transferID string, policy localbackuppolicy.Policy, workloads []string, closure ...[]localbackuppolicy.ApplicationRuntime) error {
	if err := requireApplicationTransferTargetAbsent(ctx, workspace, policy, workloads, true, nil, closure...); err != nil {
		return err
	}
	graphs, _, err := backuplifecycle.SelectApplicationTransfer(policy, workloads, closure...)
	if err != nil {
		return err
	}
	projects := make([]string, len(graphs))
	for i, g := range graphs {
		projects[i] = g.ComposeProject
	}
	return setAsideRenderedRuntimes(workspace, "aborted-transfers", transferID, projects)
}

// setAsideRenderedRuntimes moves the rendered runtime directories that exist to
// .stackkit/runtime/<parent>/<transfer>.
func setAsideRenderedRuntimes(workspace, parent, transferID string, projects []string) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	aside := path.Join(".stackkit/runtime", parent, strings.TrimPrefix(transferID, "sha256:"))
	for _, project := range projects {
		rendered := path.Join(".stackkit/runtime/applications", project)
		if _, err := root.Lstat(rendered); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := root.MkdirAll(aside, 0o700); err != nil {
			return err
		}
		if err := root.Rename(rendered, path.Join(aside, project)); err != nil {
			return err
		}
	}
	return nil
}

func requireApplicationTransferTargetAbsent(ctx context.Context, workspace string, policy localbackuppolicy.Policy, workloads []string, allowRendered bool, retired map[string]RetiredApplicationRuntime, closure ...[]localbackuppolicy.ApplicationRuntime) error {
	r, err := NewDockerRuntime(workspace)
	if err != nil {
		return err
	}
	runtime := r.(*dockerRuntime)
	graphs, volumes, err := backuplifecycle.SelectApplicationTransfer(policy, workloads, closure...)
	if err != nil {
		return err
	}
	var retained []string
	for _, g := range graphs {
		left, moved := retired[g.WorkloadRef]
		if moved && left.ComposeProject != g.ComposeProject {
			return errors.New("receiving workload differs from the runtime an earlier move retired here")
		}
		for _, v := range left.Volumes {
			retained = append(retained, v.Name)
		}
		dir := filepath.Join(workspace, ".stackkit", "runtime", "applications", g.ComposeProject)
		if info, e := os.Lstat(dir); e == nil {
			if !allowRendered && !moved || !info.IsDir() {
				return errors.New("receiving workload already has runtime custody; initial transfer preparation requires an un-applied application")
			}
			// What an earlier move left was checked against its signed removal.
			if !moved {
				if e := requireNothingStartedFrom(ctx, runtime, g.ComposeProject, dir); e != nil {
					return e
				}
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		present, e := deploymentcontract.HasOwnerHostDeployment(workspace, g.ComposeProject)
		if e != nil {
			return e
		}
		if present {
			return errors.New("receiving workload already has manager custody")
		}
		containers, e := runtime.docker(ctx, "ps", "-aq", "--filter", "label=com.docker.compose.project="+g.ComposeProject)
		if e != nil {
			return e
		}
		if strings.TrimSpace(string(containers)) != "" {
			return errors.New("receiving workload already owns containers")
		}
	}
	names, err := runtime.docker(ctx, "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return err
	}
	existing := strings.Fields(string(names))
	for _, v := range volumes {
		if slices.Contains(existing, v.VolumeName) && !slices.Contains(retained, v.VolumeName) {
			return errors.New("receiving workload already has a destination data volume")
		}
	}
	return nil
}

// requireNothingStartedFrom refuses a rendered runtime directory Docker already
// owns something for: a network or volume of its Compose project, or a container
// started from the directory under another project name.
func requireNothingStartedFrom(ctx context.Context, runtime *dockerRuntime, project, dir string) error {
	for _, args := range [][]string{
		{"network", "ls", "-q", "--filter", "label=com.docker.compose.project=" + project},
		{"volume", "ls", "-q", "--filter", "label=com.docker.compose.project=" + project},
		{"ps", "-aq", "--filter", "label=com.docker.compose.project.working_dir=" + dir},
	} {
		owned, err := runtime.docker(ctx, args...)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(owned)) != "" {
			return errors.New("receiving workload already owns Docker resources")
		}
	}
	return nil
}
