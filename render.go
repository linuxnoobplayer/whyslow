//go:build linux

package main

// render.go turns findings into text for the terminal. There are three
// screens:
//
//	renderQuick   the default: only the cause, or "everything looks normal"
//	renderLive    an animated dashboard that keeps updating
//	renderDetails every number, plus the programs using the most of each
//
// All of them wrap to the window width, use color when allowed, and fall
// back to plain ASCII on terminals that can't show symbols like ● and ✓.

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type renderOpts struct {
	color   bool
	unicode bool
	width   int
	top     int // rows per table in --details
}

type glyphs struct {
	dot, tick, note, arrow, sep string
	full, empty                 string   // meter bars
	pOn, pOff                   string   // sampling progress bar
	spark                       []string // tiny graphs, low to high
	spin                        []string // spinner frames
}

func glyphsFor(unicode bool) glyphs {
	if unicode {
		return glyphs{
			dot: "●", tick: "✓", note: "•", arrow: "→", sep: "·",
			full: "█", empty: "░", pOn: "▰", pOff: "▱",
			spark: strings.Split("▁▂▃▄▅▆▇█", ""),
			spin:  strings.Split("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏", ""),
		}
	}
	return glyphs{
		dot: "*", tick: "ok", note: "-", arrow: "->", sep: "|",
		full: "#", empty: "-", pOn: "#", pOff: ".",
		spark: strings.Split("._-=+*#%", ""),
		spin:  strings.Split(`|/-\`, ""),
	}
}

type renderer struct {
	renderOpts
	g glyphs
	b strings.Builder
}

func newRenderer(o renderOpts) *renderer {
	if o.width < 40 {
		o.width = 80
	}
	return &renderer{renderOpts: o, g: glyphsFor(o.unicode)}
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// wrap breaks text into lines no longer than width characters.
func wrap(s string, width int) []string {
	if width < 20 {
		width = 20
	}
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		switch {
		case cur == "":
			cur = w
		case runeLen(cur)+1+runeLen(w) > width:
			lines = append(lines, cur)
			cur = w
		default:
			cur += " " + w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	return lines
}

// sty wraps text in an ANSI color code (or leaves it alone with no color).
func (r *renderer) sty(code, s string) string {
	if !r.color || code == "" {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

// clean swaps fancy characters for plain ones on non-unicode terminals.
func (r *renderer) clean(s string) string {
	if r.unicode {
		return s
	}
	return strings.NewReplacer("°C", " C", "—", "-", "·", "|", "…", "...", "’", "'").Replace(s)
}

func (r *renderer) line(s string) {
	r.b.WriteString(s)
	r.b.WriteByte('\n')
}

func (r *renderer) blank() { r.b.WriteByte('\n') }

// para prints text wrapped to the window, with an optional bullet on the
// first line and everything after it lined up underneath.
func (r *renderer) para(indent int, bullet, bulletStyle, text, textStyle string) {
	bullet, text = r.clean(bullet), r.clean(text)
	lines := wrap(text, r.width-indent-runeLen(bullet))
	pad := strings.Repeat(" ", indent)
	cont := pad + strings.Repeat(" ", runeLen(bullet))
	for i, ln := range lines {
		if i == 0 {
			r.line(pad + r.sty(bulletStyle, bullet) + r.sty(textStyle, ln))
		} else {
			r.line(cont + r.sty(textStyle, ln))
		}
	}
}

func sevStyle(s Severity) string {
	switch s {
	case SevBad:
		return "1;31" // bold red
	case SevWarn:
		return "1;33" // bold yellow
	case SevNotice:
		return "36" // cyan
	}
	return "32" // green
}

func trunc(s string, n int) string {
	if runeLen(s) <= n {
		return s
	}
	rs := []rune(s)
	return string(rs[:n-1]) + "~"
}

func areaOf(fs []Finding, area string) *Finding {
	for i := range fs {
		if fs[i].Area == area {
			return &fs[i]
		}
	}
	return nil
}

func sevOfArea(fs []Finding, area string) Severity {
	if f := areaOf(fs, area); f != nil {
		return f.Severity
	}
	return SevOK
}

// problemBlock prints one problem: what it is, the cause, and what to do.
func (r *renderer) problemBlock(f Finding, maxDetails int) {
	r.para(2, r.g.dot+" ", sevStyle(f.Severity), f.Headline, "1")
	for i, d := range f.Details {
		if i >= maxDetails {
			break
		}
		r.para(4, "", "", d, "")
	}
	if f.Fix != "" {
		r.para(4, r.g.arrow+" What to do: ", "1;36", f.Fix, "")
	}
}

func usedMem(s *Snapshot) uint64 {
	return s.MemTotal - min(s.MemAvail, s.MemTotal)
}

// parts prints items separated by a divider, starting a new line between
// items (never in the middle of one) when the window is too narrow.
func (r *renderer) parts(indent int, items []string) {
	pad := strings.Repeat(" ", indent)
	sep := " " + r.g.sep + " "
	cur := ""
	for _, it := range items {
		it = r.clean(it)
		switch {
		case cur == "":
			cur = it
		case indent+runeLen(cur)+runeLen(sep)+runeLen(it) > r.width:
			r.line(pad + cur)
			cur = it
		default:
			cur += sep + it
		}
	}
	if cur != "" {
		r.line(pad + cur)
	}
}

// specsParts is the short summary shown when everything is fine.
func specsParts(s *Snapshot) []string {
	var parts []string
	if s.MemTotal > 0 {
		parts = append(parts, fmt.Sprintf("Memory %s of %s used", fmtBytes(usedMem(s)), fmtBytes(s.MemTotal)))
	}
	parts = append(parts, fmt.Sprintf("Processor %.0f%% busy", s.CPUBusyPct))
	parts = append(parts, "Disk fine")
	if s.MaxTempC > 0 {
		parts = append(parts, fmt.Sprintf("%.0f°C", s.MaxTempC))
	}
	if len(s.Disks) > 0 {
		parts = append(parts, fmtBytes(s.Disks[0].FreeBytes)+" free")
	}
	return parts
}

// ---------- 1. quick (the default) ----------

func renderQuick(s *Snapshot, fs []Finding, o renderOpts) string {
	r := newRenderer(o)
	r.line(r.sty("1", "whyslow") + r.sty("2", r.clean(fmt.Sprintf(" %s watched for %.0fs", r.g.sep, s.SampleSeconds))))
	r.blank()

	var problems, notices []Finding
	for _, f := range fs {
		switch {
		case f.Severity >= SevWarn:
			problems = append(problems, f)
		case f.Severity == SevNotice:
			notices = append(notices, f)
		}
	}

	if len(problems) == 0 {
		r.para(2, r.g.tick+" ", "1;32", "Everything looks normal", "1;32")
		r.parts(4, specsParts(s))
		if len(notices) > 0 {
			r.blank()
			r.line(r.sty("1", "Heads-up"))
			for i, n := range notices {
				if i == 2 {
					break // at most two, so a normal day stays quiet
				}
				r.para(2, r.g.note+" ", "36", n.Headline+".", "")
				if n.Fix != "" {
					r.para(4, "", "", n.Fix, "2")
				}
			}
		}
		r.blank()
		r.para(0, "", "", "Still feels slow? Run `whyslow --live`, then use your computer as normal.", "2")
		return r.b.String()
	}

	r.problemBlock(problems[0], 2)
	if len(problems) > 1 {
		var areas []string
		for _, p := range problems[1:] {
			areas = append(areas, strings.ToLower(p.Area))
		}
		r.blank()
		r.para(2, "", "", "Also worth a look: "+strings.Join(areas, ", ")+".", "")
	}
	r.blank()
	r.para(0, "", "", "Want every number? Run `whyslow --details`.", "2")
	return r.b.String()
}

// ---------- 2. details ----------

func (r *renderer) table(title string, header []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	r.line("  " + r.sty("2", title))
	h := fmt.Sprintf("    %-26s", header[0])
	for _, c := range header[1:] {
		h += fmt.Sprintf(" %10s", c)
	}
	r.line(r.sty("2", h))
	for _, row := range rows {
		l := fmt.Sprintf("    %-26s", r.clean(trunc(row[0], 26)))
		for _, c := range row[1:] {
			l += fmt.Sprintf(" %10s", c)
		}
		r.line(l)
	}
	r.blank()
}

func renderDetails(s *Snapshot, fs []Finding, o renderOpts) string {
	r := newRenderer(o)
	n := o.top
	if n < 1 {
		n = 5
	}
	r.line(r.sty("1", "whyslow") + r.sty("2", r.clean(fmt.Sprintf(" %s details %s watched for %.0fs %s %d processor cores",
		r.g.sep, r.g.sep, s.SampleSeconds, r.g.sep, s.Cores))))
	r.blank()

	// head prints a section title with a color that matches how it is doing.
	head := func(title, area string) *Finding {
		f := areaOf(fs, area)
		sev := sevOfArea(fs, area)
		glyph := r.g.tick
		switch {
		case sev >= SevWarn:
			glyph = r.g.dot
		case sev == SevNotice:
			glyph = r.g.note
		}
		r.line(r.sty(sevStyle(sev), glyph) + " " + r.sty("1", title))
		return f
	}
	spec := func(text string) { r.para(2, "", "", text, "") }
	explain := func(f *Finding) {
		if f == nil || f.Severity < SevNotice {
			return
		}
		r.para(2, "", "", f.Headline, sevStyle(f.Severity))
		for _, d := range f.Details {
			r.para(2, "", "", d, "")
		}
		if f.Fix != "" {
			r.para(2, r.g.arrow+" What to do: ", "1;36", f.Fix, "")
		}
	}
	pressure := func(p PSI, what string) {
		if p.OK {
			spec(fmt.Sprintf("Programs were stalled waiting for %s for %.0f%% of the last 10 seconds.", what, p.Some))
		}
	}

	// Memory
	f := head("MEMORY", "Memory")
	if s.MemTotal > 0 {
		avail := min(s.MemAvail, s.MemTotal)
		spec(fmt.Sprintf("%s of %s in use (%.0f%%), %s still available.",
			fmtBytes(usedMem(s)), fmtBytes(s.MemTotal), 100*float64(usedMem(s))/float64(s.MemTotal), fmtBytes(avail)))
		if s.SwapTotal > 0 {
			spec(fmt.Sprintf("Backup memory (swap): %s of %s used.", fmtBytes(s.SwapTotal-min(s.SwapFree, s.SwapTotal)), fmtBytes(s.SwapTotal)))
		} else {
			spec("No backup memory (swap) is set up.")
		}
	}
	if s.MemAccounted > 0 {
		spec(fmt.Sprintf("Programs account for %s of that.", fmtBytes(min(s.MemAccounted, usedMem(s)))))
		if other := otherMemory(s); other >= 512<<20 {
			spec(fmt.Sprintf("%s is not tied to any one program. %s", fmtBytes(other), otherMemoryNote(s)))
		}
	}
	pressure(s.MemPSI, "memory")
	explain(f)
	var rows [][]string
	for _, a := range sortedApps(s.Apps, byMem) {
		if len(rows) == n || a.MemBytes == 0 {
			break
		}
		procs := fmt.Sprintf("%d", a.Procs)
		if a.Tabs > 0 {
			procs += fmt.Sprintf(" (~%d tabs)", a.Tabs)
		}
		share := fmt.Sprintf("%.0f%%", 100*float64(a.MemBytes)/float64(max(s.MemTotal, 1)))
		rows = append(rows, []string{a.Name, fmtBytes(a.MemBytes), share, procs})
	}
	r.table("Biggest memory users", []string{"Program", "Memory", "Share", "Processes"}, rows)
	if len(rows) == 0 {
		r.blank()
	}

	// Processor
	f = head("PROCESSOR", "Processor")
	spec(fmt.Sprintf("%.0f%% busy across %d cores. Average load over the last minute: %.2f.", s.CPUBusyPct, s.Cores, s.Load1))
	pressure(s.CPUPSI, "the processor")
	explain(f)
	rows = nil
	cores := float64(max(s.Cores, 1))
	for _, a := range sortedApps(s.Apps, byCPU) {
		if len(rows) == n || a.CPUPct < 0.5 {
			break
		}
		rows = append(rows, []string{a.Name, fmt.Sprintf("%.1f cores", a.CPUPct/100), fmt.Sprintf("%.0f%%", a.CPUPct/cores), fmt.Sprintf("%d", a.Procs)})
	}
	r.table("Busiest programs", []string{"Program", "Using", "Of total", "Processes"}, rows)
	if len(rows) == 0 {
		r.blank()
	}

	// Processor speed
	if sf := areaOf(fs, "Processor speed"); sf != nil {
		head("PROCESSOR SPEED", "Processor speed")
		if s.FreqMaxMHz > 0 {
			spec(fmt.Sprintf("Running at %s of a possible %s (%.0f%%).", ghz(s.FreqMHz), ghz(s.FreqMaxMHz), 100*s.FreqMHz/s.FreqMaxMHz))
		}
		if s.PowerProfile != "" {
			spec("Power mode: " + s.PowerProfile + ".")
		}
		if s.BatteryPct >= 0 && (s.OnBattery || s.BatteryPct > 0) {
			state := "plugged in"
			if s.OnBattery {
				state = "on battery"
			}
			spec(fmt.Sprintf("Battery: %d%%, %s.", s.BatteryPct, state))
		}
		spec(fmt.Sprintf("Heat slowdowns during the check: %d.", s.ThrottleEvents))
		explain(sf)
		r.blank()
	}

	// Disk speed
	f = head("DISK SPEED", "Disk speed")
	spec(fmt.Sprintf("The processor spent %.0f%% of its time waiting for the disk.", s.IOWaitPct))
	if len(s.SpinningDisks) > 0 {
		spec("Spinning hard drive found: " + strings.Join(s.SpinningDisks, ", ") + ".")
	}
	pressure(s.IOPSI, "the disk")
	explain(f)
	rows = nil
	for _, a := range sortedApps(s.Apps, byIO) {
		if len(rows) == n || a.IOBps < 100<<10 {
			break
		}
		rows = append(rows, []string{a.Name, fmtBytes(uint64(a.IOBps)) + "/s", fmt.Sprintf("%d", a.Procs)})
	}
	r.table("Most disk activity", []string{"Program", "Read+write", "Processes"}, rows)
	if len(rows) == 0 {
		r.blank()
	}

	// Disk space
	f = head("DISK SPACE", "Disk space")
	for _, d := range s.Disks {
		if d.TotalBytes > 0 {
			spec(fmt.Sprintf("%s: %s free of %s (%.0f%% free).", d.Mount, fmtBytes(d.FreeBytes), fmtBytes(d.TotalBytes), 100*float64(d.FreeBytes)/float64(d.TotalBytes)))
		}
	}
	explain(f)
	r.blank()

	// Temperature and uptime
	f = head("TEMPERATURE", "Temperature")
	if s.MaxTempC > 0 {
		src := ""
		if s.TempSource != "" {
			src = " (sensor: " + s.TempSource + ")"
		}
		spec(fmt.Sprintf("%.0f°C%s.", s.MaxTempC, src))
	} else {
		spec("No temperature sensor could be read.")
	}
	explain(f)
	r.blank()

	f = head("UPTIME", "Uptime")
	spec(fmt.Sprintf("%.1f days since the last restart.", s.UptimeDays))
	if f != nil {
		r.para(2, r.g.arrow+" ", "1;36", f.Fix, "")
	}

	var hints []Finding
	for _, x := range fs {
		if x.Area == hintArea {
			hints = append(hints, x)
		}
	}
	if len(hints) > 0 {
		r.blank()
		r.line(r.sty("36", r.g.note) + " " + r.sty("1", "HEADS-UP"))
		for _, h := range hints {
			r.para(2, "", "", h.Headline+".", "")
			if h.Fix != "" {
				r.para(2, r.g.arrow+" ", "1;36", h.Fix, "")
			}
		}
	}
	return r.b.String()
}

// ---------- 3. live ----------

const historyLen = 16

// history remembers the last few readings for the little graphs.
type history struct{ cpu, mem []float64 }

func appendCap(xs []float64, v float64) []float64 {
	xs = append(xs, v)
	if len(xs) > historyLen {
		xs = xs[len(xs)-historyLen:]
	}
	return xs
}

func (h *history) add(s *Snapshot) {
	h.cpu = appendCap(h.cpu, s.CPUBusyPct)
	if s.MemTotal > 0 {
		h.mem = appendCap(h.mem, 100*float64(usedMem(s))/float64(s.MemTotal))
	}
}

func (r *renderer) spark(vals []float64, lo, hi float64) string {
	if len(vals) == 0 {
		return ""
	}
	if hi-lo < 1 {
		hi = lo + 1
	}
	var sb strings.Builder
	top := len(r.g.spark) - 1
	for _, v := range vals {
		i := int((v-lo)/(hi-lo)*float64(top) + 0.5)
		sb.WriteString(r.g.spark[max(0, min(i, top))])
	}
	return sb.String()
}

func (r *renderer) meter(label string, pct float64, sev Severity, extra, spark string) {
	barW := 20
	if r.width < 60 {
		barW = 10
	}
	pct = max(0, min(pct, 100))
	filled := int(pct/100*float64(barW) + 0.5)
	bar := strings.Repeat(r.g.full, filled) + strings.Repeat(r.g.empty, barW-filled)
	l := fmt.Sprintf("  %-11s ", label) + r.sty(sevStyle(sev), bar) + fmt.Sprintf(" %3.0f%%", pct)
	if extra != "" {
		l += "  " + extra
	}
	if spark != "" && r.width >= 72 {
		l += "  " + r.sty("2", spark)
	}
	r.line(l)
}

func (r *renderer) kv(label, value string, sev Severity) {
	style := ""
	if sev != SevOK {
		style = sevStyle(sev)
	}
	r.line(fmt.Sprintf("  %-11s ", label) + r.sty(style, r.clean(value)))
}

// renderLive draws one frame of the live screen. frame drives the spinner
// and progress is how far through the current 2-second check we are (0 to 1).
// s is nil until the first check has finished.
func renderLive(s *Snapshot, fs []Finding, h *history, frame int, progress float64, o renderOpts) string {
	r := newRenderer(o)

	spin := r.g.spin[frame%len(r.g.spin)]
	const cells = 8
	on := int(max(0, min(progress, 1))*cells + 0.5)
	bar := strings.Repeat(r.g.pOn, on) + strings.Repeat(r.g.pOff, cells-on)
	left := " " + spin + " whyslow live"
	right := "checking " + bar
	pad := max(1, r.width-runeLen(left)-runeLen(right)-2)
	r.line(" " + r.sty("1;36", spin) + r.sty("1", " whyslow live") + strings.Repeat(" ", pad) + r.sty("2", "checking ") + r.sty("36", bar))
	r.blank()

	if s == nil {
		r.para(2, "", "", "Looking at your computer...", "")
		r.blank()
		r.para(2, "", "", "Ctrl+C to quit", "2")
		return r.b.String()
	}

	// Status: the cause, or "normal".
	var problem *Finding
	for i := range fs {
		if fs[i].Severity >= SevWarn {
			problem = &fs[i]
			break
		}
	}
	if problem == nil {
		r.para(2, r.g.tick+" ", "1;32", "Everything looks normal", "1;32")
		shown := 0
		for _, f := range fs {
			if f.Severity == SevNotice && shown < 2 {
				r.para(2, r.g.note+" ", "36", f.Headline, "")
				shown++
			}
		}
	} else {
		r.problemBlock(*problem, 2)
	}
	r.blank()

	// Meters with tiny history graphs.
	if s.MemTotal > 0 {
		lo, hi := 100.0, 0.0
		for _, v := range h.mem {
			lo, hi = min(lo, v), max(hi, v)
		}
		hi = max(hi, lo+5)
		r.meter("Memory", 100*float64(usedMem(s))/float64(s.MemTotal), sevOfArea(fs, "Memory"),
			fmt.Sprintf("%s / %s", fmtBytes(usedMem(s)), fmtBytes(s.MemTotal)), r.spark(h.mem, lo, hi))
	}
	r.meter("Processor", s.CPUBusyPct, sevOfArea(fs, "Processor"), fmt.Sprintf("%d cores", s.Cores), r.spark(h.cpu, 0, 100))
	r.meter("Disk wait", s.IOWaitPct, sevOfArea(fs, "Disk speed"), "", "")
	if s.MaxTempC > 0 {
		r.kv("Temperature", fmt.Sprintf("%.0f°C", s.MaxTempC), sevOfArea(fs, "Temperature"))
	}
	if len(s.Disks) > 0 {
		r.kv("Disk space", fmt.Sprintf("%s free on %s", fmtBytes(s.Disks[0].FreeBytes), s.Disks[0].Mount), sevOfArea(fs, "Disk space"))
	}
	r.blank()
	r.para(2, "", "", "Ctrl+C to quit", "2")
	return r.b.String()
}
