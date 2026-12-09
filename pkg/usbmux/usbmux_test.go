package usbmux

import "testing"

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
	if d.ID != 7 || d.ProductID != 4753 || d.UDID != "abc123" || !d.IsIPodTouch1G() {
		t.Fatalf("unexpected device: %+v", d)
	}
}
