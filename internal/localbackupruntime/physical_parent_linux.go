package localbackupruntime

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// diskMatch compares the physical disks below a copy with those below its
// sources. A disk the kernel only sees through a hypervisor, a RAID controller
// or an unknown layer says nothing about the hardware, so it never confirms.
func diskMatch(sources []string, target string) string {
	targetDisks, targetKnown := pathDisks(target)
	return compareDisks(sources, targetDisks, targetKnown)
}

// driveMatch is diskMatch for the filesystem with this UUID. A drive that is not
// connected while every source is readable on a known disk is another disk: a
// partition of a source disk would still be there.
func driveMatch(sources []string, uuid string) string {
	info, err := os.Stat("/dev/disk/by-uuid/" + uuid)
	if os.IsNotExist(err) {
		return compareDisks(sources, nil, true)
	}
	if err != nil {
		return IndependenceUnknown
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return IndependenceUnknown
	}
	disks, known := deviceDisks(uint64(stat.Rdev)) //nolint:unconvert // the width differs per platform
	return compareDisks(sources, disks, known)
}

func compareDisks(sources []string, target []string, known bool) string {
	if len(sources) == 0 {
		return IndependenceUnknown
	}
	for _, source := range sources {
		disks, sourceKnown := pathDisks(source)
		for _, disk := range disks {
			if slices.Contains(target, disk) {
				return IndependenceSameDisk
			}
		}
		known = known && sourceKnown
	}
	if !known {
		return IndependenceUnknown
	}
	return IndependenceConfirmed
}

func pathDisks(path string) ([]string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, false
	}
	return deviceDisks(uint64(stat.Dev)) //nolint:unconvert // the width differs per platform
}

func deviceDisks(device uint64) ([]string, bool) {
	link := "/sys/dev/block/" + strconv.FormatUint(uint64(unix.Major(device)), 10) + ":" + strconv.FormatUint(uint64(unix.Minor(device)), 10)
	folder, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, false // a network, btrfs or ZFS filesystem names no disk here
	}
	return blockDisks(folder, runsVirtualized(), 0)
}

func blockDisks(folder string, virtualized bool, depth int) ([]string, bool) {
	if depth > 8 {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(folder, "partition")); err == nil {
		folder = filepath.Dir(folder)
	}
	if layers, err := os.ReadDir(filepath.Join(folder, "slaves")); err == nil && len(layers) != 0 {
		var disks []string
		known := true
		for _, layer := range layers {
			below, err := filepath.EvalSymlinks(filepath.Join(folder, "slaves", layer.Name()))
			if err != nil {
				return disks, false
			}
			found, foundKnown := blockDisks(below, virtualized, depth+1)
			disks, known = append(disks, found...), known && foundKnown
		}
		return disks, known
	}
	// Namespaces of one NVMe drive and units of one SCSI target share hardware.
	disk := folder
	if device, err := filepath.EvalSymlinks(filepath.Join(folder, "device")); err == nil {
		disk = device
		if _, err := os.Stat(filepath.Join(device, "scsi_level")); err == nil {
			disk = filepath.Dir(device)
		}
	} else if !strings.Contains(folder, "/nvme-subsystem/") {
		return []string{disk}, false
	} else {
		disk = filepath.Dir(folder)
	}
	usb := strings.Contains(folder, "/usb")
	if virtualized && !usb || strings.Contains(folder, "/virtio") {
		return []string{disk}, false
	}
	for _, name := range []string{"vendor", "model"} {
		raw, _ := os.ReadFile(filepath.Join(folder, "device", name)) // #nosec G304 -- a fixed attribute below the kernel's device tree.
		text := strings.ToLower(string(raw))
		for _, made := range []string{"qemu", "vmware", "vbox", "virtual", "msft", "xen", "amazon", "google", "perc", "megaraid", "logical volume", "raid"} {
			if strings.Contains(text, made) {
				return []string{disk}, false
			}
		}
	}
	return []string{disk}, true
}

func runsVirtualized() bool {
	if _, err := os.Stat("/sys/hypervisor/type"); err == nil {
		return true
	}
	if raw, err := os.ReadFile("/sys/class/dmi/id/sys_vendor"); err == nil {
		vendor := strings.ToLower(string(raw))
		for _, made := range []string{"qemu", "vmware", "innotek", "xen", "amazon", "google", "hetzner", "digitalocean", "openstack"} {
			if strings.Contains(vendor, made) {
				return true
			}
		}
	}
	file, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return true
	}
	defer func() { _ = file.Close() }()
	lines := bufio.NewScanner(file)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		if name, flags, ok := strings.Cut(lines.Text(), ":"); ok && strings.TrimSpace(name) == "flags" {
			return slices.Contains(strings.Fields(flags), "hypervisor")
		}
	}
	return false
}
