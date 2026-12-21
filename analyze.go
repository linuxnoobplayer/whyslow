//go:build linux

package main

// analyze.go looks at a Snapshot and decides what is wrong, in plain words.
// Every check returns one Finding: either "this is fine" or "this is a problem".

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Severity int

const (
	SevOK Severity = iota
	SevNotice
	SevWarn
	SevBad
)

func (s Severity) String() string {
	return [...]string{"ok", "notice", "warning", "problem"}[s]
}

// MarshalText makes --json print "problem" instead of 3.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

type Finding struct {
	Area     string   `json:"area"`
	Severity Severity `json:"severity"`
	Headline string   `json:"headline"`
	Details  []string `json:"details,omitempty"`
	Fix      string   `json:"fix,omitempty"`
	Cause    string   `json:"cause,omitempty"`   // used in the one-line "short answer"
	Culprit  string   `json:"culprit,omitempty"` // the one program to blame, if there is one
	rank     int      // tie-breaker when two findings are equally serious
}

func analyze(s *Snapshot) []Finding {
	var out []Finding
	checks := []*Finding{
		analyzeMemory(s),
		analyzeCPU(s),
		analyzeSpeed(s),
		analyzeDiskSpeed(s),
		analyzeHeat(s),
		analyzeSpace(s),
		analyzeUptime(s),
	}
	for _, f := range checks {
		if f != nil {
			out = append(out, *f)
		}
	}
	out = append(out, analyzeHints(s)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity
		}
		return out[i].rank < out[j].rank
	})
	return out
}

// verdict is the "short answer" shown at the very top.
func verdict(fs []Finding) (main, tail string) {
	var problems []Finding
	for _, f := range fs {
		if f.Severity >= SevWarn {
			problems = append(problems, f)
		}
	}
	if len(problems) == 0 {
		return "Nothing is slowing your computer down right now.",
			"If it still feels slow, run `whyslow --watch` while it is happening. Slowdowns often come in short bursts."
	}
	p := problems[0]
	lead := "Your computer is slow because "
	if p.Severity == SevWarn {
		lead = "Your computer may be slow because "
	}
	main = lead + p.Cause + "."
	switch n := len(problems) - 1; {
	case n == 1:
		tail = "1 other thing is worth a look (see below)."
	case n > 1:
		tail = fmt.Sprintf("%d other things are worth a look (see below).", n)
	}
	return main, tail
}

// ---------- helpers ----------

func fmtBytes(b uint64) string {
	const mb, gb = 1 << 20, 1 << 30
	switch {
	case b >= gb:
		return fmt.Sprintf("%.1f GB", float64(b)/gb)
	case b >= mb:
		return fmt.Sprintf("%.0f MB", float64(b)/mb)
	}
	return fmt.Sprintf("%.0f KB", float64(b)/1024)
}

// describeCPU turns "140" (percent of one core) into words.
func describeCPU(pct float64, cores int) string {
	if cores <= 1 {
		return fmt.Sprintf("about %.0f%% of your processor", pct)
	}
	if pct < 95 {
		return fmt.Sprintf("about %.0f%% of one processor core", pct)
	}
	return fmt.Sprintf("about %.1f of your %d processor cores", pct/100, cores)
}

func sortedApps(apps []App, less func(a, b App) bool) []App {
	c := append([]App(nil), apps...)
	sort.SliceStable(c, func(i, j int) bool { return less(c[i], c[j]) })
	return c
}

func byMem(a, b App) bool { return a.MemBytes > b.MemBytes }
func byCPU(a, b App) bool { return a.CPUPct > b.CPUPct }
func byIO(a, b App) bool  { return a.IOBps > b.IOBps }

func names(apps []App, n int) string {
	var out []string
	for i := 0; i < len(apps) && i < n; i++ {
		out = append(out, apps[i].Name)
	}
	return strings.Join(out, ", ")
}

// closeAdvice says what to do about one program that is using too much.
func closeAdvice(a App) string {
	switch {
	case a.Hint != "":
		return a.Hint
	case a.System:
		return fmt.Sprintf("%s is part of your system, so don't close it. If it stays high, logging out and back in (or restarting) usually settles it down.", a.Name)
	case a.Kind == "browser":
		return fmt.Sprintf("Close tabs you aren't using, or quit and reopen %s. Browsers hold on to more and more memory the longer they stay open.", a.Name)
	}
	return fmt.Sprintf("If you aren't using %s right now, close it. Quitting and reopening it also frees memory it has been holding on to.", a.Name)
}

// ---------- the checks ----------

func analyzeMemory(s *Snapshot) *Finding {
	if s.MemTotal == 0 {
		return nil
	}
	avail := s.MemAvail
	if avail > s.MemTotal {
		avail = s.MemTotal
	}
	availPct := 100 * float64(avail) / float64(s.MemTotal)
	used := s.MemTotal - avail

	sev := SevOK
	switch {
	case availPct < 8:
		sev = SevBad
	case availPct < 15:
		sev = SevWarn
	}
	// Even with free memory, programs can be stalling while waiting for it.
	if s.MemPSI.OK {
		switch {
		case s.MemPSI.Some >= 25 && sev < SevBad:
			sev = SevBad
		case s.MemPSI.Some >= 10 && sev < SevWarn:
			sev = SevWarn
		}
	}

	f := &Finding{Area: "Memory", Severity: sev, rank: 1}
	usage := fmt.Sprintf("%s of %s in use", fmtBytes(used), fmtBytes(s.MemTotal))
	if sev == SevOK {
		f.Headline = fmt.Sprintf("Memory is fine (%s)", usage)
		return f
	}
	switch {
	case availPct < 8:
		f.Headline = "Your memory is almost full (" + usage + ")"
	case availPct < 15:
		f.Headline = "Your memory is getting full (" + usage + ")"
	default:
		f.Headline = "Programs are stalling while they wait for memory (" + usage + ")"
	}
	f.Cause = "you're running out of memory"

	apps := sortedApps(s.Apps, byMem)
	if len(apps) > 0 && apps[0].MemBytes > 0 {
		top := apps[0]
		share := 100 * float64(top.MemBytes) / float64(s.MemTotal)
		line := fmt.Sprintf("%s is using %s (%.0f%% of all your memory)", top.Name, fmtBytes(top.MemBytes), share)
		if top.Procs > 1 {
			line += fmt.Sprintf(", spread over %d processes", top.Procs)
		}
		if top.Tabs > 0 {
			line += fmt.Sprintf(" (roughly %d tabs)", top.Tabs)
		}
		f.Details = append(f.Details, line+".")
		if len(apps) > 2 {
			f.Details = append(f.Details, fmt.Sprintf("Next biggest: %s (%s), %s (%s).",
				apps[1].Name, fmtBytes(apps[1].MemBytes), apps[2].Name, fmtBytes(apps[2].MemBytes)))
		}
		if share >= 20 {
			f.Cause += ", mostly because of " + top.Name
			f.Culprit = top.Name
			f.Fix = closeAdvice(top)
		}
	}
	if f.Fix == "" {
		f.Fix = "No single program is to blame; many add up together. Closing a few you don't need will help."
	}

	if swapUsed := s.SwapTotal - s.SwapFree; s.SwapTotal > 0 && swapUsed >= 256<<20 {
		f.Details = append(f.Details, fmt.Sprintf("Your computer has started using the disk as backup memory (%s so far). The disk is far slower than real memory, which is why everything feels sticky.", fmtBytes(swapUsed)))
	} else if s.SwapTotal == 0 && sev == SevBad {
		f.Details = append(f.Details, "There is no backup memory (swap) set up, so when memory runs out, programs can freeze or get shut down.")
	}
	if other := otherMemory(s); other >= 2<<30 && float64(other) >= 0.25*float64(used) {
		f.Details = append(f.Details, fmt.Sprintf("About %s of the memory in use isn't tied to any one program. %s", fmtBytes(other), otherMemoryNote(s)))
	}
	return f
}

func analyzeCPU(s *Snapshot) *Finding {
	busy := s.CPUBusyPct
	sev := SevOK
	switch {
	case busy >= 90:
		sev = SevBad
	case busy >= 70:
		sev = SevWarn
	}
	f := &Finding{Area: "Processor", Severity: sev, rank: 2}
	switch sev {
	case SevOK:
		f.Headline = fmt.Sprintf("Processor is fine (%.0f%% busy)", busy)
		return f
	case SevBad:
		f.Headline = fmt.Sprintf("Your processor is maxed out (%.0f%% busy)", busy)
	default:
		f.Headline = fmt.Sprintf("Your processor is very busy (%.0f%% busy)", busy)
	}
	f.Cause = "the processor is overloaded"

	cores := s.Cores
	if cores < 1 {
		cores = 1
	}
	apps := sortedApps(s.Apps, byCPU)
	busyCores := busy / 100 * float64(cores)
	if len(apps) > 0 && apps[0].CPUPct > 0 && busyCores > 0 && (apps[0].CPUPct/100)/busyCores >= 0.3 {
		top := apps[0]
		f.Details = append(f.Details, fmt.Sprintf("%s is using %s.", top.Name, describeCPU(top.CPUPct, cores)))
		var others []App
		for _, a := range apps[1:] {
			if a.CPUPct >= 10 && len(others) < 2 {
				others = append(others, a)
			}
		}
		if len(others) > 0 {
			f.Details = append(f.Details, "Also busy: "+names(others, 2)+".")
		}
		f.Cause += ", mostly because of " + top.Name
		f.Culprit = top.Name
		switch {
		case top.Hint != "":
			f.Fix = top.Hint
		case top.Kind == "browser":
			f.Fix = "Look for a tab that is playing video, running a web app or loaded with ads. Closing or reloading it usually calms things down."
		case top.System:
			f.Fix = closeAdvice(top)
		default:
			f.Fix = fmt.Sprintf("If you aren't using %s, close it. If it's something you started (a build, a video export), it may just need time to finish.", top.Name)
		}
	} else if len(apps) > 0 {
		f.Details = append(f.Details, "No single program stands out. The work is spread across many, mostly: "+names(apps, 3)+".")
		f.Fix = "Close a few programs you aren't using. If it only happens at certain moments, run `whyslow --watch` and catch it live."
	}
	return f
}

func analyzeDiskSpeed(s *Snapshot) *Finding {
	sev := SevOK
	switch {
	case s.IOWaitPct >= 40:
		sev = SevBad
	case s.IOWaitPct >= 15:
		sev = SevWarn
	}
	if s.IOPSI.OK {
		switch {
		case s.IOPSI.Full >= 20 && sev < SevBad:
			sev = SevBad
		case s.IOPSI.Full >= 8 && sev < SevWarn:
			sev = SevWarn
		}
	}
	f := &Finding{Area: "Disk speed", Severity: sev, rank: 3}
	switch sev {
	case SevOK:
		f.Headline = "Disk speed is fine (nothing is waiting on the disk)"
		return f
	case SevBad:
		f.Headline = "Your disk can't keep up"
	default:
		f.Headline = "Your disk is slowing things down"
	}
	f.Cause = "the disk can't keep up"

	if s.IOWaitPct >= 10 {
		f.Details = append(f.Details, fmt.Sprintf("Your processor is spending %.0f%% of its time just waiting for the disk.", s.IOWaitPct))
	}
	apps := sortedApps(s.Apps, byIO)
	const loud = 2 << 20 // 2 MB per second
	if len(apps) > 0 && apps[0].IOBps >= loud {
		top := apps[0]
		f.Details = append(f.Details, fmt.Sprintf("%s is reading and writing about %s per second.", top.Name, fmtBytes(uint64(top.IOBps))))
		f.Cause += ", mostly because of " + top.Name
		f.Culprit = top.Name
		f.Fix = fmt.Sprintf("Wait for %s to finish (copying, updating and indexing all hammer the disk), or close it if you don't need it.", top.Name)
		if top.Hint != "" {
			f.Fix = top.Hint
		}
	} else {
		f.Details = append(f.Details, "Something is working the disk hard, but it may be a system service I can't see without extra permission. Try running `"+sudoCommand()+"` to see which one.")
	}
	if len(s.SpinningDisks) > 0 {
		f.Details = append(f.Details, fmt.Sprintf("This computer has a spinning hard drive (%s), which is much slower than an SSD.", strings.Join(s.SpinningDisks, ", ")))
		if f.Fix == "" {
			f.Fix = "Switching to an SSD is the biggest speed-up you can make."
		} else {
			f.Fix += " If it's like this all the time, switching to an SSD is the biggest speed-up you can make."
		}
	}
	return f
}

func analyzeHeat(s *Snapshot) *Finding {
	if s.MaxTempC <= 0 {
		return nil
	}
	sev := SevOK
	switch {
	case s.MaxTempC >= 95:
		sev = SevBad
	case s.MaxTempC >= 88:
		sev = SevWarn
	}
	f := &Finding{Area: "Temperature", Severity: sev, rank: 4}
	if sev == SevOK {
		f.Headline = fmt.Sprintf("Temperature is fine (%.0f°C)", s.MaxTempC)
		return f
	}
	f.Headline = fmt.Sprintf("Your computer is running hot (%.0f°C)", s.MaxTempC)
	f.Cause = "the computer is overheating"
	f.Details = []string{"When a processor gets this hot it may slow itself down on purpose to cool off, and that feels like lag."}
	f.Fix = "Make sure the vents aren't blocked (avoid using it on a bed or sofa). If it's several years old, dust inside the fan is a common cause. Closing heavy programs helps it cool down too."
	return f
}

func analyzeSpace(s *Snapshot) *Finding {
	if len(s.Disks) == 0 {
		return nil
	}
	worst := -1
	worstPct := 101.0
	for i, d := range s.Disks {
		if d.TotalBytes == 0 {
			continue
		}
		if p := 100 * float64(d.FreeBytes) / float64(d.TotalBytes); p < worstPct {
			worst, worstPct = i, p
		}
	}
	if worst < 0 {
		return nil
	}
	d := s.Disks[worst]
	const gb = 1 << 30
	sev := SevOK
	switch {
	case worstPct < 5 || d.FreeBytes < 2*gb:
		sev = SevBad
	case worstPct < 10 || d.FreeBytes < 5*gb:
		sev = SevWarn
	}
	f := &Finding{Area: "Disk space", Severity: sev, rank: 5}
	switch sev {
	case SevOK:
		f.Headline = fmt.Sprintf("Disk space is fine (%s free on %s)", fmtBytes(d.FreeBytes), d.Mount)
		return f
	case SevBad:
		f.Headline = fmt.Sprintf("Your disk is almost full (only %s free on %s)", fmtBytes(d.FreeBytes), d.Mount)
		f.Cause = "your disk is almost full"
	default:
		f.Headline = fmt.Sprintf("Your disk is running low on space (%s free on %s)", fmtBytes(d.FreeBytes), d.Mount)
		f.Cause = "your disk is running low on space"
	}
	f.Details = []string{"Linux needs some free space to work smoothly. When a disk is nearly full, programs can't save temporary files and everything gets slower."}
	f.Fix = "Delete what you don't need: old downloads, big videos, unused apps. To see what is taking the space, run: du -h --max-depth=1 ~ | sort -h"
	return f
}

func analyzeUptime(s *Snapshot) *Finding {
	if s.UptimeDays < 14 {
		return nil
	}
	return &Finding{
		Area:     "Uptime",
		Severity: SevNotice,
		rank:     20,
		Headline: fmt.Sprintf("Your computer hasn't been restarted in %.0f days", s.UptimeDays),
		Details:  []string{"Over time some programs slowly leak memory, and updates wait for a restart to finish."},
		Fix:      "Save your work and restart when it suits you.",
	}
}

// exePath is where this program is installed. It is a variable so tests can change it.
var exePath = func() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}()

// shellQuote wraps a path in quotes only if it needs them (spaces, etc.).
func shellQuote(s string) string {
	if !strings.ContainsAny(s, " \t'\"$`\\&;|<>()*?[]{}!#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sudoCommand returns a command that really works for running whyslow with
// sudo. sudo only searches a few system folders and NOT ~/.local/bin, so if
// whyslow is installed anywhere else, plain `sudo whyslow` would say
// "command not found". In that case we give the full path instead.
func sudoCommand() string {
	if exePath == "" {
		return "sudo whyslow"
	}
	switch filepath.Dir(exePath) {
	case "/usr/local/bin", "/usr/bin", "/bin", "/usr/local/sbin", "/usr/sbin", "/sbin":
		if filepath.Base(exePath) == "whyslow" {
			return "sudo whyslow"
		}
	}
	return "sudo " + shellQuote(exePath)
}
