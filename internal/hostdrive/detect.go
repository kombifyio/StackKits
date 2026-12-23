// Package hostdrive makes a drive the owner attached usable without technical
// knowledge: it finds drives, prepares an empty one, mounts one for media, and
// keeps a second copy of the backup on one. The copy is mirrored from the host,
// so the backup container keeps its fixed mounts, and it holds only encrypted
// data plus files free of household data. A drive's content is untrusted:
// every access below its root goes through os.Root.
package hostdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Drive states the owner can act on.
const (
	// StateReady is a filesystem the backup can be added to; nothing on it changes.
	StateReady = "ready"
	// StateBlank is a disk without partitions, filesystem or any known signature.
	StateBlank = "blank"
	// StateUnusable is a drive the backup cannot use; Reason says why.
	StateUnusable = "unusable"
)

// supportedFilesystems maps what lsblk reports to the kernel driver.
var supportedFilesystems = map[string]string{
	"ext2": "ext2", "ext3": "ext3", "ext4": "ext4", "xfs": "xfs", "btrfs": "btrfs",
	"exfat": "exfat", "vfat": "vfat", "ntfs": "ntfs3",
}

// Drive is one place a second copy could live: a filesystem on an attached
// drive, or a blank disk that has to be prepared first. The disk this server
// runs from is never one.
type Drive struct {
	// ID selects the drive: the filesystem UUID, or the device path of a blank disk.
	ID         string `json:"id"`
	State      string `json:"state"`
	Reason     string `json:"reason,omitempty"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	SizeBytes  int64  `json:"sizeBytes"`
	FSType     string `json:"fsType,omitempty"`
	UUID       string `json:"uuid,omitempty"`
	Label      string `json:"label,omitempty"`
	Removable  bool   `json:"removable"`
	MountPoint string `json:"mountPoint,omitempty"`
	// Package is installed before the first use, because the kernel of this
	// server came without the driver for this drive.
	Package string `json:"package,omitempty"`
	// readable is a write-protected drive whose files can still be read.
	readable bool
}

// OnlyReadable reports whether the files can be read but nothing is written.
func (d Drive) OnlyReadable() bool { return d.State == StateUnusable && d.readable }

// NotClosed reports a media drive that stays read-only because Windows had not
// closed it when it was mounted. MountForMedia looks again.
func (d Drive) NotClosed() bool {
	return d.OnlyReadable() && d.Reason == errWindowsUnfinished.Error()
}

// A drive sold as "4 GB" holds a little less than four billion bytes.
const minimumSize = 3_500_000_000

const (
	reasonTooSmall   = "too small: a drive needs at least 4 GB"
	reasonNotEmpty   = "holds data this server does not recognise, so it is not formatted; if you do not need what is on it, format it on a computer and plug it in again"
	reasonUnchecked  = "could not be checked for data, so it is not formatted; run the command with sudo"
	reasonDuplicate  = "carries the same identifier as another attached drive, as a copied drive does; unplug one of the two"
	reasonNoUsable   = "holds no part this server can use; format it on a computer and plug it in again"
	reasonEmptyTable = "is split into no parts and has no filesystem; format it on a computer and plug it in again"
)

type blockDevice struct {
	Name     string        `json:"name"`
	Path     string        `json:"path"`
	MajMin   string        `json:"maj:min"`
	Size     flexibleInt   `json:"size"`
	Type     string        `json:"type"`
	FSType   string        `json:"fstype"`
	PTType   string        `json:"pttype"`
	UUID     string        `json:"uuid"`
	Label    string        `json:"label"`
	Model    string        `json:"model"`
	Vendor   string        `json:"vendor"`
	Tran     string        `json:"tran"`
	RM       flexibleBool  `json:"rm"`
	RO       flexibleBool  `json:"ro"`
	Hotplug  flexibleBool  `json:"hotplug"`
	Children []blockDevice `json:"children"`
}

const lsblkColumns = "NAME,PATH,MAJ:MIN,SIZE,TYPE,FSTYPE,PTTYPE,UUID,LABEL,MODEL,VENDOR,TRAN,RM,RO,HOTPLUG"

// flexibleInt and flexibleBool read both the native and the quoted JSON values
// that different util-linux releases print.
type flexibleInt int64

func (v *flexibleInt) UnmarshalJSON(raw []byte) error {
	text := strings.Trim(string(raw), `"`)
	if text == "" || text == "null" {
		return nil
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	*v = flexibleInt(parsed)
	return err
}

type flexibleBool bool

func (v *flexibleBool) UnmarshalJSON(raw []byte) error {
	text := strings.Trim(string(raw), `"`)
	*v = flexibleBool(text == "true" || text == "1")
	return nil
}

// virtualDisk matches block devices no owner ever connected: compressed RAM,
// network disks and the boot areas of soldered eMMC storage.
var virtualDisk = regexp.MustCompile(`^(zram|nbd)\d+$|^mmcblk\d+(boot\d+|rpmb)$`)

type mount struct {
	majMin, source, point, fsType string
	readOnly                      bool
}

// Detect lists the attached drives that are not the disk this server runs
// from. protected names further paths whose disk must never be offered: the
// workspace and the live backup repository.
func Detect(ctx context.Context, protected ...string) ([]Drive, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "lsblk", "--json", "-b", "-o", lsblkColumns).Output()
	if err != nil {
		return nil, fmt.Errorf("list the attached drives: %w", err)
	}
	mountInfo, err := mountedFilesystems()
	if err == nil && releaseAbandoned(ctx, parseMountInfo(mountInfo)) {
		mountInfo, err = mountedFilesystems()
	}
	if err != nil {
		return nil, err
	}
	swaps, err := os.ReadFile("/proc/swaps")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read the swap devices: %w", err)
	}
	drives, err := classify(raw, mountInfo, string(swaps), protected)
	if err != nil {
		return nil, err
	}
	for i := range drives {
		drives[i].inspect()
	}
	return drives, nil
}

// mountedFilesystems lists the mounts of the server and then those of this
// command. Under a service with mounts of its own, as the Homelab's executor,
// only the first list shows that a drive became writable after it was mounted.
func mountedFilesystems() (string, error) {
	server, _ := os.ReadFile("/proc/1/mountinfo")
	own, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", fmt.Errorf("read the mounted filesystems: %w", err)
	}
	return string(server) + string(own), nil
}

// inspect adds what only the drive and the kernel can tell. A disk is empty
// only when it reads as empty, not merely when nothing on it is recognised.
func (drive *Drive) inspect() {
	switch drive.State {
	case StateBlank:
		empty, err := holdsOnlyZeros(drive.Path, drive.SizeBytes)
		switch {
		case errors.Is(err, os.ErrPermission):
			drive.State, drive.Reason = StateUnusable, reasonUnchecked
		case err != nil || !empty:
			drive.State, drive.Reason = StateUnusable, reasonNotEmpty
		}
	case StateReady:
		// A drive that is mounted is used where it is, with whatever driver.
		if drive.MountPoint != "" {
			return
		}
		driver := supportedFilesystems[drive.FSType]
		if driverAvailable(driver) {
			return
		}
		if pkg, ok := driverPackage(); ok {
			drive.Package = pkg
			return
		}
		drive.State, drive.Reason = StateUnusable, missingDriver(drive.FSType)
	}
}

// Sizes of the reads that decide whether a disk may be formatted: the whole
// start and end, where partition tables, filesystems and their copies lie, and
// regions spread evenly over the rest. Data lying only between two of those
// regions is not seen, so such a disk is never called empty to the owner.
const (
	emptyHead    = 64 << 20
	emptyTail    = 64 << 20
	emptySample  = 64 << 10
	emptySamples = 512
)

// holdsOnlyZeros reports whether every sampled region of the disk holds only
// zeros. Encrypted volumes and disks whose partition table was wiped have no
// signature a probe could find.
func holdsOnlyZeros(device string, size int64) (bool, error) {
	if !safeDevicePath.MatchString(device) || size <= 0 {
		return false, errors.New("not a disk")
	}
	disk, err := os.Open(device) // #nosec G304 -- validated device path, read only.
	if err != nil {
		return false, err
	}
	defer func() { _ = disk.Close() }()
	buffer := make([]byte, 1<<20)
	zero := func(offset, length int64) (bool, error) {
		for end := min(offset+length, size); offset < end; {
			part := buffer[:min(int64(len(buffer)), end-offset)]
			if _, err := disk.ReadAt(part, offset); err != nil {
				return false, err
			}
			if slices.ContainsFunc(part, func(b byte) bool { return b != 0 }) {
				return false, nil
			}
			offset += int64(len(part))
		}
		return true, nil
	}
	regions := [][2]int64{{0, emptyHead}, {max(0, size-emptyTail), emptyTail}}
	for i := range int64(emptySamples) {
		regions = append(regions, [2]int64{size / emptySamples * i &^ 4095, emptySample})
	}
	for _, region := range regions {
		if empty, err := zero(region[0], region[1]); err != nil || !empty {
			return false, err
		}
	}
	return true, nil
}

func classify(raw []byte, mountInfo, swaps string, protected []string) ([]Drive, error) {
	var listing struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return nil, fmt.Errorf("read the drive listing: %w", err)
	}
	mounts := parseMountInfo(mountInfo)
	system := systemDevices(mounts, append([]string{"/", "/boot", "/boot/efi", "/usr", "/var", "/var/lib/docker"}, protected...))
	for _, line := range strings.Split(swaps, "\n") {
		if fields := strings.Fields(line); len(fields) != 0 && strings.HasPrefix(fields[0], "/dev/") {
			system[fields[0]] = struct{}{}
		}
	}
	if len(system) == 0 {
		// Without the system disk nothing may be offered: a wrong guess formats it.
		return nil, errors.New("the disk this server runs from could not be identified, so no drive is offered")
	}
	drives := []Drive{}
	// Two filesystems with one identifier cannot be told apart at the next
	// mount, which goes by that identifier. Every device counts, also this
	// server's own disk and what is not offered. A device can be listed below
	// more than one disk.
	seen, counted := map[string]int{}, map[string]bool{}
	for _, disk := range listing.Devices {
		anyDevice(disk, func(d blockDevice) bool {
			if !counted[d.Path] {
				counted[d.Path] = true
				seen[strings.ToLower(d.UUID)]++
			}
			return false
		})
		if disk.Type != "disk" || disk.Size == 0 || virtualDisk.MatchString(disk.Name) {
			continue
		}
		if anyDevice(disk, func(d blockDevice) bool {
			_, byPath := system[d.Path]
			_, byNumber := system[d.MajMin]
			return byPath || byNumber
		}) {
			continue
		}
		drives = append(drives, disk.drives(mounts)...)
	}
	for i := range drives {
		if drives[i].UUID != "" && seen[strings.ToLower(drives[i].UUID)] > 1 {
			drives[i].ID = drives[i].Path // each entry keeps an identifier of its own
			// The parts of a RAID share one; they are unusable for another reason.
			if drives[i].State == StateReady || drives[i].readable {
				drives[i].State, drives[i].Reason, drives[i].readable = StateUnusable, reasonDuplicate, false
			}
		}
	}
	return drives, nil
}

func anyDevice(device blockDevice, match func(blockDevice) bool) bool {
	return match(device) || slices.ContainsFunc(device.Children, func(child blockDevice) bool { return anyDevice(child, match) })
}

func (disk blockDevice) drives(mounts []mount) []Drive {
	base := Drive{Name: disk.displayName(), Removable: bool(disk.RM) || bool(disk.Hotplug) || disk.Tran == "usb"}
	if disk.FSType != "" || len(disk.Children) == 0 {
		return []Drive{disk.volume(base, mounts, true)}
	}
	var drives []Drive
	for _, child := range disk.Children {
		if child.Type != "part" || (child.FSType == "" && len(disk.Children) > 1) || (child.Size < 1<<30 && len(disk.Children) > 1) {
			continue // reserved, EFI and recovery partitions
		}
		drives = append(drives, child.volume(base, mounts, false))
	}
	if len(drives) == 0 {
		// Every attached disk is listed, also one with nothing to use.
		base.ID, base.Path, base.SizeBytes = disk.Path, disk.Path, int64(disk.Size)
		base.State, base.Reason = StateUnusable, reasonNoUsable
		drives = append(drives, base)
	}
	return drives
}

// volume judges one filesystem or unformatted disk. whole is true when device
// is the disk itself, the only thing this package ever formats.
func (device blockDevice) volume(drive Drive, mounts []mount, whole bool) Drive {
	drive.ID, drive.Path, drive.SizeBytes = device.UUID, device.Path, int64(device.Size)
	drive.FSType, drive.UUID, drive.Label = device.FSType, device.UUID, device.Label
	drive.State = StateUnusable
	readOnly := bool(device.RO)
	for _, mounted := range mounts {
		if mounted.majMin == device.MajMin || mounted.source == device.Path {
			drive.MountPoint, readOnly = mounted.point, readOnly || mounted.readOnly
			break
		}
	}
	_, supported := supportedFilesystems[device.FSType]
	switch {
	case readOnly && !bool(device.RO) && device.FSType == "ntfs" && path.Dir(drive.MountPoint) == mediaMountRoot:
		drive.Reason, drive.readable = errWindowsUnfinished.Error(), device.UUID != ""
	case readOnly:
		drive.Reason, drive.readable = "write-protected", supported && device.UUID != ""
	case device.Size < minimumSize:
		drive.Reason = reasonTooSmall
	case device.FSType == "" && whole && device.PTType == "" && drive.MountPoint == "":
		drive.ID, drive.State = device.Path, StateBlank
	case device.FSType == "" && whole && device.PTType != "" && len(device.Children) == 0:
		drive.Reason = reasonEmptyTable
	case device.FSType == "":
		drive.Reason = "has partitions without a readable filesystem"
	case device.FSType == "crypto_LUKS":
		drive.Reason = "encrypted and locked"
	case !supported:
		drive.Reason = "filesystem " + device.FSType + " is not supported"
	case device.UUID == "":
		drive.Reason = "filesystem has no identifier"
	default:
		drive.State = StateReady
	}
	if drive.ID == "" {
		drive.ID = device.Path
	}
	return drive
}

func (disk blockDevice) displayName() string {
	name := strings.Join(strings.Fields(disk.Vendor+" "+disk.Model), " ")
	if name == "" {
		name = disk.Name
	}
	return name
}

// parseMountInfo reads /proc/self/mountinfo: id parent major:minor root mount
// options optional... - fstype source superOptions.
func parseMountInfo(content string) []mount {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var mounts []mount
	for _, line := range strings.Split(content, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		fields, tail := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 6 || len(tail) < 3 {
			continue
		}
		mounts = append(mounts, mount{
			majMin: fields[2], point: unescape.Replace(fields[4]), source: unescape.Replace(tail[1]), fsType: tail[0],
			readOnly: slices.Contains(strings.Split(fields[5], ","), "ro") || slices.Contains(strings.Split(tail[2], ","), "ro"),
		})
	}
	return mounts
}

// systemDevices returns the device numbers and paths that hold any of paths.
func systemDevices(mounts []mount, paths []string) map[string]struct{} {
	system := map[string]struct{}{}
	for _, wanted := range paths {
		if !path.IsAbs(wanted) {
			continue
		}
		wanted = path.Clean(wanted)
		if resolved, err := filepath.EvalSymlinks(wanted); err == nil {
			wanted = resolved // a linked folder lives on the disk it points to
		}
		best := -1
		for i, candidate := range mounts {
			within := candidate.point == "/" || wanted == candidate.point || strings.HasPrefix(wanted, candidate.point+"/")
			// A later entry on the same path hides the earlier one.
			if within && (best < 0 || len(candidate.point) >= len(mounts[best].point)) {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		if strings.HasPrefix(mounts[best].source, "/dev/") {
			system[mounts[best].source] = struct{}{}
			if resolved := resolveDevice(mounts[best].source); resolved != "" {
				system[resolved] = struct{}{}
			}
			system[mounts[best].majMin] = struct{}{}
		}
	}
	return system
}

// resolveDevice follows /dev/root, /dev/disk/by-* and similar names.
func resolveDevice(device string) string {
	if target, err := filepath.EvalSymlinks(device); err == nil {
		return target
	}
	return ""
}

// Find returns the one drive that id names: its ID, UUID, label or device path.
func Find(drives []Drive, id string) (Drive, error) {
	var matches []Drive
	for _, drive := range drives {
		if id != "" && (drive.ID == id || drive.UUID == id || drive.Path == id || drive.Label == id) {
			matches = append(matches, drive)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Drive{}, fmt.Errorf("no attached drive matches %q; `stackkit drive list` shows what is attached", id)
	default:
		if id == matches[0].UUID && matches[0].UUID == matches[1].UUID {
			return Drive{}, fmt.Errorf("%q %s", id, reasonDuplicate)
		}
		return Drive{}, fmt.Errorf("%q names more than one attached drive; use the ID from `stackkit drive list`", id)
	}
}
