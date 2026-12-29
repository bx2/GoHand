package cli

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"
)

// iTerm2 shows agent state on the tab through the Program Status Protocol.
// Claude Code and Codex report the same states, and iTerm2 paints working,
// waiting, done, error, background, and idle with the matching subtitle and dot.
var statusOut io.Writer = os.Stdout

var statusSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type statusReport struct {
	enabled                     bool
	started                     bool
	last                        string
	lastTitle                   string
	outcome                     string
	outcomeMsg                  string
	spin                        int
	spinAt                      time.Time
	generatedID, generatedTitle string
}

func itermStatusEnabled() bool {
	if os.Getenv("GOHAND_ITERM_STATUS") == "0" || !term.IsTerminal(int(os.Stdout.Fd())) {
		return false
	}
	return os.Getenv("TERM_PROGRAM") == "iTerm.app" || os.Getenv("LC_TERMINAL") == "iTerm2" || os.Getenv("ITERM_SESSION_ID") != ""
}

func (u *app) startStatus() {
	u.status.enabled = itermStatusEnabled()
	u.status.started = true
	if u.status.enabled {
		u.writeStatus("\x1b[22;0t") // Save the original icon and window titles.
	}
	u.syncStatus(time.Now())
}

func (u *app) stopStatus() {
	if !u.status.started {
		return
	}
	u.status.started = false
	if !u.status.enabled {
		return
	}
	u.writeStatus("\x1b]7501;state=clear\a\x1b]21337;status=;indicator=;status-color=;detail=\a\x1b[23;0t")
	u.status.last, u.status.lastTitle = "", ""
}

func (u *app) noteStatusOutcome(status, msg string) {
	u.status.outcome, u.status.outcomeMsg = status, clipStatus(msg, 180)
}

func (u *app) clearStatusOutcome() {
	u.status.outcome, u.status.outcomeMsg = "", ""
}

func (u *app) syncStatus(now time.Time) {
	if !u.status.enabled || !u.status.started || u.quitting {
		return
	}
	report, title := u.statusView(now)
	if report != u.status.last {
		u.writeStatus(report)
		u.status.last = report
	}
	if title != u.status.lastTitle {
		u.writeStatus("\x1b]0;" + title + "\a")
		u.status.lastTitle = title
	}
}

func (u *app) statusView(now time.Time) (report, title string) {
	folder := printableStatus(filepath.Base(u.opts.dir))
	if folder == "" || folder == "." || folder == string(filepath.Separator) {
		folder = "gohand"
	}
	label := u.s.Title
	if !u.s.Named && u.status.generatedID == u.s.ID && u.status.generatedTitle != "" {
		label = u.status.generatedTitle
	}
	label = clipStatus(printableStatus(label), 60)
	if label == "" {
		label = folder
	}
	title = label + " | " + folder + " (gohand)"
	state, kind, msg := "idle", "", ""
	switch {
	case u.panel != nil:
		state, kind, msg = "blocked", "question", u.panel.Title
	case u.busy() && u.activity == "Waiting for ChatGPT":
		state, kind, msg = "blocked", "auth", "Sign in with ChatGPT"
	case u.busy():
		state, msg = "working", u.activity
		if msg == "" {
			msg = "Working"
		}
		if u.status.spinAt.IsZero() || now.Sub(u.status.spinAt) >= 120*time.Millisecond {
			u.status.spin = (u.status.spin + 1) % len(statusSpinner)
			u.status.spinAt = now
		}
		title = statusSpinner[u.status.spin] + " " + title
	case len(u.agents) > 0 || len(u.jobs) > 0:
		state, msg = "background", "Background work is still running"
	case u.status.outcome != "":
		state, msg = u.status.outcome, u.status.outcomeMsg
	}
	return statusSequence(state, kind, msg), title
}

func statusSequence(state, kind, msg string) string {
	if state == "background" {
		detail := escapeStatus(clipStatus(msg, 180))
		return "\x1b]21337;status=background;indicator=#af5fff;status-color=#af5fff;detail=" + detail + "\a"
	}
	var b strings.Builder
	b.WriteString("\x1b]7501;state=")
	b.WriteString(state)
	b.WriteString(":app=gohand")
	if kind != "" {
		b.WriteString(":kind=")
		b.WriteString(kind)
	}
	if msg = clipStatus(msg, 180); msg != "" {
		b.WriteString(":msg=")
		b.WriteString(base64.RawStdEncoding.EncodeToString([]byte(msg)))
	}
	b.WriteByte('\a')
	return b.String()
}

func (u *app) writeStatus(seq string) {
	if os.Getenv("TMUX") != "" {
		seq = "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	fmt.Fprint(statusOut, seq)
}

func clipStatus(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func printableStatus(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

func escapeStatus(s string) string {
	s = printableStatus(s)
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, ";", `\;`)
}
