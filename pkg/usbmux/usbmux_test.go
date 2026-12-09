package usbmux

import (
	"encoding/binary"
	"testing"
)

func TestEncodePortNumber(t *testing.T) {
	cases := []struct {
		port uint16
		want uint64
	}{
		{22, 0x1600},
		{62080, 0x80f2},
		{8080, 0x901f},
	}
	for _, c := range cases {
		if got := EncodePortNumber(c.port); got != c.want {
			t.Fatalf("EncodePortNumber(%d) = 0x%x, want 0x%x", c.port, got, c.want)
		}
	}
}

func TestDeviceIsUSB(t *testing.T) {
	if !(Device{}).IsUSB() {
		t.Fatal("empty ConnectionType should be treated as USB")
	}
	if !(Device{Connection: "USB"}).IsUSB() {
		t.Fatal("USB not recognized")
	}
	if (Device{Connection: "Network"}).IsUSB() {
		t.Fatal("Network device must be rejected")
	}
}

func TestDeviceFromMap(t *testing.T) {
	d := deviceFromMap(map[string]any{
		"DeviceID": uint64(7),
		"Properties": map[string]any{
			"SerialNumber":   "ABC123",
			"UniqueDeviceID": "abc123",
			"ProductID":      uint64(4753),
			"ConnectionType": "USB",
		},
	})
	if d.ID != 7 || d.ProductID != 4753 || d.UDID != "abc123" || !d.IsLegacyTouch() {
		t.Fatalf("unexpected device: %+v", d)
	}
}

func TestKnownProductModels(t *testing.T) {
	cases := map[uint32]string{
		4752: "iPhone 1G",
		4753: "iPod touch 1G",
		4754: "iPhone 3G",
		4755: "iPod touch 2G",
		4756: "iPhone 3GS",
		4759: "iPhone 4",
		4758: "iPod touch 3G (8GB)",
		4761: "iPod touch 3G",
		4768: "iPhone 4S",
		4772: "iPad 3",
		4776: "iPhone 5/5c",
		4778: "iPod touch 5G+",
		4779: "iPad 4/mini 1",
	}
	for id, want := range cases {
		if got := (Device{ProductID: id}).Model(); got != want {
			t.Fatalf("ProductID %d = %q, want %q", id, got, want)
		}
	}
	if (Device{ProductID: 4776}).IsLegacyTouch() {
		t.Fatal("iPhone 5/5c must not be a legacy touch")
	}
}

func TestEncodeV1Connect(t *testing.T) {
	got := encodeV1Connect(110, 62080)
	if len(got) != 28 {
		t.Fatalf("length = %d", len(got))
	}
	if binary.LittleEndian.Uint32(got[4:8]) != legacyProto {
		t.Fatalf("version = %d, want legacy %d", binary.LittleEndian.Uint32(got[4:8]), legacyProto)
	}
	if binary.LittleEndian.Uint32(got[16:20]) != 110 {
		t.Fatalf("device id = %d", binary.LittleEndian.Uint32(got[16:20]))
	}
	if binary.BigEndian.Uint16(got[20:22]) != 62080 {
		t.Fatalf("port = %d", binary.BigEndian.Uint16(got[20:22]))
	}
}
