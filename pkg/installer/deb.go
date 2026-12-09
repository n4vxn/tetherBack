package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type arMember struct {
	Name string
	Data []byte
}

func parseAR(data []byte) ([]arMember, error) {
	if len(data) < 8 || string(data[:8]) != "!<arch>\n" {
		return nil, fmt.Errorf("not a Debian ar archive")
	}
	off := 8
	var out []arMember
	for off+60 <= len(data) {
		h := data[off : off+60]
		name := strings.TrimRight(string(h[0:16]), " ")
		name = strings.TrimSuffix(name, "/")
		sizeStr := strings.TrimSpace(string(h[48:58]))
		if string(h[58:60]) != "`\n" {
			return nil, fmt.Errorf("bad ar member header at %d", off)
		}
		size, err := strconv.Atoi(sizeStr)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("bad ar member size %q", sizeStr)
		}
		start := off + 60
		end := start + size
		if end > len(data) {
			return nil, fmt.Errorf("truncated ar member %s", name)
		}
		out = append(out, arMember{Name: name, Data: data[start:end]})
		off = end
		if off%2 == 1 {
			off++
		}
	}
	return out, nil
}

// debDataTarGz returns the decompressed data.tar.gz payload from a .deb.
func debDataTarGz(deb []byte) ([]byte, error) {
	members, err := parseAR(deb)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if m.Name != "data.tar.gz" {
			continue
		}
		zr, err := gzip.NewReader(bytes.NewReader(m.Data))
		if err != nil {
			return nil, fmt.Errorf("data.tar.gz: %w", err)
		}
		defer zr.Close()
		out, err := io.ReadAll(zr)
		if err != nil {
			return nil, fmt.Errorf("data.tar.gz: %w", err)
		}
		return out, nil
	}
	for _, m := range members {
		if strings.HasPrefix(m.Name, "data.tar.") {
			return nil, fmt.Errorf("unsupported deb compression %s; rebuild with dpkg-deb -Zgzip", m.Name)
		}
	}
	return nil, fmt.Errorf("deb has no data.tar.gz")
}

type debEntry struct {
	Name     string
	Mode     int64
	Typeflag byte
	Linkname string
	Data     []byte
}

// walkDebData extracts all data.tar entries into memory. Vintage packages are
// small, and this lets the ramdisk installer stream each file without a temp
// copy on the iPod.
func walkDebData(deb []byte) ([]debEntry, error) {
	tgz, err := debDataTarGz(deb)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(bytes.NewReader(tgz))
	var out []debEntry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" || name == "." {
			continue
		}
		if strings.Contains(name, "..") {
			return nil, fmt.Errorf("unsafe path in deb: %s", name)
		}
		e := debEntry{Name: name, Mode: hdr.Mode, Typeflag: hdr.Typeflag, Linkname: hdr.Linkname}
		switch hdr.Typeflag {
		case tar.TypeReg:
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			e.Data = b
		}
		out = append(out, e)
	}
	return out, nil
}
