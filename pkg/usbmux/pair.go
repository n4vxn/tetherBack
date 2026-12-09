package usbmux

import "fmt"

// PairRecord returns the host/device pair record stored by usbmuxd for udid.
// It is useful for lockdownd services and for diagnostics.
func (c *Client) PairRecord(udid string) ([]byte, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	req := map[string]any{
		"MessageType":         "ReadPairRecord",
		"ClientVersionString": "tetherback 1.0",
		"ProgName":            "tetherback",
		"kLibUSBMuxVersion":   uint64(3),
		"PairRecordID":        udid,
	}
	if err := sendPlist(conn, 3, req); err != nil {
		return nil, err
	}
	h, err := readHeader(conn)
	if err != nil {
		return nil, err
	}
	payload, err := readPayload(conn, h)
	if err != nil {
		return nil, err
	}
	if h.Message != msgPlist {
		return nil, fmt.Errorf("usbmuxd: unexpected ReadPairRecord reply %d", h.Message)
	}
	d, err := decodePlist(payload)
	if err != nil {
		return nil, err
	}
	if mt := asString(d["MessageType"]); mt != "" && mt != "Result" {
		return nil, fmt.Errorf("usbmuxd: unexpected ReadPairRecord reply %q", mt)
	}
	if n, ok := d["Number"]; ok && asUint(n) != 0 {
		return nil, fmt.Errorf("usbmuxd: ReadPairRecord failed with code %d", asUint(n))
	}
	data, _ := d["PairRecordData"].([]byte)
	if len(data) == 0 {
		return nil, fmt.Errorf("usbmuxd: no pair record for %s", udid)
	}
	return data, nil
}
