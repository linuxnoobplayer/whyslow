//go:build linux

package main

// notify.go is `whyslow --notify`: it keeps checking quietly in the
// foreground and shows a desktop notification when something starts slowing
// your computer down.
//
// It is opt-in, it never installs anything or runs in the background by
// itself, and it is polite: the same problem is announced at most once every
// 30 minutes, and nothing is shown while everything is fine.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type notifier struct {
	last  map[string]time.Time
	every time.Duration
}

func newNotifier(every time.Duration) *notifier {
	return &notifier{last: map[string]time.Time{}, every: every}
}

// decide says whether to show a notification for these findings right now.
func (n *notifier) decide(fs []Finding, now time.Time) (summary, body string, ok bool) {
	var p *Finding
	for i := range fs {
		if fs[i].Severity >= SevWarn {
			p = &fs[i]
			break
		}
	}
	if p == nil {
		return "", "", false
	}
	key := p.Area + "|" + p.Culprit
	if t, seen := n.last[key]; seen && now.Sub(t) < n.every {
		return "", "", false // already told you about this one recently
	}
	n.last[key] = now
	main, _ := verdict(fs)
	body = main
	if p.Fix != "" {
		body += "\n" + p.Fix
	}
	return "Your computer is slow", body, true
}

var errNoNotify = errors.New("notify-send not found")

// escapeMarkup stops program names like "a<b>" from being read as formatting
// by the notification pop-up.
var escapeMarkup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// sendNotification shows a pop-up using notify-send. The words are passed as
// separate arguments (never through a shell), so nothing in a program name
// can run as a command.
func sendNotification(summary, body string) error {
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return errNoNotify
	}
	return exec.Command(path, "-a", "whyslow", "-u", "normal", "--", escapeMarkup(summary), escapeMarkup(body)).Run()
}

func runNotify(interval, every time.Duration, out io.Writer) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintln(out, "whyslow is watching quietly. You'll get a desktop notification if something slows your computer down.")
	fmt.Fprintln(out, "Press Ctrl+C to stop.")
	n := newNotifier(30 * time.Minute)
	warned := false

	for ctx.Err() == nil {
		snap, err := collect(interval)
		if err != nil {
			fmt.Fprintln(os.Stderr, "whyslow:", err)
			os.Exit(1)
		}
		if ctx.Err() != nil {
			break
		}
		if summary, body, ok := n.decide(analyze(snap), time.Now()); ok {
			fmt.Fprintf(out, "%s  %s\n", time.Now().Format("15:04:05"), strings.ReplaceAll(body, "\n", " "))
			if err := sendNotification(summary, body); errors.Is(err, errNoNotify) && !warned {
				fmt.Fprintln(out, "(notify-send isn't installed, so there is no pop-up. Install it with your package manager: libnotify on Fedora and Arch, libnotify-bin on Ubuntu.)")
				warned = true
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
	fmt.Fprintln(out, "Stopped.")
}
