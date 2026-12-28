// Package pocketidruntime observes the existing Core's single-host Docker/SQLite
// provider. Callers hold the installation lifecycle mutation lock throughout a
// transition or managed command; this package does not create another lifecycle.
package pocketidruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"gopkg.in/yaml.v3"
)

var identifier = regexp.MustCompile(`^[a-f0-9]{64}$`)
var imageDigest = regexp.MustCompile(`^(?:[^\s]+@)?sha256:[a-f0-9]{64}$`)

type container struct {
	ID    string `json:"Id"`
	Image string
	State struct {
		Running, Restarting, Dead bool
		Pid                       int
		StartedAt                 string
		FinishedAt                string
		ExitCode                  int
	}
	HostConfig struct{ RestartPolicy struct{ Name string } }
	Config     struct {
		Image, WorkingDir, User string
		Env                     []string
		Labels                  map[string]string
	}
	Mounts []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
}

func validProject(project string) bool {
	return project == "stackkit-basement-core" || project == "stackkit-cloud-core" || project == "stackkit-cloud-core-standalone"
}

func managedImage(image string) bool {
	// The product compiler admits only the declared derivative Registry route.
	// A config digest also permits the isolated, unpublished local qualification.
	return strings.HasPrefix(image, "ghcr.io/kombifyio/stackkits:pocketid-cas-") || strings.HasPrefix(image, "sha256:")
}

// Only upstream Cloud images skip membership verification in Complete.
// The v3 CAS derivative goes through managedImage and the same volume migration.
func upstreamV3(image string) bool {
	return strings.HasPrefix(image, "ghcr.io/pocket-id/pocket-id:v3.")
}

const (
	dockerTimeout = 45 * time.Second
	// A cold registry pull is no local observation: it gets its own bound
	// and a few attempts, so a slow mirror cannot fail the first Apply.
	helperPullTimeout  = 3 * time.Minute
	helperPullAttempts = 3
)

// docker never returns provider output in errors: inspect includes secret env.
func docker(ctx context.Context, args ...string) ([]byte, error) {
	return dockerWithin(ctx, dockerTimeout, args...)
}

// dockerWithin names only the closed Docker operation and how it ended.
func dockerWithin(ctx context.Context, limit time.Duration, args ...string) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("PocketID runtime needs a context")
	}
	bounded, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := exec.CommandContext(bounded, "docker", args...).Output() //nolint:gosec // closed commands and validated IDs below
	if err == nil && len(out) <= 8<<20 {
		return out, nil
	}
	outcome := "output exceeds bound"
	var exit *exec.ExitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		outcome = "canceled"
	case errors.Is(bounded.Err(), context.DeadlineExceeded):
		outcome = "timed out after " + limit.String()
	case errors.As(err, &exit):
		outcome = fmt.Sprintf("exit status %d", exit.ExitCode())
	default:
		outcome = "did not start"
	}
	return nil, fmt.Errorf("PocketID runtime Docker observation/operation failed (%s: %s)", dockerOperation(args), outcome)
}

// dockerOperation is the command's closed verb, never an ID or a reference.
func dockerOperation(args []string) string {
	if len(args) == 0 {
		return "docker"
	}
	switch args[0] {
	case "container", "image", "volume":
		if len(args) > 1 {
			return "docker " + args[0] + " " + args[1]
		}
	}
	return "docker " + args[0]
}

func inventory(ctx context.Context) ([]container, error) {
	raw, err := docker(ctx, "container", "ls", "--all", "--quiet", "--no-trunc")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(raw))
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 256 {
		return nil, errors.New("PocketID runtime inventory exceeds bounded scope")
	}
	for _, id := range ids {
		if !identifier.MatchString(id) {
			return nil, errors.New("PocketID container identity malformed")
		}
	}
	raw, err = docker(ctx, append([]string{"container", "inspect"}, ids...)...)
	if err != nil {
		return nil, err
	}
	var result []container
	if json.Unmarshal(raw, &result) != nil || len(result) != len(ids) {
		return nil, errors.New("PocketID runtime inventory malformed")
	}
	return result, nil
}

func selectedImage(definition []byte) (string, error) {
	var compose struct {
		Services map[string]struct{ Image string }
	}
	if yaml.Unmarshal(definition, &compose) != nil || !imageDigest.MatchString(compose.Services["pocketid"].Image) {
		return "", errors.New("PocketID runtime requires the compiler's immutable provider image")
	}
	return compose.Services["pocketid"].Image, nil
}

func owned(items []container, project string) (*container, error) {
	if !validProject(project) {
		return nil, errors.New("PocketID runtime project outside supported Core")
	}
	var found *container
	for i := range items {
		c := &items[i]
		if c.Config.Labels["com.docker.compose.project"] == project && c.Config.Labels["com.docker.compose.service"] == "pocketid" {
			if found != nil {
				return nil, errors.New("PocketID runtime has duplicate provider containers")
			}
			found = c
		}
	}
	return found, nil
}

func localVolume(ctx context.Context, items []container, selected *container, project string) (string, error) {
	if selected == nil || !identifier.MatchString(selected.ID) || selected.Config.WorkingDir != "/app" {
		return "", errors.New("PocketID runtime provider unavailable")
	}
	for _, entry := range selected.Config.Env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "DB_CONNECTION_STRING":
			if value != "" && value != "data/pocket-id.db" {
				return "", errors.New("PocketID drain supports only the existing local SQLite database")
			}
		case "DB_PROVIDER":
			if value != "" && value != "sqlite" {
				return "", errors.New("PocketID drain refuses an external database")
			}
		case "DB_CONNECTION_STRING_FILE", "DB_PROVIDER_FILE":
			if value != "" {
				return "", errors.New("PocketID drain refuses database file overrides")
			}
		}
	}
	volume, source := "", ""
	for _, mount := range selected.Mounts {
		if mount.Destination == "/app/data" {
			if volume != "" || mount.Type != "volume" || mount.Name != project+"_pocketid-data" || !mount.RW {
				return "", errors.New("PocketID drain requires the existing named data volume")
			}
			volume, source = mount.Name, mount.Source
		} else if strings.HasPrefix(mount.Destination, "/app/data/") {
			return "", errors.New("PocketID drain refuses overlapping data mounts")
		}
	}
	if volume == "" || source == "" {
		return "", errors.New("PocketID runtime data volume unavailable")
	}
	if err := checkLocalVolume(ctx, items, selected.ID, project, volume, source); err != nil {
		return "", err
	}
	return volume, nil
}

func checkLocalVolume(ctx context.Context, items []container, excludedID, project, volume, source string) error {
	raw, err := docker(ctx, "volume", "inspect", volume)
	if err != nil {
		return err
	}
	var volumes []struct {
		Name, Driver, Scope, Mountpoint string
		Options, Labels                 map[string]string
	}
	if json.Unmarshal(raw, &volumes) != nil || len(volumes) != 1 {
		return errors.New("PocketID volume inspection failed")
	}
	v := volumes[0]
	if v.Name != volume || v.Driver != "local" || v.Scope != "local" || len(v.Options) != 0 ||
		v.Labels["com.docker.compose.project"] != project || v.Mountpoint == "" || (source != "" && v.Mountpoint != source) {
		return errors.New("PocketID drain refuses shared/network/unowned storage")
	}
	for _, c := range items {
		if c.ID == excludedID {
			continue
		}
		for _, m := range c.Mounts {
			// A stopped writer could restart. Read-only backup mounts are safe.
			if (m.Name == volume || m.Source == v.Mountpoint) && m.RW {
				return errors.New("PocketID volume has another container consumer")
			}
		}
	}
	return nil
}

const pocketIDUser = "65532:65532"

// OwnershipHelperImage is the same pinned Alpine as the Core's stackkit-server.
const OwnershipHelperImage = "docker.io/library/alpine:3.24@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6"

// ensureOwnershipHelper makes the pinned helper local before its bounded run.
// On a fresh host it runs before the first Compose `up`, so nothing has pulled
// it yet; pulling inside the 45-second `docker run` failed a slow first Apply.
func ensureOwnershipHelper(ctx context.Context) error {
	if ctx == nil {
		return errors.New("pull the pinned PocketID ownership helper: missing context")
	}
	if _, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", OwnershipHelperImage); err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("pull the pinned PocketID ownership helper: %w", err)
	}
	var err error
	for attempt := 1; attempt <= helperPullAttempts; attempt++ {
		if _, err = dockerWithin(ctx, helperPullTimeout, "image", "pull", "--quiet", OwnershipHelperImage); err == nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("pull the pinned PocketID ownership helper: %w", ctxErr)
		}
		if attempt == helperPullAttempts {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * 5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("pull the pinned PocketID ownership helper: %w", ctx.Err())
		case <-timer.C:
		}
	}
	return fmt.Errorf("pull the pinned PocketID ownership helper: %w", err)
}

// Compose starts the provider. Its v3 image has no shell or privileged
// entrypoint to hand the v2 SQLite files and the new cache to the nonroot user.
func prepareVolumes(ctx context.Context, items []container, project string, requireData bool) error {
	if err := ensureOwnershipHelper(ctx); err != nil {
		return err
	}
	args := []string{"run", "--rm", "--pull=never", "--network=none", "--read-only", "--user=0:0",
		"--cap-drop=ALL", "--cap-add=CHOWN", "--cap-add=DAC_OVERRIDE", "--security-opt=no-new-privileges"}
	for _, dir := range []string{"data", "cache"} {
		key := "pocketid-" + dir
		name := project + "_" + key
		// Docker returns the existing volume unchanged. Never recreate a
		// missing database after a drain, even when retrying a failed migration.
		if dir != "data" || !requireData {
			if _, err := docker(ctx, "volume", "create", "--driver", "local",
				"--label", "com.docker.compose.project="+project, "--label", "com.docker.compose.volume="+key, name); err != nil {
				return err
			}
		}
		if err := checkLocalVolume(ctx, items, "", project, name, ""); err != nil {
			return err
		}
		args = append(args, "--mount", "type=volume,source="+name+",target=/app/"+dir+",volume-nocopy")
	}
	// Before the ownership helper, which also covers what this leaves.
	if err := releaseUpstreamSchemaVersion(ctx, project); err != nil {
		return err
	}
	// Never mount custody or pass the encryption key. Do not follow
	// symlinks or rewrite already owned entries.
	args = append(args, OwnershipHelperImage,
		"find", "/app/data", "/app/cache", "(", "!", "-user", "65532", "-o", "!", "-group", "65532", ")",
		"-exec", "chown", "-h", pocketIDUser, "{}", "+")
	if _, err := docker(ctx, args...); err != nil {
		return fmt.Errorf("prepare PocketID data and cache ownership: %w", err)
	}
	return nil
}

func hasRootlessCache(c *container, project string) bool {
	if c.Config.User != pocketIDUser {
		return false
	}
	found := false
	for _, m := range c.Mounts {
		if m.Destination == "/app/cache" {
			if found || !m.RW || m.Type != "volume" || m.Name != project+"_pocketid-cache" {
				return false
			}
			found = true
		} else if strings.HasPrefix(m.Destination, "/app/cache/") {
			return false
		}
	}
	return found
}

// Prepare runs before every supported executor's up. The old container's
// process, HTTP queues, and restart identity must be gone before replacement.
// Restore activation and rollback use it: their data swap needs the drain.
func Prepare(ctx context.Context, workspace, project string, definition []byte) error {
	return prepare(ctx, workspace, project, definition, false)
}

// PrepareApply is Prepare for an Apply, which swaps no data: a provider that
// already runs the authorized qualified image on the managed volume is kept.
func PrepareApply(ctx context.Context, workspace, project string, definition []byte) error {
	return prepare(ctx, workspace, project, definition, true)
}

func prepare(ctx context.Context, workspace, project string, definition []byte, keepQualified bool) error {
	image, err := selectedImage(definition)
	if err != nil {
		return err
	}
	if !validProject(project) {
		return errors.New("PocketID transition project unavailable")
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(workspace)
	bindingMissing := errors.Is(err, localevidence.ErrOwnerRuntimeBindingMissing)
	if err != nil && !errors.Is(err, localevidence.ErrOwnerRuntimeBindingMissing) {
		return err
	}
	previous := binding.PocketIDRuntime
	officialV3 := upstreamV3(image)
	if !officialV3 && !managedImage(image) && (previous == nil || previous.Contract != pocketid.MembershipContract) {
		return nil // Preserve the existing official/manual installation lifecycle.
	}
	if previous != nil && previous.Contract == pocketid.MembershipContract && !strings.HasPrefix(image, "ghcr.io/kombifyio/stackkits:pocketid-cas-") {
		return errors.New("PocketID managed storage cannot downgrade to an unfenced provider")
	}
	items, err := inventory(ctx)
	if err != nil {
		return err
	}
	old, err := owned(items, project)
	if err != nil {
		return err
	}
	running := old != nil && old.State.Running && !old.State.Restarting && !old.State.Dead && old.Config.Image == image && hasRootlessCache(old, project)
	firstApply, err := localevidence.PocketIDFirstApplyPending(workspace, project, image)
	if err != nil {
		return err
	}
	// A first Apply that failed after Compose started this provider and before
	// the owner was bound resumes here. The record proves that this workspace
	// started it on empty storage; a lost binding or another workspace's
	// provider has none and stays refused.
	resumesFirstApply := bindingMissing && firstApply && keepQualified && running && officialV3
	if old != nil && bindingMissing && !resumesFirstApply {
		return errors.New("PocketID existing provider requires its owner installation binding before transition")
	}
	if old != nil {
		if _, err := localVolume(ctx, items, old, project); err != nil {
			return err
		}
	}
	if running && previous != nil && previous.Ready && previous.ImageRef == image && previous.ContainerID == old.ID && previous.StartedAt == old.State.StartedAt && previous.ImageID == old.Image {
		return nil // Reconcile the same running incarnation without a needless restart.
	}
	if keepQualified && running && (officialV3 || (previous != nil && previous.Contract == pocketid.MembershipContract)) {
		// The qualified provider already runs the authorized image on the managed
		// volume (restarted in place by a backup, or recreated by a recovery): no
		// unfenced writer is left to drain, and Complete re-observes and binds it.
		if raw, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", image); err == nil && strings.TrimSpace(string(raw)) == old.Image {
			return nil
		}
	}
	if resumesFirstApply {
		return errors.New("PocketID existing provider requires its owner installation binding before transition")
	}
	if err := localevidence.InvalidatePocketIDRuntime(workspace); err != nil {
		return err
	}
	if old == nil {
		if bindingMissing && !firstApply && keepQualified && officialV3 {
			data, err := docker(ctx, "volume", "ls", "--quiet", "--filter", "name=^"+project+"_pocketid-data$")
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(data)) == "" {
				if err := localevidence.MarkPocketIDFirstApply(workspace, project, image); err != nil {
					return err
				}
			}
		}
		return prepareVolumes(ctx, items, project, previous != nil && (previous.Volume != "" || previous.PreviousContainerID != ""))
	}
	if _, err := docker(ctx, "container", "update", "--restart=no", old.ID); err != nil {
		return err
	}
	if _, err := docker(ctx, "container", "stop", "--time", "30", old.ID); err != nil {
		return err
	}
	items, err = inventory(ctx)
	if err != nil {
		return err
	}
	stopped, err := owned(items, project)
	if err != nil || stopped == nil || stopped.ID != old.ID || stopped.State.Running || stopped.State.Restarting || stopped.State.Pid != 0 || stopped.HostConfig.RestartPolicy.Name != "no" {
		return errors.New("PocketID old process did not exit")
	}
	if _, err := localVolume(ctx, items, stopped, project); err != nil {
		return err
	}
	if _, err := docker(ctx, "container", "rm", old.ID); err != nil {
		return err
	}
	items, err = inventory(ctx)
	if err != nil {
		return err
	}
	for _, c := range items {
		if c.ID == old.ID {
			return errors.New("PocketID old restart identity still exists")
		}
	}
	if err := localevidence.RecordPocketIDDrain(workspace, old.ID, time.Now().UTC(), localevidence.PocketIDStoppedProcess{
		PID: stopped.State.Pid, ExitCode: stopped.State.ExitCode, FinishedAt: stopped.State.FinishedAt, RestartPolicy: stopped.HostConfig.RestartPolicy.Name,
	}); err != nil {
		return err
	}
	return prepareVolumes(ctx, items, project, true)
}

// Complete binds the actual new incarnation to existing signed installation
// evidence. A restart/recreate invalidates it until the executor re-observes it.
func Complete(ctx context.Context, workspace, project string, definition []byte, installed localevidence.OwnerRuntimeBinding) (localevidence.OwnerRuntimeBinding, error) {
	image, err := selectedImage(definition)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if !managedImage(image) {
		if installed.PocketIDRuntime != nil && installed.PocketIDRuntime.Contract == pocketid.MembershipContract {
			return localevidence.OwnerRuntimeBinding{}, errors.New("PocketID managed storage cannot lose its qualified provider")
		}
		if !upstreamV3(image) {
			return installed, nil
		}
	}
	items, err := inventory(ctx)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	current, err := owned(items, project)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	volume, err := localVolume(ctx, items, current, project)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if !hasRootlessCache(current, project) {
		return localevidence.OwnerRuntimeBinding{}, errors.New("PocketID requires its rootless user and writable cache volume")
	}
	if !current.State.Running || current.State.Restarting || current.State.Dead || current.State.Pid <= 0 || current.Config.Image != image {
		return localevidence.OwnerRuntimeBinding{}, errors.New("PocketID started incarnation differs from authorized image")
	}
	raw, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", image)
	if err != nil || strings.TrimSpace(string(raw)) != current.Image {
		return localevidence.OwnerRuntimeBinding{}, errors.New("PocketID image content differs from selected immutable reference")
	}
	contract := ""
	if managedImage(image) {
		if contract, err = membershipContract(ctx, workspace); err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
	} else if installed.PocketIDRuntime == nil {
		// The owner binding digest leaves the container out only once one is
		// bound. The upstream Cloud provider, which has no membership contract,
		// is therefore bound in the first Apply: a later restore replaces the
		// container, and the owner must keep its digest. An installation
		// recorded without a bound container keeps the digest it has.
		first, err := localevidence.PocketIDFirstApplyPending(workspace, project, image)
		if err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
		if !first {
			return installed, nil
		}
	}
	bound, err := localevidence.BindPocketIDRuntime(workspace, localevidence.PocketIDRuntimeBinding{Project: project, ContainerID: current.ID, ImageRef: image, ImageID: current.Image, StartedAt: current.State.StartedAt, Volume: volume, Contract: contract, Ready: true})
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	return bound, localevidence.FinishPocketIDFirstApply(workspace)
}

func membershipContract(ctx context.Context, workspace string) (string, error) {
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(workspace)
	if err != nil {
		return "", err
	}
	err = pocketid.NewClient("http://127.0.0.1:1411", key).RequireMembershipCAS(ctx)
	if errors.Is(err, pocketid.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("PocketID authenticated capability unavailable")
	}
	return pocketid.MembershipContract, nil
}

// Require is called by the managed receiver before any provider effect. It
// reads signed installation custody and real Docker state, never request data.
func Require(ctx context.Context, workspace string) error {
	binding, err := localevidence.LoadOwnerRuntimeBinding(workspace)
	if err != nil {
		return err
	}
	proof := binding.PocketIDRuntime
	if proof == nil || !proof.Ready || proof.Contract != pocketid.MembershipContract {
		return errors.New("PocketID managed admission requires an executor drain binding")
	}
	items, err := inventory(ctx)
	if err != nil {
		return err
	}
	current, err := owned(items, proof.Project)
	if err != nil {
		return err
	}
	volume, err := localVolume(ctx, items, current, proof.Project)
	if err != nil {
		return err
	}
	if !current.State.Running || current.State.Restarting || current.State.Dead || current.State.Pid <= 0 || current.ID != proof.ContainerID || current.Image != proof.ImageID || current.Config.Image != proof.ImageRef || volume != proof.Volume {
		return fmt.Errorf("PocketID managed admission: installed incarnation changed")
	}
	if current.State.StartedAt == proof.StartedAt {
		return nil
	}
	// The bound container was stopped and started in place, as a backup's
	// quiescence does: same container, image content and volume. Re-observe the
	// authenticated CAS capability, as Complete does, and bind the new start;
	// the caller holds the lifecycle mutation lock.
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(workspace)
	if err != nil {
		return err
	}
	if err := pocketid.NewClient("http://127.0.0.1:1411", key).RequireMembershipCAS(ctx); err != nil {
		return fmt.Errorf("PocketID managed admission: restarted incarnation membership contract unavailable: %w", err)
	}
	rebound := *proof
	rebound.StartedAt = current.State.StartedAt
	_, err = localevidence.BindPocketIDRuntime(workspace, rebound)
	return err
}

// RoutesWelcomePage reports whether the running PocketID container sends the
// guided welcome page to the passkey guard. A core that has not applied this
// release yet does not, and a link to the page would open nothing there.
func RoutesWelcomePage(ctx context.Context) bool {
	items, err := inventory(ctx)
	if err != nil {
		return false
	}
	for i := range items {
		labels := items[i].Config.Labels
		if validProject(labels["com.docker.compose.project"]) && labels["com.docker.compose.service"] == "pocketid" &&
			strings.Contains(labels["traefik.http.routers.pocketid-proof.rule"], "Path(`"+pocketid.WelcomePath+"`)") {
			return true
		}
	}
	return false
}
