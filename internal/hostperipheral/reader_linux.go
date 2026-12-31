package hostperipheral

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var usbPort = regexp.MustCompile(`^[0-9]+-[0-9]+(\.[0-9]+)*$`)

func (r LinuxReader) ReadHost(ctx context.Context) (Inventory, error) {
	var inv Inventory
	if r.ReadIntegrations != nil {
		known, err := r.ReadIntegrations(ctx)
		if err != nil {
			return Inventory{}, err
		}
		inv.Integrations = known
	}
	const bus = "/sys/bus/usb/devices"
	entries, err := os.ReadDir(bus)
	if err != nil {
		return Inventory{}, err
	}
	ports := make(map[string]int)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return Inventory{}, err
		}
		// Skip root hubs and interface entries.
		if !usbPort.MatchString(entry.Name()) {
			continue
		}
		dir, err := filepath.EvalSymlinks(filepath.Join(bus, entry.Name()))
		if err != nil {
			return Inventory{}, err
		}
		d, err := usbDevice(dir)
		if err != nil {
			return Inventory{}, err
		}
		ports[dir] = len(inv.Devices)
		inv.Devices = append(inv.Devices, d)
	}
	if len(ports) == 0 {
		return inv, nil
	}
	if err := attachSerial(ctx, &inv, ports); err != nil {
		return Inventory{}, err
	}
	return inv, nil
}

func attribute(dir, name string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	return strings.TrimSpace(string(raw)), err
}

func usbDevice(dir string) (Device, error) {
	var d Device
	d.USBPortPath = filepath.Base(dir)
	for name, dst := range map[string]*string{"idVendor": &d.VendorID, "idProduct": &d.ProductID, "serial": &d.Serial, "product": &d.Product} {
		value, err := attribute(dir, name)
		if err != nil && !((name == "serial" || name == "product") && errors.Is(err, os.ErrNotExist)) {
			return Device{}, err
		}
		*dst = value
	}
	// Interface class is more reliable than branding for staged peripherals.
	children, err := os.ReadDir(dir)
	if err != nil {
		return Device{}, err
	}
	for _, child := range children {
		if !strings.HasPrefix(child.Name(), d.USBPortPath+":") {
			continue
		}
		path := filepath.Join(dir, child.Name())
		class, err := attribute(path, "bInterfaceClass")
		if err != nil {
			return Device{}, err
		}
		switch class {
		case "07":
			d.Capability = CapabilityPrinter
		case "0e":
			d.Capability = CapabilityCamera
		case "e0":
			sub, err := attribute(path, "bInterfaceSubClass")
			if err != nil {
				return Device{}, err
			}
			protocol, err := attribute(path, "bInterfaceProtocol")
			if err != nil {
				return Device{}, err
			}
			if sub == "01" && protocol == "01" {
				d.Capability = CapabilityBluetooth
			}
		}
	}
	return d, nil
}

func serialLinks() (map[string]string, error) {
	const dir = "/dev/serial/by-id"
	links := map[string]string{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return links, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		node, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		if _, ok := links[node]; ok {
			return nil, fmt.Errorf("ambiguous by-id links for %s", node)
		}
		links[node] = path
	}
	return links, nil
}

// Match tty ancestry and kernel device numbers, never infer a tty from
// directory ordering or from a substring of the udev link name.
func attachSerial(ctx context.Context, inv *Inventory, ports map[string]int) error {
	links, err := serialLinks()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir("/sys/class/tty")
	if err != nil {
		return err
	}
	nodes := map[uint64]int{}
	for _, entry := range entries {
		node := "/dev/" + entry.Name()
		if !serialNode.MatchString(node) {
			continue
		}
		path, err := filepath.EvalSymlinks("/sys/class/tty/" + entry.Name())
		if err != nil {
			return err
		}
		dir := path
		for dir != "/" {
			if _, ok := ports[dir]; ok {
				break
			}
			dir = filepath.Dir(dir)
		}
		idx, ok := ports[dir]
		if !ok {
			return fmt.Errorf("cannot verify USB parent of %s", node)
		}
		dev, err := attribute(path, "dev")
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Stat(node, &st); err != nil {
			return err
		}
		rdev := uint64(st.Rdev)
		if st.Mode&unix.S_IFMT != unix.S_IFCHR || dev != fmt.Sprintf("%d:%d", unix.Major(rdev), unix.Minor(rdev)) {
			return fmt.Errorf("tty identity changed for %s", node)
		}
		d := inv.Devices[idx]
		if d.DeviceNode != "" { // composite USB device with multiple serial endpoints
			idx = len(inv.Devices)
			inv.Devices = append(inv.Devices, d)
		}
		d.DeviceNode = node
		d.ByIDPath = links[node]
		_, err = os.Lstat("/run/lock/LCK.." + entry.Name())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		d.Busy = err == nil
		nodes[rdev] = idx
		inv.Devices[idx] = d
	}
	if len(nodes) == 0 {
		return nil
	}
	if err := markOpen(ctx, inv.Devices, nodes); err != nil {
		return err
	}
	for _, idx := range nodes {
		d := inv.Devices[idx]
		if d.ByIDPath == "" {
			continue
		}
		// A hot swap can reuse the same tty number while scanning /proc.
		serial, err := attribute(filepath.Join("/sys/bus/usb/devices", d.USBPortPath), "serial")
		if d.Serial != "" && (err != nil || serial != d.Serial) {
			return fmt.Errorf("USB serial changed during discovery: %s", d.DeviceNode)
		}
		current, err := filepath.EvalSymlinks(d.ByIDPath)
		if err != nil || current != d.DeviceNode {
			return fmt.Errorf("by-id link changed during discovery: %s", d.ByIDPath)
		}
	}
	return nil
}

// An open fd also covers kernel advisory locks. Compare device numbers so
// container paths such as /dev/zigbee and alternate names cannot hide use.
// Process exits race with enumeration; permission failures are not absence.
func markOpen(ctx context.Context, devices []Device, nodes map[uint64]int) error {
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, proc := range processes {
		if _, err := strconv.Atoi(proc.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := "/proc/" + proc.Name() + "/fd"
		fds, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("verify open serial devices with host proc access: %w", err)
		}
		for _, fd := range fds {
			var st unix.Stat_t
			err := unix.Stat(filepath.Join(dir, fd.Name()), &st)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("verify serial device holder: %w", err)
			}
			if i, ok := nodes[uint64(st.Rdev)]; ok && st.Mode&unix.S_IFMT == unix.S_IFCHR {
				devices[i].Busy = true
				// Do not expose arbitrary host process names or command lines.
				comm, err := attribute("/proc/"+proc.Name(), "comm")
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				switch comm {
				case "hass", "homeassistant", "home-assistant", "zigbee2mqtt", "otbr-agent":
					devices[i].Owner = comm
				}
			}
		}
	}
	return nil
}
