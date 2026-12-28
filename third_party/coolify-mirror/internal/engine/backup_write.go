package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mtalavi/coolify-mirror/internal/archive"
	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/docker"
)

// --- writing -------------------------------------------------------------------

func (b *backupper) saveDatabase(ctx context.Context, w *archive.Writer, st *Step) error {
	if b.req.Mode != ModeFull {
		if err := w.AddBytes(entryExport, b.export); err != nil {
			return err
		}
		// Registry logins, so images from private registries can be pulled on the target.
		if c, err := os.ReadFile("/root/.docker/config.json"); err == nil {
			if err := w.AddBytes(entryDockerConfig, c); err != nil {
				return err
			}
		}
		st.Finish(HumanBytes(int64(len(b.export))))
		return nil
	}
	st.SetDetail("pg_dump")
	tmp, err := os.CreateTemp(b.req.OutputDir, ".coolify-db-*.dump")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := b.in.Dump(ctx, tmp); err != nil {
		return err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := w.AddStream(entryDump, size, tmp, nil); err != nil {
		return err
	}
	env, err := os.ReadFile(coolify.EnvPath)
	if err != nil {
		return err
	}
	if err := w.AddBytes(entryEnv, env); err != nil {
		return err
	}
	if c, err := os.ReadFile(filepath.Join(coolify.SourceDir, "docker-compose.custom.yml")); err == nil {
		if err := w.AddBytes(entryCustomCompose, c); err != nil {
			return err
		}
	}
	if c, err := os.ReadFile("/root/.docker/config.json"); err == nil {
		if err := w.AddBytes(entryDockerConfig, c); err != nil {
			return err
		}
	}
	st.Finish(HumanBytes(size))
	return nil
}

func (b *backupper) saveItems(ctx context.Context, w *archive.Writer) error {
	// Paths and volumes used by the same running containers are saved while
	// those containers are frozen (or stopped) once.
	var group []string
	groupKey := "\x00"
	flush := func() error {
		err := resume(b.req.Consistency, group)
		group, groupKey = nil, "\x00"
		return err
	}
	defer func() { _ = flush() }()

	// enter freezes the containers of a new group. The users are looked up
	// again right now: the list from the measuring step may be stale.
	enter := func(it *saveItem) error {
		key := strings.Join(it.running, ",")
		if key == groupKey {
			return nil
		}
		if err := flush(); err != nil {
			return err
		}
		groupKey = key
		if len(it.running) == 0 || b.req.Consistency == ConsistencyLive {
			return nil
		}
		var users []string
		if it.kind == "volume" {
			users, _ = volumeUsers(ctx, it.vol.Name)
		} else {
			users, _ = docker.BindUsers(ctx, it.path.Path)
		}
		if len(users) == 0 {
			return nil
		}
		it.step.Begin(fmt.Sprintf("%s %d container(s)", b.req.Consistency, len(users)))
		savePaused(b.req.Consistency, users)
		var err error
		if b.req.Consistency == ConsistencyStop {
			err = docker.Stop(ctx, users...)
		} else {
			err = docker.Pause(ctx, users...)
		}
		if err == nil {
			group = users
			return nil
		}
		// Some containers may have changed state before the error: remember
		// exactly those so they are resumed later.
		rctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var changed []string
		for _, id := range users {
			running, paused := docker.State(rctx, id)
			if (b.req.Consistency == ConsistencyStop && !running) || (b.req.Consistency != ConsistencyStop && paused) {
				changed = append(changed, id)
			}
		}
		group = changed
		if len(changed) > 0 {
			savePaused(b.req.Consistency, changed)
		} else {
			clearPaused()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.pr.Warn("could not %s every container using %s (%v); copying the rest live", b.req.Consistency, it.step.Title, err)
		return nil
	}
	frozen := func() string {
		if len(group) > 0 {
			return fmt.Sprintf("%d container(s) %sd", len(group), b.req.Consistency)
		}
		return ""
	}

	imgIndex := 0
	for _, it := range b.items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch it.kind {
		case "path":
			if err := enter(it); err != nil {
				return err
			}
			it.step.Begin(frozen())
			stats, err := w.AddTree(prefixPaths+it.path.Path, it.path.Path, archive.TreeOptions{
				Ctx: ctx, Progress: it.step.Advance, Skip: b.pathSkip(it.path.Path),
				Warn: func(m string) { b.pr.Warn("%s", m) }})
			if err != nil {
				it.step.Fail(err)
				return fmt.Errorf("save %s: %w", it.path.Path, err)
			}
			it.step.Finish(fmt.Sprintf("%s · %d files", HumanBytes(stats.Bytes), stats.Files))

		case "volume":
			if it.vol.External {
				it.step.Begin("")
				it.step.Finish("definition only (data lives outside the volume)")
				continue
			}
			if it.vol.Dumped {
				it.step.Begin("")
				it.step.Finish("saved as a database dump")
				continue
			}
			if err := enter(it); err != nil {
				return err
			}
			it.step.Begin(frozen())
			stats, err := w.AddTree(prefixVolumes+"/"+it.vol.Name, it.mountpoint, archive.TreeOptions{
				Ctx: ctx, Progress: it.step.Advance, Warn: func(m string) { b.pr.Warn("%s", m) }})
			if err != nil {
				it.step.Fail(err)
				return fmt.Errorf("save volume %s: %w", it.vol.Name, err)
			}
			it.step.Finish(fmt.Sprintf("%s · %d files", HumanBytes(stats.Bytes), stats.Files))

		case "dump":
			it.step.Begin(it.dump.Engine + " dump, database keeps running")
			if err := saveDump(ctx, w, it.dump, it.step); err != nil {
				it.step.Fail(err)
				return err
			}
			it.step.Finish(HumanBytes(it.dump.Size))

		case "image":
			if err := flush(); err != nil {
				return err
			}
			it.step.Begin("docker save")
			if err := b.saveImages(ctx, w, fmt.Sprintf("%s/%d", prefixImages, imgIndex), it); err != nil {
				it.step.Fail(err)
				return err
			}
			imgIndex++
			it.step.Finish(HumanBytes(it.img.Size))
		}
	}
	return flush()
}

// volumeUsers lists running containers (other than Coolify's own) mounting a volume.
func volumeUsers(ctx context.Context, volume string) ([]string, error) {
	cs, err := docker.RunningUsing(ctx, volume)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range cs {
		if docker.IsInfra(c.Names) || c.Label("coolify-mirror.share") != "" {
			continue
		}
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)
	return ids, nil
}

func (b *backupper) saveImages(ctx context.Context, w *archive.Writer, prefix string, it *saveItem) error {
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		err := docker.Save(ctx, it.img.Refs, pw)
		pw.CloseWithError(err)
		errc <- err
	}()
	err := w.AddTarStream(prefix, pr, it.step.Advance)
	pr.CloseWithError(err)
	if serr := <-errc; serr != nil {
		return fmt.Errorf("docker save: %w", serr)
	}
	return err
}
