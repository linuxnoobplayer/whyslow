//go:build linux

// whyslow tells you, in plain words, why your Linux computer is slow.
//
// Instead of showing a wall of numbers like top or htop, it reads the same
// numbers from /proc, decides what they mean, and says things like
// "Google Chrome is using 3.1 GB, close some tabs".
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const version = "0.4.0"

const usageText = `whyslow - tells you, in plain words, why your computer is slow

Usage:
  whyslow [options]

With no options it checks for 2 seconds and shows only the cause of any
slowness, or tells you everything looks normal.

Options:
  -l, --live       live mode: keeps checking, with an animated screen
                   (Ctrl+C to quit)
  -d, --details    show every number, plus the programs using the most
      --top N      how many programs to list per table (default 5)
      --fix        offer to close the program causing the slowness. It
                   always asks first, and refuses system programs, other
                   users' programs, terminals and shells
      --notify     keep watching quietly and show a desktop notification when
                   something slows your computer down (Ctrl+C to stop)
      --every S    seconds between checks in --notify mode (default 30)
      --sample S   seconds to watch for each check (default 2)
      --json       print the raw results as JSON, for scripts
      --no-color   turn off colors (NO_COLOR is also respected)
      --version    print the version
`

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	fmt.Fprintf(os.Stderr, "\nTip: to also see which system services are using the disk, run:\n  %s\n", sudoCommand())
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// termWidth asks the terminal how many columns wide it is.
func termWidth() int {
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 || ws.Col == 0 {
		return 80
	}
	return int(ws.Col)
}

// hasUnicode guesses from the locale whether the terminal can show ● and ✓.
func hasUnicode() bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(k); v != "" {
			v = strings.ToLower(v)
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}

func main() {
	var (
		live, details, asJSON, noColor, showVersion, fix bool
		sample                                           float64
		top                                              int
	)
	var notify bool
	var every float64
	flag.BoolVar(&notify, "notify", false, "")
	flag.Float64Var(&every, "every", 30, "")
	flag.BoolVar(&live, "live", false, "")
	flag.BoolVar(&live, "l", false, "")
	flag.BoolVar(&live, "watch", false, "") // the old name still works
	flag.BoolVar(&live, "w", false, "")
	flag.BoolVar(&details, "details", false, "")
	flag.BoolVar(&details, "d", false, "")
	flag.BoolVar(&fix, "fix", false, "")
	flag.BoolVar(&asJSON, "json", false, "")
	flag.BoolVar(&noColor, "no-color", false, "")
	flag.BoolVar(&showVersion, "version", false, "")
	flag.Float64Var(&sample, "sample", 2, "")
	flag.IntVar(&top, "top", 5, "")
	flag.Usage = usage
	flag.Parse()

	if showVersion {
		fmt.Println("whyslow", version)
		return
	}
	if live && asJSON {
		fmt.Fprintln(os.Stderr, "whyslow: --live and --json can't be used together")
		os.Exit(2)
	}
	if fix && (live || asJSON || details) {
		fmt.Fprintln(os.Stderr, "whyslow: --fix can't be combined with --live, --json or --details")
		os.Exit(2)
	}
	if notify && (live || asJSON || details || fix) {
		fmt.Fprintln(os.Stderr, "whyslow: --notify can't be combined with --live, --json, --details or --fix")
		os.Exit(2)
	}
	sample = max(0.5, min(sample, 30))
	interval := time.Duration(sample * float64(time.Second))

	stdoutTTY := isTTY(os.Stdout)
	opts := renderOpts{
		color:   stdoutTTY && !noColor && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb",
		unicode: hasUnicode(),
		top:     top,
	}
	width := func() int {
		w := 80
		if stdoutTTY {
			w = termWidth()
		}
		return max(40, min(w, 100))
	}

	if notify {
		runNotify(interval, time.Duration(max(5.0, every)*float64(time.Second)), os.Stdout)
		return
	}

	if live {
		runLive(interval, opts, width)
		return
	}

	// One-off check.
	progress := isTTY(os.Stderr) && !asJSON
	if progress {
		fmt.Fprintf(os.Stderr, "Checking your computer for %gs...", sample)
	}
	snap, err := collect(interval)
	if progress {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "whyslow:", err)
		os.Exit(1)
	}
	findings := analyze(snap)

	switch {
	case fix:
		opts.width = width()
		os.Exit(runFix(snap, findings, opts, bufio.NewReader(os.Stdin), os.Stdout, isTTY(os.Stdin) && stdoutTTY))
	case asJSON:
		short, _ := verdict(findings)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(struct {
			Summary  string    `json:"summary"`
			Findings []Finding `json:"findings"`
			Snapshot *Snapshot `json:"snapshot"`
		}{short, findings, snap})
	case details:
		opts.width = width()
		fmt.Print(renderDetails(snap, findings, opts))
	default:
		opts.width = width()
		fmt.Print(renderQuick(snap, findings, opts))
	}
}

// runLive keeps checking in the background and redraws the screen about ten
// times a second, so the spinner and progress bar show that it is working.
func runLive(interval time.Duration, opts renderOpts, width func() int) {
	const hideCursor, showCursor = "\033[?25l", "\033[?25h"
	fmt.Print(hideCursor + "\033[2J")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		fmt.Print(showCursor + "\n")
		os.Exit(0)
	}()

	snaps := make(chan *Snapshot, 1)
	errs := make(chan error, 1)
	go func() {
		for {
			s, err := collect(interval)
			if err != nil {
				errs <- err
				return
			}
			snaps <- s
		}
	}()

	var (
		cur      *Snapshot
		findings []Finding
		hist     = &history{}
		lastDone = time.Now()
		frame    int
		tick     = time.NewTicker(100 * time.Millisecond)
	)
	defer tick.Stop()

	for {
		select {
		case s := <-snaps:
			cur, findings, lastDone = s, analyze(s), time.Now()
			hist.add(s)
		case err := <-errs:
			fmt.Print(showCursor)
			fmt.Fprintln(os.Stderr, "whyslow:", err)
			os.Exit(1)
		case <-tick.C:
			frame++
		}
		o := opts
		o.width = width()
		progress := float64(time.Since(lastDone)) / float64(interval)
		text := renderLive(cur, findings, hist, frame, progress, o)
		// Redraw from the top-left, clearing the end of each line, so the
		// screen updates without flickering.
		text = strings.ReplaceAll(text, "\n", "\033[K\n")
		fmt.Print("\033[H" + text + "\033[J")
	}
}
