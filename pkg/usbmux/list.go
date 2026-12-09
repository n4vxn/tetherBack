package usbmux

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func (c *Client) ListDevices() ([]Device, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, fmt.Errorf("usbmuxd: connect %s: %w", c.Socket, err)
	}
	defer conn.Close()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}

	req := map[string]any{
		"MessageType":         "ListDevices",
		"ClientVersionString": "tetherback 1.0",
		"ProgName":            "tetherback",
		"kLibUSBMuxVersion":   uint64(3),
	}
	if err := sendPlist(conn, 1, req); err != nil {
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
		return nil, fmt.Errorf("usbmuxd: unexpected ListDevices reply message %d", h.Message)
	}
	dict, err := decodePlist(payload)
	if err != nil {
		return nil, err
	}
	if mt := asString(dict["MessageType"]); mt != "" && mt != "Result" && mt != "ListDevices" {
		if num, ok := dict["Number"]; ok && asUint(num) != 0 {
			return nil, fmt.Errorf("usbmuxd: ListDevices failed with code %d", asUint(num))
		}
	}
	list, _ := dict["DeviceList"].([]any)
	devices := make([]Device, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		devices = append(devices, deviceFromMap(m))
	}
	return devices, nil
}

func (c *Client) Find(selector string, any bool) (Device, error) {
	devices, err := c.ListDevices()
	if err != nil {
		return Device{}, err
	}
	if len(devices) == 0 {
		return Device{}, errors.New("usbmuxd: no iOS devices attached")
	}
	selector = strings.TrimSpace(selector)
	if selector != "" {
		if n, err := strconv.ParseUint(selector, 0, 32); err == nil && n != 0 {
			for _, d := range devices {
				if uint64(d.ID) == n {
					return d, nil
				}
			}
		}
		for _, d := range devices {
			if strings.EqualFold(d.UDID, selector) || strings.EqualFold(d.SerialNumber, selector) ||
				strings.Contains(strings.ToUpper(d.UDID), strings.ToUpper(selector)) {
				return d, nil
			}
		}
		return Device{}, fmt.Errorf("usbmuxd: no attached device matches %q", selector)
	}
	usb := devices[:0]
	for _, d := range devices {
		if d.IsUSB() {
			usb = append(usb, d)
		}
	}
	if len(usb) > 0 {
		devices = usb
	}
	if len(devices) == 1 {
		return devices[0], nil
	}
	for _, d := range devices {
		if d.IsLegacyTouch() {
			return d, nil
		}
	}
	if any {
		return devices[0], nil
	}
	var names []string
	for _, d := range devices {
		names = append(names, fmt.Sprintf("%s (%s, id=%d)", d.UDID, d.Model(), d.ID))
	}
	return Device{}, fmt.Errorf("usbmuxd: several devices attached; choose one with --device: %s", strings.Join(names, ", "))
}

// Connect asks usbmuxd to open a TCP connection to port on the device's
// loopback interface. The returned connection is the raw byte stream.
