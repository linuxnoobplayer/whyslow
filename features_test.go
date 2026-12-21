//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- laptop checks ----------

func fakeSys(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestReadSysfs(t *testing.T) {
	root := fakeSys(t, map[string]string{
		"devices/system/cpu/cpu0/thermal_throttle/core_throttle_count": "5\n",
		"devices/system/cpu/cpu1/thermal_throttle/core_throttle_count": "7\n",
		"devices/system/cpu/cpu0/cpufreq/scaling_cur_freq":             "2000000\n",
		"devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq":             "4000000\n",
		"devices/system/cpu/cpu1/cpufreq/scaling_cur_freq":             "3000000\n",
		"devices/system/cpu/cpu1/cpufreq/cpuinfo_max_freq":             "4000000\n",
		"devices/system/cpu/cpufreq/boost":                             "1\n", // not a core: must be ignored
		"firmware/acpi/platform_profile":                               "low-power\n",
		"class/power_supply/BAT0/status":                               "Discharging\n",
		"class/power_supply/BAT0/capacity":                             "63\n",
		"class/power_supply/AC/online":                                 "0\n",
	})
	if got := readThrottleCount(root); got != 12 {
		t.Errorf("throttle count: got %d, want 12", got)
	}
	cur, max := readCPUFreq(root)
	if cur != 2500 || max != 4000 {
		t.Errorf("frequency: got %v of %v MHz, want 2500 of 4000", cur, max)
	}
	if got := readPowerProfile(root); got != "low-power" {
		t.Errorf("profile: %q", got)
	}
	if on, pct := readBattery(root); !on || pct != 63 {
		t.Errorf("battery: on=%v pct=%d", on, pct)
	}
}

func TestReadSysfsOnAComputerThatReportsNothing(t *testing.T) {
	root := t.TempDir()
	if readThrottleCount(root) != 0 || readPowerProfile(root) != "" {
		t.Error("an empty /sys should read as nothing")
	}
	if c, m := readCPUFreq(root); c != 0 || m != 0 {
		t.Error("no frequency data should read as zero")
	}
	if on, pct := readBattery(root); on || pct != -1 {
		t.Errorf("no battery: on=%v pct=%d", on, pct)
	}
}

func TestSpeedWhenHot(t *testing.T) {
	s := healthy()
	s.SampleSeconds = 2
	s.ThrottleEvents = 6
	f := analyzeSpeed(s)
	if f.Severity != SevWarn || !strings.Contains(f.Cause, "too hot") || !strings.Contains(strings.Join(f.Details, " "), "6 times") {
		t.Errorf("%+v", f)
	}
	main, _ := verdict(analyze(s))
	if !strings.Contains(main, "too hot") {
		t.Errorf("heat should be the stated cause: %q", main)
	}
}

func TestSpeedPowerSaver(t *testing.T) {
	s := healthy()
	s.PowerProfile = "low-power"
	s.CPUBusyPct = 20
	if f := analyzeSpeed(s); f.Severity != SevNotice {
		t.Errorf("power saver while idle is only a heads-up: %+v", f)
	}
	s.CPUBusyPct = 85
	f := analyzeSpeed(s)
	if f.Severity != SevWarn || !strings.Contains(f.Fix, "Balanced") {
		t.Errorf("power saver while busy is a problem: %+v", f)
	}
}

func TestSpeedFarBelowTopSpeed(t *testing.T) {
	s := healthy()
	s.CPUBusyPct = 90
	s.FreqMHz, s.FreqMaxMHz = 1200, 4500
	s.OnBattery = true
	f := analyzeSpeed(s)
	if f.Severity != SevWarn || !strings.Contains(f.Headline, "1.2 GHz of 4.5 GHz") || !strings.Contains(strings.Join(f.Details, " "), "battery") {
		t.Errorf("%+v", f)
	}
	s.CPUBusyPct = 10 // idle processors slow down on purpose: not a problem
	if f := analyzeSpeed(s); f.Severity != SevOK {
		t.Errorf("a slow idle processor is normal: %+v", f)
	}
}

func TestSpeedHealthyAndUnknown(t *testing.T) {
	s := healthy()
	if analyzeSpeed(s) != nil {
		t.Error("a computer that reports nothing should get no speed check")
	}
	s.FreqMHz, s.FreqMaxMHz = 3600, 4500
	if f := analyzeSpeed(s); f.Severity != SevOK || !strings.Contains(f.Headline, "3.6 GHz of 4.5 GHz") {
		t.Errorf("%+v", f)
	}
}

// ---------- heads-up hints ----------

func hintsOf(s *Snapshot) []Finding {
	var out []Finding
	for _, f := range analyze(s) {
		if f.Area == hintArea {
			out = append(out, f)
		}
	}
	return out
}

func TestNoHintsOnANormalDay(t *testing.T) {
	if h := hintsOf(healthy()); len(h) != 0 {
		t.Errorf("a normal day should be quiet: %+v", h)
	}
}

func TestHintManyTabs(t *testing.T) {
	s := healthy()
	s.MemTotal, s.MemAvail = gb(16), gb(10)
	s.Apps = []App{{Name: "Chromium", Kind: "browser", Tabs: 31, Procs: 40, MemBytes: gb(2.9)}}
	h := hintsOf(s)
	if len(h) != 1 || !strings.Contains(h[0].Headline, "Chromium has about 31 tabs open (2.9 GB)") || h[0].Severity != SevNotice {
		t.Fatalf("%+v", h)
	}
	s.Apps[0].Tabs = 24
	if len(hintsOf(s)) != 0 {
		t.Error("24 tabs is not worth mentioning")
	}
}

func TestHintIdleDevTools(t *testing.T) {
	s := healthy()
	s.Apps = []App{
		{Name: "Gradle daemon", Kind: "devtool", MemBytes: gb(1.2), CPUPct: 0.1, Hint: "Run ./gradlew --stop."},
		{Name: "Ollama (local AI models)", Kind: "models", MemBytes: gb(4), CPUPct: 0},
	}
	h := hintsOf(s)
	if len(h) != 2 {
		t.Fatalf("%+v", h)
	}
	var gradle *Finding
	for i := range h {
		if strings.Contains(h[i].Headline, "Gradle daemon") {
			gradle = &h[i]
		}
	}
	if gradle == nil || !strings.Contains(gradle.Headline, "Gradle daemon is holding 1.2 GB while idle") || gradle.Fix != "Run ./gradlew --stop." {
		t.Errorf("%+v", h)
	}
	s.Apps[0].CPUPct = 80 // busy compiling: not idle
	s.Apps[1].CPUPct = 50
	if len(hintsOf(s)) != 0 {
		t.Error("a busy tool is working, not idle")
	}
}

func TestHintBigProgram(t *testing.T) {
	s := healthy()
	s.MemTotal, s.MemAvail = gb(16), gb(8)
	s.Apps = []App{{Name: "Android Studio", MemBytes: gb(6)}, {Name: "Slack", MemBytes: gb(0.5)}}
	h := hintsOf(s)
	if len(h) != 1 || !strings.Contains(h[0].Headline, "Android Studio is using 6.0 GB (38% of your memory)") {
		t.Fatalf("%+v", h)
	}
	s.Apps[0].System = true
	if len(hintsOf(s)) != 0 {
		t.Error("system programs are not worth a hint")
	}
	s.Apps[0].System = false
	s.MemAvail = gb(1.5) // memory is tight: the memory check already explains it
	if len(hintsOf(s)) != 0 {
		t.Errorf("don't repeat what the memory problem already says: %+v", hintsOf(s))
	}
}

func TestHintForgottenServers(t *testing.T) {
	day := 86400.0
	s := healthy()
	s.Apps = []App{{Name: "server.js (Node.js)", Kind: "script", MemBytes: gb(0.6), AgeSeconds: 3.2 * day}}
	h := hintsOf(s)
	if len(h) != 1 || !strings.Contains(h[0].Headline, "server.js (Node.js) has been running for 3 days and uses 614 MB") {
		t.Fatalf("%+v", h)
	}
	s.Apps = append(s.Apps,
		App{Name: "bot.py (Python)", Kind: "script", MemBytes: gb(0.5), AgeSeconds: 2 * day},
		App{Name: "new.py (Python)", Kind: "script", MemBytes: gb(0.9), AgeSeconds: 600},        // started minutes ago
		App{Name: "tiny.js (Node.js)", Kind: "script", MemBytes: 50 << 20, AgeSeconds: 9 * day}, // too small to matter
	)
	h = hintsOf(s)
	if len(h) != 1 || !strings.Contains(h[0].Headline, "2 scripts or servers have been running for over a day") || strings.Contains(h[0].Headline, "new.py") || strings.Contains(h[0].Headline, "tiny.js") {
		t.Errorf("%+v", h)
	}
}

func TestOtherMemoryExplainedWhenTight(t *testing.T) {
	s := healthy()
	s.MemTotal, s.MemAvail = gb(14.9), gb(1.9) // 13 GB in use, like a real laptop
	s.MemAccounted = gb(4)
	s.MemShmem, s.MemKernel = gb(1.5), gb(0.8)
	s.Apps = []App{{Name: "Chromium", Kind: "browser", Procs: 23, MemBytes: gb(3.4)}}
	m := find(analyze(s), "Memory")
	all := strings.Join(m.Details, " ")
	for _, want := range []string{"About 9.0 GB of the memory in use isn't tied to any one program", "shared memory and temporary files held in RAM (1.5 GB)", "Linux itself (" + fmtBytes(gb(0.8)) + ")", "graphics memory"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in: %s", want, all)
		}
	}
}

func TestOtherMemoryHintWhenMemoryIsFine(t *testing.T) {
	s := healthy()
	s.MemTotal, s.MemAvail = gb(16), gb(5) // 11 GB used, but programs only explain 3
	s.MemAccounted = gb(3)
	h := hintsOf(s)
	if len(h) != 1 || !strings.Contains(h[0].Headline, "isn't tied to any one program") {
		t.Fatalf("%+v", h)
	}
	s.MemAccounted = gb(9) // programs explain most of it
	if len(hintsOf(s)) != 0 {
		t.Error("no hint when programs explain the memory")
	}
}

// ---------- how hints are shown ----------

func manyHints() *Snapshot {
	s := healthy()
	s.SampleSeconds = 2
	s.MemTotal, s.MemAvail = gb(16), gb(8)
	s.Apps = []App{
		{Name: "Chromium", Kind: "browser", Tabs: 30, MemBytes: gb(2.9)},
		{Name: "Gradle daemon", Kind: "devtool", MemBytes: gb(1.2), Hint: "Run ./gradlew --stop."},
		{Name: "Android Studio", MemBytes: gb(6)},
	}
	return s
}

func TestQuickShowsAtMostTwoHints(t *testing.T) {
	s := manyHints()
	if n := len(hintsOf(s)); n != 3 {
		t.Fatalf("setup: expected 3 hints, got %d", n)
	}
	out := renderQuick(s, analyze(s), renderOpts{width: 80, unicode: true})
	if !strings.Contains(out, "Everything looks normal") || !strings.Contains(out, "Heads-up") {
		t.Errorf("should say normal, then give heads-ups:\n%s", out)
	}
	if n := strings.Count(out, "•"); n != 2 {
		t.Errorf("expected exactly 2 hints, got %d:\n%s", n, out)
	}
	if strings.Contains(out, "Android Studio is using") {
		t.Errorf("the lowest-ranked hint should be left out:\n%s", out)
	}
}

func TestQuickSkipsHintsWhenThereIsAProblem(t *testing.T) {
	s := manyHints()
	s.CPUBusyPct = 97
	s.Apps[0].CPUPct = 400
	out := renderQuick(s, analyze(s), renderOpts{width: 80})
	if strings.Contains(out, "Heads-up") || !strings.Contains(out, "What to do") {
		t.Errorf("when something is wrong, stay focused on it:\n%s", out)
	}
}

func TestDetailsListsEveryHintAndSpeed(t *testing.T) {
	s := manyHints()
	s.FreqMHz, s.FreqMaxMHz, s.PowerProfile = 3200, 4500, "balanced"
	s.OnBattery, s.BatteryPct = true, 80
	s.MemAccounted = gb(3)
	out := renderDetails(s, analyze(s), renderOpts{width: 80, top: 5})
	checkPlain(t, out, 80)
	for _, want := range []string{"HEADS-UP", "Chromium has about 30 tabs", "Gradle daemon is holding", "Android Studio is using",
		"PROCESSOR SPEED", "3.2 GHz of a possible 4.5 GHz", "Power mode: balanced", "Battery: 80%, on battery", "Programs account for 3.0 GB"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestLiveShowsHintsWhenNormal(t *testing.T) {
	s := manyHints()
	out := renderLive(s, analyze(s), &history{}, 0, 0.3, renderOpts{width: 80, unicode: true})
	if !strings.Contains(out, "Everything looks normal") || strings.Count(out, "•") != 2 {
		t.Errorf("live should show two quiet hints:\n%s", out)
	}
}

// ---------- notifications ----------

func slowFindings() []Finding {
	s := healthy()
	s.CPUBusyPct = 98
	s.Apps = []App{{Name: "ffmpeg", CPUPct: 380}}
	return analyze(s)
}

func TestNotifierAnnouncesOnceThenStaysQuiet(t *testing.T) {
	n := newNotifier(30 * time.Minute)
	t0 := time.Now()
	sum, body, ok := n.decide(slowFindings(), t0)
	if !ok || sum != "Your computer is slow" || !strings.Contains(body, "ffmpeg") || !strings.Contains(body, "What to do") && !strings.Contains(body, "close it") {
		t.Fatalf("first time should notify: %q %q %v", sum, body, ok)
	}
	if _, _, ok := n.decide(slowFindings(), t0.Add(2*time.Minute)); ok {
		t.Error("the same problem must not be announced again after 2 minutes")
	}
	if _, _, ok := n.decide(slowFindings(), t0.Add(29*time.Minute)); ok {
		t.Error("still inside the 30-minute quiet period")
	}
	if _, _, ok := n.decide(slowFindings(), t0.Add(31*time.Minute)); !ok {
		t.Error("after 30 minutes a lasting problem can be mentioned again")
	}
}

func TestNotifierIgnoresHeadsUpsAndHealthyComputers(t *testing.T) {
	n := newNotifier(time.Minute)
	if _, _, ok := n.decide(analyze(healthy()), time.Now()); ok {
		t.Error("nothing is wrong: no notification")
	}
	if _, _, ok := n.decide(analyze(manyHints()), time.Now()); ok {
		t.Error("heads-ups are not worth interrupting you for")
	}
}

func TestNotifierTreatsDifferentCulpritsSeparately(t *testing.T) {
	n := newNotifier(30 * time.Minute)
	t0 := time.Now()
	n.decide(slowFindings(), t0)
	other := healthy()
	other.CPUBusyPct = 98
	other.Apps = []App{{Name: "Google Chrome", Kind: "browser", CPUPct: 380}}
	if _, _, ok := n.decide(analyze(other), t0.Add(time.Minute)); !ok {
		t.Error("a different program causing trouble deserves its own notification")
	}
}

func TestEscapeMarkup(t *testing.T) {
	if got := escapeMarkup(`a<b>&c`); got != "a&lt;b&gt;&amp;c" {
		t.Errorf("got %q", got)
	}
}
