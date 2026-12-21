//go:build linux

package main

// collect.go reads the raw numbers from the Linux /proc and /sys folders.
// It does no judging; that happens in analyze.go.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// /proc counts CPU time in "ticks". It is 100 ticks per second on
// practically every Linux system.
const clockTicks = 100.0

// PSI is Linux "pressure stall information": the share of the last 10
// seconds that programs spent stuck waiting for a resource.
type PSI struct {
	Some float64 `json:"some_avg10"`
	Full float64 `json:"full_avg10"`
	OK   bool    `json:"available"`
}

// App is one program, with all of its processes added together
// (Chrome alone can be 20+ processes).
type App struct {
	Name       string   `json:"name"`
	Procs      int      `json:"processes"`
	MemBytes   uint64   `json:"memory_bytes"`
	CPUPct     float64  `json:"cpu_percent"` // 100 = one full processor core
	IOBps      float64  `json:"disk_bytes_per_sec"`
	Tabs       int      `json:"tabs_estimate,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	System     bool     `json:"system"`
	Hint       string   `json:"-"`
	Pids       []pidRef `json:"-"`
	AgeSeconds float64  `json:"age_seconds,omitempty"`
}

// pidRef pins down one process. The start time is kept so that, before
// --fix signals anything, it can check the process id still belongs to the
// same program (ids get reused after a program exits).
type pidRef struct {
	Pid   int
	Start uint64
	Uid   uint32
	Base  string // lower-case program file name, e.g. "bash"
}

type Disk struct {
	Mount      string `json:"mount"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
}

// Snapshot is everything we learned about the computer in one check.
type Snapshot struct {
	Cores          int      `json:"cores"`
	SampleSeconds  float64  `json:"sample_seconds"`
	CPUBusyPct     float64  `json:"cpu_busy_percent"`
	IOWaitPct      float64  `json:"io_wait_percent"`
	Load1          float64  `json:"load_1min"`
	MemTotal       uint64   `json:"mem_total_bytes"`
	MemAvail       uint64   `json:"mem_available_bytes"`
	SwapTotal      uint64   `json:"swap_total_bytes"`
	SwapFree       uint64   `json:"swap_free_bytes"`
	MemPSI         PSI      `json:"memory_pressure"`
	CPUPSI         PSI      `json:"cpu_pressure"`
	IOPSI          PSI      `json:"io_pressure"`
	Apps           []App    `json:"apps"`
	Disks          []Disk   `json:"disks"`
	MaxTempC       float64  `json:"max_temp_c,omitempty"`
	TempSource     string   `json:"temp_source,omitempty"`
	UptimeDays     float64  `json:"uptime_days"`
	SpinningDisks  []string `json:"spinning_disks,omitempty"`
	MemShmem       uint64   `json:"mem_shared_bytes"`
	MemKernel      uint64   `json:"mem_kernel_bytes"`
	MemAccounted   uint64   `json:"mem_in_programs_bytes"`
	PowerProfile   string   `json:"power_profile,omitempty"`
	FreqMHz        float64  `json:"cpu_mhz,omitempty"`
	FreqMaxMHz     float64  `json:"cpu_max_mhz,omitempty"`
	ThrottleEvents uint64   `json:"heat_throttle_events,omitempty"`
	OnBattery      bool     `json:"on_battery"`
	BatteryPct     int      `json:"battery_percent,omitempty"`
}

// ---------- small parsers (kept separate so they can be unit tested) ----------

type cpuTimes struct {
	total, busy, iowait uint64
	cores               int
}

func parseCPUStat(data []byte) (cpuTimes, error) {
	var t cpuTimes
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		f := strings.Fields(line)
		if f[0] != "cpu" {
			t.cores++ // cpu0, cpu1, ...
			continue
		}
		if len(f) < 9 {
			return t, fmt.Errorf("unexpected /proc/stat format")
		}
		// user nice system idle iowait irq softirq steal
		var v [8]uint64
		for i := range v {
			v[i], _ = strconv.ParseUint(f[i+1], 10, 64)
			t.total += v[i]
		}
		t.iowait = v[4]
		t.busy = v[0] + v[1] + v[2] + v[5] + v[6] + v[7]
		found = true
	}
	if !found {
		return t, fmt.Errorf("no cpu line in /proc/stat")
	}
	return t, nil
}

func parseMeminfo(data []byte) map[string]uint64 {
	m := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			v *= 1024
		}
		m[name] = v
	}
	return m
}

func parsePSI(data []byte) PSI {
	var p PSI
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		for _, kv := range f[1:] {
			v, ok := strings.CutPrefix(kv, "avg10=")
			if !ok {
				continue
			}
			x, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			switch f[0] {
			case "some":
				p.Some, p.OK = x, true
			case "full":
				p.Full = x
			}
		}
	}
	return p
}

func readPSI(name string) PSI {
	b, err := os.ReadFile("/proc/pressure/" + name)
	if err != nil {
		return PSI{}
	}
	return parsePSI(b)
}

// parseStatLine splits /proc/<pid>/stat. The program name sits in
// brackets and may itself contain spaces or brackets, so we cut at the
// LAST closing bracket.
func parseStatLine(s string) (comm string, rest []string, ok bool) {
	i := strings.IndexByte(s, '(')
	j := strings.LastIndexByte(s, ')')
	if i < 0 || j < i {
		return "", nil, false
	}
	return s[i+1 : j], strings.Fields(s[j+1:]), true
}

func parseIO(data []byte) uint64 {
	var total uint64
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && (k == "read_bytes" || k == "write_bytes") {
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			total += n
		}
	}
	return total
}

// ---------- per-process sampling ----------

type procTimes struct {
	comm  string
	ticks uint64 // user + system CPU time used so far
	start uint64 // when the process started (to spot reused process ids)
	io    uint64 // bytes read + written to storage so far
	ioOK  bool
}

func sampleProcs() map[int]procTimes {
	out := map[int]procTimes{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + e.Name()
		b, err := os.ReadFile(dir + "/stat")
		if err != nil {
			continue
		}
		comm, rest, ok := parseStatLine(string(b))
		if !ok || len(rest) < 20 || rest[0] == "Z" || rest[0] == "X" {
			continue // gone, or a zombie (uses nothing)
		}
		ut, _ := strconv.ParseUint(rest[11], 10, 64)
		st, _ := strconv.ParseUint(rest[12], 10, 64)
		start, _ := strconv.ParseUint(rest[19], 10, 64)
		t := procTimes{comm: comm, ticks: ut + st, start: start}
		if iob, err := os.ReadFile(dir + "/io"); err == nil {
			t.io, t.ioOK = parseIO(iob), true
		}
		out[pid] = t
	}
	return out
}

// readMem returns how much memory one process really uses. PSS splits
// memory shared between processes fairly, so adding up Chrome's 20
// processes does not count the shared parts 20 times. If we are not
// allowed to read it (another user's process), fall back to RSS.
func readMem(pid string) uint64 {
	if b, err := os.ReadFile("/proc/" + pid + "/smaps_rollup"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Pss:") {
				f := strings.Fields(line)
				if len(f) >= 2 {
					if kb, err := strconv.ParseUint(f[1], 10, 64); err == nil {
						return kb * 1024
					}
				}
			}
		}
	}
	if b, err := os.ReadFile("/proc/" + pid + "/statm"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 2 {
			pages, _ := strconv.ParseUint(f[1], 10, 64)
			return pages * uint64(os.Getpagesize())
		}
	}
	return 0
}

func procUID(pid string) uint32 {
	fi, err := os.Stat("/proc/" + pid)
	if err != nil {
		return 0
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid
	}
	return 0
}

// ---------- machine-wide readings ----------

func readDisks() []Disk {
	var out []Disk
	var seen []syscall.Fsid
	for _, mount := range []string{"/", "/home"} {
		var st syscall.Statfs_t
		if err := syscall.Statfs(mount, &st); err != nil {
			continue
		}
		dup := false
		for _, f := range seen {
			if f == st.Fsid {
				dup = true
			}
		}
		if dup {
			continue // /home lives on the same disk as /
		}
		seen = append(seen, st.Fsid)
		bs := uint64(st.Bsize)
		out = append(out, Disk{Mount: mount, TotalBytes: uint64(st.Blocks) * bs, FreeBytes: uint64(st.Bavail) * bs})
	}
	return out
}

func readTemp() (float64, string) {
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	var best float64
	var src string
	for _, z := range zones {
		b, err := os.ReadFile(z)
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
		if err != nil {
			continue
		}
		c := milli / 1000
		if c <= 0 || c > 125 {
			continue // sensor reporting nonsense
		}
		if c > best {
			best = c
			t, _ := os.ReadFile(filepath.Join(filepath.Dir(z), "type"))
			src = strings.TrimSpace(string(t))
		}
	}
	return best, src
}

func readSpinning() []string {
	var out []string
	dirs, _ := filepath.Glob("/sys/block/*")
	for _, d := range dirs {
		name := filepath.Base(d)
		if !strings.HasPrefix(name, "sd") && !strings.HasPrefix(name, "hd") {
			continue
		}
		rot, _ := os.ReadFile(filepath.Join(d, "queue", "rotational"))
		rem, _ := os.ReadFile(filepath.Join(d, "removable"))
		if strings.TrimSpace(string(rot)) == "1" && strings.TrimSpace(string(rem)) != "1" {
			out = append(out, name)
		}
	}
	return out
}

// ---------- the main entry point of this file ----------

// collect watches the computer for `interval` and returns what it saw.
func collect(interval time.Duration) (*Snapshot, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil, fmt.Errorf("can't read /proc (is this Linux?): %w", err)
	}
	cpu1, err := parseCPUStat(b)
	if err != nil {
		return nil, err
	}
	procs1 := sampleProcs()
	throttle1 := readThrottleCount("/sys")

	began := time.Now()
	time.Sleep(interval)

	b, err = os.ReadFile("/proc/stat")
	if err != nil {
		return nil, err
	}
	cpu2, err := parseCPUStat(b)
	if err != nil {
		return nil, err
	}
	elapsed := time.Since(began).Seconds()
	procs2 := sampleProcs()
	throttle2 := readThrottleCount("/sys")

	s := &Snapshot{SampleSeconds: elapsed, Cores: cpu2.cores}
	var uptimeSecs float64
	if s.Cores == 0 {
		s.Cores = runtime.NumCPU()
	}
	if dt := cpu2.total - cpu1.total; cpu2.total > cpu1.total && dt > 0 {
		s.CPUBusyPct = 100 * float64(cpu2.busy-cpu1.busy) / float64(dt)
		s.IOWaitPct = 100 * float64(cpu2.iowait-cpu1.iowait) / float64(dt)
	}

	if mb, err := os.ReadFile("/proc/meminfo"); err == nil {
		m := parseMeminfo(mb)
		s.MemTotal = m["MemTotal"]
		s.MemAvail = m["MemAvailable"]
		if _, ok := m["MemAvailable"]; !ok { // very old kernels
			s.MemAvail = m["MemFree"] + m["Buffers"] + m["Cached"]
		}
		s.SwapTotal, s.SwapFree = m["SwapTotal"], m["SwapFree"]
		s.MemShmem = m["Shmem"]
		s.MemKernel = m["SUnreclaim"] + m["PageTables"] + m["KernelStack"]
	}
	if lb, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(lb)); len(f) > 0 {
			s.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if ub, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(ub)); len(f) > 0 {
			secs, _ := strconv.ParseFloat(f[0], 64)
			s.UptimeDays = secs / 86400
			uptimeSecs = secs
		}
	}
	s.MemPSI, s.CPUPSI, s.IOPSI = readPSI("memory"), readPSI("cpu"), readPSI("io")
	s.Disks = readDisks()
	s.MaxTempC, s.TempSource = readTemp()
	s.SpinningDisks = readSpinning()
	s.PowerProfile = readPowerProfile("/sys")
	s.FreqMHz, s.FreqMaxMHz = readCPUFreq("/sys")
	var batPct int
	s.OnBattery, batPct = readBattery("/sys")
	if batPct >= 0 {
		s.BatteryPct = batPct
	}
	if throttle2 > throttle1 {
		s.ThrottleEvents = throttle2 - throttle1
	}

	// Group every process into its program.
	self := os.Getpid()
	groups := map[string]*App{}
	for pid, t2 := range procs2 {
		if pid == self {
			continue
		}
		var cpuPct, ioBps float64
		if t1, ok := procs1[pid]; ok && t1.start == t2.start {
			if t2.ticks >= t1.ticks && elapsed > 0 {
				cpuPct = float64(t2.ticks-t1.ticks) / (elapsed * clockTicks) * 100
			}
			if t1.ioOK && t2.ioOK && t2.io >= t1.io && elapsed > 0 {
				ioBps = float64(t2.io-t1.io) / elapsed
			}
		}
		pidStr := strconv.Itoa(pid)
		uid := procUID(pidStr)
		info := identify(pid, t2.comm, uid)
		var mem uint64
		if !info.kernel {
			mem = readMem(pidStr)
		}
		g := groups[info.name]
		if g == nil {
			g = &App{Name: info.name, Kind: info.kind, System: info.system, Hint: info.hint}
			groups[info.name] = g
		}
		g.Procs++
		g.Pids = append(g.Pids, pidRef{Pid: pid, Start: t2.start, Uid: uid, Base: info.base})
		if age := uptimeSecs - float64(t2.start)/clockTicks; age > g.AgeSeconds {
			g.AgeSeconds = age
		}
		g.MemBytes += mem
		g.CPUPct += cpuPct
		g.IOBps += ioBps
		if info.tab {
			g.Tabs++
		}
	}
	for _, g := range groups {
		s.Apps = append(s.Apps, *g)
		s.MemAccounted += g.MemBytes
	}
	sort.Slice(s.Apps, func(i, j int) bool { return s.Apps[i].MemBytes > s.Apps[j].MemBytes })
	return s, nil
}
