package installer

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"howett.net/plist"

	"cablenet/pkg/usbmux"
)

const afcMagic = "CFA6LPAA"

const (
	afcOpStatus      = 0x01
	afcOpData        = 0x02
	afcOpMakeDir     = 0x09
	afcOpGetFileInfo = 0x0A
	afcOpFileOpen    = 0x0D
	afcOpFileOpenRes = 0x0E
	afcOpFileRead    = 0x0F
	afcOpFileWrite   = 0x10
	afcOpFileClose   = 0x14
	afcOpRenamePath  = 0x18
	afcOpRemovePath  = 0x08
)

// AFC is a minimal Apple File Conduit client for the jailbreak afc2 service.
type AFC struct {
	conn net.Conn
	seq  uint64
}

func OpenAFC(conn net.Conn) *AFC {
	return &AFC{conn: conn}
}

func (a *AFC) Close() error { return a.conn.Close() }

func (a *AFC) request(op uint64, data []byte) (uint64, []byte, error) {
	a.seq++
	var hdr [40]byte
	copy(hdr[0:8], afcMagic)
	binary.LittleEndian.PutUint64(hdr[8:16], uint64(40+len(data)))
	binary.LittleEndian.PutUint64(hdr[16:24], uint64(40+len(data)))
	binary.LittleEndian.PutUint64(hdr[24:32], a.seq)
	binary.LittleEndian.PutUint64(hdr[32:40], op)
	if _, err := a.conn.Write(hdr[:]); err != nil {
		return 0, nil, err
	}
	if len(data) > 0 {
		if _, err := a.conn.Write(data); err != nil {
			return 0, nil, err
		}
	}
	var rh [40]byte
	if _, err := io.ReadFull(a.conn, rh[:]); err != nil {
		return 0, nil, err
	}
	if string(rh[0:8]) != afcMagic {
		return 0, nil, fmt.Errorf("afc: bad magic")
	}
	entire := binary.LittleEndian.Uint64(rh[8:16])
	this := binary.LittleEndian.Uint64(rh[16:24])
	opRes := binary.LittleEndian.Uint64(rh[32:40])
	if entire < 40 || this < 40 || entire > 64<<20 || this > entire {
		return 0, nil, fmt.Errorf("afc: invalid packet lengths")
	}
	payload := make([]byte, entire-40)
	if len(payload) > 0 {
		if _, err := io.ReadFull(a.conn, payload); err != nil {
			return 0, nil, err
		}
	}
	if opRes == afcOpStatus {
		if len(payload) < 8 {
			return 0, nil, fmt.Errorf("afc: short status")
		}
		status := binary.LittleEndian.Uint64(payload[:8])
		return status, nil, nil
	}
	if opRes == afcOpData || opRes == afcOpFileOpenRes {
		return 0, payload, nil
	}
	return 0, nil, fmt.Errorf("afc: unexpected response op 0x%x", opRes)
}

func (a *AFC) status(op uint64, data []byte) error {
	st, _, err := a.request(op, data)
	if err != nil {
		return err
	}
	if st != 0 {
		return fmt.Errorf("afc: operation 0x%x failed with status 0x%x", op, st)
	}
	return nil
}

func cstring(s string) []byte {
	return append([]byte(s), 0)
}

// MkdirAll creates a directory hierarchy under the afc2 root.
func (a *AFC) MkdirAll(path string) error {
	if path == "" || path == "/" {
		return nil
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	cur := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		cur += "/" + p
		err := a.status(afcOpMakeDir, cstring(cur))
		// Status 16 == EEXIST on AFC. Ignore it.
		if err != nil && !strings.Contains(err.Error(), "0x10") {
			// Try GetFileInfo to distinguish an existing directory.
			if !a.exists(cur) {
				return err
			}
		}
	}
	return nil
}

func (a *AFC) exists(path string) bool {
	st, _, err := a.request(afcOpGetFileInfo, cstring(path))
	return err == nil && st == 0
}

// WriteFile writes data atomically: temp file + rename.
func (a *AFC) WriteFile(path string, data []byte) error {
	tmp := path + ".cablenet.tmp"
	if err := a.writeRaw(tmp, data); err != nil {
		_ = a.remove(tmp)
		return err
	}
	_ = a.remove(path)
	if err := a.status(afcOpRenamePath, append(cstring(tmp), cstring(path)...)); err != nil {
		_ = a.remove(tmp)
		return err
	}
	return nil
}

func (a *AFC) writeRaw(path string, data []byte) error {
	open := append(cstring(path), make([]byte, 8)...)
	binary.LittleEndian.PutUint64(open[len(open)-8:], 4) // w+ (create + truncate)
	st, payload, err := a.request(afcOpFileOpen, open)
	if err != nil {
		return err
	}
	if st != 0 {
		return fmt.Errorf("afc: open %s status 0x%x", path, st)
	}
	if len(payload) < 8 {
		return fmt.Errorf("afc: open %s missing handle", path)
	}
	handle := binary.LittleEndian.Uint64(payload[:8])
	write := make([]byte, 8+len(data))
	binary.LittleEndian.PutUint64(write[:8], handle)
	copy(write[8:], data)
	if st, _, err := a.request(afcOpFileWrite, write); err != nil {
		return err
	} else if st != 0 {
		return fmt.Errorf("afc: write %s status 0x%x", path, st)
	}
	closeReq := make([]byte, 8)
	binary.LittleEndian.PutUint64(closeReq, handle)
	_, _, _ = a.request(afcOpFileClose, closeReq)
	return nil
}

func (a *AFC) remove(path string) error {
	st, _, err := a.request(afcOpRemovePath, cstring(path))
	if err != nil {
		return err
	}
	if st != 0 {
		return fmt.Errorf("afc: remove %s status 0x%x", path, st)
	}
	return nil
}

// Size returns a file size via GetFileInfo, or -1 if unavailable.
func (a *AFC) Size(path string) int64 {
	st, payload, err := a.request(afcOpGetFileInfo, cstring(path))
	if err != nil || st != 0 || len(payload) < 48 {
		return -1
	}
	// GetFileInfo returns a null-terminated key string followed by a
	// binary plist-like structure; st_size is not reliably parseable across
	// iOS versions. Callers use this only as a best-effort check.
	return int64(binary.LittleEndian.Uint64(payload[40:48]))
}

// startService opens a lockdownd service (after validating the pairing session).
func startService(mux *usbmux.Client, devID uint32, udid, name string) (net.Conn, error) {
	record, err := mux.PairRecord(udid)
	if err != nil {
		return nil, err
	}
	hostID, systemBUID, err := pairRecordIDs(record)
	if err != nil {
		return nil, err
	}
	l, err := dialLockdownClient(mux, devID)
	if err != nil {
		return nil, err
	}
	// Keep the lockdownd session open; the started service is tied to it.
	if err := l.startSession(hostID, systemBUID); err != nil {
		return nil, err
	}
	port, ssl, err := l.startService(name)
	if err != nil {
		return nil, err
	}
	if ssl {
		return nil, fmt.Errorf("%s requires SSL, which this build does not support", name)
	}
	conn, err := mux.Connect(devID, port)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// OpenAFCSession opens com.apple.afc2 through lockdownd using the pair record
// stored by usbmuxd.
func OpenAFCSession(mux *usbmux.Client, devID uint32, udid string) (*AFC, error) {
	conn, err := startService(mux, devID, udid, "com.apple.afc2")
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	_ = conn.SetDeadline(time.Time{})
	return OpenAFC(conn), nil
}

func dialLockdownClient(mux *usbmux.Client, devID uint32) (*lockdownConn, error) {
	conn, err := mux.Connect(devID, 62078)
	if err != nil {
		return nil, err
	}
	l := &lockdownConn{conn: conn}
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	if err := l.queryType(); err != nil {
		conn.Close()
		return nil, err
	}
	return l, nil
}

func pairRecordIDs(data []byte) (string, string, error) {
	var m map[string]any
	if _, err := plist.Unmarshal(data, &m); err != nil {
		return "", "", err
	}
	host, _ := m["HostID"].(string)
	buid, _ := m["SystemBUID"].(string)
	if host == "" || buid == "" {
		return "", "", fmt.Errorf("pair record is missing HostID/SystemBUID")
	}
	return host, buid, nil
}
