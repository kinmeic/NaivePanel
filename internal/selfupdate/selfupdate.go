// Package selfupdate checks GitHub for newer NaivePanel releases and
// replaces the running binary in place.
package selfupdate

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kinmeic/NaivePanel/internal/release"
)

const repoAPI = "https://api.github.com/repos/kinmeic/NaivePanel/releases/latest"

var httpClient = &http.Client{
	Timeout: 120 * time.Second,
	CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("拒绝更新下载重定向到非 HTTPS 地址")
		}
		return nil
	},
}

// Release is a GitHub release with its downloadable assets.
type Release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// Latest queries GitHub for the newest NaivePanel release. mirror optionally
// prefixes asset URLs (e.g. a GitHub proxy like https://ghproxy.net).
func Latest(mirror string) (*Release, error) {
	return latest(repoAPI, mirror)
}

func latest(api, mirror string) (*Release, error) {
	req, err := http.NewRequest(http.MethodGet, api, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "naivepanel")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub API 返回 %d", resp.StatusCode)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	if mirror != "" {
		// Keep checksums independent of the configured mirror.
		for i := range rel.Assets {
			if rel.Assets[i].Name == "SHA256SUMS" {
				continue
			}
			rel.Assets[i].URL = strings.TrimSuffix(mirror, "/") + "/" +
				strings.TrimPrefix(rel.Assets[i].URL, "https://")
		}
	}
	return &rel, nil
}

// Newer reports whether latest is a strictly newer version tag than current.
// Unparseable versions (e.g. "dev") never auto-update.
func Newer(current, latest string) bool {
	c, ok1 := parseVersion(current)
	l, ok2 := parseVersion(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := range c {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// assetName returns the release asset matching this platform, or "" when the
// platform has no published binary (self-update is linux-only).
func assetName() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if runtime.GOARCH == "arm64" {
		return "naivepanel-linux-arm64.tar.gz"
	}
	return "naivepanel-linux-amd64.tar.gz"
}

// Apply downloads the latest release, verifies it against SHA256SUMS, smoke
// checks the binary and atomically replaces the running executable. It
// returns the installed tag. The caller is responsible for restarting the
// service afterwards.
func Apply(mirror string) (string, error) {
	want := assetName()
	if want == "" {
		return "", fmt.Errorf("当前平台 %s/%s 没有发布二进制，无法自动更新", runtime.GOOS, runtime.GOARCH)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}

	rel, err := Latest(mirror)
	if err != nil {
		return "", fmt.Errorf("查询 release 失败: %w", err)
	}
	tmp, err := rel.stage(want, exe, "naivepanel")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	if out, err := exec.Command(tmp, "version").Output(); err != nil || strings.TrimSpace(string(out)) != "naivepanel "+rel.TagName {
		return "", fmt.Errorf("面板版本自检失败")
	}
	if err = os.Rename(tmp, exe); err != nil {
		return "", err
	}
	return rel.TagName, nil
}

// RestartSelf restarts the panel through the available service manager so the
// new binary takes over. As a last resort it exits, relying on the
// supervisor's restart policy.
func RestartSelf() {
	if _, err := exec.LookPath("systemctl"); err == nil &&
		exec.Command("systemctl", "is-active", "--quiet", "naivepanel").Run() == nil {
		_ = exec.Command("systemctl", "restart", "naivepanel").Run()
	}
	if _, err := os.Stat("/etc/init.d/naivepanel"); err == nil {
		_ = exec.Command("/etc/init.d/naivepanel", "restart").Run()
	}
	os.Exit(0)
}

func fetchBytes(url string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("下载 %s 返回 %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func sha256ForAsset(sums []byte, filename string) (string, error) {
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if strings.TrimPrefix(fields[1], "*") == filename && len(fields[0]) == 64 {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS 中找不到 %s 的校验值", filename)
}

func (rel *Release) stage(want, exe, name string) (string, error) {
	var binURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case want:
			binURL = a.URL
		case "SHA256SUMS":
			sumsURL = a.URL
		}
	}
	if binURL == "" {
		return "", fmt.Errorf("release %s 中没有 %s", rel.TagName, want)
	}
	if sumsURL == "" {
		return "", fmt.Errorf("release %s 缺少 SHA256SUMS 校验文件，中止更新", rel.TagName)
	}
	sums, err := fetchBytes(sumsURL)
	if err != nil {
		return "", fmt.Errorf("下载 SHA256SUMS 失败: %w", err)
	}
	digest, err := sha256ForAsset(sums, want)
	if err != nil {
		return "", err
	}
	tmp, _, err := release.Stage(httpClient, binURL, digest, exe, name, "")
	return tmp, err
}
