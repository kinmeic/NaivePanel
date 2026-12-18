package caddymgr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func putImport(t *testing.T, m *Manager, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(m.cfg.Caddy.SitesDir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.cfg.Caddy.SitesDir, name)
	if err := os.WriteFile(path, []byte(content), 0640); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadImports(t *testing.T) {
	m, dir := testManager(t, "")
	putImport(t, m, "a.caddy", "a.test {\n}\n")
	putImport(t, m, "b.caddy", "b.test {\n}\n")
	putImport(t, m, ".hidden.caddy", "hidden.test {\n}\n")
	putImport(t, m, "other.caddy", "other.test {\n}\n")
	if err := os.Symlink(m.cfg.Caddy.MainFile, filepath.Join(dir, "sites", "alias.caddy")); err != nil {
		t.Fatal(err)
	}
	main := `# import sites/*.caddy
(shared) {
    import sites/*.caddy
}
:80 {
    respond "{"
    import sites/*.caddy
}
import "sites/a*.caddy" # first
import sites/a.caddy
import ` + filepath.Join(dir, "sites", "b.caddy") + "\nimport ../*.caddy\n"
	files, err := m.ReadImports([]byte(main))
	if err != nil || len(files) != 2 || files[0].Name != "a.caddy" || files[1].Name != "b.caddy" {
		t.Fatalf("imports: %+v, %v", files, err)
	}
}

func TestCheckImports(t *testing.T) {
	const main = "import sites/*.caddy\n"
	m, dir := testManager(t, main)
	const old = "# keep\n:8081 {\n respond old\n}\n"
	path := putImport(t, m, "one.caddy", old)
	putImport(t, m, "two.caddy", ":8082 {\n respond second\n}\n")
	files, err := m.ReadImports([]byte(main))
	if err != nil || len(files) != 2 {
		t.Fatalf("imports: %+v, %v", files, err)
	}
	edit := files[0]
	for _, name := range []string{"../one.caddy", "missing.caddy"} {
		bad := edit
		bad.Name = name
		if err := m.SaveConfig([]byte(main), bad); err == nil || !strings.Contains(err.Error(), "导入范围") {
			t.Fatalf("unexpected path check: %v", err)
		}
	}
	if err := m.SaveConfig(nil, files...); err == nil || !strings.Contains(err.Error(), "取消导入") {
		t.Fatalf("missing import: %v", err)
	}
	bin, err := exec.LookPath("caddy")
	if err != nil {
		t.Skip("integration test needs caddy")
	}
	m.cfg.Caddy.Bin = bin
	check := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
	edit.Content = strings.Replace(old, "respond old", "unknown_test_directive", 1)
	if err := m.SaveConfig([]byte(main), edit); err == nil || !strings.Contains(err.Error(), "unknown_test_directive") {
		t.Fatalf("invalid draft: %v", err)
	}
	check(path, old)
	edit.Content = strings.Replace(old, "respond old", "respond new", 1)
	if err := m.ValidateConfig([]byte(main), edit); err != nil {
		t.Fatal(err)
	}
	check(path, old)
	if err := m.SaveConfig([]byte("import sites/*.caddy\r\n"), edit); err != nil {
		t.Fatal(err)
	}
	check(path, edit.Content)
	check(m.cfg.Caddy.MainFile, main)
	check(filepath.Join(dir, "sites", "two.caddy"), files[1].Content)
	backups, _ := filepath.Glob(filepath.Join(dir, "backup", "*", "sites", "one.caddy"))
	if len(backups) != 1 {
		t.Fatalf("backups: %v", backups)
	}
	check(backups[0], old)
	if err := m.SaveConfig([]byte(main), edit); err == nil {
		t.Fatal("accepted stale revision")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("snippet permissions: %v, %v", info, err)
	}
	files, err = m.ReadImports([]byte(main))
	if err != nil || len(files) != 2 {
		t.Fatalf("read imports: %+v, %v", files, err)
	}
	next := "# absolute import\nimport " + filepath.Join(dir, "sites", "*.caddy") + "\n"
	for i := range files {
		files[i].Content += "# updated\n"
	}
	if err := m.SaveConfig([]byte(next), files...); err != nil {
		t.Fatal(err)
	}
	check(m.cfg.Caddy.MainFile, next)
	for _, file := range files {
		check(filepath.Join(dir, "sites", file.Name), file.Content)
	}
	entries, _ := os.ReadDir(m.cfg.Caddy.SitesDir)
	if len(entries) != 2 {
		t.Fatalf("temporary files left: %v", entries)
	}
}
