//go:build linux

package main

// names.go turns a raw process into a friendly program name.
// "/opt/google/chrome/chrome --type=renderer ..." becomes "Google Chrome",
// and `node server.js` becomes "Node.js: server.js".

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	hintIndexer = "That's your computer indexing your files so search works. It usually finishes on its own, though it can take a while after a lot of files change."
	hintUpdates = "Your system is checking for or installing updates. Let it finish and things should speed back up."
	hintShell   = "That's the desktop itself (panel, windows and animations). If it keeps growing over days, logging out and back in resets it."
	hintKswapd  = "That's Linux scrambling to free up memory because it is nearly out."
)

type appInfo struct {
	name   string
	kind   string // "browser", "indexer", "updater", "desktop", "kernel" or ""
	hint   string // program-specific advice, used instead of the generic advice
	system bool   // part of the system: never tell the person to close it
}

type procInfo struct {
	name   string
	kind   string
	hint   string
	system bool
	kernel bool
	tab    bool   // looks like one browser tab
	base   string // lower-case program file name, used by --fix's safety checks
}

var known = map[string]appInfo{}

// me is the person who is really using the computer. Programs owned by
// other low-numbered users (root, daemons) are "system" programs that we
// should not tell them to close. Under sudo the real user is in SUDO_UID.
var me = currentUID()

func currentUID() uint32 {
	if v := os.Getenv("SUDO_UID"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			return uint32(n)
		}
	}
	return uint32(os.Getuid())
}

func reg(info appInfo, keys ...string) {
	for _, k := range keys {
		known[k] = info
	}
}

func init() {
	// Browsers
	reg(appInfo{name: "Google Chrome", kind: "browser"}, "chrome", "google-chrome", "google-chrome-stable")
	reg(appInfo{name: "Chromium", kind: "browser"}, "chromium", "chromium-browser")
	reg(appInfo{name: "Brave", kind: "browser"}, "brave", "brave-browser")
	reg(appInfo{name: "Microsoft Edge", kind: "browser"}, "msedge", "microsoft-edge")
	reg(appInfo{name: "Firefox", kind: "browser"}, "firefox", "firefox-bin", "firefox-esr")
	reg(appInfo{name: "Opera", kind: "browser"}, "opera")
	reg(appInfo{name: "Vivaldi", kind: "browser"}, "vivaldi", "vivaldi-bin")
	reg(appInfo{name: "LibreWolf", kind: "browser"}, "librewolf")

	// Everyday apps
	reg(appInfo{name: "VS Code"}, "code", "code-oss", "codium")
	reg(appInfo{name: "Slack"}, "slack")
	reg(appInfo{name: "Discord"}, "discord")
	reg(appInfo{name: "Spotify"}, "spotify")
	reg(appInfo{name: "Zoom"}, "zoom")
	reg(appInfo{name: "Telegram"}, "telegram-desktop")
	reg(appInfo{name: "Obsidian"}, "obsidian")
	reg(appInfo{name: "Steam"}, "steam")
	reg(appInfo{name: "Thunderbird"}, "thunderbird", "thunderbird-bin")
	reg(appInfo{name: "LibreOffice"}, "soffice.bin")
	reg(appInfo{name: "OBS Studio"}, "obs")

	// Developer tools
	reg(appInfo{name: "Android Studio"}, "android-studio")
	reg(appInfo{name: "Gradle daemon", kind: "devtool", hint: "Gradle keeps a background process running to make builds faster. Run `./gradlew --stop` in your project to stop it; it starts again by itself on the next build."}, "gradle-daemon")
	reg(appInfo{name: "Kotlin compiler daemon", kind: "devtool", hint: "The Kotlin compiler keeps a background process running to speed up builds. It is safe to stop it, and it starts again on the next build."}, "kotlin-daemon")
	reg(appInfo{name: "Ollama (local AI models)", kind: "models", hint: "Ollama keeps AI models loaded in memory after you use them. Run `ollama ps` to see what is loaded and `ollama stop <model>` to unload one."}, "ollama")
	reg(appInfo{name: "MongoDB"}, "mongod")

	// The desktop itself
	reg(appInfo{name: "GNOME desktop (gnome-shell)", kind: "desktop", system: true, hint: hintShell}, "gnome-shell")
	reg(appInfo{name: "KDE desktop (plasmashell)", kind: "desktop", system: true}, "plasmashell")
	reg(appInfo{name: "KDE window manager", kind: "desktop", system: true}, "kwin_x11", "kwin_wayland")
	reg(appInfo{name: "Display server", kind: "desktop", system: true}, "xorg", "xwayland")

	// Background jobs that are slow for a while and then stop
	reg(appInfo{name: "File indexer", kind: "indexer", hint: hintIndexer},
		"tracker-miner-fs-3", "tracker-extract-3", "localsearch-3", "localsearch-extract-3",
		"baloo_file", "baloo_file_extractor")
	reg(appInfo{name: "System updater", kind: "updater", system: true, hint: hintUpdates},
		"packagekitd", "dnf", "dnf5", "dnf-3", "apt", "apt-get", "dpkg", "unattended-upgrade", "rpm-ostree")
}

func isInterpreter(base string) (label string, ok bool) {
	b := strings.ToLower(base)
	switch {
	case strings.HasPrefix(b, "python"):
		return "Python", true
	case b == "node" || b == "nodejs":
		return "Node.js", true
	case b == "deno":
		return "Deno", true
	case b == "bun":
		return "Bun", true
	case b == "perl":
		return "Perl", true
	case b == "ruby":
		return "Ruby", true
	case b == "bash" || b == "sh" || b == "dash" || b == "zsh" || b == "fish":
		return "Shell script", true
	}
	return "", false
}

// scriptName finds the script an interpreter is running: for
// `python3 -u app.py` it returns "app.py".
func scriptName(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "-m" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, "-") || a == "" {
			continue
		}
		return filepath.Base(a)
	}
	return ""
}

func kernelInfo(comm string) procInfo {
	if strings.HasPrefix(comm, "kswapd") {
		return procInfo{name: "Linux memory cleanup (kswapd)", kind: "kernel", hint: hintKswapd, system: true, kernel: true}
	}
	return procInfo{name: "Linux kernel background work", kind: "kernel", system: true, kernel: true}
}

func identify(pid int, comm string, uid uint32) procInfo {
	dir := "/proc/" + strconv.Itoa(pid)
	exe, _ := os.Readlink(dir + "/exe")
	exe = strings.TrimSuffix(exe, " (deleted)")

	var args []string
	if raw, err := os.ReadFile(dir + "/cmdline"); err == nil && len(raw) > 0 {
		args = strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	}
	if exe == "" && len(args) == 0 {
		return kernelInfo(comm)
	}

	base := ""
	switch {
	case exe != "":
		base = filepath.Base(exe)
	case len(args) > 0:
		if f := strings.Fields(args[0]); len(f) > 0 {
			base = filepath.Base(strings.TrimSuffix(f[0], ":"))
		}
	}
	if base == "" || base == "." || base == "/" {
		base = comm
	}

	// Programs written as scripts show up as "python3" or "node";
	// what matters is which script they are running.
	key := strings.ToLower(base)
	display := base
	scriptKind := false
	if label, ok := isInterpreter(base); ok {
		script := scriptName(args)
		if script != "" {
			key = strings.TrimSuffix(strings.ToLower(script), ".py")
			display = script + " (" + label + ")"
			scriptKind = label != "Shell script"
		} else {
			key = ""
			display = label
		}
	}

	// Java programs all look like "java"; the command line says which one.
	if strings.EqualFold(base, "java") {
		cl := strings.ToLower(strings.Join(args, " "))
		switch {
		case strings.Contains(cl, "android-studio"), strings.Contains(cl, "androidstudio"), strings.Contains(cl, "com.intellij.idea"):
			key = "android-studio"
		case strings.Contains(cl, "gradledaemon"):
			key = "gradle-daemon"
		case strings.Contains(cl, "kotlincompiledaemon"):
			key = "kotlin-daemon"
		}
	}

	info := procInfo{name: display, system: uid < 1000 && uid != me, base: strings.ToLower(base)}
	if k, ok := known[key]; ok {
		info.name, info.kind, info.hint = k.name, k.kind, k.hint
		info.system = info.system || k.system
	}

	if scriptKind && info.kind == "" {
		info.kind = "script"
	}

	if info.kind == "browser" {
		hasArg := func(want string) bool {
			for _, a := range args {
				if a == want {
					return true
				}
			}
			return false
		}
		// Chrome-style: one "renderer" process per tab (extensions excluded).
		if hasArg("--type=renderer") && !hasArg("--extension-process") {
			info.tab = true
		}
		// Firefox-style: content processes end with the word "tab".
		if hasArg("-contentproc") && len(args) > 0 && args[len(args)-1] == "tab" {
			info.tab = true
		}
	}
	return info
}
