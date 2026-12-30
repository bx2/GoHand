package cli

import (
	"encoding/json"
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
	u.jobData = nil
	u.jobView = disclosure{row: -1}
	u.layoutCache = layoutCache{}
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

// Keep the worker's snapshot, rendering caches and draft separate from the
// parent, which continues processing stream events while this view is open.
type workerView struct {
	id, path, status string
	history          session.LiveTimeline
	log              []Item
	input            termui.Panel
	scroll           int
	workerLayout
}

type workerLayout struct {
	key          layoutKey
	events       int
	prefix       workerPrefix
	rows         []string
	markdown     markdownCache
	commandKinds map[string]int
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
	log, kept, err := v.history.Refresh(session.Session{Path: v.path})
	if err != nil {
		v.history = session.LiveTimeline{}
	}
	if kept < len(v.log) {
		// A rewind or replacement can reuse positions with different content.
		v.workerLayout = workerLayout{}
	}
	v.log = log
	for i, entry := range log[kept:] {
		if entry.Bool("context_only") && !deliveredJob(entry.String("text"), log[:kept+i]) {
			entry["type"] = "notice"
		}
	}
}

// A worker also receives its result as model context. Keep that mail
// hidden only if the same result is already in the rendered transcript.
func deliveredJob(text string, history []Item) bool {
	body, ok := strings.CutPrefix(text, "[job] ")
	if !ok {
		return false
	}
	var mail struct{ ID, Result string }
	if json.Unmarshal([]byte(body), &mail) != nil || mail.ID == "" {
		return false
	}
	for i := len(history) - 1; i >= 0; i-- {
		if history[i]["completed_job_id"] == mail.ID {
			return history[i]["result"] == mail.Result
		}
	}
	return false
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
	u.activityRow, u.jobsRow, u.agentView.row = -1, -1, -1
	u.placements = nil
	w, h := u.screen.Width, u.screen.Height
	v := u.view
	v.input.Title = "Agent " + v.id + " · " + v.status + " · Ctrl+C stop · Esc back"
	bottom, x, y := v.input.Rows(w, max(1, h/2), accent, dim, band)
	key := layoutKey{width: w, height: h, dir: u.c.Dir, styles: replyStyles}
	if v.key != key {
		v.workerLayout = workerLayout{key: key, markdown: markdownCache{dir: key.dir}}
	}
	if v.events != len(v.log) {
		body := app{c: u.c, log: v.log, markdown: v.markdown, commandKinds: v.commandKinds}
		body.screen.Width, body.screen.Height = w, h
		// This view has no Ctrl+O, so keep individual agent calls visible.
		v.rows = body.layoutFrom(false, &v.prefix).rows
		v.events, v.markdown, v.commandKinds = len(v.log), body.markdown, body.commandKinds
	}
	lines := v.rows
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
