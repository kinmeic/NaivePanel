package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCaddyReleaseRevision(t *testing.T) {
	info := CaddyInfo{Version: "v2.11.9", Tag: "v2.11.9-naive.2"}
	for tag, want := range map[string]bool{"v2.11.9-naive.10": true, "v2.11.9-naive.2": false, "v2.11.8-naive.9": false, "v2.12.0-naive.1": true, "dev": false} {
		if ok, _ := info.UpdateStatus(tag); ok != want {
			t.Errorf("unexpected update decision for %s", tag)
		}
	}
}

func TestCaddyRollback(t *testing.T) {
	for _, fail := range []bool{true, false} {
		dest := filepath.Join(t.TempDir(), "caddy")
		tmp := dest + ".new"
		if err := os.WriteFile(dest, []byte("old"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmp, []byte("new"), 0755); err != nil {
			t.Fatal(err)
		}
		calls := 0
		err := activateCaddy(tmp, dest, func(path string) error {
			calls++
			if fail && calls == 1 {
				return errors.New("restart failed")
			}
			return nil
		})
		data, _ := os.ReadFile(dest)
		if fail && (err == nil || calls != 2 || string(data) != "old") {
			t.Fatal("rollback failed")
		}
		if !fail && (err != nil || calls != 1 || string(data) != "new") {
			t.Fatal("activation failed")
		}
	}
}

func TestCaddyRecordMatchesBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "caddy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho v2.11.9\n"), 0755); err != nil {
		t.Fatal(err)
	}
	tag := "v2.11.9-naive.2"
	if err := os.WriteFile(path+".naivepanel", []byte(tag+" "+fileHash(path)), 0600); err != nil {
		t.Fatal(err)
	}
	if InspectCaddy(path).ForwardProxy != tag {
		t.Fatal("release not detected")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho v2.11.9 changed\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if InspectCaddy(path).Tag != "" {
		t.Fatal("stale release record accepted")
	}
}
