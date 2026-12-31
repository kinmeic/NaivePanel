package selfupdate

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kinmeic/NaivePanel/internal/sysd"
)

const caddyAPI = "https://api.github.com/repos/kinmeic/forwardproxy/releases/latest"

var caddyTag = regexp.MustCompile(`^(v2\.[0-9]+\.[0-9]+)-naive\.([0-9]+)$`)

type CaddyInfo struct{ Version, ForwardProxy, Tag string }

func command(path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).Output()
	return strings.TrimSpace(string(out)), err
}

func fileHash(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func InspectCaddy(path string) CaddyInfo {
	info := CaddyInfo{ForwardProxy: "未知"}
	out, err := command(path, "version")
	if err != nil || out == "" {
		return info
	}
	info.Version = strings.Fields(out)[0]
	record, _ := os.ReadFile(path + ".naivepanel")
	fields := strings.Fields(string(record))
	if len(fields) == 2 && caddyTag.MatchString(fields[0]) && strings.HasPrefix(fields[0], info.Version+"-naive.") && fields[1] == fileHash(path) {
		info.Tag = fields[0]
		info.ForwardProxy = info.Tag
		return info
	}
	if build, err := buildinfo.ReadFile(path); err == nil {
		info.ForwardProxy = "未检测到"
		for _, dep := range build.Deps {
			if !strings.HasSuffix(dep.Path, "/forwardproxy") {
				continue
			}
			if dep.Replace != nil {
				dep = dep.Replace
			}
			info.ForwardProxy = dep.Version
			if dep.Version == "" || dep.Version == "(devel)" {
				info.ForwardProxy = "本地构建，版本未知"
			}
			break
		}
	}
	return info
}

func LatestCaddy(mirror string) (*Release, error) {
	rel, err := latest(caddyAPI, mirror)
	if err != nil {
		return nil, err
	}
	if !caddyTag.MatchString(rel.TagName) {
		return nil, fmt.Errorf("无法识别 forwardproxy 发布版本")
	}
	return rel, nil
}

func (info CaddyInfo) UpdateStatus(tag string) (bool, string) {
	match := caddyTag.FindStringSubmatch(tag)
	if match == nil || info.Version == "" {
		return false, "无法确认 Caddy 版本"
	}
	if info.Version != match[1] {
		if !Newer(info.Version, match[1]) {
			return false, "当前 Caddy 版本更高或无法比较，已阻止覆盖"
		}
		return true, "可更新到 " + tag
	}
	if info.Tag == "" {
		return true, "Caddy 版本相同，可切换到 forwardproxy " + tag
	}
	old, err := strconv.Atoi(strings.TrimPrefix(info.Tag, info.Version+"-naive."))
	next, e := strconv.Atoi(match[2])
	if err != nil || e != nil {
		return false, "无法比较 forwardproxy 版本"
	}
	if old >= next {
		return false, "当前已是最新或更高版本"
	}
	return true, "可更新到 " + tag
}

func (rel *Release) UpdateCaddy(path, config string) error {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64") {
		return fmt.Errorf("仅支持 Linux amd64/arm64")
	}
	if ok, msg := InspectCaddy(path).UpdateStatus(rel.TagName); !ok {
		return fmt.Errorf("%s", msg)
	}
	dest, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	tmp, err := rel.stage("caddy-linux-"+runtime.GOARCH+".tar.gz", dest, "caddy")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if InspectCaddy(tmp).Version != caddyTag.FindStringSubmatch(rel.TagName)[1] {
		return fmt.Errorf("Caddy 版本校验失败")
	}
	mods, err := command(tmp, "list-modules")
	if err != nil || !strings.Contains("\n"+mods+"\n", "\nhttp.handlers.forward_proxy\n") {
		return fmt.Errorf("缺少 forward_proxy 模块")
	}
	if _, err = command(tmp, "validate", "--config", config, "--adapter", "caddyfile"); err != nil {
		return fmt.Errorf("新版无法通过现有 Caddyfile 校验，已取消更新")
	}
	record, err := os.CreateTemp(filepath.Dir(path), ".caddy-version-*")
	if err != nil {
		return err
	}
	defer os.Remove(record.Name())
	digest := fileHash(tmp)
	_, err = fmt.Fprintln(record, rel.TagName, digest)
	if closeErr := record.Close(); closeErr != nil || err != nil || digest == "" {
		return fmt.Errorf("无法写入版本记录")
	}
	if err = activateCaddy(tmp, dest, restartCaddy); err != nil {
		return err
	}
	if err = os.Rename(record.Name(), path+".naivepanel"); err != nil {
		return fmt.Errorf("Caddy 已更新，但版本记录写入失败: %w", err)
	}
	return nil
}

func restartCaddy(path string) error {
	if err := sysd.Action("restart", "caddy"); err != nil {
		return err
	}
	time.Sleep(time.Second)
	pid, err := command("systemctl", "show", "caddy", "-p", "MainPID", "--value")
	if err != nil || !sysd.IsActive("caddy") {
		return fmt.Errorf("Caddy 未恢复运行")
	}
	live, err := os.Stat("/proc/" + pid + "/exe")
	expected, e := os.Stat(path)
	if err != nil || e != nil || !os.SameFile(live, expected) {
		return fmt.Errorf("Caddy 服务未使用预期二进制")
	}
	return nil
}

func activateCaddy(tmp, dest string, restart func(string) error) error {
	backup := tmp + ".old"
	if err := os.Link(dest, backup); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(backup)
		return err
	}
	if err := restart(dest); err != nil {
		if e := os.Rename(backup, dest); e != nil {
			return fmt.Errorf("回滚失败，原文件保留在 %s: %w", backup, e)
		}
		if e := restart(dest); e != nil {
			return fmt.Errorf("已还原二进制，服务恢复失败: %w", e)
		}
		return fmt.Errorf("更新失败，已恢复旧版本: %w", err)
	}
	return os.Remove(backup)
}
