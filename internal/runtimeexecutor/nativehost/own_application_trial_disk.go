package nativehost

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/klauspost/compress/zstd"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
)

// Docker has no disk quota on an ordinary ext4 server, neither for a volume nor
// for the writable layer of a container. Three things keep a trial from filling
// the disk instead:
//
//   - every image is measured before the engine gets it, because the engine
//     finishes an import even when nobody waits for it any more;
//   - a container cannot reserve space without writing it (trialAllocations),
//     so the disk fills no faster than it writes;
//   - the watch looks often and stops the containers a whole trialDiskHeadroom
//     before the space the trial promises to leave is touched.
const (
	trialFreeDisk      = 2 << 30
	trialDiskHeadroom  = 1 << 30
	trialFreeFiles     = 50_000
	trialFilesHeadroom = 50_000
	trialDiskInterval  = 20 * time.Millisecond
	// trialImageLimit bounds what one image and the copies of its content take.
	// The engine cannot be stopped while it unpacks, and more would not end
	// within the time of a trial.
	trialImageLimit = 16 << 30
	// trialBlock is what the smallest file or directory takes on disk.
	trialBlock = 4 << 10
	// trialZstdWindow is the largest window a zstd layer may ask memory for.
	trialZstdWindow = 128 << 20
)

// trialSpace is disk space and the number of files (inodes) in it.
type trialSpace struct{ bytes, files uint64 }

func (s trialSpace) plus(more trialSpace) trialSpace {
	return trialSpace{s.bytes + more.bytes, s.files + more.files}
}

func (s trialSpace) times(n uint64) trialSpace { return trialSpace{s.bytes * n, s.files * n} }

// trialDisks are the paths a trial fills: images, volumes and the archive an
// image is imported from.
type trialDisks []string

func (r *OwnApplicationRuntime) trialDisks(ctx context.Context) (trialDisks, error) {
	root, err := trialDocker(ctx, standaloneComposeDockerRootArgs...)
	if err != nil {
		return nil, trialRefusal(TrialUnavailable, "the local Docker engine does not answer: %v", err)
	}
	disks := trialDisks{r.ops.workspaceRoot, strings.TrimSpace(root)}
	if _, err := os.Stat("/var/lib/containerd"); err == nil {
		disks = append(disks, "/var/lib/containerd")
	}
	return disks, nil
}

// trialKept is what has to be free for a trial to go on.
var trialKept = trialSpace{trialFreeDisk + trialDiskHeadroom, trialFreeFiles + trialFilesHeadroom}

// admit refuses to go on when less than needed is left above the point at which
// a trial ends.
func (d trialDisks) admit(needed trialSpace) error {
	if short := d.shortage(trialKept, needed); short != nil {
		return trialDiskFull(short.disk, short.unit, short.free, short.kept, short.needed)
	}
	return nil
}

// diskShortage is a disk that cannot take needed and still keep kept free.
type diskShortage struct {
	disk, unit         string
	free, kept, needed uint64
}

func (d trialDisks) shortage(kept, needed trialSpace) *diskShortage {
	for _, disk := range d {
		if free, ok := hostpreflight.FreeBytes(disk); !ok || free < kept.bytes+needed.bytes {
			return &diskShortage{disk, "MiB of free disk", free >> 20, kept.bytes >> 20, needed.bytes >> 20}
		}
		// A file system that makes inodes as it needs them reports none.
		if free, ok := hostpreflight.FreeFiles(disk); ok && free < kept.files+needed.files {
			return &diskShortage{disk, "free inodes", free, kept.files, needed.files}
		}
	}
	return nil
}

func trialDiskFull(disk, unit string, free, kept, needed uint64) error {
	if needed == 0 {
		return trialRefusal(TrialDiskInsufficient, "a trial ends below %d %s; %s has %d", kept, unit, disk, free)
	}
	return trialRefusal(TrialDiskInsufficient, "a trial ends below %d %s and this image needs at least %d more; %s has %d", kept, unit, needed, disk, free)
}

// watch calls full once, as soon as the disk is too full for the trial.
func (d trialDisks) watch(ctx context.Context, full func(error)) {
	tick := time.NewTicker(trialDiskInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := d.admit(trialSpace{}); err != nil {
				full(err)
				return
			}
		}
	}
}

// admitImport measures the archive of one image and refuses it when the disk
// cannot hold what the engine makes of it: a copy of its layers, their content,
// and the copy of that content Docker puts into every new volume mounted over
// it. Only what is measured here may reach the engine.
func (t *ownTrial) admitImport(ctx context.Context, archive io.ReadSeeker, manifest *v1.Manifest, compressed uint64, mounts []string) error {
	copied, err := measureTrialImage(ctx, archive, manifest, mounts, func(needed trialSpace) error {
		if needed.bytes > trialImageLimit {
			return trialRefusal(TrialTimeLimit, "the image unpacks to more than %d GiB, too much for a trial; it may need the real creation", trialImageLimit>>30)
		}
		return t.disks.admit(needed.plus(t.volumes).plus(trialSpace{bytes: compressed}))
	})
	// The containers, and with them the volumes, are created after all imports.
	t.volumes = t.volumes.plus(copied)
	return err
}

// measureTrialImage reads every layer in the archive once and returns what the
// volumes at mounts copy from it. admit gets the space needed so far and ends
// it early, so that a layer which unpacks without end is not read to its end.
func measureTrialImage(ctx context.Context, archive io.ReadSeeker, manifest *v1.Manifest, mounts []string, admit func(trialSpace) error) (trialSpace, error) {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return trialSpace{}, err
	}
	// The archive holds a repeated layer once, the engine unpacks it each time.
	repeats := map[string]uint64{}
	for _, layer := range manifest.Layers {
		repeats[layer.Digest.Hex]++
	}
	size := trialImageSize{admit: admit, volumes: make([]trialVolumeSize, len(mounts))}
	for i, mount := range mounts {
		size.volumes[i].path = strings.TrimPrefix(mount, "/")
	}
	files := tar.NewReader(archive)
	for {
		file, err := files.Next()
		if errors.Is(err, io.EOF) {
			return size.copied(), nil
		}
		if err != nil {
			return trialSpace{}, err
		}
		if hex, layer := strings.CutSuffix(file.Name, ".tar.gz"); layer {
			if err = size.add(ctx, files, max(repeats[hex], 1)); err != nil {
				return trialSpace{}, err
			}
		}
	}
}

// trialImageSize adds up the layers of one image.
type trialImageSize struct {
	admit   func(trialSpace) error
	content trialSpace
	volumes []trialVolumeSize
}

// trialVolumeSize is the content of an image under one mount path. whole: a
// link at or above the path, or a hard link out of it, may put any other
// content of the image there.
type trialVolumeSize struct {
	path    string
	content trialSpace
	whole   bool
}

// copied is what the new volumes take.
func (s *trialImageSize) copied() trialSpace {
	var copied trialSpace
	for _, volume := range s.volumes {
		if volume.whole {
			copied = copied.plus(s.content)
		} else {
			copied = copied.plus(volume.content)
		}
	}
	return copied
}

// add reads one layer the way the engine does, with the same archive reader.
func (s *trialImageSize) add(ctx context.Context, layer io.Reader, repeats uint64) error {
	unpacked, done, err := unpackTrialLayer(layer)
	if err != nil {
		return err
	}
	defer done()
	raw := &trialLayerReader{ctx: ctx, next: unpacked}
	entries := tar.NewReader(raw)
	previous := ""
	// The engine keeps about ten small files of its own for every layer.
	s.content = s.content.plus(trialSpace{bytes: 16 * trialBlock, files: 16}.times(repeats))
	for {
		before := raw.read
		entry, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return s.addRest(ctx, raw, repeats)
		}
		if err != nil {
			return trialLayerError(ctx, err)
		}
		// Before any arithmetic: a size that is admitted cannot overflow it.
		if err = s.admit(trialSpace{bytes: uint64(max(entry.Size, 0))}); err != nil { // #nosec G115 -- not negative
			return err
		}
		name := strings.TrimPrefix(path.Clean("/"+entry.Name), "/")
		// The engine makes missing parent directories. An entry next to the one
		// before it adds none.
		created := 1 + missingParents(previous, name)
		takes := trialSpace{files: created, bytes: (created - 1) * trialBlock}
		takes.bytes += (uint64(max(entry.Size, 0)) + trialBlock - 1) / trialBlock * trialBlock // #nosec G115 -- not negative
		if entry.Typeflag == tar.TypeDir || len(entry.Linkname) > 59 || hasExtendedAttributes(entry) {
			takes.bytes += trialBlock
		}
		previous = name
		// The classic engine also keeps the headers, encoded as text.
		header := trialSpace{bytes: (raw.read - before) / 3 * 4}
		s.content = s.content.plus(takes.plus(header).times(repeats))
		for i := range s.volumes {
			s.volumes[i].add(entry, name, takes.times(repeats))
		}
		if err = s.admit(s.content.plus(s.copied())); err != nil {
			return err
		}
		if _, err = io.Copy(io.Discard, entries); err != nil { // #nosec G110 -- its size was admitted
			return trialLayerError(ctx, err)
		}
	}
}

// addRest counts what follows the last entry, which the classic engine keeps.
func (s *trialImageSize) addRest(ctx context.Context, raw io.Reader, repeats uint64) error {
	for {
		n, err := io.CopyN(io.Discard, raw, 1<<20)
		if err != nil && !errors.Is(err, io.EOF) {
			return trialLayerError(ctx, err)
		}
		s.content.bytes += uint64(n) / 3 * 4 * repeats // #nosec G115 -- not negative
		if refused := s.admit(s.content.plus(s.copied())); refused != nil || err != nil {
			return refused
		}
	}
}

func (v *trialVolumeSize) add(entry *tar.Header, name string, takes trialSpace) {
	inside := name == v.path || strings.HasPrefix(name, v.path+"/")
	if inside {
		v.content = v.content.plus(takes)
	}
	switch entry.Typeflag {
	case tar.TypeSymlink:
		v.whole = v.whole || name == v.path || strings.HasPrefix(v.path, name+"/")
	case tar.TypeLink:
		target := strings.TrimPrefix(path.Clean("/"+entry.Linkname), "/")
		v.whole = v.whole || inside && !strings.HasPrefix(target, v.path+"/")
	}
}

// missingParents counts the directories above name that the entry before it
// does not share. It may count one that exists, never the other way round.
func missingParents(previous, name string) uint64 {
	before, parts := strings.Split(previous, "/"), strings.Split(name, "/")
	shared := 0
	for shared < len(before) && shared < len(parts)-1 && before[shared] == parts[shared] {
		shared++
	}
	return uint64(len(parts) - 1 - shared) // #nosec G115 -- shared is smaller
}

func hasExtendedAttributes(entry *tar.Header) bool {
	for key := range entry.PAXRecords {
		if strings.HasPrefix(key, "SCHILY.xattr.") {
			return true
		}
	}
	return false
}

// trialLayerReader counts what it reads and ends with its context.
type trialLayerReader struct {
	ctx  context.Context
	next io.Reader
	read uint64
}

func (r *trialLayerReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.next.Read(p)
	r.read += uint64(n) // #nosec G115 -- not negative
	return n, err
}

func trialLayerError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &ImageRefusal{Code: ImageRefusalImport, Err: fmt.Errorf("the image has a damaged layer: %w", err)}
}

// unpackTrialLayer recognizes the compression by content like the engine does.
// What only the engine would unpack is refused, because nobody measured it.
func unpackTrialLayer(layer io.Reader) (io.Reader, func(), error) {
	buffered := bufio.NewReaderSize(layer, 64<<10)
	start, _ := buffered.Peek(6)
	starts := func(magic ...byte) bool { return bytes.HasPrefix(start, magic) }
	switch {
	case starts(0x1f, 0x8b, 0x08):
		unpacked, err := gzip.NewReader(buffered)
		if err != nil {
			return nil, nil, &ImageRefusal{Code: ImageRefusalImport, Err: fmt.Errorf("the image has a damaged layer: %w", err)}
		}
		return unpacked, func() {}, nil
	case starts(0x28, 0xb5, 0x2f, 0xfd), len(start) >= 4 && start[0]&0xf0 == 0x50 && bytes.Equal(start[1:4], []byte{0x2a, 0x4d, 0x18}):
		unpacked, err := zstd.NewReader(buffered, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(trialZstdWindow))
		if err != nil {
			return nil, nil, &ImageRefusal{Code: ImageRefusalImport, Err: fmt.Errorf("the image has a damaged layer: %w", err)}
		}
		return unpacked, unpacked.Close, nil
	case starts('B', 'Z', 'h'), starts(0xfd, '7', 'z', 'X', 'Z', 0x00):
		return nil, nil, &ImageRefusal{Code: ImageRefusalUnsupported, Err: errors.New("a layer of the image is neither gzip nor zstd compressed")}
	}
	return buffered, func() {}, nil
}
