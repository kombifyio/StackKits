package hostdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/storagequalify"
)

// Backing is the physical storage below a folder of this server.
type Backing struct {
	// ID is the disk, or the array or pool several disks form. It is empty when
	// one of the disks is not known to be a disk of its own.
	ID string
	// Disks are the identities of the disks that state one.
	Disks []string
	RAID  storagequalify.RAIDKind
}

var hardwareRAID = regexp.MustCompile(`(?i)\b(perc|megaraid|smart ?array|logical volume|raid)\b`)

// BackingOf follows the filesystem that holds folder down to its disks,
// through partitions, encryption, volume groups, arrays and pools.
func BackingOf(ctx context.Context, folder string) (Backing, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	folder, err := existingFolder(folder)
	if err != nil {
		return Backing{}, err
	}
	listed, err := mountedFilesystems()
	if err != nil {
		return Backing{}, err
	}
	var at mount
	for _, candidate := range parseMountInfo(listed) {
		within := candidate.point == "/" || folder == candidate.point || strings.HasPrefix(folder, candidate.point+"/")
		if within && len(candidate.point) >= len(at.point) {
			at = candidate
		}
	}
	var facts storagequalify.BackingFacts
	var devices []string
	array := ""
	switch {
	case at.fsType == "zfs":
		if array, devices, facts.ZFSVdevs, err = zfsPool(ctx, at.source); err != nil {
			return Backing{}, err
		}
	case strings.HasPrefix(at.source, "/dev/"):
		device := resolveDevice("/dev/block/" + at.majMin)
		if device == "" { // Btrfs numbers its mounts itself
			device = resolveDevice(at.source)
		}
		if device == "" {
			return Backing{}, fmt.Errorf("the device below %s was not found", folder)
		}
		devices = []string{device}
		if at.fsType == "btrfs" {
			if array, devices, facts.BtrfsDataProfile, err = btrfsPool(device); err != nil {
				return Backing{}, err
			}
		}
	default:
		return Backing{}, fmt.Errorf("%s does not lie on a disk of this server", folder)
	}
	guest, links := virtualMachine(), physicalPaths()
	unproven, seen := false, map[string]bool{}
	var backing Backing
	for _, device := range devices {
		raw, err := exec.CommandContext(ctx, "lsblk", "--json", "-b", "--inverse", "-o", lsblkColumns, device).Output() // #nosec G204 -- a device the kernel listed.
		if err != nil {
			return Backing{}, fmt.Errorf("read what %s consists of: %w", device, err)
		}
		var listing struct {
			Devices []blockDevice `json:"blockdevices"`
		}
		if err := json.Unmarshal(raw, &listing); err != nil {
			return Backing{}, err
		}
		for _, top := range listing.Devices {
			anyDevice(top, func(d blockDevice) bool {
				facts.BlockTypes = append(facts.BlockTypes, d.Type)
				switch {
				case d.Type == "lvm" && facts.LVMSegmentType == "":
					segment, _ := exec.CommandContext(ctx, "lvs", "--noheadings", "-o", "segtype", d.Path).Output() // #nosec G204 -- a device lsblk listed.
					facts.LVMSegmentType = strings.TrimSpace(string(segment))
				case strings.HasPrefix(d.Type, "raid") && array == "":
					array = "md:" + arrayUUID(d.Path)
				}
				if d.Type != "disk" || seen[d.Path] {
					return false
				}
				seen[d.Path] = true
				disk := d.physical()
				disk.settle(guest, links[disk.Device])
				facts.HardwareRAID = facts.HardwareRAID || hardwareRAID.MatchString(disk.model)
				if disk.ID != "" {
					backing.Disks = append(backing.Disks, disk.ID)
				}
				unproven = unproven || !disk.IndependenceProven
				return false
			})
		}
	}
	backing.RAID = storagequalify.IdentifyRAID(facts)
	switch {
	case unproven || len(backing.Disks) == 0:
	case len(backing.Disks) == 1:
		backing.ID = backing.Disks[0]
	case array != "":
		backing.ID = array
	default:
		backing.ID = strings.Join(slices.Sorted(slices.Values(backing.Disks)), "+") // a volume group over several disks
	}
	return backing, nil
}

// existingFolder resolves links and goes up to what exists already.
func existingFolder(folder string) (string, error) {
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("%q is no absolute folder", folder)
	}
	for folder = filepath.Clean(folder); ; folder = filepath.Dir(folder) {
		resolved, err := filepath.EvalSymlinks(folder)
		if err == nil {
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) || folder == "/" {
			return "", err
		}
	}
}

func arrayUUID(device string) string {
	entries, _ := os.ReadDir("/dev/disk/by-id")
	for _, entry := range entries {
		if uuid, ok := strings.CutPrefix(entry.Name(), "md-uuid-"); ok && resolveDevice("/dev/disk/by-id/"+entry.Name()) == device {
			return uuid
		}
	}
	return device
}

// btrfsPool returns every device of the filesystem on device.
func btrfsPool(device string) (id string, devices []string, profile string, _ error) {
	found, err := filepath.Glob("/sys/fs/btrfs/*/devices/" + filepath.Base(device))
	if err != nil || len(found) != 1 {
		return "", nil, "", fmt.Errorf("the Btrfs filesystem on %s was not found", device)
	}
	folder := filepath.Dir(filepath.Dir(found[0]))
	entries, err := os.ReadDir(filepath.Join(folder, "devices"))
	if err != nil {
		return "", nil, "", err
	}
	for _, entry := range entries {
		devices = append(devices, "/dev/"+entry.Name())
	}
	profiles, err := os.ReadDir(filepath.Join(folder, "allocation", "data"))
	if err != nil {
		return "", nil, "", err
	}
	for _, entry := range profiles {
		if entry.IsDir() && (profile == "" || strings.HasPrefix(entry.Name(), "raid")) {
			profile = entry.Name()
		}
	}
	return "btrfs:" + filepath.Base(folder), devices, profile, nil
}

// zfsPool returns the disks of the pool a dataset is cut from.
func zfsPool(ctx context.Context, dataset string) (id string, devices, vdevs []string, _ error) {
	pool, _, _ := strings.Cut(dataset, "/")
	guid, err := run(ctx, "zpool", "get", "-H", "-o", "value", "guid", pool)
	if err != nil {
		return "", nil, nil, err
	}
	status, err := run(ctx, "zpool", "status", "-L", "-P", pool)
	if err != nil {
		return "", nil, nil, err
	}
	for line := range strings.Lines(status) {
		fields := strings.Fields(line)
		switch {
		case len(fields) < 2:
		case strings.HasPrefix(fields[0], "/dev/"):
			devices = append(devices, fields[0])
		case strings.HasPrefix(fields[0], "mirror-"), strings.HasPrefix(fields[0], "raidz"):
			vdevs = append(vdevs, fields[0])
		}
	}
	if len(devices) == 0 {
		return "", nil, nil, fmt.Errorf("the disks of the pool %s were not found", pool)
	}
	return "zfs:" + guid, devices, vdevs, nil
}

// VirtualMachine reports whether a hypervisor runs this server, so that what
// its disks lie on cannot be seen from here.
func VirtualMachine() bool { return virtualMachine() }
