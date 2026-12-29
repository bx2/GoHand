package cli

import (
	"encoding/json"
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
	if got := view(); !strings.Contains(got, "Background jobs") || strings.Contains(got, "Scheduled reminders") {
		t.Fatal(got)
	}
	u.screen.Height = 8
	u.observe("reminders", Item{"pending": []session.Reminder(nil)})
	if got := view(); strings.Contains(got, "Scheduled reminders") || !strings.Contains(got, "Background jobs") {
		t.Fatal(got)
	}
}
