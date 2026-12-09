package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"
)

func buildTestDeb(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "./" + name, Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	fmt.Fprintf(&ar, "%-16s%-12s%-6s%-6s%-8s%-10d`\n", "debian-binary", "0", "0", "0", "100644", 4)
	ar.WriteString("2.0\n")
	fmt.Fprintf(&ar, "%-16s%-12s%-6s%-6s%-8s%-10d`\n", "data.tar.gz", "0", "0", "0", "100644", tgz.Len())
	ar.Write(tgz.Bytes())
	return ar.Bytes()
}

func TestWalkDebData(t *testing.T) {
	deb := buildTestDeb(t, map[string]string{
		"usr/bin/cablenetd": "binary",
		"Library/LaunchDaemons/com.n4vxn.cablenetd.plist": "plist",
	})
	entries, err := walkDebData(deb)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries", len(entries))
	}
	found := false
	for _, e := range entries {
		if e.Name == "usr/bin/cablenetd" && string(e.Data) == "binary" {
			found = true
		}
	}
	if !found {
		t.Fatal("cablenetd not extracted")
	}
}

func TestRejectNonGzipDeb(t *testing.T) {
	deb := []byte("!<arch>\n")
	if _, err := debDataTarGz(deb); err == nil {
		t.Fatal("expected error")
	}
}
