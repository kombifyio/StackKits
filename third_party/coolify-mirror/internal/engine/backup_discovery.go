package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/dbx"
	"github.com/mtalavi/coolify-mirror/internal/docker"
	"github.com/mtalavi/coolify-mirror/internal/run"
)

// --- discovery ---------------------------------------------------------------

func (b *backupper) addPath(p, owner string) {
	p = filepath.Clean(p)
	if deniedHostPath(p) {
		run.Logf("skip denied host path %s", p)
		return
	}
	if b.pathSeen[p] {
		return
	}
	for seen := range b.pathSeen {
		if strings.HasPrefix(p, seen+"/") {
			return
		}
	}
	if _, err := os.Lstat(p); err != nil {
		run.Logf("skip missing host path %s: %v", p, err)
		return
	}
	// Drop already added children of p.
	var kept []*saveItem
	for _, it := range b.items {
		if it.kind == "path" && strings.HasPrefix(it.path.Path, p+"/") {
			delete(b.pathSeen, it.path.Path)
			continue
		}
		kept = append(kept, it)
	}
	b.items = kept
	b.pathSeen[p] = true
	b.items = append(b.items, &saveItem{kind: "path", path: PathEntry{Path: p, Owner: owner}})
}

func (b *backupper) addVolume(ctx context.Context, name, owner string) {
	if name == "" || b.volSeen[name] || isAnonymousVolume(name) {
		return
	}
	switch name {
	case "coolify-db", "coolify-redis":
		return
	}
	v, err := docker.InspectVolume(ctx, name)
	if err != nil || v == nil {
		run.Logf("skip volume %s: not found (%v)", name, err)
		return
	}
	if v.Driver != "local" || v.Mountpoint == "" {
		b.pr.Warn("volume %s uses driver %q and cannot be read directly; it was skipped", name, v.Driver)
		return
	}
	b.volSeen[name] = true
	entry := VolumeEntry{Name: name, Driver: v.Driver, Labels: v.Labels, Options: v.Options, Owner: owner}
	// A "local" volume with driver options (NFS/CIFS mount, or bind to a host
	// directory) keeps its data somewhere else, not in _data.
	if dev := v.Options["device"]; dev != "" || v.Options["type"] != "" {
		entry.External = true
		if strings.Contains(v.Options["o"], "bind") && strings.HasPrefix(dev, "/") {
			b.addPath(dev, owner)
		} else {
			b.pr.Warn("volume %s is a %s mount (%s): its data stays there; it is recreated with the same options", name, v.Options["type"], dev)
		}
	}
	b.items = append(b.items, &saveItem{kind: "volume", mountpoint: v.Mountpoint, vol: entry})
}

func (b *backupper) addImage(ref, owner string) {
	if ref == "" || b.imgSeen[ref] {
		return
	}
	b.imgSeen[ref] = true
	b.items = append(b.items, &saveItem{kind: "image", img: ImageEntry{Refs: []string{ref}, Owner: owner}})
}

func resourceDir(r coolify.Resource) string {
	switch {
	case r.Table == "applications":
		return filepath.Join(coolify.BaseDir, "applications", r.UUID)
	case r.Table == "services":
		return filepath.Join(coolify.BaseDir, "services", r.UUID)
	case r.IsDatabase():
		return filepath.Join(coolify.BaseDir, "databases", r.UUID)
	}
	return ""
}

func (b *backupper) discoverSelective(ctx context.Context) error {
	for _, r := range b.req.Resources {
		if !r.Local() {
			return fmt.Errorf("%s %q runs on remote server %q; only resources on this server can be backed up",
				r.Label(), r.Name, r.ServerName)
		}
	}
	ex, err := dbx.Collect(ctx, b.in, b.req.Resources)
	if err != nil {
		return err
	}
	for _, w := range append(ex.Warnings, ex.Drift...) {
		b.pr.Warn("%s", w)
	}
	b.export, err = json.Marshal(ex)
	if err != nil {
		return err
	}
	b.man.Resources = b.req.Resources

	owners := map[string]string{} // morph#id -> root uuid
	for _, r := range b.req.Resources {
		owners[r.Morph()+"#"+fmt.Sprint(r.ID)] = r.UUID
		if dir := resourceDir(r); dir != "" {
			b.addPath(dir, r.UUID)
		}
	}
	for _, t := range []string{"service_applications", "service_databases"} {
		morph := coolify.TableToMorph[t]
		for _, row := range ex.Tables[t] {
			sid, _ := dbx.Int64(row["service_id"])
			id, _ := dbx.Int64(row["id"])
			owners[morph+"#"+fmt.Sprint(id)] = owners[coolify.MorphService+"#"+fmt.Sprint(sid)]
		}
	}
	ownerOf := func(row coolify.Row) string {
		t, _ := row["resource_type"].(string)
		id, _ := dbx.Int64(row["resource_id"])
		return owners[t+"#"+fmt.Sprint(id)]
	}
	for _, row := range ex.Tables["local_persistent_volumes"] {
		host, _ := dbx.PlainString(row["host_path"])
		name, _ := dbx.PlainString(row["name"])
		if strings.TrimSpace(host) != "" {
			b.addPath(host, ownerOf(row))
		} else {
			b.addVolume(ctx, name, ownerOf(row))
		}
	}
	for _, row := range ex.Tables["local_file_volumes"] {
		fsPath, _ := dbx.PlainString(row["fs_path"])
		if fsPath != "" {
			b.addPath(fsPath, ownerOf(row))
		}
	}
	for _, r := range b.req.Resources {
		if err := b.fromContainers(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// fromContainers adds named volumes and images used by a resource's containers.
func (b *backupper) fromContainers(ctx context.Context, r coolify.Resource) error {
	cs, err := docker.Containers(ctx, "label=com.docker.compose.project="+r.UUID)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if pr := c.Label("coolify.pullRequestId"); pr != "" && pr != "0" {
			continue // preview deployments are not part of the mirror
		}
		mounts, err := docker.Mounts(ctx, c.ID)
		if err != nil {
			continue
		}
		for _, m := range mounts {
			if m.Type == "volume" {
				b.addVolume(ctx, m.Name, r.UUID)
			}
		}
		if b.wantImages(r) {
			b.addImage(c.Image, r.UUID)
		}
	}
	if r.Table == "applications" && b.wantImages(r) {
		b.addDeployedImages(ctx, r)
	}
	return nil
}

func (b *backupper) wantImages(r coolify.Resource) bool {
	return b.req.Images == ImagesAll || (b.req.Images == ImagesApps && r.Table == "applications")
}

// addDeployedImages adds the images built by the application's last
// successful deployment (<uuid>:<commit>, <uuid>_<service>:<commit>), also
// when no container runs right now, so the target can start without a build.
func (b *backupper) addDeployedImages(ctx context.Context, r coolify.Resource) {
	commit, err := b.in.Scalar(ctx, fmt.Sprintf(`SELECT commit FROM application_deployment_queues WHERE application_id = '%d'
  AND status = 'finished' AND pull_request_id = 0 ORDER BY created_at DESC, id DESC LIMIT 1`, r.ID))
	if err != nil || commit == "" {
		return
	}
	refs, err := docker.Images(ctx)
	if err != nil {
		return
	}
	for _, ref := range deployedImages(refs, r.UUID, commit) {
		b.addImage(ref, r.UUID)
	}
}

// deployedImages picks the images Coolify built for an application at a
// commit: <uuid>:<commit> (Dockerfile/Nixpacks) and <uuid>_<service>:<commit>
// (Docker Compose).
func deployedImages(refs []string, uuid, commit string) []string {
	var out []string
	for _, ref := range refs {
		repo, tag, ok := strings.Cut(ref, ":")
		if ok && tag == commit && (repo == uuid || strings.HasPrefix(repo, uuid+"_")) {
			out = append(out, ref)
		}
	}
	return out
}

// recordRuntime stores which compose services of each resource are up now,
// and warns about resources that are not healthy on the source: a restore can
// only be as healthy as what was backed up.
func (b *backupper) recordRuntime(ctx context.Context, rs []coolify.Resource) {
	b.man.Runtime = map[string][]string{}
	for _, r := range rs {
		// A drained resource is stopped for a consistent backup: it restores
		// with the services that ran before the drain (kombify fork).
		if up, ok := b.req.Drained[r.UUID]; ok {
			b.man.Runtime[r.UUID] = uniq(append([]string{}, up...))
			continue
		}
		cs, err := docker.Containers(ctx, "label=com.docker.compose.project="+r.UUID)
		if err != nil {
			continue
		}
		var ids []string
		for _, c := range cs {
			if pr := c.Label("coolify.pullRequestId"); pr == "" || pr == "0" {
				ids = append(ids, c.ID)
			}
		}
		ds, _ := docker.Inspect(ctx, ids...)
		var up, bad []string
		for _, d := range ds {
			svc := d.Config.Labels["com.docker.compose.service"]
			if svc == "" {
				svc = strings.TrimPrefix(d.Name, "/")
			}
			switch containerState(d) {
			case stateUp, stateDone:
				up = append(up, svc)
			case stateStarting:
				up = append(up, svc)
			default:
				bad = append(bad, svc+" "+describeState(d))
			}
		}
		sort.Strings(up)
		if len(up) > 0 {
			b.man.Runtime[r.UUID] = uniq(up)
		}
		switch {
		case !r.Running() && len(up) == 0:
			b.pr.Warn("%s is not running on this server: it is restored stopped, as it is here", r.Name)
		case len(bad) > 0:
			b.pr.Warn("%s is not healthy on this server (%s): the restored copy will have the same problem", r.Name, strings.Join(bad, ", "))
		}
	}
}

func (b *backupper) discoverFull(ctx context.Context) error {
	all, err := b.in.ListResources(ctx)
	if err != nil {
		return err
	}
	var local []coolify.Resource
	for _, r := range all {
		if r.Local() {
			local = append(local, r)
		}
	}
	b.man.Resources = all
	var loc []struct {
		User string `json:"user"`
		Key  string `json:"key_uuid"`
	}
	if err := b.in.Query(ctx, fmt.Sprintf(`SELECT s."user", pk.uuid AS key_uuid FROM servers s JOIN private_keys pk ON pk.id = s.private_key_id WHERE s.id = %d`, coolify.LocalServerID), &loc); err == nil && len(loc) == 1 {
		b.man.LocalUser, b.man.LocalKeyUUID = loc[0].User, loc[0].Key
	}

	skipTop := map[string]bool{"source": true, "sentinel": true, "metrics": true,
		"webhooks-during-maintenance": true, "clone": true, "backups": !b.req.IncludeBackups}
	entries, err := os.ReadDir(coolify.BaseDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if skipTop[e.Name()] {
			continue
		}
		b.addPath(filepath.Join(coolify.BaseDir, e.Name()), "")
	}

	// Volumes and bind mounts registered in Coolify for resources on this server.
	localOwner := map[string]string{}
	for _, r := range local {
		localOwner[r.Morph()+"#"+fmt.Sprint(r.ID)] = r.UUID
	}
	var children []struct {
		Morph string `json:"morph"`
		ID    int64  `json:"id"`
		SID   int64  `json:"service_id"`
	}
	_ = b.in.Query(ctx, `SELECT 'App\Models\ServiceApplication' AS morph, id, service_id FROM service_applications WHERE deleted_at IS NULL
UNION ALL SELECT 'App\Models\ServiceDatabase', id, service_id FROM service_databases WHERE deleted_at IS NULL`, &children)
	for _, c := range children {
		if u, ok := localOwner[coolify.MorphService+"#"+fmt.Sprint(c.SID)]; ok {
			localOwner[c.Morph+"#"+fmt.Sprint(c.ID)] = u
		}
	}
	var vols []struct {
		Name  string  `json:"name"`
		Host  *string `json:"host_path"`
		Type  string  `json:"resource_type"`
		ResID int64   `json:"resource_id"`
	}
	if err := b.in.Query(ctx, `SELECT name, host_path, resource_type, resource_id FROM local_persistent_volumes`, &vols); err != nil {
		return err
	}
	for _, v := range vols {
		owner, ok := localOwner[v.Type+"#"+fmt.Sprint(v.ResID)]
		if !ok {
			continue
		}
		if v.Host != nil && strings.TrimSpace(*v.Host) != "" {
			b.addPath(*v.Host, owner)
		} else {
			b.addVolume(ctx, v.Name, owner)
		}
	}
	var files []struct {
		Path  string `json:"fs_path"`
		Type  string `json:"resource_type"`
		ResID int64  `json:"resource_id"`
	}
	if err := b.in.Query(ctx, `SELECT fs_path, resource_type, resource_id FROM local_file_volumes`, &files); err == nil {
		for _, f := range files {
			if owner, ok := localOwner[f.Type+"#"+fmt.Sprint(f.ResID)]; ok {
				b.addPath(f.Path, owner)
			}
		}
	}
	for _, r := range local {
		if err := b.fromContainers(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
