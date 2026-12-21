//go:build linux

package main

// laptop.go looks at things that make a laptop slow even when no program is
// to blame: the processor slowing itself down because it is hot, a
// power-saver mode, or running on battery. It only reads files under /sys.
//
// Every reader takes the folder to read from ("/sys" in real use), so the
// tests can point it at a made-up folder.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func trimFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// readThrottleCount adds up how many times the processor cores have slowed
// themselves down because of heat since the computer started. Comparing two
// readings shows whether it happened during the check.
func readThrottleCount(root string) uint64 {
	files, _ := filepath.Glob(filepath.Join(root, "devices/system/cpu/cpu[0-9]*/thermal_throttle/core_throttle_count"))
	var total uint64
	for _, f := range files {
		n, _ := strconv.ParseUint(trimFile(f), 10, 64)
		total += n
	}
	return total
}

// readCPUFreq returns the average current and the average top speed of the
// processor cores, in MHz. Both are 0 if the computer doesn't report them.
func readCPUFreq(root string) (cur, max float64) {
	curs, _ := filepath.Glob(filepath.Join(root, "devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq"))
	var sumCur, sumMax float64
	n := 0
	for _, c := range curs {
		cv, err1 := strconv.ParseFloat(trimFile(c), 64)
		mv, err2 := strconv.ParseFloat(trimFile(filepath.Join(filepath.Dir(c), "cpuinfo_max_freq")), 64)
		if err1 != nil || err2 != nil || cv <= 0 || mv <= 0 {
			continue
		}
		sumCur += cv
		sumMax += mv
		n++
	}
	if n == 0 {
		return 0, 0
	}
	return sumCur / float64(n) / 1000, sumMax / float64(n) / 1000 // kHz to MHz
}

// readPowerProfile returns the laptop's power mode, such as "low-power",
// "balanced" or "performance", or "" if the computer doesn't say.
func readPowerProfile(root string) string {
	return trimFile(filepath.Join(root, "firmware/acpi/platform_profile"))
}

// readBattery says whether the laptop is running on battery, and how full it is.
func readBattery(root string) (onBattery bool, pct int) {
	pct = -1
	bats, _ := filepath.Glob(filepath.Join(root, "class/power_supply/BAT*"))
	for _, b := range bats {
		if trimFile(filepath.Join(b, "status")) == "Discharging" {
			onBattery = true
		}
		if p, err := strconv.Atoi(trimFile(filepath.Join(b, "capacity"))); err == nil && pct < 0 {
			pct = p
		}
	}
	return onBattery, pct
}

func ghz(mhz float64) string { return fmt.Sprintf("%.1f GHz", mhz/1000) }

func isSaverProfile(p string) bool {
	return p == "low-power" || p == "quiet" || p == "cool"
}

// analyzeSpeed checks whether the processor is being held back.
func analyzeSpeed(s *Snapshot) *Finding {
	haveFreq := s.FreqMaxMHz > 0
	if !haveFreq && s.PowerProfile == "" && s.ThrottleEvents == 0 {
		return nil // this computer doesn't report anything we can use
	}
	busy := s.CPUBusyPct
	saver := isSaverProfile(s.PowerProfile)
	var pct float64
	if haveFreq {
		pct = 100 * s.FreqMHz / s.FreqMaxMHz
	}

	f := &Finding{Area: "Processor speed", rank: 2}
	switch {
	case s.ThrottleEvents > 0:
		f.Severity = SevWarn
		f.Headline = "Your processor is slowing itself down because it is too hot"
		f.Cause = "the processor is too hot and is slowing itself down"
		f.Details = []string{fmt.Sprintf("It had to cut its speed %d times in the last %.0f seconds to cool off.", s.ThrottleEvents, s.SampleSeconds)}
		f.Fix = "Make sure the vents aren't blocked (avoid using it on a bed or sofa) and that the fan is spinning. If it's several years old, dust inside is a common cause. Closing heavy programs helps it cool down too."

	case saver && busy >= 60:
		f.Severity = SevWarn
		f.Headline = fmt.Sprintf("Your laptop is in %s mode, which holds back its speed", s.PowerProfile)
		f.Cause = "the laptop is in power-saver mode, which limits how fast it can go"
		f.Details = []string{"Power-saver mode keeps the processor slow on purpose to save battery."}
		f.Fix = "Switch to Balanced or Performance mode in your system's power settings, or run: powerprofilesctl set balanced"

	case haveFreq && busy >= 70 && pct < 40:
		f.Severity = SevWarn
		f.Headline = fmt.Sprintf("Your processor is running well below its top speed (%s of %s)", ghz(s.FreqMHz), ghz(s.FreqMaxMHz))
		f.Cause = "the processor is running far below its top speed"
		f.Details = []string{"On a laptop this is usually caused by power-saver mode, heat, or running on battery."}
		f.Fix = "Check your power mode in the system settings and make sure the vents are clear."
		if s.OnBattery {
			f.Details = append(f.Details, "You are running on battery, and plugging in the charger often lets the processor run faster.")
		}

	case saver:
		f.Severity = SevNotice
		f.Headline = fmt.Sprintf("Your laptop is in %s mode", s.PowerProfile)
		f.Details = []string{"It holds back the processor's speed to save battery."}
		f.Fix = "If it ever feels slow, switch to Balanced mode in your power settings."

	default:
		f.Severity = SevOK
		switch {
		case haveFreq:
			f.Headline = fmt.Sprintf("Processor speed is fine (%s of %s)", ghz(s.FreqMHz), ghz(s.FreqMaxMHz))
		default:
			f.Headline = "Processor speed is fine (power mode: " + s.PowerProfile + ")"
		}
	}
	return f
}
