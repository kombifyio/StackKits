package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kinds of disk an owner can attach.
const (
	KindUSBHDD   = "usb-hdd"
	KindUSBSSD   = "usb-ssd"
	KindUSBFlash = "usb-flash"
	KindSDCard   = "sd-card"
	KindSATAHDD  = "sata-hdd"
	KindSATASSD  = "sata-ssd"
	KindNVMe     = "nvme"
	// KindGuestDisk is a disk a hypervisor gives to this server. What it lies
	// on is unknown: it may share one physical disk with the system.
	KindGuestDisk = "guest-disk"
	KindDisk      = "disk"
)

// What is known about writing to a filesystem.
const (
	WriteWritable   = "writable"
	WriteReadOnly   = "read-only"
	WriteUnverified = "unverified"
)

// InventoryMaxAge is how long a listing of the drives may be acted on.
const InventoryMaxAge = 60 * time.Second

// Physical is one disk as it is attached, whatever is on it.
type Physical struct {
	// Device is the path of the whole disk, the parent of every partition.
	Device string `json:"device"`
	// ID stays the same across reboots and ports where the disk states a
	// world wide name or serial number, and names the port otherwise.
	ID string `json:"id,omitempty"`
	// Serial and WWN are what the disk says about itself; cheap sticks say
	// nothing or all the same.
	Serial string `json:"serial,omitempty"`
	WWN    string `json:"wwn,omitempty"`
	// Path names the port or slot, as in /dev/disk/by-path.
	Path      string `json:"path,omitempty"`
	Kind      string `json:"kind"`
	Bus       string `json:"bus,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
	// Virtual is a disk a hypervisor provides.
	Virtual bool `json:"virtual,omitempty"`
	// IndependenceProven is whether this is known to be a disk of its own. A
	// virtual disk and one without an identity never are: a copy on them may
	// lie on the disk that fails together with the original.
	IndependenceProven bool `json:"independenceProven"`

	rotational, removableMedia bool
	model                      string
}

var (
	virtualModel = regexp.MustCompile(`(?i)\b(qemu|vmware|vbox|virtualbox|virtual|msft|xen|virtio|persistentdisk|elastic block store|hc volume|blockvolume)\b`)
	cardReader   = regexp.MustCompile(`(?i)\b(card|reader|sd|mmc|microsd)\b`)
)

// physical reads what the listing says about a whole disk.
func (disk blockDevice) physical() Physical {
	return Physical{
		Device: disk.Path, Serial: strings.TrimSpace(disk.Serial), WWN: strings.TrimSpace(disk.WWN),
		Bus: strings.ToLower(strings.TrimSpace(disk.Tran)), SizeBytes: int64(disk.Size),
		rotational: bool(disk.Rota), removableMedia: bool(disk.RM),
		model: strings.Join(strings.Fields(disk.Vendor+" "+disk.Model), " "),
	}
}

// settle decides kind, identity and independence. guest is whether this
// server is itself a virtual machine; link is the name of the port.
func (p *Physical) settle(guest bool, link string) {
	p.Path = link
	name := filepath.Base(p.Device)
	prefixed := func(prefixes ...string) bool {
		return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
	}
	// A disk on a USB port of a virtual machine is the owner's own, passed
	// through, unless the hypervisor made it up. Everything else in a virtual
	// machine comes from the hypervisor.
	p.Virtual = p.Bus == "virtio" || prefixed("vd", "xvd") || virtualModel.MatchString(p.model) || (guest && p.Bus != "usb")
	switch {
	case p.Virtual:
		p.Kind = KindGuestDisk
	case p.Bus == "mmc" || prefixed("mmcblk"):
		p.Kind = KindSDCard
	case p.Bus == "usb" && p.removableMedia && cardReader.MatchString(p.model):
		p.Kind = KindSDCard
	case p.Bus == "usb" && p.removableMedia:
		p.Kind = KindUSBFlash
	case p.Bus == "usb" && p.rotational:
		p.Kind = KindUSBHDD // some USB adapters report a solid-state disk as rotating
	case p.Bus == "usb":
		p.Kind = KindUSBSSD
	case p.Bus == "nvme" || prefixed("nvme"):
		p.Kind = KindNVMe
	case (p.Bus == "sata" || p.Bus == "ata") && p.rotational:
		p.Kind = KindSATAHDD
	case p.Bus == "sata" || p.Bus == "ata":
		p.Kind = KindSATASSD
	default:
		p.Kind = KindDisk
	}
	switch {
	case p.WWN != "":
		p.ID = "wwn:" + p.WWN
	case p.Serial != "":
		p.ID = "serial:" + p.Serial
	case p.Path != "":
		p.ID = "path:" + p.Path
	}
	p.IndependenceProven = !p.Virtual && p.ID != "" && p.Kind != KindDisk
}

// PhysicalDisk is one attached disk with every entry on it.
type PhysicalDisk struct {
	Physical
	// DriveIDs are the entries of Detect that lie on this disk.
	DriveIDs []string `json:"driveIds"`
}

// PhysicalDisks counts every attached disk once, however many partitions it
// holds, in the order they were listed.
func PhysicalDisks(drives []Drive) []PhysicalDisk {
	var disks []PhysicalDisk
	for _, drive := range drives {
		at := slices.IndexFunc(disks, func(d PhysicalDisk) bool { return d.Device == drive.Physical.Device })
		if at < 0 {
			disks, at = append(disks, PhysicalDisk{Physical: drive.Physical}), len(disks)
		}
		disks[at].DriveIDs = append(disks[at].DriveIDs, drive.ID)
	}
	return disks
}

// PhysicallyIndependent reports whether a and b are proven to lie on two
// different disks. Two partitions of one disk, two disks with one identity and
// any disk of unknown backing are not.
func PhysicallyIndependent(a, b Drive) bool {
	return a.Physical.IndependenceProven && b.Physical.IndependenceProven &&
		a.Physical.Device != b.Physical.Device && a.Physical.ID != b.Physical.ID
}

// virtualMachine reports whether a hypervisor runs this server.
func virtualMachine() bool {
	if _, err := os.Stat("/sys/hypervisor/type"); err == nil {
		return true
	}
	if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.Lines(string(info)) {
			if key, flags, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "flags" {
				return slices.Contains(strings.Fields(flags), "hypervisor")
			}
		}
	}
	for _, name := range []string{"sys_vendor", "product_name"} {
		if text, err := os.ReadFile("/sys/class/dmi/id/" + name); err == nil && virtualModel.Match(text) {
			return true
		}
	}
	return false
}

// physicalPaths maps each whole disk to the name of its port.
func physicalPaths() map[string]string {
	const folder = "/dev/disk/by-path"
	paths := map[string]string{}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return paths
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "-part") {
			continue
		}
		if device, err := filepath.EvalSymlinks(filepath.Join(folder, entry.Name())); err == nil {
			if known, ok := paths[device]; !ok || entry.Name() < known {
				paths[device] = entry.Name() // one disk can carry several names; the first in order is kept
			}
		}
	}
	return paths
}

// lastMark is the state of the attached disks at the newest Detect.
var lastMark atomic.Pointer[string]

// hotplugMark changes whenever a disk or card is plugged in, pulled or
// replaced, also by another one under the same device name. Empty means the
// kernel could not be asked, which never counts as unchanged.
func hotplugMark() string {
	const folder = "/sys/class/block"
	entries, err := os.ReadDir(folder)
	if err != nil {
		return ""
	}
	var mark strings.Builder
	for _, entry := range entries {
		mark.WriteString(entry.Name())
		for _, attribute := range []string{"diskseq", "size", "ro"} {
			value, _ := os.ReadFile(filepath.Join(folder, entry.Name(), attribute)) // #nosec G304 -- kernel attributes of listed block devices.
			mark.WriteString(":" + strings.TrimSpace(string(value)))
		}
		mark.WriteString("\n")
	}
	return mark.String()
}

// Inventory is what was attached at one moment.
type Inventory struct {
	ObservedAt time.Time      `json:"observedAt"`
	Drives     []Drive        `json:"drives"`
	Disks      []PhysicalDisk `json:"disks"`
	mark       string
}

// Observe looks at the attached drives now.
func Observe(ctx context.Context, protected ...string) (Inventory, error) {
	drives, err := Detect(ctx, protected...)
	if err != nil {
		return Inventory{}, err
	}
	inventory := Inventory{ObservedAt: time.Now().UTC(), Drives: drives, Disks: PhysicalDisks(drives)}
	if mark := lastMark.Load(); mark != nil {
		inventory.mark = *mark
	}
	return inventory, nil
}

// Stale reports whether the inventory may no longer be acted on: it is older
// than InventoryMaxAge, or a disk was plugged in or pulled since.
func (i Inventory) Stale() bool {
	return i.staleAt(time.Now(), hotplugMark())
}

func (i Inventory) staleAt(now time.Time, mark string) bool {
	return i.ObservedAt.IsZero() || now.Sub(i.ObservedAt) > InventoryMaxAge || now.Before(i.ObservedAt) || mark == "" || mark != i.mark
}

// Cache answers repeated questions about the drives from one look, and looks
// again as soon as that is stale. It is for a process that stays running.
type Cache struct {
	// Protected names the paths whose disk is never offered, as for Detect.
	Protected []string

	lock      sync.Mutex
	inventory Inventory
}

// Current returns an inventory that is not stale.
func (c *Cache) Current(ctx context.Context) (Inventory, error) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if !c.inventory.Stale() {
		return c.inventory, nil
	}
	inventory, err := Observe(ctx, c.Protected...)
	if err != nil {
		c.inventory = Inventory{}
		return Inventory{}, err
	}
	c.inventory = inventory
	return inventory, nil
}

// Invalidate makes the next Current look again, as after a hotplug event.
func (c *Cache) Invalidate() {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.inventory = Inventory{}
}

// Confirmation is what the owner saw and agreed to before a drive is changed.
// It is compared with the drive as it is at that moment.
type Confirmation struct {
	// Serial identifies the disk. PhysicalPath, the port, stands in for a disk
	// that states no serial number.
	Serial       string `json:"serial,omitempty"`
	PhysicalPath string `json:"physicalPath,omitempty"`
	// UUID is the filesystem that was shown, empty for a disk without one.
	UUID      string `json:"uuid,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Confirmation returns what to show the owner about this drive.
func (d Drive) Confirmation() Confirmation {
	return Confirmation{Serial: d.Physical.Serial, PhysicalPath: d.Physical.Path, UUID: d.UUID, SizeBytes: d.SizeBytes}
}

// ErrChanged reports that the drive is not, or not only, the one the owner
// confirmed. Nothing is changed then.
var ErrChanged = errors.New("the drive is not the one that was confirmed, so nothing is changed; look at the attached drives again")

// Confirmed returns the one attached drive the owner confirmed. A drive that
// was replaced, repartitioned or reformatted since, and a second disk with
// the same serial number, are refused.
func Confirmed(drives []Drive, confirmed Confirmation) (Drive, error) {
	if confirmed.SizeBytes <= 0 || (confirmed.Serial == "" && confirmed.PhysicalPath == "") {
		return Drive{}, fmt.Errorf("%w: the disk states no serial number and its port is unknown, so it cannot be told from another", ErrChanged)
	}
	same := func(p Physical) bool {
		if confirmed.Serial != "" {
			return p.Serial == confirmed.Serial
		}
		return p.Serial == "" && p.Path == confirmed.PhysicalPath
	}
	var matches []Drive
	devices := map[string]bool{}
	for _, drive := range drives {
		if !same(drive.Physical) {
			continue
		}
		devices[drive.Physical.Device] = true
		if drive.SizeBytes == confirmed.SizeBytes && strings.EqualFold(drive.UUID, confirmed.UUID) {
			matches = append(matches, drive)
		}
	}
	switch {
	case len(devices) > 1:
		return Drive{}, fmt.Errorf("%w: two attached disks carry the same identity; unplug one of them", ErrChanged)
	case len(matches) != 1:
		return Drive{}, ErrChanged
	}
	return matches[0], nil
}

// Reprobe looks at the drives now, never from an earlier listing, and returns
// the one the owner confirmed. Every change to a drive starts with it.
func Reprobe(ctx context.Context, confirmed Confirmation, protected ...string) (Drive, error) {
	drives, err := Detect(ctx, protected...)
	if err != nil {
		return Drive{}, err
	}
	return Confirmed(drives, confirmed)
}
