package caddymgr

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kinmeic/NaivePanel/internal/sites"
)

// ImportedFile carries the original revision through validation and formatting.
type ImportedFile struct {
	Name, Content, Revision string
}

// Resolve only direct imports in the configured sites directory. Never use
// a client-supplied filename as a filesystem path.
func (m *Manager) importPaths(lines []string) (map[int][]string, error) {
	out := make(map[int][]string)
	for i, pattern := range sites.TopLevelImports(lines) {
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(filepath.Dir(m.cfg.Caddy.MainFile), pattern)
		}
		if filepath.Dir(pattern) != filepath.Clean(m.cfg.Caddy.SitesDir) || !strings.HasSuffix(pattern, ".caddy") {
			continue
		}
		pattern = filepath.Clean(pattern)
		paths, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			if strings.HasPrefix(filepath.Base(pattern), "*") && strings.HasPrefix(filepath.Base(path), ".") {
				continue
			}
			out[i] = append(out[i], path)
		}
	}
	return out, nil
}

func (m *Manager) ReadImports(main []byte) ([]ImportedFile, error) {
	paths, err := m.importPaths(strings.Split(string(main), "\n"))
	if err != nil {
		return nil, err
	}
	var files []ImportedFile
	var warnings []error
	seen := map[string]bool{}
	for _, group := range paths {
		for _, path := range group {
			if seen[path] || path == m.cfg.Caddy.MainFile {
				continue
			}
			seen[path] = true
			info, err := os.Lstat(path)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > maxRawConfigSize {
				warnings = append(warnings, fmt.Errorf("%s 超过 2 MiB", path))
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			files = append(files, ImportedFile{filepath.Base(path), string(data), fmt.Sprintf("%x", sha256.Sum256(data))})
		}
	}
	slices.SortFunc(files, func(a, b ImportedFile) int { return strings.Compare(a.Name, b.Name) })
	return files, errors.Join(warnings...)
}

// checkImports validates the entire draft. Temporary files sit beside their
// originals so relative imports inside a site still resolve correctly.
func (m *Manager) checkImports(main []byte, edits []ImportedFile, save bool) error {
	current, err := m.ReadConfig()
	if err != nil {
		return err
	}
	originals, err := m.ReadImports(current)
	if err != nil {
		return err
	}
	lines := strings.Split(string(main), "\n")
	groups, err := m.importPaths(lines)
	if err != nil {
		return err
	}
	staged := map[string]string{}
	before := map[string][]byte{}
	defer func() {
		for _, tmp := range staged {
			os.Remove(tmp)
		}
	}()
	for _, edit := range edits {
		idx := slices.IndexFunc(originals, func(f ImportedFile) bool { return f.Name == edit.Name })
		if idx < 0 || originals[idx].Revision != edit.Revision {
			return fmt.Errorf("导入文件 %s 已变化或不在导入范围内，请刷新页面", edit.Name)
		}
		path := filepath.Join(m.cfg.Caddy.SitesDir, originals[idx].Name)
		if _, ok := staged[path]; ok {
			return fmt.Errorf("重复提交 %s", path)
		}
		tmp, err := stageFile(path, []byte(edit.Content), 0600)
		if err != nil {
			return err
		}
		staged[path] = tmp
		before[path] = []byte(originals[idx].Content)
	}
	if err := m.validateDraft(lines, groups, staged); err != nil || !save {
		return err
	}
	return m.commitDraft(main, current, staged, before)
}

func (m *Manager) validateDraft(lines []string, groups map[int][]string, staged map[string]string) error {
	used := map[string]bool{}
	for i, paths := range groups {
		var replacements []string
		changed := false
		for _, path := range paths {
			if tmp, ok := staged[path]; ok {
				used[path] = true
				path = tmp
				changed = true
			}
			if strings.ContainsAny(path, "\n\r\"*?[") {
				return fmt.Errorf("无法校验特殊文件名 %q", path)
			}
			replacements = append(replacements, `import "`+path+`"`)
		}
		if changed {
			lines[i] = strings.Join(replacements, "\n")
		}
	}
	if len(used) != len(staged) {
		return fmt.Errorf("主配置已取消导入正在编辑的文件，请恢复 import 后再提交")
	}
	if err := m.validateContent([]byte(strings.Join(lines, "\n"))); err != nil {
		message := err.Error()
		for path, tmp := range staged {
			message = strings.ReplaceAll(message, tmp, path)
		}
		return errors.New(message)
	}
	return nil
}

func (m *Manager) commitDraft(main, current []byte, staged map[string]string, before map[string][]byte) error {
	backup, err := m.backup()
	if err != nil {
		return err
	}
	if data, err := os.ReadFile(filepath.Join(backup, "Caddyfile")); err != nil || !bytes.Equal(data, current) {
		return fmt.Errorf("备份与主配置不一致，请重新加载配置")
	}
	for path, old := range before {
		data, err := os.ReadFile(filepath.Join(backup, "sites", filepath.Base(path)))
		if err != nil || !bytes.Equal(old, data) {
			return fmt.Errorf("备份与原文件不一致：%s", path)
		}
	}
	// Commit the main file last. A form POST normalizes textarea newlines.
	if !bytes.Equal(bytes.ReplaceAll(main, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n"))) {
		tmp, err := stageFile(m.cfg.Caddy.MainFile, main, 0644)
		if err != nil {
			return err
		}
		staged[m.cfg.Caddy.MainFile] = tmp
	}
	var committed []string
	for path := range before {
		if err = os.Rename(staged[path], path); err != nil {
			break
		}
		committed = append(committed, path)
	}
	if tmp, ok := staged[m.cfg.Caddy.MainFile]; ok && err == nil {
		err = os.Rename(tmp, m.cfg.Caddy.MainFile)
	}
	if err != nil {
		for _, path := range committed {
			err = errors.Join(err, writeFileAtomic(path, before[path], 0600))
		}
	}
	return err
}
