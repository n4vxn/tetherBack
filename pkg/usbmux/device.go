package usbmux

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

type Device struct {
	ID           uint32
	SerialNumber string
	UDID         string
	ProductID    uint32
	LocationID   uint32
	Connection   string
	Properties   map[string]any
}

// USB product IDs for supported models. IDs that are shared by several
// generations use the name of the supported member(s).
var knownProducts = map[uint32]string{
	4752: "iPhone 1G",
	4753: "iPod touch 1G",
	4754: "iPhone 3G",
	4755: "iPod touch 2G",
	4756: "iPhone 3GS",
	4758: "iPod touch 3G (8GB)",
	4759: "iPhone 4",
	4761: "iPod touch 3G",
	4762: "iPad",
	4764: "iPhone 4 (CDMA)",
	4766: "iPod touch 4G",
	4767: "iPad 2",
	4768: "iPhone 4S",
	4770: "iPad 2 (3G)",
	4771: "iPad 2 (CDMA)",
	4772: "iPad 3",
	4773: "iPad 3 (CDMA)",
	4774: "iPad 3 (3G)",
	4776: "iPhone 5/5c",
	4777: "iPad 2",
	4778: "iPod touch 5G+",
	4779: "iPad 4/mini 1",
}

// Model returns a human readable model name when the product ID is known.
func (d Device) Model() string {
	if s, ok := knownProducts[d.ProductID]; ok {
		return s
	}
	return "unknown"
}

// IsLegacyTouch reports whether the device identifies as a first-generation legacy touch. The USB
// product ID is authoritative; the serial/UDID fallback covers daemons that
// omit ProductID.
func (d Device) IsLegacyTouch() bool {
	if d.ProductID == 4753 {
		return true
	}
	return strings.Contains(strings.ToUpper(d.SerialNumber), "IPOD1,1") ||
		strings.Contains(strings.ToUpper(d.UDID), "IPOD1,1")
}

// Client talks to usbmuxd.
func deviceFromMap(m map[string]any) Device {
	d := Device{ID: uint32(asUint(m["DeviceID"])), Properties: m}
	if props, ok := m["Properties"].(map[string]any); ok {
		d.Properties = props
		if d.ID == 0 {
			d.ID = uint32(asUint(props["DeviceID"]))
		}
		d.SerialNumber = asString(props["SerialNumber"])
		d.UDID = asString(props["UniqueDeviceID"])
		if d.UDID == "" {
			d.UDID = d.SerialNumber
		}
		d.ProductID = uint32(asUint(props["ProductID"]))
		d.LocationID = uint32(asUint(props["LocationID"]))
		d.Connection = asString(props["ConnectionType"])
	}
	if d.SerialNumber == "" {
		d.SerialNumber = asString(m["SerialNumber"])
	}
	if d.UDID == "" {
		d.UDID = d.SerialNumber
	}
	return d
}

// IsUSB reports whether the device is connected over the USB transport.
// usbmuxd may also report Wi-Fi sync devices; TetherBack only wants USB.
func (d Device) IsUSB() bool {
	c := strings.ToLower(strings.TrimSpace(d.Connection))
	return c == "" || c == "usb"
}

// EncodePortNumber converts a TCP port to the htons-style integer that
// usbmuxd expects inside the PortNumber plist value.
func EncodePortNumber(port uint16) uint64 {
	return uint64((port << 8) | (port >> 8))
}

// Find selects a device by numeric ID, UDID, or serial number. An empty
// selector selects the only attached device, or a known legacy touch when one is
// present. any permits selecting the first device when several are attached.
func (d Device) DebugString() string {
	return fmt.Sprintf("id=%d udid=%s serial=%s model=%s product=0x%04x location=0x%08x conn=%s",
		d.ID, d.UDID, d.SerialNumber, d.Model(), d.ProductID, d.LocationID, d.Connection)
}

// HexID is a convenience for logs.
func (d Device) HexID() string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], d.ID)
	return hex.EncodeToString(b[:])
}

// EncodePlistForTest exposes the framing to tests without duplicating it.
