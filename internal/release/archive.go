// Package release stages verified executables without buffering archives in RAM.
package release

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Stage returns a private same-directory temporary executable and optional
// configuration. The caller must rename or remove the executable.
func Stage(client *http.Client, url, digest, dest, name, config string) (string, []byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return "", nil, fmt.Errorf("下载地址必须使用 HTTPS")
	}
	resp, err := client.Get(url)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", nil, fmt.Errorf("下载返回 %d", resp.StatusCode)
	}
	return stage(resp.Body, digest, dest, name, config)
}

func stage(body io.Reader, digest, dest, name, config string) (string, []byte, error) {
	dir := filepath.Dir(dest)
	archive, err := os.CreateTemp(dir, ".archive-*")
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	hash := sha256.New()
	const maxArchive = 256 << 20
	n, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(body, maxArchive+1))
	if err != nil {
		return "", nil, err
	}
	if n > maxArchive || hex.EncodeToString(hash.Sum(nil)) != digest {
		return "", nil, fmt.Errorf("安装包过大或 SHA256 校验失败")
	}
	if _, err = archive.Seek(0, 0); err != nil {
		return "", nil, err
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return "", nil, err
	}
	defer gz.Close()
	limit := &io.LimitedReader{R: gz, N: 512 << 20}
	tr := tar.NewReader(limit)
	bin, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return "", nil, err
	}
	keep := false
	defer func() {
		if !keep {
			bin.Close()
			os.Remove(bin.Name())
		}
	}()
	var example []byte
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(h.Name)
		switch {
		case base == name || (name == "bypasscore" && strings.HasPrefix(base, "bypasscore-linux-")) || (name == "bypasscore" && strings.HasPrefix(base, "bypasscore-openwrt-")):
			if found || h.Size <= 0 || h.Size > 256<<20 {
				return "", nil, fmt.Errorf("无效或重复的 %s", name)
			}
			if _, err = io.Copy(bin, tr); err != nil {
				return "", nil, err
			}
			found = true
		case config != "" && base == config:
			if h.Size > 1<<20 || example != nil {
				return "", nil, fmt.Errorf("示例配置过大或重复")
			}
			example, err = io.ReadAll(tr)
			if err != nil {
				return "", nil, err
			}
		}
	}
	if _, err = io.Copy(io.Discard, limit); err != nil {
		return "", nil, err
	}
	if !found || limit.N == 0 {
		return "", nil, fmt.Errorf("压缩包过大或缺少 %s", name)
	}
	if err = bin.Chmod(0755); err != nil {
		return "", nil, err
	}
	if err = bin.Close(); err != nil {
		return "", nil, err
	}
	keep = true
	return bin.Name(), example, nil
}
