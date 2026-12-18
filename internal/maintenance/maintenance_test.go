package maintenance

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSubmissionGuards(t *testing.T) {
	prev := Job{ID: "p", Boot: "a", Action: "preview", Status: "done", Created: time.Now().Unix(), Digest: "d", Packages: []string{"apt"}}
	j, err := next(prev, "a", "upgrade", "p", nil)
	if err != nil || j.Digest != "d" || j.Status != "queued" {
		t.Fatalf("%+v %v", j, err)
	}
	for _, action := range []string{"install", "reboot", "preview", "upgrade", "services", "scan"} {
		if _, err := next(j, "a", action, j.ID, nil); err == nil {
			t.Fatalf("concurrent %s accepted", action)
		}
	}
	for _, change := range []func(*Job){
		func(j *Job) { j.Created -= 3601 }, func(j *Job) { j.Boot = "old" }, func(j *Job) { j.ID = "old" },
		func(j *Job) { j.Action = "scan" }, func(j *Job) { j.Status = "failed" }, func(j *Job) { j.Packages = nil },
	} {
		stale := prev
		change(&stale)
		if _, err := next(stale, "a", "upgrade", "p", nil); err == nil {
			t.Fatalf("accepted %+v", stale)
		}
	}
}

func TestPreviewAndUpgrade(t *testing.T) {
	var installs int
	output := "Inst example [1] (2 repo)\nConf example (2 repo)\n"
	w := worker{dir: t.TempDir(), disk: func() error { return nil }, job: Job{Action: "preview"}, run: func(cmd string, args ...string) (string, error) {
		switch cmd {
		case "dpkg":
			return "", nil
		case "apt-get":
			if args[0] == "-s" {
				return output, nil
			}
			if args[len(args)-1] == "upgrade" {
				if !slices.Contains(args, "--no-remove") || !slices.Contains(args, "Dpkg::Options::=--force-confold") {
					t.Fatal(args)
				}
				installs++
			}
		case "needrestart":
			return "NEEDRESTART-VER: 3.6\nNEEDRESTART-SVC: ssh.service", nil
		default:
			t.Fatal(cmd)
		}
		return "", nil
	}}
	if err := w.execute(); err != nil || installs != 0 || len(w.job.Packages) != 1 {
		t.Fatalf("%+v %v", w.job, err)
	}
	w.job.Action = "upgrade"
	original := output
	output = strings.ReplaceAll(output, "2 repo", "3 repo")
	if err := w.execute(); err == nil || installs != 0 {
		t.Fatal("changed plan executed")
	}
	output = original
	if err := w.execute(); err != nil || installs != 1 || !slices.Equal(w.job.Services, []string{"ssh.service"}) {
		t.Fatalf("%+v %v", w.job, err)
	}
	if _, _, err := plan("Remv example [1]"); err == nil {
		t.Fatal("removal allowed")
	}
}

func TestServiceSelection(t *testing.T) {
	names := "NEEDRESTART-VER: 3.6\nNEEDRESTART-SVC: ssh.service\nNEEDRESTART-SVC: bad;cmd.service"
	var commands []string
	w := worker{dir: t.TempDir(), job: Job{ID: "p", Boot: "a", Action: "scan", Status: "done"}, run: func(cmd string, args ...string) (string, error) {
		if cmd == "needrestart" {
			return names, nil
		}
		commands = append(commands, cmd+" "+strings.Join(args, " "))
		return "", nil
	}}
	if err := w.execute(); err != nil || !slices.Equal(w.job.Services, []string{"ssh.service"}) {
		t.Fatal(w.job, err)
	}
	if _, err := next(w.job, "a", "services", "p", []string{"other.service"}); err == nil {
		t.Fatal("unexpected service accepted")
	}
	j, err := next(w.job, "a", "services", "p", []string{"ssh.service", "ssh.service"})
	if err != nil {
		t.Fatal(err)
	}
	w.job = j
	names = "NEEDRESTART-VER: 3.6"
	if err = w.execute(); err == nil || len(commands) > 0 {
		t.Fatal("stale selection restarted")
	}
	names += "\nNEEDRESTART-SVC: ssh.service"
	if err = w.execute(); err != nil || !slices.Equal(commands, []string{"systemctl restart -- ssh.service", "systemctl is-active -- ssh.service"}) {
		t.Fatal(commands, err)
	}
	persisted, err := load(w.dir)
	if err != nil || persisted.ID != j.ID {
		t.Fatal(persisted, err)
	}
}

func TestReconcileBoot(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		status, boot, want string
		age                time.Duration
	}{
		{"rebooting", "same", "rebooting", time.Minute},
		{"rebooting", "same", "unknown", 11 * time.Minute},
		{"rebooting", "new", "done", time.Minute},
		{"running", "new", "unknown", time.Minute},
		{"queued", "new", "unknown", time.Minute},
	} {
		j := Job{Status: tc.status, Boot: "same", Created: time.Now().Add(-tc.age).Unix()}
		if err := atomicSave(dir, j); err != nil {
			t.Fatal(err)
		}
		got, err := current(dir, tc.boot)
		if err != nil || got.Status != tc.want {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
	}
}
