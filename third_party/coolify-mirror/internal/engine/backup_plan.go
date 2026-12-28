package engine

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/archive"
	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/docker"
)

func (b *backupper) measure(ctx context.Context, st *Step) error {
	var total int64
	for _, it := range b.items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch it.kind {
		case "path":
			st.SetDetail(it.path.Path)
			n, _, err := archive.TreeSize(it.path.Path, b.pathSkip(it.path.Path))
			if err != nil {
				b.pr.Warn("cannot measure %s: %v", it.path.Path, err)
			}
			it.path.Size = n
			total += n
			// Containers writing into this directory through a bind mount are
			// frozen while it is copied, exactly like volume users.
			it.running, _ = docker.BindUsers(ctx, it.path.Path)
		case "volume":
			st.SetDetail("volume " + it.vol.Name)
			if it.vol.External || it.vol.Dumped {
				continue
			}
			n, _, err := archive.TreeSize(it.mountpoint, nil)
			if err != nil {
				b.pr.Warn("cannot measure volume %s: %v", it.vol.Name, err)
			}
			it.vol.Size = n
			total += n
			it.running, _ = volumeUsers(ctx, it.vol.Name)
		case "image":
			st.SetDetail("image " + it.img.Refs[0])
			n := docker.ImageSize(ctx, it.img.Refs[0])
			if n < 0 {
				b.pr.Warn("image %s is not present locally; skipped", it.img.Refs[0])
				it.kind = "skip"
				continue
			}
			it.img.Size = n
			total += n
		}
	}
	// Merge all images into one `docker save` so shared layers are stored once.
	var imgs []*saveItem
	var rest []*saveItem
	for _, it := range b.items {
		switch it.kind {
		case "image":
			imgs = append(imgs, it)
		case "skip":
		default:
			rest = append(rest, it)
		}
	}
	// Paths first, then volumes; within each kind, items used by the same
	// containers are adjacent so those containers are frozen only once.
	sort.SliceStable(rest, func(i, j int) bool {
		a, c := rest[i], rest[j]
		if a.kind != c.kind {
			return a.kind == "path"
		}
		return strings.Join(a.running, ",") < strings.Join(c.running, ",")
	})
	if len(imgs) > 0 {
		merged := &saveItem{kind: "image"}
		for _, it := range imgs {
			merged.img.Refs = append(merged.img.Refs, it.img.Refs...)
			merged.img.Size += it.img.Size
		}
		rest = append(rest, merged)
	}
	b.items = rest
	b.man.TotalBytes = total
	b.man.Paths, b.man.Volumes, b.man.Images = nil, nil, nil
	for _, it := range b.items {
		switch it.kind {
		case "path":
			b.man.Paths = append(b.man.Paths, it.path)
		case "volume":
			b.man.Volumes = append(b.man.Volumes, it.vol)
		case "image":
			b.man.Images = append(b.man.Images, it.img)
		case "dump":
			b.man.Dumps = append(b.man.Dumps, *it.dump)
		}
	}
	return nil
}

// planDumps replaces the raw copy of PostgreSQL/MySQL/MariaDB data volumes by
// native dumps for databases that are running now.
func (b *backupper) planDumps(ctx context.Context, owners []string) {
	vols := map[string]*saveItem{}
	for _, it := range b.items {
		if it.kind == "volume" {
			vols[it.vol.Name] = it
		}
	}
	for _, owner := range owners {
		cs, err := docker.Containers(ctx, "label=com.docker.compose.project="+owner, "status=running")
		if err != nil {
			continue
		}
		for _, c := range cs {
			d, note := detectDump(ctx, c.ID, owner)
			if note != "" {
				b.pr.Warn("%s", note)
			}
			if d == nil {
				continue
			}
			v := vols[d.Volume]
			if v == nil || v.vol.External {
				continue
			}
			v.vol.Dumped = true
			b.items = append(b.items, &saveItem{kind: "dump", dump: d})
		}
	}
}

func (b *backupper) pathSkip(root string) func(string) bool {
	if root == filepath.Join(coolify.BaseDir, "ssh") {
		return func(rel string) bool { return rel == "mux" || strings.HasPrefix(rel, "mux/") }
	}
	return nil
}
