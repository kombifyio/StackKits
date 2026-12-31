// Package hostperipheral inventories local USB devices without opening a
// serial port or starting a workload. Only a verified Zigbee coordinator can
// produce a container device mapping.
package hostperipheral

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Capability string

const (
	CapabilityZigbee             Capability = "zigbee"
	CapabilityThreadBorderRouter Capability = "thread-border-router"
	CapabilityBluetooth          Capability = "bluetooth"
	CapabilityUPS                Capability = "ups"
	CapabilityPrinter            Capability = "printer"
	CapabilityCamera             Capability = "camera"
	CapabilityUnknown            Capability = "unknown"
)

type Stage string

const (
	StageSupported   Stage = "supported"
	StageStaged      Stage = "staged"
	StageUnsupported Stage = "unsupported"
)

// Identity includes the observed location so approval of a selection cannot
// silently follow a device to a different port or tty.
type Identity struct {
	ByIDPath    string `json:"byIdPath"`
	VendorID    string `json:"vendorId"`
	ProductID   string `json:"productId"`
	Serial      string `json:"serial"`
	USBPortPath string `json:"usbPortPath"`
	DeviceNode  string `json:"deviceNode"`
}

var (
	stablePath = regexp.MustCompile(`^/dev/serial/by-id/[A-Za-z0-9_+-][A-Za-z0-9._+-]*$`)
	serialNode = regexp.MustCompile(`^/dev/tty(USB|ACM)[0-9]+$`)
	usbID      = regexp.MustCompile(`^[[:xdigit:]]{4}$`)
)

func (id Identity) stable() bool {
	return stablePath.MatchString(id.ByIDPath) && serialNode.MatchString(id.DeviceNode) &&
		usbID.MatchString(id.VendorID) && usbID.MatchString(id.ProductID) &&
		validIdentifier(id.USBPortPath) && validIdentifier(id.Serial)
}

func validIdentifier(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

type Device struct {
	Identity
	Product    string
	ObservedAt time.Time
	Capability Capability
	Stage      Stage
	Duplicate  bool
	Busy       bool
	Owner      string
}

// Claim is a read-only reservation from Home Assistant, ZHA, Zigbee2MQTT,
// OTBR or another integration. Any matching identifier protects the device,
// including when its old port or by-id link has disappeared.
type Claim struct {
	Owner      string
	Serial     string
	ByIDPath   string
	DeviceNode string
}

type Integrations struct {
	// A non-nil, empty list explicitly confirms no reservations. An unknown
	// inventory still permits discovery but can never authorize passthrough.
	Claims             []Claim
	ThreadBorderRouter bool
}

type Inventory struct {
	Devices []Device
	Integrations
}

// HostReader is a trusted live host observation, never supplied by a client.
// Readers must verify by-id targets and report incomplete busy scans as errors.
type HostReader interface {
	ReadHost(context.Context) (Inventory, error)
}

// LinuxReader combines local sysfs, udev and process observations with
// reservations from the host's integration inventory (including idle owners).
type LinuxReader struct {
	ReadIntegrations func(context.Context) (Integrations, error)
}

type MatterEligibility struct {
	Eligible            bool
	RequiredUSBAdapters int
	ThreadBorderRouter  bool
}

// MatterOverWiFiEligible depends only on LAN reachability.
func MatterOverWiFiEligible(hasLANReachable bool) MatterEligibility {
	return MatterEligibility{Eligible: hasLANReachable, RequiredUSBAdapters: 0}
}

// MatterOverWiFiEligible also reports an available router for Thread devices.
func (inv Inventory) MatterOverWiFiEligible(hasLANReachable bool) MatterEligibility {
	result := MatterOverWiFiEligible(hasLANReachable)
	result.ThreadBorderRouter = inv.ThreadBorderRouter
	return result
}

func Discover(ctx context.Context, reader HostReader) (Inventory, error) {
	if err := ctx.Err(); err != nil {
		return Inventory{}, err
	}
	if reader == nil {
		reader = LinuxReader{}
	}
	inv, err := reader.ReadHost(ctx)
	if err != nil {
		return Inventory{}, err
	}
	if err := ctx.Err(); err != nil {
		return Inventory{}, err
	}
	for _, claim := range inv.Claims {
		if !validIdentifier(claim.Owner) || (claim.Serial == "" && claim.ByIDPath == "" && claim.DeviceNode == "") ||
			(claim.Serial != "" && !validIdentifier(claim.Serial)) || (claim.ByIDPath != "" && !stablePath.MatchString(claim.ByIDPath)) ||
			(claim.DeviceNode != "" && !serialNode.MatchString(claim.DeviceNode)) {
			return Inventory{}, errors.New("peripheral reservation needs owner and device identity")
		}
	}
	// Never annotate the integration's own records or reader cache.
	inv.Devices = slices.Clone(inv.Devices)
	inv.Claims = slices.Clone(inv.Claims)
	now := time.Now().UTC()
	for i := range inv.Devices {
		d := &inv.Devices[i]
		if d.ObservedAt.IsZero() {
			d.ObservedAt = now
		}
		if d.Capability == "" {
			d.Capability = classify(d.Product)
		}
		switch d.Capability {
		case CapabilityThreadBorderRouter:
			inv.ThreadBorderRouter = true
			d.Stage = StageSupported
		case CapabilityZigbee:
			d.Stage = StageSupported
		case CapabilityBluetooth, CapabilityUPS, CapabilityPrinter, CapabilityCamera:
			d.Stage = StageStaged
		default:
			d.Capability, d.Stage = CapabilityUnknown, StageUnsupported
		}
		for _, c := range inv.Claims {
			if matches(c.Serial, d.Serial) || matches(c.ByIDPath, d.ByIDPath) || matches(c.DeviceNode, d.DeviceNode) {
				d.Owner = c.Owner
				break
			}
		}
		for j := 0; j < i; j++ {
			other := &inv.Devices[j]
			if overlaps(d.Identity, other.Identity) || (d.Serial == "" && other.Serial == "" &&
				d.ByIDPath == "" && other.ByIDPath == "" && d.VendorID == other.VendorID && d.ProductID == other.ProductID) {
				d.Duplicate, other.Duplicate = true, true
			}
		}
	}
	return inv, nil
}

func matches(a, b string) bool { return a != "" && a == b }

func overlaps(a, b Identity) bool {
	return matches(a.Serial, b.Serial) || matches(a.ByIDPath, b.ByIDPath) || matches(a.DeviceNode, b.DeviceNode)
}

// Generic CP210x/CH34x bridge IDs do not identify the attached radio.
func classify(product string) Capability {
	name := strings.ToLower(product)
	switch {
	case strings.Contains(name, "thread border router"), strings.Contains(name, "otbr"):
		return CapabilityThreadBorderRouter
	case strings.Contains(name, "zigbee coordinator"), strings.Contains(name, "zigbee 3.0 usb dongle"),
		strings.Contains(name, "zigbee usb dongle"), strings.Contains(name, "zbdongle"), strings.Contains(name, "conbee"):
		return CapabilityZigbee
	case strings.Contains(name, "bluetooth"):
		return CapabilityBluetooth
	case strings.Contains(name, "ups"), strings.Contains(name, "uninterruptible power"):
		return CapabilityUPS
	case strings.Contains(name, "printer"):
		return CapabilityPrinter
	case strings.Contains(name, "camera"), strings.Contains(name, "webcam"):
		return CapabilityCamera
	}
	return CapabilityUnknown
}
