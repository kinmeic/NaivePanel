package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStage(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"dir/agent-core", "dir/agent-core.yaml"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: 4, Mode: 0755}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("test")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	dir := t.TempDir()
	dest := filepath.Join(dir, "agent-core")
	for _, tc := range []struct{ sum, name string }{{"invalid", "agent-core"}, {digest, "caddy"}} {
		if _, _, err := stage(bytes.NewReader(buf.Bytes()), tc.sum, dest, tc.name, ""); err == nil {
			t.Fatal("invalid archive accepted")
		}
		if files, _ := os.ReadDir(dir); len(files) != 0 {
			t.Fatal("temporary files left behind")
		}
	}
	bin, cfg, err := stage(bytes.NewReader(buf.Bytes()), digest, dest, "agent-core", "agent-core.yaml")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bin)
	if err != nil || string(data) != "test" || string(cfg) != "test" {
		t.Fatal("unexpected contents")
	}
}
