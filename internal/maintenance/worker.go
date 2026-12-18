package maintenance

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

type worker struct {
	job  Job
	dir  string
	disk func() error
	run  func(string, ...string) (string, error)
}

func (w *worker) phase(title string) error {
	w.job.Phase = title
	return atomicSave(w.dir, w.job)
}

func command(log io.Writer) func(string, ...string) (string, error) {
	return func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1"}
		var stdout bytes.Buffer
		fmt.Fprintln(log, "\n$", name, strings.Join(args, " "))
		cmd.Stdout = log
		if name == "dpkg" || name == "needrestart" || (name == "apt-get" && args[0] == "-s") {
			cmd.Stdout = io.MultiWriter(log, &stdout)
		}
		cmd.Stderr = log
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s 执行失败: %w", name, err)
		}
		return stdout.String(), nil
	}
}

var serviceLine = regexp.MustCompile(`(?m)^NEEDRESTART-SVC:[ \t]*([A-Za-z0-9_.@:-]+\.service)$`)

func (w *worker) scan() error {
	out, err := w.run("needrestart", "-b", "-r", "l")
	if err != nil {
		return err
	}
	if !strings.Contains(out, "NEEDRESTART-") {
		return errors.New("无法解析 needrestart 扫描结果")
	}
	var names []string
	for _, m := range serviceLine.FindAllStringSubmatch(out, -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	w.job.Services = slices.Compact(names)
	return nil
}

func (w *worker) audit() error {
	out, err := w.run("dpkg", "--audit")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return errors.New("dpkg 状态异常，请检查日志")
	}
	return nil
}

func plan(out string) (string, []string, error) {
	h := sha256.New()
	var packages []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Remv ") || strings.HasPrefix(line, "Purg ") {
			return "", nil, errors.New("升级计划包含删除操作")
		}
		if strings.HasPrefix(line, "Inst ") {
			packages = append(packages, line[5:])
		} else if !strings.HasPrefix(line, "Conf ") {
			continue
		}
		fmt.Fprintln(h, line)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), packages, nil
}

func (w *worker) refresh() error {
	if err := w.phase("正在刷新软件源"); err != nil {
		return err
	}
	_, err := w.run("apt-get", "-o", "APT::Update::Error-Mode=any", "-o", "Acquire::Retries=3", "update")
	return err
}

func checkDisk() error {
	for _, path := range []string{"/", "/var", "/boot"} {
		var stat unix.Statfs_t
		if err := unix.Statfs(path, &stat); err != nil {
			return err
		}
		minMB := 512
		if path == "/boot" {
			minMB = 100
		}
		if uint64(stat.Bavail)*uint64(stat.Bsize) < uint64(minMB)<<20 {
			return fmt.Errorf("%s 可用空间不足 %d MiB", path, minMB)
		}
	}
	return nil
}

func (w *worker) packages() error {
	if err := w.audit(); err != nil {
		return err
	}
	if err := w.disk(); err != nil {
		return err
	}
	if w.job.Action == "preview" {
		if err := w.refresh(); err != nil {
			return err
		}
	}
	if err := w.phase("正在核对升级计划"); err != nil {
		return err
	}
	args := []string{"-o", "DPkg::Lock::Timeout=120", "-o", "Acquire::Retries=3", "-o", "Dpkg::Options::=--force-confold", "--no-remove", "--with-new-pkgs", "-y", "upgrade"}
	out, err := w.run("apt-get", append([]string{"-s"}, args...)...)
	if err != nil {
		return err
	}
	digest, packages, err := plan(out)
	if err != nil {
		return err
	}
	if w.job.Action == "preview" {
		w.job.Digest, w.job.Packages = digest, packages
		return nil
	}
	if digest != w.job.Digest {
		return errors.New("升级计划已变化，请重新检测更新")
	}
	if err = w.phase("正在下载并升级软件包"); err != nil {
		return err
	}
	if _, err = w.run("apt-get", args...); err != nil {
		return err
	}
	return w.audit()
}

func (w *worker) restart() error {
	if err := w.scan(); err != nil {
		return err
	}
	for _, name := range w.job.Chosen {
		if !slices.Contains(w.job.Services, name) {
			return errors.New("候选服务已变化，请重新扫描")
		}
	}
	for _, name := range w.job.Chosen {
		if err := w.phase("正在重启 " + name); err != nil {
			return err
		}
		if _, err := w.run("systemctl", "restart", "--", name); err != nil {
			return err
		}
		if _, err := w.run("systemctl", "is-active", "--", name); err != nil {
			return err
		}
	}
	return nil
}

func (w *worker) reboot() error {
	for _, path := range []string{"/var/lib/dpkg/lock-frontend", "/var/lib/dpkg/lock"} {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		if err = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != nil {
			return errors.New("无法获取 dpkg 锁，请稍后重试")
		}
	}
	if err := w.audit(); err != nil {
		return err
	}
	w.job.Status = "rebooting"
	if err := w.phase("等待系统重新上线"); err != nil {
		return err
	}
	_, err := w.run("systemctl", "--no-block", "reboot")
	return err
}

func (w *worker) execute() error {
	var err error
	switch w.job.Action {
	case "install":
		if _, e := exec.LookPath("needrestart"); e != nil {
			if err = w.refresh(); err != nil {
				return err
			}
			if err = w.phase("正在安装 needrestart"); err != nil {
				return err
			}
			if _, err = w.run("apt-get", "-o", "DPkg::Lock::Timeout=120", "--no-remove", "-y", "install", "needrestart"); err != nil {
				return err
			}
		}
		if !ready() {
			return errors.New("需要支持 NEEDRESTART_SUSPEND 的 needrestart")
		}
		return w.audit()
	case "preview":
		return w.packages()
	case "upgrade":
		err = w.packages()
	case "services":
		err = w.restart()
	case "scan":
	case "reboot":
		return w.reboot()
	default:
		return errors.New("未知任务")
	}
	w.job.Services = nil
	if e := w.phase("正在扫描待重启服务"); e != nil {
		return e
	}
	return errors.Join(err, w.scan())
}

// RunWorker claims only the queued job accepted by the panel on this boot.
func RunWorker(id string) error {
	boot, err := environment()
	if err != nil {
		return err
	}
	f, err := lock()
	if err != nil {
		return err
	}
	j, err := load(root)
	if err != nil || j.ID != id || j.Boot != boot || j.Status != "queued" {
		f.Close()
		return errors.New("维护任务无效或已过期")
	}
	log, err := os.OpenFile(root+"/task.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		f.Close()
		return err
	}
	defer log.Close()
	w := worker{job: j, dir: root, disk: checkDisk, run: command(log)}
	w.job.Status = "running"
	err = w.phase("正在检查维护环境")
	f.Close()
	if err != nil {
		return err
	}
	err = w.execute()
	if err != nil {
		w.job.Status, w.job.Phase = "failed", err.Error()
		fmt.Fprintln(log, err)
	} else if w.job.Status != "rebooting" {
		w.job.Status, w.job.Phase = "done", "已完成"
	}
	return errors.Join(err, atomicSave(root, w.job))
}
