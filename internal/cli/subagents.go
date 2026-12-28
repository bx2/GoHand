package cli

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
	"gohand/internal/termui"
)

func (u *app) flushWorkers() bool {
	events := u.takeWorkerEvents()
	for _, v := range events {
		u.observe(v.kind, v.data)
	}
	return len(events) > 0
}

func (u *app) takeWorkerEvents() []event {
	u.workerMu.Lock()
	defer u.workerMu.Unlock()
	events := u.workerEvents
	u.workerEvents = nil
	return events
}

// The old workers have joined, including their final notifications.
func (u *app) resetWorkers() {
	u.takeWorkerEvents()
	u.agents, u.view, u.jobs = nil, nil, nil
	if u.a != nil {
		u.s.State.IncludeWorkers(u.a.WorkerUsage())
	}
}

func (u *app) closeAgent() {
	// Workers may be publishing into a full event queue when the terminal
	// stops reading or switches sessions. Release those senders before joining.
	if u.retire != nil {
		u.retire()
		u.retire = nil
	}
	u.a.Close()
	u.s.State.IncludeWorkers(u.a.WorkerUsage())
}

// A worker view owns only a snapshot and draft. Keep processing parent
// stream events normally, without changing its writer, history or editor.
type workerView struct {
	id, path, status string
	log              []Item
	input            termui.Panel
	scroll           int
}

func (u *app) pickWorker() {
	workers := u.a.Workers()
	if len(workers) == 0 {
		u.say("No subagents in this session.")
		return
	}
	var rows []choice
	for _, w := range workers {
		rows = append(rows, choice{Label: w.String("id") + " · " + w.String("status"), Hint: strings.Join(strings.Fields(text(w.String("task"))), " ")})
	}
	u.choose("Subagents", "Open a conversation to send a message or stop its current work.", rows, 0, func(i int, _ string) {
		if i < 0 {
			return
		}
		w := workers[i]
		v := &workerView{id: w.String("id"), path: w.String("session")}
		v.input = termui.Panel{Prompt: true, WrapInput: true}
		v.refresh(w.String("status"))
		u.view = v
	})
}

func (v *workerView) refresh(status string) {
	v.status = status
	s := session.Session{Path: v.path}
	v.log = s.Visible()
	for _, entry := range v.log {
		if entry.Bool("context_only") {
			entry["type"] = "notice"
		}
	}
}

func (u *app) workerKey(k string) {
	v := u.view
	switch k {
	case termui.Esc, "\x04":
		u.view = nil
	case "\x03":
		u.a.StopWorker(v.id)
	case termui.PgUp:
		v.scroll += max(1, u.screen.Height/2)
	case termui.PgDn:
		v.scroll = max(0, v.scroll-max(1, u.screen.Height/2))
	case termui.Enter:
		msg := v.input.Input.Text
		if strings.TrimSpace(msg) == "" {
			return
		}
		v.status = u.a.MessageWorker(u.ctx, v.id, msg)
		if !strings.HasPrefix(v.status, "send_message:") {
			v.input.Input.Set("")
			v.scroll = 0
		}
	default:
		v.input.Key(k)
	}
}

func (u *app) workerFrame() ([]string, int, int) {
	u.activityRow, u.activityEnd = -1, 0
	u.placements = nil
	w, h := u.screen.Width, u.screen.Height
	v := u.view
	v.input.Title = "Agent " + v.id + " · " + v.status + " · Ctrl+C stop · Esc back"
	bottom, x, y := v.input.Rows(w, max(1, h/2), accent, dim, band)
	body := &app{c: u.c, log: v.log}
	body.markdown.dir = u.c.Dir
	body.screen.Width, body.screen.Height = w, h
	// This view has no Ctrl+O, so keep individual agent calls visible.
	lines := body.layoutHistory(false).rows
	n := max(0, h-len(bottom))
	v.scroll = min(v.scroll, max(0, len(lines)-n))
	end := len(lines) - v.scroll
	rows := make([]string, h)
	copy(rows, lines[max(0, end-n):end])
	copy(rows[n:], bottom)
	for i, r := range rows {
		rows[i] = ansi.Truncate(strings.ReplaceAll(r, "\n", " "), w, "…")
	}
	if y >= 0 {
		y += n
	}
	return rows, min(w-1, x), y
}
