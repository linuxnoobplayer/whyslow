//go:build linux

package main

// hints.go makes the "heads-up" notes: things that aren't slowing your
// computer down yet, but are worth knowing about. Examples are 30 browser
// tabs, a forgotten background server, or a developer tool holding on to
// memory while idle.
//
// Hints are shown in a quiet style, never as a problem, and only a couple
// at a time, so a normal day stays quiet.

import (
	"fmt"
	"strings"
)

const hintArea = "Heads-up"

// otherMemoryNote explains where memory that isn't tied to a program goes.
func otherMemoryNote(s *Snapshot) string {
	var bits []string
	if s.MemShmem >= 256<<20 {
		bits = append(bits, "shared memory and temporary files held in RAM ("+fmtBytes(s.MemShmem)+")")
	}
	if s.MemKernel >= 256<<20 {
		bits = append(bits, "Linux itself ("+fmtBytes(s.MemKernel)+")")
	}
	bits = append(bits, "graphics memory")
	return "This can include " + strings.Join(bits, ", ") + "."
}

// otherMemory is memory in use that none of the programs account for.
func otherMemory(s *Snapshot) uint64 {
	used := usedMem(s)
	if s.MemAccounted == 0 || used <= s.MemAccounted {
		return 0
	}
	return used - s.MemAccounted
}

func howLong(secs float64) string {
	if days := int(secs / 86400); days >= 2 {
		return fmt.Sprintf("%d days", days)
	}
	return fmt.Sprintf("%d hours", int(secs/3600))
}

func analyzeHints(s *Snapshot) []Finding {
	if s.MemTotal == 0 {
		return nil
	}
	var out []Finding
	hint := func(rank int, headline, fix string) {
		out = append(out, Finding{Area: hintArea, Severity: SevNotice, rank: rank, Headline: headline, Fix: fix})
	}
	// When memory is already tight the memory check explains it; hints would repeat it.
	memTight := 100*float64(min(s.MemAvail, s.MemTotal))/float64(s.MemTotal) < 15
	apps := sortedApps(s.Apps, byMem)

	// 1. Lots of browser tabs.
	tabbed := map[string]bool{}
	for _, a := range apps {
		if a.Kind == "browser" && a.Tabs >= 25 {
			tabbed[a.Name] = true
			hint(10, fmt.Sprintf("%s has about %d tabs open (%s)", a.Name, a.Tabs, fmtBytes(a.MemBytes)),
				"Fine for now, but every open tab uses memory, and browsers hold on to more the longer they stay open. Closing tabs you're done with keeps things fast.")
		}
	}

	// 2. Developer tools holding memory while doing nothing.
	devtool := map[string]bool{}
	for _, a := range apps {
		if a.Kind != "devtool" && a.Kind != "models" {
			continue
		}
		devtool[a.Name] = true
		if a.MemBytes >= 500<<20 && a.CPUPct < 2 {
			hint(11, fmt.Sprintf("%s is holding %s while idle", a.Name, fmtBytes(a.MemBytes)), a.Hint)
		}
	}

	// 3. One program using a big share of memory (only the biggest).
	if !memTight {
		for _, a := range apps {
			if a.System || tabbed[a.Name] || devtool[a.Name] {
				continue
			}
			share := 100 * float64(a.MemBytes) / float64(s.MemTotal)
			if share >= 35 && a.MemBytes >= 1536<<20 {
				hint(12, fmt.Sprintf("%s is using %s (%.0f%% of your memory)", a.Name, fmtBytes(a.MemBytes), share),
					"Nothing is wrong yet, but if the computer starts to feel slow, this is the first place to look.")
			}
			break
		}
	}

	// 4. Scripts and servers left running for a day or more.
	var scripts []App
	var scriptMem uint64
	for _, a := range apps {
		if a.Kind == "script" && !a.System && a.AgeSeconds >= 86400 && a.MemBytes >= 300<<20 {
			scripts = append(scripts, a)
			scriptMem += a.MemBytes
		}
	}
	switch len(scripts) {
	case 0:
	case 1:
		a := scripts[0]
		hint(13, fmt.Sprintf("%s has been running for %s and uses %s", a.Name, howLong(a.AgeSeconds), fmtBytes(a.MemBytes)),
			"If you're done with it, close it to free the memory.")
	default:
		var names []string
		for i, a := range scripts {
			if i == 3 {
				break
			}
			names = append(names, a.Name)
		}
		hint(13, fmt.Sprintf("%d scripts or servers have been running for over a day, using %s together: %s",
			len(scripts), fmtBytes(scriptMem), strings.Join(names, ", ")),
			"If you're done with some of them, close them to free the memory.")
	}

	// 5. A big chunk of memory that no program accounts for.
	if other := otherMemory(s); !memTight && other >= 3<<30 && float64(other) >= 0.30*float64(s.MemTotal) {
		hint(14, fmt.Sprintf("About %s of your memory isn't tied to any one program", fmtBytes(other)),
			otherMemoryNote(s)+" That's normal on many systems, but worth knowing if memory ever feels tight.")
	}
	return out
}
