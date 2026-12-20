//go:build linux

package main

// fix.go is `whyslow --fix`: it offers to close the one program that is
// causing the slowness.
//
// Closing programs is the riskiest thing this tool does, so the rules are
// strict and all live here:
//
//  1. It only ever offers ONE program: the one named as the cause.
//  2. It refuses anything that is part of the system, belongs to another
//     user (including root), or is a terminal, shell, desktop or similar.
//  3. It refuses the program whyslow itself is running inside of.
//  4. It always shows what will happen and asks. The default answer is no.
//  5. It asks the program to quit politely (SIGTERM) and waits. Forcing it
//     to stop (SIGKILL) is a separate question, asked only if needed.
//  6. Before sending any signal it re-checks that the process id still
//     belongs to the same program, because ids are reused.

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// neverClose lists program file names that --fix will not touch, whatever
// else is true. Closing these would close your shell or your session.
var neverClose = map[string]bool{
	// terminals and terminal multiplexers
	"gnome-terminal": true, "gnome-terminal-server": true, "kgx": true, "ptyxis": true,
	"konsole": true, "xfce4-terminal": true, "xterm": true, "kitty": true,
	"alacritty": true, "foot": true, "wezterm-gui": true, "tilix": true,
	"terminator": true, "tmux": true, "screen": true,
	// shells and remote access
	"bash": true, "zsh": true, "fish": true, "sh": true, "dash": true,
	"ssh": true, "sshd": true, "ssh-agent": true, "gpg-agent": true, "sudo": true, "su": true,
	// the session and the desktop
	"systemd": true, "dbus-daemon": true, "dbus-broker": true, "gdm": true, "sddm": true,
	"lightdm": true, "gnome-shell": true, "plasmashell": true, "kwin_wayland": true,
	"kwin_x11": true, "xorg": true, "xwayland": true, "pipewire": true, "wireplumber": true,
	"pulseaudio": true, "networkmanager": true, "polkitd": true, "login": true,
}

// canClose decides whether --fix may even offer to close this program.
// It returns a plain-words reason when it refuses.
func canClose(a App, me uint32, ancestors map[int]bool) (bool, string) {
	if len(a.Pids) == 0 {
		return false, "I couldn't work out which processes belong to it."
	}
	if me == 0 {
		return false, "--fix won't run as root. Run it as your normal user, so it can only touch your own programs."
	}
	switch a.Kind {
	case "desktop":
		return false, a.Name + " is your desktop. Closing it would close everything on screen."
	case "kernel":
		return false, a.Name + " is part of Linux itself and can't be closed."
	case "updater":
		return false, a.Name + " is installing or checking for updates. Closing it halfway can break your system. Let it finish."
	case "indexer":
		return false, a.Name + " is indexing your files and will finish by itself. Closing it only makes it start over later."
	}
	if a.System {
		return false, a.Name + " is part of your system, so I won't close it."
	}
	for _, p := range a.Pids {
		switch {
		case p.Uid != me:
			return false, a.Name + " belongs to another user (such as root), so I won't touch it."
		case ancestors[p.Pid]:
			return false, "You are running whyslow from inside " + a.Name + ", so closing it would close this too. Run whyslow from a separate terminal."
		case neverClose[p.Base]:
			return false, a.Name + " includes `" + p.Base + "`, which is a terminal, shell or part of your session, so I won't close it."
		}
	}
	return true, ""
}

// ---------- looking at processes ----------

// procState returns a process's start time and state letter. ok is false
// if the process is gone.
func procState(pid int) (start uint64, state string, ppid int, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", 0, false
	}
	_, rest, good := parseStatLine(string(b))
	if !good || len(rest) < 20 {
		return 0, "", 0, false
	}
	start, _ = strconv.ParseUint(rest[19], 10, 64)
	ppid, _ = strconv.Atoi(rest[1])
	return start, rest[0], ppid, true
}

// alive is true only if this exact process (same id AND same start time) is
// still running. A zombie counts as gone: it uses nothing.
func alive(p pidRef) bool {
	start, state, _, ok := procState(p.Pid)
	return ok && start == p.Start && state != "Z" && state != "X"
}

// ancestorsOf returns this process and every process above it (its shell,
// its terminal, and so on up to the first process).
func ancestorsOf(pid int) map[int]bool {
	out := map[int]bool{}
	for pid > 1 && !out[pid] {
		out[pid] = true
		_, _, ppid, ok := procState(pid)
		if !ok {
			break
		}
		pid = ppid
	}
	return out
}

// signalAll sends sig to each process that is still the same program, and
// returns how many it signaled.
func signalAll(pids []pidRef, sig syscall.Signal) int {
	n := 0
	for _, p := range pids {
		if !alive(p) {
			continue // gone, or the id now belongs to something else
		}
		if syscall.Kill(p.Pid, sig) == nil {
			n++
		}
	}
	return n
}

// waitGone waits up to grace for all the processes to exit and returns the
// ones that are still running.
func waitGone(pids []pidRef, grace time.Duration) []pidRef {
	deadline := time.Now().Add(grace)
	for {
		var left []pidRef
		for _, p := range pids {
			if alive(p) {
				left = append(left, p)
			}
		}
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// ---------- the --fix screen ----------

func yes(in *bufio.Reader, out io.Writer, question string) bool {
	fmt.Fprintf(out, "%s [y/N] ", question)
	line, _ := in.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// runFix is the whole --fix flow. It returns the program's exit code.
func runFix(s *Snapshot, fs []Finding, o renderOpts, in *bufio.Reader, out io.Writer, interactive bool) int {
	r := newRenderer(o)
	r.line(r.sty("1", "whyslow") + r.sty("2", " "+r.g.sep+" fix"))
	r.blank()

	var problem *Finding
	for i := range fs {
		if fs[i].Severity >= SevWarn {
			problem = &fs[i]
			break
		}
	}
	if problem == nil {
		r.para(2, r.g.tick+" ", "1;32", "Nothing to fix. Everything looks normal.", "1;32")
		fmt.Fprint(out, r.b.String())
		return 0
	}
	r.problemBlock(*problem, 2)
	r.blank()

	// Problems like a full disk or heat aren't one program, so there is
	// nothing safe to close.
	var app *App
	for i := range s.Apps {
		if problem.Culprit != "" && s.Apps[i].Name == problem.Culprit {
			app = &s.Apps[i]
		}
	}
	if app == nil {
		r.para(2, "", "", "This isn't caused by one program, so there is nothing for me to close. The advice above is the best fix.", "")
		fmt.Fprint(out, r.b.String())
		return 0
	}

	if ok, why := canClose(*app, me, ancestorsOf(os.Getpid())); !ok {
		r.para(2, r.g.note+" ", "1;33", why, "")
		r.para(2, "", "", "Nothing was closed.", "2")
		fmt.Fprint(out, r.b.String())
		return 0
	}

	r.para(2, "", "", fmt.Sprintf("I can ask %s to quit. That is %d %s.", app.Name, len(app.Pids), plural(len(app.Pids), "process", "processes")), "")
	if app.MemBytes > 0 {
		r.para(2, "", "", "It should free about "+fmtBytes(app.MemBytes)+" of memory.", "")
	}
	r.para(2, "", "", "Anything you haven't saved in it may be lost.", "1;33")
	r.blank()
	fmt.Fprint(out, r.b.String())

	if !interactive {
		fmt.Fprintln(out, "I need to ask you first, so --fix only works in a terminal. Nothing was closed.")
		return 1
	}
	if !yes(in, out, "Ask "+app.Name+" to quit?") {
		fmt.Fprintln(out, "OK, nothing was closed.")
		return 0
	}

	signalAll(app.Pids, syscall.SIGTERM)
	fmt.Fprint(out, "Waiting for it to quit...")
	left := waitGone(app.Pids, 5*time.Second)
	fmt.Fprint(out, "\r\033[K")
	if len(left) == 0 {
		fmt.Fprintf(out, "Done. %s has quit. Run `whyslow` again to see the difference.\n", app.Name)
		return 0
	}

	fmt.Fprintf(out, "%d of %d %s didn't quit. The program may be busy, or asking you to save first.\n",
		len(left), len(app.Pids), plural(len(app.Pids), "process", "processes"))
	if !yes(in, out, "Force them to stop? This can lose unsaved work and can't be undone.") {
		fmt.Fprintln(out, "OK, I left them running.")
		return 0
	}
	signalAll(left, syscall.SIGKILL)
	if rest := waitGone(left, 3*time.Second); len(rest) > 0 {
		fmt.Fprintf(out, "%d %s still running. You may need to close it yourself.\n", len(rest), plural(len(rest), "process is", "processes are"))
		return 1
	}
	fmt.Fprintf(out, "Done. %s was stopped.\n", app.Name)
	return 0
}
