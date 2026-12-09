package usbmux

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// EventType describes a device attach/detach transition.
type EventType int

const (
	EventAttached EventType = iota
	EventDetached
)

// Event is a hotplug notification from usbmuxd.
type Event struct {
	Type   EventType
	Device Device
	At     time.Time
}

// Watch emits attach/detach events. It prefers usbmuxd's Listen protocol and
// falls back to lightweight ListDevices polling if the daemon does not support
// it. The returned channel closes when ctx is cancelled.
func (c *Client) Watch(ctx context.Context) <-chan Event {
	out := make(chan Event, 16)
	go func() {
		defer close(out)
		known := map[string]Device{}
		var mu sync.Mutex
		emit := func(ev Event) bool {
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		syncList := func() bool {
			devices, err := c.ListDevices()
			if err != nil {
				return false
			}
			next := map[string]Device{}
			for _, d := range devices {
				if !d.IsUSB() {
					continue
				}
				next[d.UDID] = d
				mu.Lock()
				old, ok := known[d.UDID]
				mu.Unlock()
				if !ok || old.ID != d.ID {
					if ok {
						if !emit(Event{Type: EventDetached, Device: old, At: time.Now()}) {
							return false
						}
					}
					if !emit(Event{Type: EventAttached, Device: d, At: time.Now()}) {
						return false
					}
				}
			}
			mu.Lock()
			for id, old := range known {
				if _, ok := next[id]; !ok {
					if !emit(Event{Type: EventDetached, Device: old, At: time.Now()}) {
						mu.Unlock()
						return false
					}
				}
			}
			known = next
			mu.Unlock()
			return true
		}

		if !syncList() {
			return
		}

		// Try the native Listen stream. If it fails (or the daemon restarts),
		// fall back to polling forever.
		for {
			if ctx.Err() != nil {
				return
			}
			ch, err := c.listen(ctx)
			if err != nil {
				break
			}
			for ev := range ch {
				if !ev.Device.IsUSB() {
					continue
				}
				mu.Lock()
				if ev.Type == EventDetached {
					var old Device
					var ok bool
					for udid, d := range known {
						if d.ID == ev.Device.ID {
							old, ok = d, true
							delete(known, udid)
							break
						}
					}
					mu.Unlock()
					if !ok {
						continue
					}
					ev.Device = old
				} else {
					known[ev.Device.UDID] = ev.Device
					mu.Unlock()
				}
				if !emit(ev) {
					return
				}
			}
			if ctx.Err() != nil {
				return
			}
			time.Sleep(time.Second)
			if !syncList() {
				return
			}
		}

		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !syncList() {
					// usbmuxd may be restarting; keep trying with a small
					// fixed delay rather than hammering the socket.
					time.Sleep(time.Second)
				}
			}
		}
	}()
	return out
}

// listen opens a usbmuxd Listen stream.
func (c *Client) listen(ctx context.Context) (<-chan Event, error) {
	conn, err := c.dialDaemon()
	if err != nil {
		return nil, err
	}
	tag := uint32(2)
	req := map[string]any{
		"MessageType":         "Listen",
		"ClientVersionString": "tetherback 1.0",
		"ProgName":            "tetherback",
		"kLibUSBMuxVersion":   uint64(3),
	}
	if err := sendPlist(conn, tag, req); err != nil {
		conn.Close()
		return nil, err
	}
	h, err := readHeader(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	payload, err := readPayload(conn, h)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if h.Message == msgPlist {
		d, err := decodePlist(payload)
		if err != nil {
			conn.Close()
			return nil, err
		}
		if asString(d["MessageType"]) == "Result" {
			if n, ok := d["Number"]; ok && asUint(n) != 0 {
				conn.Close()
				return nil, fmt.Errorf("usbmuxd: Listen failed with code %d", asUint(n))
			}
		}
	}

	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		defer conn.Close()
		for {
			if ctx.Err() != nil {
				return
			}
			h, err := readHeader(conn)
			if err != nil {
				return
			}
			payload, err := readPayload(conn, h)
			if err != nil {
				return
			}
			if h.Message != msgPlist {
				continue
			}
			d, err := decodePlist(payload)
			if err != nil {
				return
			}
			switch asString(d["MessageType"]) {
			case "Attached":
				if props, ok := d["Properties"].(map[string]any); ok {
					dev := deviceFromMap(map[string]any{"Properties": props, "DeviceID": d["DeviceID"]})
					select {
					case ch <- Event{Type: EventAttached, Device: dev, At: time.Now()}:
					case <-ctx.Done():
						return
					}
				}
			case "Detached":
				id := uint32(asUint(d["DeviceID"]))
				select {
				case ch <- Event{Type: EventDetached, Device: Device{ID: id}, At: time.Now()}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}
