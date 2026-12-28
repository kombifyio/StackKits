package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mtalavi/coolify-mirror/internal/archive"
	"github.com/mtalavi/coolify-mirror/internal/coolify"
)

// Consistency modes for running containers while their volumes are saved.
const (
	ConsistencyPause = "pause" // freeze (crash-consistent snapshot, no restart)
	ConsistencyStop  = "stop"  // clean stop + start
	ConsistencyLive  = "live"  // no interruption (not safe for databases)
)

// Image modes.
const (
	ImagesApps = "apps" // images of applications (lets the target skip rebuilds)
	ImagesAll  = "all"  // every image used by the saved resources
	ImagesNone = "none"
)

// BackupRequest describes what to back up.
type BackupRequest struct {
	ExpectedPlan   []byte
	Mode           string
	Resources      []coolify.Resource // selective mode: final list incl. dependencies
	OutputDir      string
	Consistency    string
	Images         string
	IncludeBackups bool // full mode: also /data/coolify/backups (database backup files)
	// Key, when set, is the caller's archive key (kombify fork): it is used
	// instead of a new one and is never written next to the backup file.
	Key string
	// Drained maps resources stopped by a relocation drain to the compose
	// services that ran before it (kombify fork, DrainRecord.Running).
	Drained map[string][]string
}

// BackupResult describes the finished backup file.
type BackupResult struct {
	Path     string
	Key      string
	Size     int64
	RawBytes int64
	Duration time.Duration
	Manifest *Manifest
}

type saveItem struct {
	kind       string // path | volume | image | dump
	dump       *DumpEntry
	path       PathEntry
	vol        VolumeEntry
	img        ImageEntry
	mountpoint string
	running    []string // running containers using a volume
	step       *Step
}

type backupper struct {
	in       *coolify.Instance
	req      BackupRequest
	pr       *Progress
	man      *Manifest
	export   []byte
	bundle   []byte
	items    []*saveItem
	pathSeen map[string]bool
	volSeen  map[string]bool
	imgSeen  map[string]bool
}

// Backup creates an encrypted backup file and returns its location and key.
func Backup(ctx context.Context, in *coolify.Instance, req BackupRequest, pr *Progress) (res *BackupResult, err error) {
	defer func() { pr.End(err) }()
	unlock, err := Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	start := time.Now()
	if req.Consistency == "" {
		req.Consistency = ConsistencyPause
	}
	if req.Images == "" {
		req.Images = ImagesApps
	}
	if req.OutputDir == "" {
		req.OutputDir = BackupsDir
	}
	b := &backupper{in: in, req: req, pr: pr, pathSeen: map[string]bool{}, volSeen: map[string]bool{}, imgSeen: map[string]bool{}}
	v4, v6 := in.PublicIPs(ctx)
	b.man = &Manifest{Format: FormatName, ToolVersion: Version, CreatedAt: time.Now().UTC(), Mode: req.Mode,
		Source:  SourceInfo{Hostname: in.Hostname, IPv4: v4, IPv6: v6, CoolifyVersion: in.Version, Arch: in.Arch},
		Options: BackupOptions{Consistency: req.Consistency, Images: req.Images, IncludeBackups: req.IncludeBackups}}

	stRead := pr.Add("Read Coolify configuration", 0)
	stMeasure := pr.Add("Measure data", 0)

	stRead.Begin("database")
	compat := CheckCompat(ctx, in)
	if len(compat.Blockers) > 0 {
		err = fmt.Errorf("backup not possible: %s", strings.Join(compat.Blockers, "; "))
		stRead.Fail(err)
		return nil, err
	}
	for _, w := range compat.Warnings {
		pr.Warn("%s", w)
	}
	if compat.Failed != "" {
		pr.Warn("backing up works, restoring onto Coolify %s is refused for now: %s", in.Version, compat.Failed)
	}
	if req.Mode == ModeFull {
		err = b.discoverFull(ctx)
	} else {
		err = b.discoverSelective(ctx)
	}
	if err != nil {
		stRead.Fail(err)
		return nil, err
	}
	var owners []string
	var local []coolify.Resource
	for _, r := range b.man.Resources {
		if r.Local() {
			owners = append(owners, r.UUID)
			local = append(local, r)
		}
	}
	b.planDumps(ctx, owners)
	stRead.SetDetail("host dependencies")
	if err = b.planHostDeps(ctx, local); err != nil {
		stRead.Fail(err)
		return nil, err
	}
	b.recordRuntime(ctx, local)
	if len(req.ExpectedPlan) > 0 {
		if err := MatchRelocationManifest(req.ExpectedPlan, b.man); err != nil {
			return nil, err
		}
	}
	// Coolify's own Server Transfer bundle of the same resources, so the backup
	// also carries the official export format.
	stRead.SetDetail("Coolify transfer bundle")
	if bundle, err := in.TransferBundle(ctx, owners); err != nil {
		pr.Warn("Coolify's own transfer export failed (the backup is complete without it): %v", err)
	} else if bundle != nil {
		b.bundle = bundle
		b.man.HasTransferBundle = true
	}
	stRead.Finish(fmt.Sprintf("%d resource(s)", len(b.man.Resources)))

	stMeasure.Begin("")
	if err = b.measure(ctx, stMeasure); err != nil {
		stMeasure.Fail(err)
		return nil, err
	}
	stMeasure.Finish(HumanBytes(b.man.TotalBytes))

	if err = os.MkdirAll(req.OutputDir, 0o700); err != nil {
		return nil, err
	}
	if free := FreeSpace(req.OutputDir); free >= 0 && free < b.man.TotalBytes/2 {
		pr.Warn("only %s free in %s for up to %s of data; the backup may not fit", HumanBytes(free), req.OutputDir, HumanBytes(b.man.TotalBytes))
	}

	// Steps for the heavy work, now that we know what there is.
	stDB := pr.Add("Save Coolify database", 0)
	for _, it := range b.items {
		switch it.kind {
		case "path":
			it.step = pr.Add("Files  "+it.path.Path, it.path.Size)
		case "volume":
			it.step = pr.Add("Volume "+it.vol.Name, it.vol.Size)
		case "image":
			it.step = pr.Add(imageTitle(it.img.Refs), it.img.Size)
		case "dump":
			it.step = pr.Add("Database dump "+it.dump.Container, 0)
		}
	}
	stFinal := pr.Add("Finish and verify backup file", 0)

	key := req.Key
	if key == "" {
		key = NewPassphrase()
	}
	name := fmt.Sprintf("coolify-%s-%s-%s.cmb", safeName(in.Hostname), req.Mode, time.Now().Format("20060102-150405"))
	final := filepath.Join(req.OutputDir, name)
	tmp := final + ".part"
	w, err := archive.Create(tmp, key)
	if err != nil {
		return nil, err
	}
	pr.Output = w.Written
	ok := false
	defer func() {
		if !ok {
			w.Abort()
			_ = os.Remove(tmp)
		}
	}()

	manJSON, _ := json.MarshalIndent(b.man, "", " ")
	if err = w.AddBytes(entryManifest, manJSON); err != nil {
		return nil, err
	}
	if b.bundle != nil {
		if err = w.AddBytes(entryTransfer, b.bundle); err != nil {
			return nil, err
		}
	}

	stDB.Begin("")
	if err = b.saveDatabase(ctx, w, stDB); err != nil {
		stDB.Fail(err)
		return nil, err
	}

	if err = b.saveItems(ctx, w); err != nil {
		return nil, err
	}

	stFinal.Begin("flushing")
	if err = w.Close(); err != nil {
		stFinal.Fail(err)
		return nil, err
	}
	if err = os.Rename(tmp, final); err != nil {
		stFinal.Fail(err)
		return nil, err
	}
	ok = true
	if req.Key == "" {
		_ = os.WriteFile(final+".key", []byte(key+"\n"), 0o600)
	}
	st, _ := os.Stat(final)
	stFinal.SetDetail("verifying")
	if err = VerifyFile(ctx, final, key, nil); err != nil {
		stFinal.Fail(err)
		return nil, fmt.Errorf("the backup file failed verification: %w", err)
	}
	stFinal.Finish(HumanBytes(st.Size()))
	return &BackupResult{Path: final, Key: key, Size: st.Size(), RawBytes: w.RawWritten(),
		Duration: time.Since(start), Manifest: b.man}, nil
}

func safeName(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "server"
	}
	return b.String()
}

// VerifyFile reads the whole backup, checking encryption tags, compression
// checksums and archive structure. progress receives consumed file bytes.
func VerifyFile(ctx context.Context, path, key string, progress func(int64)) error {
	r, err := archive.Open(path, key)
	if err != nil {
		return err
	}
	defer r.Close()
	var last int64
	buf := make([]byte, 1<<20)
	sawManifest := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Name == entryManifest {
			sawManifest = true
		}
		if _, err := io.CopyBuffer(io.Discard, r, buf); err != nil {
			return err
		}
		if progress != nil {
			c := r.Consumed()
			progress(c - last)
			last = c
		}
	}
	if !sawManifest {
		return errors.New("backup has no manifest")
	}
	return nil
}
