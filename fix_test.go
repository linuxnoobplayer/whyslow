//go:build linux

package main

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

const user = uint32(1000)

func appWith(name, kind string, system bool, pids ...pidRef) App {
	return App{Name: name, Kind: kind, System: system, Pids: pids}
}

func TestCanCloseAllowsAnOrdinaryProgram(t *testing.T) {
	a := appWith("Google Chrome", "browser", false,
		pidRef{Pid: 500, Uid: user, Base: "chrome"}, pidRef{Pid: 501, Uid: user, Base: "chrome"})
	if ok, why := canClose(a, user, map[int]bool{}); !ok {
		t.Errorf("an ordinary program of yours should be allowed: %s", why)
	}
}

func TestCanCloseRefusals(t *testing.T) {
	mine := func(base string) pidRef { return pidRef{Pid: 500, Uid: user, Base: base} }
	cases := []struct {
		name      string
		app       App
		me        uint32
		ancestors map[int]bool
		wantWhy   string
	}{
		{"system program", appWith("Display server", "desktop", true, mine("xorg")), user, nil, "your desktop"},
		{"desktop shell", appWith("GNOME desktop", "desktop", true, mine("gnome-shell")), user, nil, "your desktop"},
		{"kernel thread", appWith("kswapd", "kernel", true, mine("")), user, nil, "part of Linux"},
		{"updater", appWith("System updater", "updater", false, mine("dnf")), user, nil, "update"},
		{"indexer", appWith("File indexer", "indexer", false, mine("tracker")), user, nil, "indexing"},
		{"marked as system", appWith("Something", "", true, mine("x")), user, nil, "part of your system"},
		{"another user's", appWith("Postgres", "", false, pidRef{Pid: 700, Uid: 998, Base: "postgres"}), user, nil, "another user"},
		{"root's", appWith("Thing", "", false, pidRef{Pid: 700, Uid: 0, Base: "thing"}), user, nil, "another user"},
		{"one process is root's", appWith("Mixed", "", false, mine("a"), pidRef{Pid: 701, Uid: 0, Base: "a"}), user, nil, "another user"},
		{"whyslow runs inside it", appWith("VS Code", "", false, pidRef{Pid: 800, Uid: user, Base: "code"}), user, map[int]bool{800: true}, "from inside VS Code"},
		{"terminal", appWith("Terminal", "", false, mine("gnome-terminal-server")), user, nil, "terminal, shell"},
		{"shell", appWith("Shell script", "", false, mine("bash")), user, nil, "terminal, shell"},
		{"ssh", appWith("ssh", "", false, mine("sshd")), user, nil, "terminal, shell"},
		{"terminal hidden among others", appWith("Mixed", "", false, mine("a"), mine("tmux")), user, nil, "terminal, shell"},
		{"running as root", appWith("Anything", "", false, mine("a")), 0, nil, "won't run as root"},
		{"no processes known", appWith("Ghost", "", false), user, nil, "couldn't work out"},
	}
	for _, c := range cases {
		ok, why := canClose(c.app, c.me, c.ancestors)
		if ok {
			t.Errorf("%s: should have been refused", c.name)
			continue
		}
		if !strings.Contains(why, c.wantWhy) {
			t.Errorf("%s: reason %q should mention %q", c.name, why, c.wantWhy)
		}
	}
}

func TestAncestorsIncludeSelfAndParent(t *testing.T) {
	a := ancestorsOf(os.Getpid())
	if !a[os.Getpid()] || !a[os.Getppid()] {
		t.Errorf("should include this process and its parent: %v", a)
	}
}

// asUser makes the tests behave as an ordinary user (uid 1000) even when
// they are run as root, since --fix refuses to run as root.
func asUser(t *testing.T) {
	t.Helper()
	old := me
	me = user
	t.Cleanup(func() { me = old })
}

// start runs `sleep` as a stand-in for a program, and returns a handle for it.
func start(t *testing.T) (pidRef, *exec.Cmd) {
	t.Helper()
	asUser(t)
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() // reap it when it exits, so it doesn't linger as a zombie
	t.Cleanup(func() { cmd.Process.Kill() })
	st, _, _, ok := procState(cmd.Process.Pid)
	if !ok {
		t.Fatal("can't read the test process")
	}
	return pidRef{Pid: cmd.Process.Pid, Start: st, Uid: me, Base: "sleep"}, cmd
}

func TestAskingNicelyStopsTheProgram(t *testing.T) {
	p, _ := start(t)
	if !alive(p) {
		t.Fatal("should be running before we ask")
	}
	if n := signalAll([]pidRef{p}, syscall.SIGTERM); n != 1 {
		t.Fatalf("expected to signal 1 process, signaled %d", n)
	}
	if left := waitGone([]pidRef{p}, 3*time.Second); len(left) != 0 {
		t.Errorf("process should have quit: %v", left)
	}
}

func TestReusedProcessIdIsLeftAlone(t *testing.T) {
	p, cmd := start(t)
	stale := p
	stale.Start = p.Start + 12345 // pretend the id now belongs to a newer program
	if alive(stale) {
		t.Error("a process with a different start time must not count as the same one")
	}
	if n := signalAll([]pidRef{stale}, syscall.SIGTERM); n != 0 {
		t.Errorf("must not signal a process whose start time doesn't match (signaled %d)", n)
	}
	time.Sleep(300 * time.Millisecond)
	if !alive(p) {
		t.Error("the real process should still be running")
	}
	_ = cmd
}

// ---------- the whole flow, with fake input ----------

func problemSnapshot(a App) (*Snapshot, []Finding) {
	s := healthy()
	s.SampleSeconds = 2
	s.CPUBusyPct = 100
	a.CPUPct = 380
	s.Apps = []App{a}
	return s, analyze(s)
}

func runFixWith(t *testing.T, s *Snapshot, fs []Finding, input string, interactive bool) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code := runFix(s, fs, renderOpts{width: 80}, bufio.NewReader(strings.NewReader(input)), &out, interactive)
	return out.String(), code
}

func TestFixDefaultAnswerClosesNothing(t *testing.T) {
	p, _ := start(t)
	p.Uid = me
	s, fs := problemSnapshot(App{Name: "ffmpeg", Pids: []pidRef{p}, Procs: 1})
	for _, input := range []string{"\n", "n\n", "no\n", "maybe\n", ""} {
		out, _ := runFixWith(t, s, fs, input, true)
		if !strings.Contains(out, "nothing was closed") {
			t.Errorf("input %q: should leave it alone:\n%s", input, out)
		}
		if !alive(p) {
			t.Fatalf("input %q: the program was closed without a clear yes", input)
		}
	}
}

func TestFixNeverRunsWithoutATerminal(t *testing.T) {
	p, _ := start(t)
	p.Uid = me
	s, fs := problemSnapshot(App{Name: "ffmpeg", Pids: []pidRef{p}, Procs: 1})
	out, code := runFixWith(t, s, fs, "y\n", false) // even a "y" in the input must not count
	if code == 0 || !alive(p) || !strings.Contains(out, "only works in a terminal") {
		t.Errorf("must not act without a terminal (code %d):\n%s", code, out)
	}
}

func TestFixRefusesTerminalsEvenWhenAskedToClose(t *testing.T) {
	p, _ := start(t)
	p.Uid, p.Base = me, "gnome-terminal-server"
	s, fs := problemSnapshot(App{Name: "Terminal", Pids: []pidRef{p}, Procs: 1})
	out, _ := runFixWith(t, s, fs, "y\ny\n", true)
	if !alive(p) || !strings.Contains(out, "terminal, shell") {
		t.Errorf("a terminal must be refused:\n%s", out)
	}
}

func TestFixClosesAfterYes(t *testing.T) {
	p, _ := start(t)
	p.Uid = me
	s, fs := problemSnapshot(App{Name: "ffmpeg", Pids: []pidRef{p}, Procs: 1, MemBytes: 200 << 20})
	out, code := runFixWith(t, s, fs, "y\n", true)
	if code != 0 || alive(p) || !strings.Contains(out, "ffmpeg has quit") {
		t.Errorf("should have closed it (code %d):\n%s", code, out)
	}
	if !strings.Contains(out, "haven't saved") {
		t.Errorf("must warn about unsaved work before asking:\n%s", out)
	}
}

func TestFixWithNothingWrong(t *testing.T) {
	s := healthy()
	out, code := runFixWith(t, s, analyze(s), "y\n", true)
	if code != 0 || !strings.Contains(out, "Nothing to fix") {
		t.Errorf("code %d:\n%s", code, out)
	}
}

func TestFixWhenNoSingleProgramIsToBlame(t *testing.T) {
	s := healthy()
	s.Disks = []Disk{{Mount: "/", TotalBytes: gb(256), FreeBytes: gb(3)}}
	out, _ := runFixWith(t, s, analyze(s), "y\n", true)
	if !strings.Contains(out, "isn't caused by one program") {
		t.Errorf("a full disk has no program to close:\n%s", out)
	}
}

func TestFixRefusesToRunAsRoot(t *testing.T) {
	p, _ := start(t)
	me = 0 // start() restores the real value afterwards
	p.Uid = 0
	s, fs := problemSnapshot(App{Name: "ffmpeg", Pids: []pidRef{p}, Procs: 1})
	out, _ := runFixWith(t, s, fs, "y\ny\n", true)
	if !alive(p) || !strings.Contains(out, "won't run as root") {
		t.Errorf("running as root must be refused:\n%s", out)
	}
}
