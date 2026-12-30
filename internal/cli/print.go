package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
)

func count(n int) string {
	if n >= 1e6 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func latency(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.2fs", float64(ms)/1000)
}

func cachePercent(r session.ResponseStats) string {
	if !r.CacheReported || r.Input <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", 100*float64(r.Cached)/float64(r.Input))
}

func responseLabel(r session.ResponseStats) string {
	if r == (session.ResponseStats{}) {
		return ""
	}
	var fields []string
	if percent := cachePercent(r); percent != "" {
		fields = append(fields, fmt.Sprintf("%s of %s input tokens cached (%s)", agent.Number(r.Cached), agent.Number(r.Input), percent))
	} else if !r.CacheReported {
		fields = append(fields, "cache not reported")
	}
	if r.FirstTextMS > 0 {
		fields = append(fields, "TTFT "+latency(r.FirstTextMS))
	}
	if r.FirstPreviewMS > 0 {
		fields = append(fields, "TTFP "+latency(r.FirstPreviewMS))
	}
	if r.DurationMS > 0 {
		fields = append(fields, "total "+latency(r.DurationMS))
	}
	if r.Attempts > 1 {
		fields = append(fields, fmt.Sprintf("%d attempts", r.Attempts))
	}
	return strings.Join(fields, " · ")
}

func status(c config.Config, s session.Session) string {
	m := s.State
	cached, cost, used := "", "", count(m.Context)
	if m.Input > 0 {
		if m.MissingCache {
			cached = " (cache total unknown)"
		} else {
			cached = fmt.Sprintf(" (%.0f%% cached)", 100*float64(m.Cached)/float64(m.Input))
		}
		if m.Known {
			cost = " · " + s.Cost()
			if m.Auth == "chatgpt" {
				cost += " at API prices"
			}
		}
	}
	if c.Window > 0 {
		used += fmt.Sprintf("/%s (%.0f%%)", count(c.Window), 100*float64(m.Context)/float64(c.Window))
	}
	label := c.Model + " · " + c.Effort
	if c.Accelerated() {
		label += " · " + c.Speed()
	}
	result := fmt.Sprintf("%s · context %s · session in %s%s out %s%s", label, used, count(m.Input), cached, count(m.Output), cost)
	if last := responseLabel(m.LastResponse); last != "" {
		result += " · last response: " + last
	}
	return result
}

func editNote(d Item) string {
	note := fmt.Sprintf("%d → %d items", d.Int("before"), d.Int("after"))
	if n := d.Int("tokens_before"); n > 0 {
		k := d.Int("tokens_after_est")
		note = fmt.Sprintf("%s → ≈%s tokens (%+.0f%%)", count(n), count(k), float64(100*(k-n))/float64(n))
	}
	if change := d.Int("images_after") - d.Int("images_before"); change != 0 {
		note += fmt.Sprintf(" · %+d image", change)
		if change != 1 && change != -1 {
			note += "s"
		}
	}
	return note
}

func jsonEvent(kind string, d Item) { fmt.Println(obj.Compact(d.With(Item{"type": kind}))) }
func jsonListener(kind string, d Item) {
	switch kind {
	case "text", "reasoning":
		d = d.Pick("delta")
	case "tool_start":
		d = d.Pick("name", "args")
	case "tool_end":
		d = d.Pick("name", "result", "results", "job_id")
	case "job_start", "job_end", "agent_progress", "model_call", "context_edit", "retry", "transport_fallback", "compaction_start", "compaction", "compaction_failed":
	default:
		return
	}
	jsonEvent(kind, d)
}

func bashHeader(args Item) string {
	lines := strings.Split(strings.TrimSpace(safe(args.String("command"))), "\n")
	header := "$ " + lines[0]
	if n := len(lines) - 1; n > 0 {
		header += fmt.Sprintf(" +%d line", n)
		if n != 1 {
			header += "s"
		}
	}
	if n := args.Number("timeout_s"); n > 0 {
		header += fmt.Sprintf(" · timeout %.0fs", n)
	}
	return header
}

func agentStatus(d Item) string {
	label := d.String("status")
	if label == "running" && d.String("activity") != "" {
		label = d.String("activity")
	}
	u := d.Get("usage")
	if n := u.Int("input_tokens") + u.Int("output_tokens"); n > 0 {
		label += " · " + count(n) + " tokens"
	}
	return label
}

func agentHeading(d Item) string {
	return "Agent " + d.String("id") + " · " + agentStatus(d)
}

func agentLine(d Item) string {
	line := agentHeading(d) + " · " + d.String("task")
	return strings.Join(strings.Fields(safe(line)), " ")
}

func plainActivity() func(string, Item) {
	printed := false
	return func(kind string, d Item) {
		var line string
		switch kind {
		case "job_start":
			line = fmt.Sprintf(" ├─ Job %s started · %s", d.String("job_id"), d.String("agent_id"))
		case "job_end":
			line = fmt.Sprintf(" ├─ Job %s finished · %s\n │    %s", d.String("job_id"), d.String("agent_id"), strings.ReplaceAll(d.String("result"), "\n", "\n │    "))
		case "agent_progress":
			if d["status"] != "running" || d["activity"] == "Starting" {
				line = " ├─ " + agentLine(d)
			}
		case "assistant":
			line = " ├─ " + d.String("text")
		case "done":
			if printed {
				fmt.Fprintln(os.Stderr)
			}
		case "tool_start":
			switch d.String("name") {
			case "bash":
				line = " ├─ " + bashHeader(d.Get("args"))
			case "parallel":
				line = " ├─ Parallel"
				for i, command := range d.Get("args").Objects("commands") {
					line += fmt.Sprintf("\n │    [%d] %s", i+1, bashHeader(command))
				}
			default:
				line = fmt.Sprintf(" ├─ %s(%s)", d.String("name"), obj.Spaced(d.Get("args")))
			}
		case "tool_end":
			if d["job_id"] != nil {
				break
			}
			if results := d.Objects("results"); len(results) > 0 {
				var lines []string
				for i, out := range results {
					body, state, ok := shell.Parts(out.String("result"))
					if !ok && body != "" {
						state += " · " + obj.Clip(body, 200)
					}
					lines = append(lines, fmt.Sprintf(" │    [%d] %s", i+1, state))
				}
				line = strings.Join(lines, "\n")
				break
			}
			body, status, ok := shell.Parts(d.String("result"))
			if d.String("name") != "bash" {
				ok = true
			}
			lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
			if body == "" {
				lines = []string{"(no output)"}
			}
			if len(lines) > 6 {
				lines = append(append(lines[:3:3], fmt.Sprintf("… +%d lines", len(lines)-5)), lines[len(lines)-2:]...)
			}
			if !ok {
				lines = append(lines, status)
			}
			line = " │    " + strings.Join(lines, "\n │    ")
		case "retry", "transport_fallback":
			line = d.String("reason")
		case "context_edit":
			line = " ◆ The model edited its own context · " + editNote(d)
		case "compaction_start":
			line = "Summarizing earlier messages…"
			if d.String("method") == "trim" {
				line = "Trimming older tool results…"
			}
		case "compaction_failed":
			verb := "summarize"
			if d.String("method") == "trim" {
				verb = "trim"
			}
			line = "Could not " + verb + ": " + d.String("error")
		case "compaction":
			label := "Summarized earlier messages"
			if d.String("method") == "trim" {
				label = "Trimmed older tool results"
			}
			line = label + " · " + count(d.Int("tokens_before")) + " → ≈" + count(d.Int("estimated_tokens_after")) + " tokens"
		}
		if line != "" {
			if kind != "tool_end" && printed {
				fmt.Fprintln(os.Stderr)
			}
			fmt.Fprintln(os.Stderr, safe(line))
			printed = true
		}
	}
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 32 || r >= 127 && r < 160 {
			return -1
		}
		return r
	}, s)
}

// Keep redirected replies and exports byte-for-byte, but never let model
// text or tool results send control sequences to a terminal.
func stdoutText(s string) string {
	if term.IsTerminal(int(os.Stdout.Fd())) {
		return safe(ansi.Strip(s))
	}
	return s
}

func headless(ctx context.Context, o options) int {
	if strings.TrimSpace(o.task) == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return problem(err)
		}
		o.task = string(raw)
	}
	task := strings.TrimSpace(o.task)
	if task == "" {
		return problem(errors.New("No task: give it after -p, or use `-p -` and write it to standard input."))
	}
	s, err := o.earlier()
	if err != nil {
		return problem(err)
	}
	fresh := s.ID == ""
	c, err := o.resolved(s)
	if err != nil {
		return problem(err)
	}
	if fresh && !c.Project && (len(config.ProjectFiles(c.Dir)) != 0 || !slices.Equal(config.Skills(c.Dir, true), config.Skills(c.Dir, false))) {
		fmt.Fprintln(os.Stderr, "This folder is not trusted, so its AGENTS.md and project skills are left out. To load them, run `gohand` here once and trust the folder.")
	}
	if err = auth.Problem(c); err != nil {
		if o.json {
			result := Item{"status": "error", "summary": err.Error()}
			if !fresh {
				jsonSession(s, true)
				result["session"] = s.Path
			}
			jsonEvent("result", result)
		}
		return problem(err)
	}
	if fresh {
		for _, warning := range c.UseInstructionDefaults() {
			fmt.Fprintln(os.Stderr, warning)
		}
	}
	a, err := o.start(s, c)
	if err != nil {
		return problem(err)
	}
	s = a.Session
	if expanded, ok := config.Expand(c, task); ok {
		task = expanded
	}
	turn := cliTurn(c, agent.Message{Text: task, SubmittedAt: time.Now()})
	if fresh {
		turn.HeadlessTask = true
		turn.Text += "\n"
		initial, err := turn.InitialContext()
		if err != nil {
			return problem(err)
		}
		if err = files.Write(s.File("task.md"), []byte(initial+turn.ModelText())); err != nil {
			return problem(err)
		}
	}
	a.Notify = plainActivity()
	if o.json {
		a.Notify = jsonListener
		jsonSession(s, !fresh)
	}
	a.Start(ctx)
	out := a.RunTurn(ctx, turn)
	if out.OK() {
		a.Drain(ctx)
	}
	a.Close()
	s = a.Session
	if ctx.Err() != nil {
		return 130
	}
	rc := 0
	if !out.OK() {
		rc = 1
	}
	if o.json {
		jsonEvent("result", Item{"status": out.Status, "summary": out.Summary, "session": s.Path, "model": c.Model, "usage": s.State.UsageFields()})
	} else {
		a.Notify("done", nil)
		fmt.Fprintf(os.Stderr, "%s · %s · session %s\n", status(a.Config, s), out.Status, s.Path)
		if out.Summary != "" {
			if rc == 0 {
				fmt.Println(stdoutText(out.Summary))
			} else {
				fmt.Fprintln(os.Stderr, safe(out.Summary))
			}
		}
	}
	return rc
}

func jsonSession(s session.Session, resumed bool) {
	jsonEvent("session", Item{"schema": 1, "id": s.ID, "path": s.Path, "version": config.Version, "resumed": resumed})
}
