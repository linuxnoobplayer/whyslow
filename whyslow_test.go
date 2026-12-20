//go:build linux

package main

import (
	"strings"
	"testing"
)

func gb(n float64) uint64 { return uint64(n * (1 << 30)) }

// healthy returns a computer with nothing wrong with it.
func healthy() *Snapshot {
	return &Snapshot{
		Cores:      4,
		CPUBusyPct: 10,
		MemTotal:   gb(8),
		MemAvail:   gb(5),
		Apps:       []App{{Name: "Firefox", Procs: 5, MemBytes: gb(1), CPUPct: 10}},
		Disks:      []Disk{{Mount: "/", TotalBytes: gb(256), FreeBytes: gb(120)}},
		MaxTempC:   55,
		UptimeDays: 2,
	}
}

func find(fs []Finding, area string) *Finding {
	for i := range fs {
		if fs[i].Area == area {
			return &fs[i]
		}
	}
	return nil
}

func TestHealthyComputer(t *testing.T) {
	fs := analyze(healthy())
	for _, f := range fs {
		if f.Severity != SevOK {
			t.Errorf("%s: expected ok, got %s (%s)", f.Area, f.Severity, f.Headline)
		}
	}
	main, _ := verdict(fs)
	if !strings.Contains(main, "Nothing is slowing") {
		t.Errorf("unexpected verdict: %q", main)
	}
}

func TestMemoryBlamesChrome(t *testing.T) {
	s := healthy()
	s.MemAvail = gb(0.4)
	s.SwapTotal, s.SwapFree = gb(2), gb(0.5)
	s.Apps = []App{
		{Name: "Google Chrome", Kind: "browser", Procs: 24, Tabs: 18, MemBytes: gb(3.1)},
		{Name: "VS Code", Procs: 9, MemBytes: gb(1.2)},
		{Name: "Slack", Procs: 4, MemBytes: gb(0.6)},
	}
	fs := analyze(s)
	m := find(fs, "Memory")
	if m == nil || m.Severity != SevBad {
		t.Fatalf("expected a memory problem, got %+v", m)
	}
	if !strings.Contains(m.Cause, "Google Chrome") {
		t.Errorf("cause should name Chrome: %q", m.Cause)
	}
	all := strings.Join(m.Details, " ")
	for _, want := range []string{"3.1 GB", "24 processes", "18 tabs", "backup memory"} {
		if !strings.Contains(all, want) {
			t.Errorf("details missing %q: %s", want, all)
		}
	}
	if !strings.Contains(m.Fix, "Close tabs") {
		t.Errorf("fix should talk about tabs: %q", m.Fix)
	}
	if fs[0].Area != "Memory" {
		t.Errorf("memory should be listed first, got %s", fs[0].Area)
	}
	main, _ := verdict(fs)
	if !strings.Contains(main, "Google Chrome") {
		t.Errorf("verdict should name Chrome: %q", main)
	}
}

func TestMemoryNoSingleCulprit(t *testing.T) {
	s := healthy()
	s.MemAvail = gb(0.8)
	s.Apps = []App{{Name: "A", MemBytes: gb(0.8)}, {Name: "B", MemBytes: gb(0.7)}, {Name: "C", MemBytes: gb(0.6)}}
	m := find(analyze(s), "Memory")
	if m.Severity < SevWarn || strings.Contains(m.Cause, "mostly because") {
		t.Errorf("should not blame one program: %+v", m)
	}
}

func TestCPUSingleCulprit(t *testing.T) {
	s := healthy()
	s.CPUBusyPct = 95
	s.Apps = []App{{Name: "ffmpeg", CPUPct: 340}, {Name: "Firefox", CPUPct: 20}}
	c := find(analyze(s), "Processor")
	if c.Severity != SevBad || !strings.Contains(c.Cause, "ffmpeg") {
		t.Errorf("expected ffmpeg to be blamed: %+v", c)
	}
	if !strings.Contains(strings.Join(c.Details, " "), "3.4 of your 4 processor cores") {
		t.Errorf("details: %v", c.Details)
	}
}

func TestCPUSpreadAcrossMany(t *testing.T) {
	s := healthy()
	s.CPUBusyPct = 80
	s.Apps = []App{{Name: "A", CPUPct: 60}, {Name: "B", CPUPct: 60}, {Name: "C", CPUPct: 60}, {Name: "D", CPUPct: 60}, {Name: "E", CPUPct: 60}, {Name: "F", CPUPct: 20}}
	c := find(analyze(s), "Processor")
	if c.Severity != SevWarn || !strings.Contains(strings.Join(c.Details, " "), "No single program stands out") {
		t.Errorf("expected 'spread across many': %+v", c)
	}
}

func TestDiskSpeedWithSpinningDrive(t *testing.T) {
	s := healthy()
	s.IOWaitPct = 55
	s.SpinningDisks = []string{"sda"}
	s.Apps = []App{{Name: "File indexer", Kind: "indexer", Hint: hintIndexer, IOBps: 80 << 20}}
	d := find(analyze(s), "Disk speed")
	if d.Severity != SevBad || !strings.Contains(d.Cause, "File indexer") {
		t.Fatalf("expected indexer to be blamed: %+v", d)
	}
	if !strings.Contains(strings.Join(d.Details, " "), "spinning hard drive (sda)") || !strings.Contains(d.Fix, "SSD") {
		t.Errorf("should mention the spinning drive and SSD: %+v", d)
	}
}

func TestDiskSpeedUnknownCulprit(t *testing.T) {
	s := healthy()
	s.IOWaitPct = 30
	d := find(analyze(s), "Disk speed")
	if !strings.Contains(strings.Join(d.Details, " "), "sudo ") {
		t.Errorf("should suggest sudo when the culprit is hidden: %+v", d)
	}
}

func TestDiskFull(t *testing.T) {
	s := healthy()
	s.Disks = []Disk{{Mount: "/", TotalBytes: gb(256), FreeBytes: gb(6)}}
	if f := find(analyze(s), "Disk space"); f.Severity != SevBad {
		t.Errorf("2%% free should be a problem: %+v", f)
	}
	s.Disks = []Disk{{Mount: "/", TotalBytes: gb(256), FreeBytes: gb(20)}}
	if f := find(analyze(s), "Disk space"); f.Severity != SevWarn {
		t.Errorf("8%% free should be a warning: %+v", f)
	}
}

func TestHeatAndUptime(t *testing.T) {
	s := healthy()
	s.MaxTempC = 97
	s.UptimeDays = 30
	fs := analyze(s)
	if find(fs, "Temperature").Severity != SevBad {
		t.Error("97C should be a problem")
	}
	if u := find(fs, "Uptime"); u == nil || u.Severity != SevNotice {
		t.Error("30 days uptime should be a notice")
	}
}

func TestPressureAloneRaisesAlarm(t *testing.T) {
	s := healthy() // plenty of free memory...
	s.MemPSI = PSI{Some: 30, OK: true}
	if m := find(analyze(s), "Memory"); m.Severity != SevBad {
		t.Errorf("heavy memory stalls should count even with free memory: %+v", m)
	}
}

func TestMissingSensorsAreSkipped(t *testing.T) {
	s := healthy()
	s.MaxTempC = 0
	s.Disks = nil
	fs := analyze(s)
	if find(fs, "Temperature") != nil || find(fs, "Disk space") != nil {
		t.Error("checks without data should be left out, not guessed")
	}
}

// ---------- parsers ----------

func TestParseStatLineWithAwkwardName(t *testing.T) {
	line := "4242 (Web Content) S 1 4242 4242 0 -1 4194560 100 0 0 0 7 3 0 0 20 0 5 0 99999 1000 200 18446744073709551615"
	comm, rest, ok := parseStatLine(line)
	if !ok || comm != "Web Content" || rest[0] != "S" || rest[11] != "7" || rest[12] != "3" || rest[19] != "99999" {
		t.Errorf("got %q %v %v", comm, rest[:3], ok)
	}
	comm, _, ok = parseStatLine("7 (evil) name) R 1 2 3")
	if !ok || comm != "evil) name" {
		t.Errorf("name with a bracket: %q", comm)
	}
	if _, _, ok := parseStatLine("garbage"); ok {
		t.Error("garbage should not parse")
	}
}

func TestParsePSI(t *testing.T) {
	p := parsePSI([]byte("some avg10=12.50 avg60=3.00 avg300=1.00 total=123\nfull avg10=4.25 avg60=1.00 avg300=0.50 total=45\n"))
	if !p.OK || p.Some != 12.5 || p.Full != 4.25 {
		t.Errorf("%+v", p)
	}
	if parsePSI(nil).OK {
		t.Error("empty input should not look available")
	}
}

func TestParseMeminfo(t *testing.T) {
	m := parseMeminfo([]byte("MemTotal:        8000000 kB\nMemAvailable:    2000000 kB\nHugePages_Total:       0\n"))
	if m["MemTotal"] != 8000000*1024 || m["MemAvailable"] != 2000000*1024 || m["HugePages_Total"] != 0 {
		t.Errorf("%v", m)
	}
}

func TestParseCPUStat(t *testing.T) {
	c, err := parseCPUStat([]byte("cpu  100 0 50 800 40 5 5 0 0 0\ncpu0 50 0 25 400 20 2 3 0 0 0\ncpu1 50 0 25 400 20 3 2 0 0 0\nintr 1\n"))
	if err != nil || c.cores != 2 || c.total != 1000 || c.iowait != 40 || c.busy != 160 {
		t.Errorf("%+v %v", c, err)
	}
}

func TestIdentifyUnknownKernelThread(t *testing.T) {
	if got := kernelInfo("kswapd0"); !got.kernel || got.hint == "" {
		t.Errorf("kswapd should carry its explanation: %+v", got)
	}
	if got := kernelInfo("kworker/0:1"); got.name != "Linux kernel background work" {
		t.Errorf("%+v", got)
	}
}

func TestScriptName(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"node", "/home/me/app/server.js"}, "server.js"},
		{[]string{"python3", "-u", "bot.py", "--flag"}, "bot.py"},
		{[]string{"python3", "-m", "http.server"}, "http.server"},
		{[]string{"node"}, ""},
	}
	for _, c := range cases {
		if got := scriptName(c.args); got != c.want {
			t.Errorf("%v: got %q want %q", c.args, got, c.want)
		}
	}
}

// ---------- rendering ----------

func TestWrap(t *testing.T) {
	lines := wrap("one two three four five six seven eight nine ten", 20)
	for _, l := range lines {
		if len(l) > 20 {
			t.Errorf("line too long: %q", l)
		}
	}
	if strings.Join(lines, " ") != "one two three four five six seven eight nine ten" {
		t.Errorf("words lost: %v", lines)
	}
}

// busy returns a computer that is out of memory because of Chrome.
func busy() *Snapshot {
	s := healthy()
	s.SampleSeconds = 2
	s.MemAvail = gb(0.4)
	s.SwapTotal, s.SwapFree = gb(2), gb(0.5)
	s.Apps = []App{
		{Name: "Google Chrome", Kind: "browser", Procs: 24, Tabs: 17, MemBytes: gb(3.1), CPUPct: 30},
		{Name: "VS Code", Procs: 9, MemBytes: gb(1.2), CPUPct: 12},
	}
	return s
}

// checkPlain makes sure plain-terminal output has no colors, only ASCII
// characters, and never runs wider than the window.
func checkPlain(t *testing.T, out string, width int) {
	t.Helper()
	if strings.Contains(out, "\033[") {
		t.Error("color codes leaked into no-color output")
	}
	for _, r := range out {
		if r > 127 {
			t.Fatalf("non-ASCII character %q in ASCII output:\n%s", r, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if len(l) > width {
			t.Errorf("line wider than the window (%d > %d): %q", len(l), width, l)
		}
	}
}

func TestQuickShowsOnlyTheCause(t *testing.T) {
	s := busy()
	out := renderQuick(s, analyze(s), renderOpts{width: 70})
	checkPlain(t, out, 70)
	for _, want := range []string{"memory is almost full", "Google Chrome", "What to do:", "--details"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"ALL GOOD", "SHORT ANSWER", "Processor is fine", "Temperature is fine"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("quick mode should not show %q:\n%s", unwanted, out)
		}
	}
}

func TestQuickWhenEverythingIsNormal(t *testing.T) {
	s := healthy()
	s.SampleSeconds = 2
	out := renderQuick(s, analyze(s), renderOpts{width: 80})
	checkPlain(t, out, 80)
	for _, want := range []string{"Everything looks normal", "Memory 3.0 GB of 8.0 GB used", "Processor 10% busy", "55", "120.0 GB free", "--live"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "What to do") {
		t.Error("nothing is wrong, so there should be no advice")
	}
}

func TestQuickMentionsOtherProblems(t *testing.T) {
	s := busy()
	s.Disks = []Disk{{Mount: "/", TotalBytes: gb(256), FreeBytes: gb(6)}}
	out := renderQuick(s, analyze(s), renderOpts{width: 80})
	if !strings.Contains(out, "Also worth a look: disk space") {
		t.Errorf("should name the second problem in one line:\n%s", out)
	}
}

func TestDetailsShowsEverything(t *testing.T) {
	s := busy()
	s.IOWaitPct = 3
	s.Apps = append(s.Apps, App{Name: "File indexer", IOBps: 40 << 20, Procs: 2})
	out := renderDetails(s, analyze(s), renderOpts{width: 80, top: 5})
	checkPlain(t, out, 80)
	for _, want := range []string{
		"MEMORY", "PROCESSOR", "DISK SPEED", "DISK SPACE", "TEMPERATURE", "UPTIME",
		"Biggest memory users", "Google Chrome", "3.1 GB", "17 tabs", "Busiest programs", "Most disk activity", "File indexer",
		"Backup memory (swap)", "120.0 GB free of 256.0 GB", "2.0 days",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestLiveScreenHasAnimationAndNoTips(t *testing.T) {
	s := busy()
	h := &history{}
	h.add(s)
	h.add(s)
	opts := renderOpts{width: 80}
	f0 := renderLive(s, analyze(s), h, 0, 0.25, opts)
	f1 := renderLive(s, analyze(s), h, 1, 0.5, opts)
	checkPlain(t, f0, 80)
	if f0 == f1 {
		t.Error("the spinner and progress bar should change between frames")
	}
	for _, want := range []string{"whyslow live", "checking", "Memory", "Processor", "Disk wait", "Google Chrome", "Ctrl+C"} {
		if !strings.Contains(f0, want) {
			t.Errorf("missing %q:\n%s", want, f0)
		}
	}
	for _, unwanted := range []string{"Still feels slow", "--details", "--live", "SHORT ANSWER", "ALL GOOD"} {
		if strings.Contains(f0, unwanted) {
			t.Errorf("live mode should not show %q:\n%s", unwanted, f0)
		}
	}
}

func TestLiveBeforeFirstCheck(t *testing.T) {
	out := renderLive(nil, nil, &history{}, 3, 0.1, renderOpts{width: 80})
	if !strings.Contains(out, "Looking at your computer") {
		t.Errorf("should say it is working:\n%s", out)
	}
}

func TestLiveNormalStatus(t *testing.T) {
	s := healthy()
	out := renderLive(s, analyze(s), &history{}, 0, 0, renderOpts{width: 80})
	if !strings.Contains(out, "Everything looks normal") {
		t.Errorf("missing normal status:\n%s", out)
	}
}

func TestLiveGraphsAreAsciiOnPlainTerminals(t *testing.T) {
	s := healthy()
	h := &history{}
	for i := 0; i < 5; i++ {
		s.CPUBusyPct = float64(i * 20)
		h.add(s)
	}
	checkPlain(t, renderLive(s, analyze(s), h, 2, 0.9, renderOpts{width: 80}), 80)
}

func TestLiveUnicodeUsesNiceSymbols(t *testing.T) {
	s := healthy()
	h := &history{}
	h.add(s)
	out := renderLive(s, analyze(s), h, 0, 0.5, renderOpts{width: 80, unicode: true})
	for _, want := range []string{"✓", "█", "░", "▰", "▱"} {
		if !strings.Contains(out, want) {
			t.Errorf("unicode output missing %q:\n%s", want, out)
		}
	}
}

func TestSudoCommandWorksWhereverItIsInstalled(t *testing.T) {
	old := exePath
	defer func() { exePath = old }()
	cases := []struct{ path, want string }{
		{"/usr/local/bin/whyslow", "sudo whyslow"}, // sudo can find this folder
		{"/usr/bin/whyslow", "sudo whyslow"},
		{"/home/me/.local/bin/whyslow", "sudo /home/me/.local/bin/whyslow"}, // sudo can NOT find this one
		{"/home/me/Downloads/whyslow-linux-amd64", "sudo /home/me/Downloads/whyslow-linux-amd64"},
		{"/usr/local/bin/other-name", "sudo /usr/local/bin/other-name"},
		{"/home/my folder/whyslow", "sudo '/home/my folder/whyslow'"},
		{"", "sudo whyslow"},
	}
	for _, c := range cases {
		exePath = c.path
		if got := sudoCommand(); got != c.want {
			t.Errorf("installed at %q: got %q, want %q", c.path, got, c.want)
		}
	}
}
