package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func reminderApp(t *testing.T, base string) *app {
	t.Helper()
	u := sessionApp(t, base)
	if err := config.Save(Item{"hooks": Item{"post_turn": "cat > post-turn"}}); err != nil {
		t.Fatal(err)
	}
	if err := u.a.AddContext("earlier context"); err != nil {
		t.Fatal(err)
	}
	u.a.Session.State.Reminders = []session.Reminder{{Key: "job", At: time.Now().Add(-time.Minute), Message: "check job"}}
	return u
}

func TestIdleReminderStaleAfterRefresh(t *testing.T) {
	u := reminderApp(t, "http://127.0.0.1:1")
	defer u.interrupt()
	u.editor.Set("draft")
	u.scroll = 7
	u.panel = &termui.Panel{}
	if u.startReminders() {
		t.Fatal("started over panel")
	}
	u.panel = nil
	u.quitting = true
	if u.startReminders() {
		t.Fatal("started during quit")
	}
	u.quitting = false
	// The saved checkpoint no longer has the locally due reminder.
	delete(u.opts.settings, "session_titles")
	before := len(u.log)
	if !u.startReminders() || !u.busy() || u.startReminders() {
		t.Fatal("expected exactly one foreground turn")
	}
	if u.editor.Text != "draft" || u.scroll != 7 {
		t.Fatal("disturbed draft or scroll")
	}
	u.editor.Set("new draft")
	u.observe("text", Item{"delta": "transient"})
	u.observe("reasoning", Item{"delta": "thinking"})
	finishImageTurn(t, u)
	if u.activity != "" || u.live != "" || u.reasoning != "" || u.editor.Text != "new draft" {
		t.Fatal("silent completion left live activity or changed the draft")
	}
	if len(u.log) != before || u.titling != "" || files.Exists(u.c.Dir+"/post-turn") || u.s.State.Due(time.Now()) {
		t.Fatal("stale reminder was not silent", u.log)
	}
}

func TestReminderWriterFailureDoesNotSpin(t *testing.T) {
	u := reminderApp(t, "http://127.0.0.1:1")
	lock, err := u.s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	defer u.interrupt()
	if !u.startReminders() {
		t.Fatal("expected due reminder")
	}
	finishImageTurn(t, u)
	if !u.a.Session.State.Due(time.Now()) || !u.reminderRetry.After(time.Now()) || u.startReminders() {
		t.Fatal("expected backoff while locked")
	}
	u.reminderRetry = time.Time{}
	if !u.startReminders() {
		t.Fatal("did not retry")
	}
	finishImageTurn(t, u)
}

func TestReminderReplyNotifiesWithoutUserPrompt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{model.Assistant(config.Responses, "Job finished")}})
	}))
	defer server.Close()
	u := reminderApp(t, server.URL)
	s := u.a.Session
	if err := s.Append("checkpoint", Item{"state": s.State, "status": "idle"}); err != nil {
		t.Fatal(err)
	}
	if !u.startReminders() {
		t.Fatal("expected due reminder")
	}
	finishImageTurn(t, u)
	if len(u.s.Prompts()) != 0 || len(u.history) != 0 || u.s.State.Due(time.Now()) {
		t.Fatal("reminder created a user prompt or remained due")
	}
	if len(u.log) == 0 || u.log[len(u.log)-1]["type"] != "receipt" || !strings.Contains(files.Text(u.c.Dir+"/post-turn"), "Job finished") {
		t.Fatal("missing reply notification", u.log)
	}
}

func TestRestoredSilentFinishHasNoReceipt(t *testing.T) {
	u := &app{}
	u.screen.Width, u.screen.Height = 90, 26
	u.push("assistant", "Earlier update")
	before := u.layoutHistory(false)
	u.log = append(u.log, Item{"type": "finish", "outcome": "silent", "summary": "hidden"})
	after := u.layoutHistory(false)
	if !before.inTurn || after.inTurn || len(after.rows) != len(before.rows) {
		t.Fatal("silent finish should end the turn without adding rows")
	}
}

func TestResumeOnReminderRail(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", strings.Repeat("earlier\n\n", u.screen.Height))
	u.push("resume", "Resumed · 89 model calls so far")
	u.s.State.Reminders = []session.Reminder{{At: time.Now().Add(time.Hour)}}
	u.rows, _, _ = u.frame()
	u.refreshActivity(time.Now())
	if got := visibleLines(u.rows); !strings.Contains(got, " ● Resumed · 89 model calls so far\n ┆\n ● Scheduled reminders") {
		t.Fatal(got)
	}
}

func TestScheduledReminderIndicator(t *testing.T) {
	u := screenApp(t)
	next := time.Date(2027, 1, 2, 14, 17, 53, 0, time.Local)
	u.s.State.Reminders = []session.Reminder{{At: next.Add(time.Hour)}, {At: next.UTC(), Message: "private"}}
	view := func() string {
		u.rows, _, _ = u.frame()
		u.refreshActivity(time.Now())
		return visibleLines(u.rows)
	}
	if got := view(); !strings.Contains(got, " ● Scheduled reminders  2 pending · next Jan 2 14:17:53 local") || strings.Contains(got, "private") || u.activityRow >= 0 {
		t.Fatal(got)
	}
	u.remindersPaused = true
	if got := view(); !strings.Contains(got, "2 pending · paused") {
		t.Fatal(got)
	}
	u.remindersPaused = false
	u.cancel = func() {}
	u.activity, u.tail = "Running", "first\nlast"
	u.screen.Height = 8
	u.observe("job_start", Item{"job_id": "abc"})
	u.observe("reminders", Item{"pending": []session.Reminder{{At: next}}})
	if got := view(); !strings.Contains(got, "Running…") || !strings.Contains(got, "Background jobs") || !strings.Contains(got, "Scheduled reminders  1 pending") {
		t.Fatal(got)
	}
	u.screen.Height = 7
	if got := view(); !strings.Contains(got, "Running…") || !strings.Contains(got, "Background jobs") || strings.Contains(got, "Scheduled reminders") {
		t.Fatal(got)
	}
	u.screen.Height = 6
	if got := view(); !strings.Contains(got, "Running…") || strings.Contains(got, "Background jobs") || strings.Contains(got, "Scheduled reminders") {
		t.Fatal(got)
	}
	u.screen.Height = 8
	u.observe("reminders", Item{"pending": []session.Reminder(nil)})
	if got := view(); strings.Contains(got, "Scheduled reminders") || !strings.Contains(got, "Background jobs") {
		t.Fatal(got)
	}
}

func TestUnfoldScheduledReminders(t *testing.T) {
	u, _ := mouseApp(t)
	next := time.Date(2027, 1, 2, 14, 17, 53, 0, time.Local)
	u.s.State.Reminders = []session.Reminder{{At: next.Add(time.Hour), Message: "later"}, {At: next.UTC(), Message: "first"}}
	view := func() string { rows, _, _ := u.frame(); return visibleLines(rows) }
	click := func() { row := u.reminderView.row; mouseAt(u, "down", 4, row); mouseAt(u, "up", 4, row) }
	view()
	mouseAt(u, "down", 4, u.reminderView.row)
	mouseAt(u, "move", 6, u.reminderView.row)
	mouseAt(u, "up", 4, u.reminderView.row)
	if got := view(); strings.Contains(got, "later") {
		t.Fatal(got)
	}
	click()
	if got := view(); !strings.Contains(got, "○ Scheduled reminders  2 pending · local\n ├─ Jan 2 14:17:53  first\n └─ Jan 2 15:17:53  later") || u.s.State.Reminders[0].Message != "later" {
		t.Fatal(got)
	}
	click()
	if got := view(); strings.Contains(got, "later") {
		t.Fatal(got)
	}
	u.key("\x0f")
	if got := view(); !strings.Contains(got, "later") {
		t.Fatal(got)
	}
	click()
	if got := view(); strings.Contains(got, "later") {
		t.Fatal(got)
	}
	u.key("\x0f")
	if got := view(); strings.Contains(got, "later") {
		t.Fatal(got)
	}
}

func TestWrappedReminderDetails(t *testing.T) {
	u, _ := mouseApp(t)
	u.expanded = true
	u.screen.Width = 25
	at := time.Date(2027, 1, 2, 14, 17, 53, 0, time.Local)
	u.s.State.Reminders = []session.Reminder{{At: at, Message: "first part"}, {At: at, Message: "final part"}}
	const want = ` ├─ Jan 2 14:17:53  first
 │  part
 └─ Jan 2 14:17:53  final
    part`
	if got := visibleLines(u.reminderDetails(4)); got != want {
		t.Fatal(got)
	}
}

func TestScrollScheduledReminders(t *testing.T) {
	u, _ := mouseApp(t)
	u.screen.Height = 12
	u.s.State.Reminders = []session.Reminder{{Message: "first\na\nb\nc\nd\nlast"}}
	u.key("\x0f")
	rows, _, _ := u.frame()
	if got := visibleLines(rows); !strings.Contains(got, "first") || strings.Contains(got, "last") {
		t.Fatal(got)
	}
	u.mouse(fmt.Sprintf("\x1b[<65;4;%dM", u.reminderView.row+2))
	rows, _, _ = u.frame()
	if got := visibleLines(rows); !strings.Contains(got, "last") || strings.Contains(got, "first") || u.scroll != 0 {
		t.Fatal(got)
	}
	mouseAt(u, "wheel", 4, u.reminderView.row)
	rows, _, _ = u.frame()
	if got := visibleLines(rows); !strings.Contains(got, "first") {
		t.Fatal(got)
	}
}

func TestActivityDisclosures(t *testing.T) {
	u, _ := mouseApp(t)
	u.s.State.Reminders = []session.Reminder{{At: time.Now(), Message: "Call back"}}
	u.jobs = []string{"job"}
	u.cancel = func() {}
	u.activity = "Running"
	agent := Item{"id": "abc", "status": "running", "task": "Check files", "activity": "Thinking", "usage": Item{"input_tokens": 31}}
	u.observe("agent_progress", agent)
	check := func(agents, reminders bool) {
		t.Helper()
		u.rows, _, _ = u.frame()
		u.refreshActivity(time.Now().Add(time.Second))
		got := visibleLines(u.rows)
		if !(u.jobsRow >= 0 && u.jobsRow < u.agentView.row && u.agentView.row+1+u.agentView.height == u.reminderView.row && u.reminderView.row+1+u.reminderView.height == u.activityRow) || !strings.Contains(got, "Background agents  1 running") || !strings.Contains(got, "Running…") || strings.Contains(got, "Check files · Thinking · 31 tokens") != agents || strings.Contains(got, "Call back") != reminders {
			t.Fatal(got)
		}
	}
	click := func(row int) { mouseAt(u, "down", 4, row); mouseAt(u, "up", 4, row) }
	check(false, false)
	mouseAt(u, "down", 4, u.agentView.row)
	mouseAt(u, "move", 5, u.agentView.row)
	mouseAt(u, "up", 4, u.agentView.row)
	check(false, false)
	click(u.agentView.row)
	check(true, false)
	click(u.reminderView.row)
	check(true, true)
	click(u.agentView.row)
	check(false, true)
	u.key("\x0f")
	check(true, true)
	click(u.agentView.row)
	check(false, true)
	u.key("\x0f")
	check(false, false)
	click(u.agentView.row)
	u.observe("agent_progress", Item{"id": "abc", "status": "done"})
	u.observe("agent_progress", agent)
	check(false, false)
	u.cancel = nil
	u.key("\x0f")
	u.rows, _, _ = u.frame()
	u.refreshActivity(time.Now().Add(time.Second))
	if got := visibleLines(u.rows); u.reminderView.row != u.agentView.row+2 || !strings.Contains(got, "Check files") || !strings.Contains(got, "Call back") {
		t.Fatal(got)
	}
}

func TestManageReminders(t *testing.T) {
	u := reminderApp(t, "http://127.0.0.1:1")
	defer u.closeAgent()
	s := u.a.Session
	if err := s.Append("checkpoint", Item{"state": s.State, "status": "idle"}); err != nil {
		t.Fatal(err)
	}
	u.s = s
	u.remindersPaused = true
	open := func() {
		t.Helper()
		if !u.slash("/reminders", "") || u.panel == nil {
			t.Fatal(u.log)
		}
		u.panel.Key(termui.Enter)
	}
	u.cancel = func() {}
	open()
	if len(u.panel.Choices) != 1 || !strings.Contains(u.panel.Subtitle, "check job") {
		t.Fatal(u.panel)
	}
	u.panel.Key(termui.Esc)
	u.cancel = nil
	open()
	u.panel.Complete(1, "")
	for _, bad := range []string{"0", "-1s", "1.5s", "25h", "garbage"} {
		u.panel.Complete(0, bad)
		if u.panel == nil || !u.panel.Prompt || !u.a.Session.State.Due(time.Now()) {
			t.Fatal(bad)
		}
	}
	before := time.Now()
	u.panel.Complete(0, "1h30m")
	saved, err := session.Open(s.Path)
	if err != nil || len(saved.State.Reminders) != 1 || u.remindersPaused || u.startReminders() {
		t.Fatal(saved.State.Reminders, err)
	}
	r := saved.State.Reminders[0]
	if r.At.Before(before.Add(90*time.Minute)) || r.At.After(time.Now().Add(90*time.Minute)) || r.Message != "check job" || r.Key != "job" {
		t.Fatal(r)
	}
	open()
	u.panel.Complete(2, "")
	u.panel.Key(termui.Enter)
	if len(u.s.State.Reminders) != 1 {
		t.Fatal("default action cancelled reminder")
	}
	open()
	u.panel.Complete(2, "")
	u.panel.Complete(1, "")
	saved, err = session.Open(s.Path)
	if err != nil || len(saved.State.Reminders)+len(u.s.State.Reminders)+len(u.a.Session.State.Reminders) != 0 {
		t.Fatal(err, saved.State.Reminders)
	}
	u.slash("/reminders", "")
	if u.panel != nil || !strings.Contains(u.log[len(u.log)-1].String("text"), "No pending") {
		t.Fatal(u.log)
	}
}

func TestReminderPickerRefreshAndScroll(t *testing.T) {
	u := reminderApp(t, "http://127.0.0.1:1")
	defer u.closeAgent()
	s := u.a.Session
	s.State.Reminders = []session.Reminder{{Key: "other", At: time.Now().Add(time.Hour), Message: "first\n" + strings.Repeat("details\n", 15) + "last"}}
	if err := s.Append("reminders", Item{"state": s.State}); err != nil {
		t.Fatal(err)
	}
	u.slash("/reminders", "")
	if u.panel == nil || u.a.Session.State.Due(time.Now()) || u.s.State.Reminders[0].Key != "other" {
		t.Fatal("stale schedule")
	}
	u.panel.Key(termui.Enter)
	view := func(h int) string { rows, _, _ := u.panel.Rows(65, h, "", "", ""); return visibleLines(rows) }
	if got := view(10); !strings.Contains(got, "first") || strings.Contains(got, "last") || !strings.Contains(got, "pgup/pgdn") {
		t.Fatal(got)
	}
	for range 6 {
		u.panel.Key(termui.PgDn)
	}
	if got := view(10); !strings.Contains(got, "last") || !strings.Contains(got, "Cancel reminder") || u.panel.Index != 0 {
		t.Fatal(got)
	}
	u.panel.Key(termui.PgUp)
	if got := view(10); strings.Contains(got, "last") {
		t.Fatal(got)
	}
	if got := view(30); !strings.Contains(got, "first") || !strings.Contains(got, "last") || strings.Contains(got, "pgup/pgdn") {
		t.Fatal(got)
	}
}
