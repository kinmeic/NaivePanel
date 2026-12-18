// Package maintenance runs local APT maintenance in transient systemd units.
// The panel and workers share one atomic state file and a submission lock.
package maintenance

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const root = "/var/lib/naivepanel-maintenance"

type Job struct {
	ID       string   `json:"id"`
	Action   string   `json:"action"`
	Status   string   `json:"status"`
	Phase    string   `json:"phase"`
	Boot     string   `json:"boot"`
	Created  int64    `json:"created"`
	Digest   string   `json:"digest,omitempty"`
	Packages []string `json:"packages,omitempty"`
	Services []string `json:"services,omitempty"`
	Chosen   []string `json:"chosen,omitempty"`
}

type State struct {
	Job        Job    `json:"job"`
	Ready      bool   `json:"ready"`
	Reboot     bool   `json:"reboot"`
	CanUpgrade bool   `json:"canUpgrade"`
	Log        string `json:"log"`
	Problem    string `json:"problem"`
}

func (j Job) active() bool {
	return j.Status == "queued" || j.Status == "running" || j.Status == "rebooting"
}

func (j Job) validPlan(boot string) bool {
	age := time.Since(time.Unix(j.Created, 0))
	return j.Boot == boot && j.Action == "preview" && j.Status == "done" && len(j.Packages) > 0 && age >= 0 && age < time.Hour
}

func (j Job) unit() string { return "naivepanel-maintenance-" + j.ID + ".service" }

func atomicSave(dir string, j Job) error {
	f, err := os.CreateTemp(dir, ".job-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(j)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "job.json"))
}

func load(dir string) (Job, error) {
	var j Job
	b, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	err = json.Unmarshal(b, &j)
	return j, err
}

func lock() (*os.File, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, errors.New("维护目录必须由 root 独占")
	}
	f, err := os.OpenFile(root+"/lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func environment() (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "", errors.New("系统运维需要以 root 运行的 Debian / Ubuntu 和 systemd")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return "", errors.New("未检测到 systemd")
	}
	for _, name := range []string{"apt-get", "dpkg", "systemctl", "systemd-run"} {
		if _, err := exec.LookPath(name); err != nil {
			return "", fmt.Errorf("缺少 %s", name)
		}
	}
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}

func ready() bool {
	_, err := exec.LookPath("needrestart")
	b, e := os.ReadFile("/usr/lib/needrestart/apt-pinvoke")
	return err == nil && e == nil && bytes.Contains(b, []byte("NEEDRESTART_SUSPEND"))
}

func current(dir, boot string) (Job, error) {
	j, err := load(dir)
	if err != nil || !j.active() {
		return j, err
	}
	if j.Boot != boot {
		if j.Status == "rebooting" {
			j.Status, j.Phase = "done", "系统已重新上线，请检查业务服务"
		} else {
			j.Status, j.Phase = "unknown", "任务中途发生系统重启，请核查 dpkg 和日志"
		}
	} else if j.Status == "rebooting" {
		if time.Since(time.Unix(j.Created, 0)) < 10*time.Minute {
			return j, nil
		}
		j.Status, j.Phase = "unknown", "未确认系统重启，请核查主机"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "systemctl", "show", "--property=ActiveState", "--value", j.unit()).Output()
		if err != nil && strings.TrimSpace(string(out)) != "inactive" {
			return j, fmt.Errorf("查询维护任务失败: %w", err)
		}
		switch strings.TrimSpace(string(out)) {
		case "inactive", "failed":
			// A worker can finish between loading the job and querying systemd.
			j, err = load(dir)
			if err != nil || !j.active() || j.Status == "rebooting" {
				return j, err
			}
			j.Status, j.Phase = "unknown", "任务已退出，请检查日志及 dpkg --audit"
		default:
			return j, nil
		}
	}
	return j, atomicSave(dir, j)
}

func Status() (State, error) {
	var s State
	boot, err := environment()
	if err != nil {
		s.Problem = err.Error()
		return s, nil
	}
	s.Ready = ready()
	_, err = os.Stat("/run/reboot-required")
	s.Reboot = err == nil
	if _, err = os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	f, err := lock()
	if err != nil {
		return s, err
	}
	defer f.Close()
	s.Job, err = current(root, boot)
	if err != nil {
		return s, err
	}
	s.CanUpgrade = s.Job.validPlan(boot)
	if s.Job.Boot != boot {
		s.Job.Services = nil
	}
	if log, e := os.Open(root + "/task.log"); e == nil {
		defer log.Close()
		if info, e := log.Stat(); e == nil && info.Size() > 65536 {
			log.Seek(-65536, io.SeekEnd)
		}
		data, _ := io.ReadAll(io.LimitReader(log, 65536))
		s.Log = string(data)
	}
	return s, nil
}

func next(prev Job, boot, action, source string, chosen []string) (Job, error) {
	var j Job
	if prev.active() {
		return j, errors.New("已有维护任务正在执行")
	}
	switch action {
	case "install", "preview", "scan", "reboot":
	case "upgrade":
		if prev.ID != source || !prev.validPlan(boot) {
			return j, errors.New("请重新检测更新并核对计划")
		}
		j.Digest = prev.Digest
	case "services":
		if prev.ID != source || prev.Boot != boot || len(chosen) == 0 || len(chosen) > 128 {
			return j, errors.New("请重新扫描并选择服务")
		}
		for _, name := range chosen {
			if !slices.Contains(prev.Services, name) {
				return j, errors.New("服务不在候选列表中")
			}
		}
		slices.Sort(chosen)
		j.Chosen = slices.Compact(chosen)
	default:
		return j, errors.New("未知运维操作")
	}
	var id [16]byte
	rand.Read(id[:])
	j.ID = hex.EncodeToString(id[:])
	j.Action, j.Boot, j.Created = action, boot, time.Now().Unix()
	j.Status, j.Phase = "queued", "等待 systemd 接管"
	return j, nil
}

func Start(action, source string, chosen []string) error {
	boot, err := environment()
	if err != nil {
		return err
	}
	f, err := lock()
	if err != nil {
		return err
	}
	defer f.Close()
	prev, err := current(root, boot)
	if err != nil {
		return err
	}
	j, err := next(prev, boot, action, source, chosen)
	if err != nil {
		return err
	}
	if action != "install" && action != "reboot" && !ready() {
		return errors.New("请先初始化运维环境")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err = os.Remove(root + "/task.log"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = atomicSave(root, j); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemd-run", "--collect", "--unit="+j.unit(),
		"--property=Type=exec", exe, "maintenance-worker", j.ID).CombinedOutput()
	if err != nil {
		// The worker cannot claim this job until we release the lock.
		j.Status = "failed"
		j.Phase = fmt.Sprintf("启动维护任务失败: %v %s", err, out)
		return errors.Join(errors.New(j.Phase), atomicSave(root, j))
	}
	return nil
}
