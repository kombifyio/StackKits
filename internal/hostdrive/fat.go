package hostdrive

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// errDriveDamaged reports a FAT volume on which two files share space, or a file
// uses space that is marked free. The kernel mounts such a volume without a word
// and gives the space of one file to the next, so nothing may be written to it.
var errDriveDamaged = errors.New("the file system of this drive is damaged, as after pulling it out while it was written to, so nothing is written to it; let a Windows computer or a Mac check and repair the drive, then repeat")

// repairOrRefuseFAT lets a FAT volume be mounted for writing only when its files
// and its allocation table agree. FAT has no journal: when a drive is pulled
// while a file is flushed, the folder already names the clusters of the file and
// the table still calls them free. The next file then gets the same clusters, and
// deleting the first one empties the second.
//
// Files that a copy left unfinished are worth nothing, so damage that touches
// only those is taken away here. Any other damage needs the owner's decision.
func repairOrRefuseFAT(ctx context.Context, drive Drive, point string) error {
	damaged, err := fatDamage(ctx, drive.Path)
	if err != nil {
		return fmt.Errorf("check %s: %w", drive.Name, err)
	}
	if len(damaged) == 0 {
		return nil
	}
	if slices.ContainsFunc(damaged, func(name string) bool { return !unfinishedFile(name) }) {
		return damagedDrive(drive.Name, damaged)
	}
	if err := removeUnfinished(ctx, drive, point, damaged); err != nil {
		return fmt.Errorf("%w (%w)", damagedDrive(drive.Name, damaged), err)
	}
	if damaged, err = fatDamage(ctx, drive.Path); err != nil {
		return fmt.Errorf("check %s: %w", drive.Name, err)
	}
	if len(damaged) != 0 {
		return damagedDrive(drive.Name, damaged)
	}
	return nil
}

func damagedDrive(name string, damaged []string) error {
	return fmt.Errorf("%s: %w; affected: %s", name, errDriveDamaged, affected(damaged))
}

func affected(damaged []string) string {
	const shown = 3
	var names []string
	for _, name := range damaged[:min(shown, len(damaged))] {
		names = append(names, strconv.Quote(name)) // a name from the drive can hold anything
	}
	text := strings.Join(names, ", ")
	if len(damaged) > shown {
		text += fmt.Sprintf(" and %d more", len(damaged)-shown)
	}
	return text
}

// unfinishedFile reports a file this package or Kopia was still writing. Both
// rename a file only after its content is complete.
func unfinishedFile(name string) bool {
	folder, rest, _ := strings.Cut(name, "/")
	base := path.Base(rest)
	return strings.EqualFold(folder, copyDirectory) &&
		(strings.EqualFold(base, partialName) || strings.Contains(strings.ToLower(base), ".f.tmp."))
}

// removeUnfinished deletes damaged unfinished files in a mount of its own, which
// allocates nothing. There, freeing clusters that are free already is the reported
// error to expect, so it must not make the volume read-only.
func removeUnfinished(ctx context.Context, drive Drive, point string, names []string) (returnErr error) {
	if err := attach(ctx, supportedFilesystems[drive.FSType], "nosuid,nodev,noexec,noatime,errors=continue", drive.Path, point); err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, unmount(ctx, point)) }()
	root, err := os.OpenRoot(point)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, name := range names {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// checkMountedFAT looks at a FAT volume that is mounted. Everything is flushed
// first, and the kernel answers from the same memory it writes from. Another
// application may write at this moment, so only damage that stays is damage.
func checkMountedFAT(ctx context.Context, root string) error {
	mounted, ok := mountAt(root)
	if !ok || mounted.fsType != "vfat" {
		return nil
	}
	for attempt := 1; ; attempt++ {
		if err := flushFilesystem(root); err != nil {
			return err
		}
		damaged, err := fatDamage(ctx, mounted.source)
		if err != nil || len(damaged) == 0 {
			return err
		}
		if attempt == 3 {
			return fmt.Errorf("%w; affected: %s", errDriveDamaged, affected(damaged))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// fatDamage names, without writing, every file and folder of a FAT volume whose
// clusters are marked free, end too early or belong to another one as well.
// Clusters no file uses, and the mark that a drive was not ejected, are harmless
// and stay unmentioned.
func fatDamage(ctx context.Context, device string) ([]string, error) {
	if !safeDevicePath.MatchString(device) {
		return nil, errors.New("not a disk")
	}
	disk, err := os.Open(device) // #nosec G304 -- validated device path, read only.
	if err != nil {
		return nil, err
	}
	defer func() { _ = disk.Close() }()
	volume, err := readFATVolume(disk)
	if err != nil {
		return nil, err
	}
	if err := volume.walk(ctx); err != nil {
		return nil, err
	}
	if len(volume.shared) != 0 {
		// The first file on a shared cluster looked whole when it was read.
		if err := volume.walk(ctx); err != nil {
			return nil, err
		}
	}
	return volume.damaged, nil
}

const (
	fatEntrySize      = 32
	fatAttributes     = 11
	fatLongName       = 0x0f
	fatVolumeLabel    = 0x08
	fatFolder         = 0x10
	fatFirstCluster   = 2
	fatMaximumEntries = 65536 // of one folder
)

type fatVolume struct {
	disk io.ReaderAt
	// table and data are where the first allocation table and the first cluster
	// begin. The kernel reads no other table.
	table, data  int64
	clusterBytes int64
	width        int64  // bytes of one table entry: 4 for FAT32, 2 for FAT16
	end          uint32 // the first number that is no cluster
	rootCluster  uint32 // FAT32 only
	rootArea     []byte // FAT16 keeps its root folder in front of the clusters

	window   []byte
	windowAt int64

	used    []uint64
	shared  map[uint32]bool
	damaged []string
}

func readFATVolume(disk io.ReaderAt) (*fatVolume, error) {
	unreadable := errors.New("the drive has no readable FAT file system")
	boot := make([]byte, 512)
	if _, err := disk.ReadAt(boot, 0); err != nil {
		return nil, err
	}
	short := func(at int) int64 { return int64(binary.LittleEndian.Uint16(boot[at:])) }
	long := func(at int) int64 { return int64(binary.LittleEndian.Uint32(boot[at:])) }
	sector, perCluster, reserved, tables := short(11), int64(boot[13]), short(14), int64(boot[16])
	if sector < 512 || sector > 4096 || sector&(sector-1) != 0 || perCluster == 0 || perCluster&(perCluster-1) != 0 || reserved == 0 || tables == 0 {
		return nil, unreadable
	}
	sectors, tableSectors, rootBytes := short(19), short(22), short(17)*fatEntrySize
	if sectors == 0 {
		sectors = long(32)
	}
	volume := &fatVolume{disk: disk, table: reserved * sector, clusterBytes: perCluster * sector, width: 2, windowAt: -1, shared: map[uint32]bool{}}
	if tableSectors == 0 {
		volume.width, tableSectors, volume.rootCluster = 4, long(36), binary.LittleEndian.Uint32(boot[44:])
	}
	rootAt := volume.table + tables*tableSectors*sector
	rootSectors := (rootBytes + sector - 1) / sector
	volume.data = rootAt + rootSectors*sector
	clusters := min((sectors*sector-volume.data)/volume.clusterBytes, tableSectors*sector/volume.width-fatFirstCluster)
	// A drive of the smallest size this package accepts has far more clusters than
	// FAT12 can count.
	if clusters <= 4084 || clusters > 0x0ffffff5 {
		return nil, unreadable
	}
	volume.end = uint32(clusters) + fatFirstCluster // #nosec G115 -- bounded above.
	if volume.width == 2 {
		volume.rootArea = make([]byte, rootBytes)
		if _, err := disk.ReadAt(volume.rootArea, rootAt); err != nil {
			return nil, err
		}
	}
	return volume, nil
}

// next returns the table entry of a cluster: 0 for a free one.
func (v *fatVolume) next(cluster uint32) (uint32, error) {
	const window = 4096
	offset := int64(cluster) * v.width
	if at := offset &^ (window - 1); at != v.windowAt {
		if v.window == nil {
			v.window = make([]byte, window)
		}
		v.windowAt = -1
		// The table may end inside the last window; what follows it is on the drive too.
		if _, err := v.disk.ReadAt(v.window, v.table+at); err != nil {
			return 0, err
		}
		v.windowAt = at
	}
	entry := v.window[offset-v.windowAt:]
	if v.width == 4 {
		return binary.LittleEndian.Uint32(entry) & 0x0fffffff, nil
	}
	return uint32(binary.LittleEndian.Uint16(entry)), nil
}

func (v *fatVolume) last(entry uint32) bool {
	if v.width == 4 {
		return entry >= 0x0ffffff8
	}
	return entry >= 0xfff8
}

// follow claims the clusters of one file or folder, at most limit of them, and
// reports whether they are all its own and reach a proper end.
func (v *fatVolume) follow(ctx context.Context, start uint32, limit int64, each func(uint32)) (count int64, whole bool, _ error) {
	for cluster := start; ; {
		if cluster < fatFirstCluster || cluster >= v.end || count == limit {
			return count, false, nil
		}
		word, bit := cluster/64, uint64(1)<<(cluster%64)
		if v.shared[cluster] || v.used[word]&bit != 0 {
			v.shared[cluster] = true
			return count, false, nil
		}
		v.used[word] |= bit
		if count%(1<<20) == 0 && ctx.Err() != nil {
			return count, false, ctx.Err()
		}
		count++
		each(cluster)
		following, err := v.next(cluster)
		if err != nil {
			return count, false, err
		}
		if v.last(following) {
			return count, true, nil
		}
		cluster = following
	}
}

type fatFolderRef struct {
	name  string
	start uint32
}

func (v *fatVolume) walk(ctx context.Context) error {
	v.used, v.damaged = make([]uint64, v.end/64+1), nil
	var pending []fatFolderRef
	if v.width == 4 {
		pending = append(pending, fatFolderRef{start: v.rootCluster})
	} else {
		found, err := v.entries(ctx, "", v.rootArea)
		if err != nil {
			return err
		}
		pending = found
	}
	for len(pending) != 0 {
		folder := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		var clusters []uint32
		_, whole, err := v.follow(ctx, folder.start, fatMaximumEntries*fatEntrySize/v.clusterBytes+1, func(cluster uint32) { clusters = append(clusters, cluster) })
		if err != nil {
			return err
		}
		content := make([]byte, 0, int64(len(clusters))*v.clusterBytes)
		for _, cluster := range clusters {
			end := int64(len(content))
			content = content[:end+v.clusterBytes]
			if _, err := v.disk.ReadAt(content[end:], v.data+int64(cluster-fatFirstCluster)*v.clusterBytes); err != nil {
				return err
			}
		}
		// A folder that was never written holds whatever was there before. The first
		// entry of a real one names the folder itself.
		if !whole || folder.name != "" && !strings.HasPrefix(string(content), ".          ") {
			v.damaged = append(v.damaged, folder.describe())
			continue
		}
		found, err := v.entries(ctx, folder.name, content)
		if err != nil {
			return err
		}
		pending = append(pending, found...)
	}
	return nil
}

func (f fatFolderRef) describe() string {
	if f.name == "" {
		return "/"
	}
	return f.name
}

// entries checks the files of a folder and returns the folders in it. Like the
// kernel it does not stop at the first empty entry.
func (v *fatVolume) entries(ctx context.Context, folder string, content []byte) ([]fatFolderRef, error) {
	var folders []fatFolderRef
	var long fatName
	for ; len(content) >= fatEntrySize; content = content[fatEntrySize:] {
		entry := content[:fatEntrySize]
		kind := entry[fatAttributes]
		switch {
		case entry[0] == 0 || entry[0] == 0xe5:
			long = fatName{}
			continue
		case kind&0x3f == fatLongName:
			long.add(entry)
			continue
		case kind&fatVolumeLabel != 0 || entry[0] == '.':
			long = fatName{}
			continue
		}
		name := path.Join(folder, long.of(entry))
		long = fatName{}
		start := uint32(binary.LittleEndian.Uint16(entry[26:]))
		if v.width == 4 {
			start |= uint32(binary.LittleEndian.Uint16(entry[20:])) << 16
		}
		if kind&fatFolder != 0 {
			folders = append(folders, fatFolderRef{name: name, start: start})
			continue
		}
		size := int64(binary.LittleEndian.Uint32(entry[28:]))
		if start == 0 && size == 0 {
			continue
		}
		count, whole, err := v.follow(ctx, start, int64(v.end), func(uint32) {})
		if err != nil {
			return nil, err
		}
		if !whole || count*v.clusterBytes < size {
			v.damaged = append(v.damaged, name)
		}
	}
	return folders, nil
}

// fatName collects a long file name, which stands in pieces, the last one first,
// in front of the entry it belongs to.
type fatName struct {
	units    []uint16
	checksum byte
}

func (n *fatName) add(entry []byte) {
	if entry[0]&0x40 != 0 || entry[13] != n.checksum {
		n.units, n.checksum = nil, entry[13]
	}
	var piece []uint16
	for _, field := range [][]byte{entry[1:11], entry[14:26], entry[28:32]} {
		for ; len(field) != 0; field = field[2:] {
			piece = append(piece, binary.LittleEndian.Uint16(field))
		}
	}
	n.units = append(piece, n.units...)
}

func (n *fatName) of(entry []byte) string {
	var sum byte
	for _, b := range entry[:fatAttributes] {
		sum = sum>>1 | sum<<7
		sum += b
	}
	if len(n.units) != 0 && sum == n.checksum {
		if end := slices.Index(n.units, 0); end >= 0 {
			n.units = n.units[:end]
		}
		return string(utf16.Decode(n.units))
	}
	name := strings.TrimRight(string(entry[:8]), " ")
	if extension := strings.TrimRight(string(entry[8:fatAttributes]), " "); extension != "" {
		name += "." + extension
	}
	return strings.ToValidUTF8(name, "?")
}
