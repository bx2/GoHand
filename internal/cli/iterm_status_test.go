package cli

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"gohand/internal/termui"
)

func TestStatusSequence(t *testing.T) {
	got := statusSequence("working", "", "Running tests")
	wantMsg := base64.RawStdEncoding.EncodeToString([]byte("Running tests"))
	if got != "\x1b]7501;state=working:app=gohand:msg="+wantMsg+"\a" {
		t.Fatalf("working sequence: %q", got)
	}
	got = statusSequence("blocked", "question", "Do you trust this folder?")
	if !strings.Contains(got, "state=blocked:app=gohand:kind=question:msg=") {
		t.Fatalf("blocked sequence: %q", got)
	}
	got = statusSequence("background", "", "still; running")
	if got != "\x1b]21337;status=background;indicator=#af5fff;status-color=#af5fff;detail=still\\; running\a" {
		t.Fatalf("background sequence: %q", got)
	}
}

func TestStatusView(t *testing.T) {
	u := &app{opts: options{dir: "/tmp/barestack-cloud"}}
	u.s.Title = "Barestack Cloud"
	report, title := u.statusView(time.Unix(0, 0))
	if title != "Barestack Cloud | barestack-cloud (gohand)" || !strings.Contains(report, "state=idle") {
		t.Fatalf("idle view: %q %q", title, report)
	}
	u.panel = &termui.Panel{Title: "Do you trust this folder?"}
	report, _ = u.statusView(time.Unix(1, 0))
	if !strings.Contains(report, "state=blocked") || !strings.Contains(report, "kind=question") {
		t.Fatalf("panel should wait: %q", report)
	}
	u.panel = nil
	u.cancel = func() {}
	u.activity = "Thinking"
	report, title = u.statusView(time.Unix(2, 0))
	if !strings.Contains(report, "state=working") || !strings.HasSuffix(title, "Barestack Cloud | barestack-cloud (gohand)") || !strings.ContainsAny(title, "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏") {
		t.Fatalf("working view: %q %q", title, report)
	}
	u.cancel = nil
	u.agents = []Item{{"id": "a"}}
	report, title = u.statusView(time.Unix(3, 0))
	if !strings.Contains(report, "status=background") || strings.ContainsAny(title, "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏") {
		t.Fatalf("background view: %q %q", title, report)
	}
	u.agents = nil
	u.noteStatusOutcome("done", "Worked for 4s")
	report, _ = u.statusView(time.Unix(4, 0))
	if !strings.Contains(report, "state=done") {
		t.Fatalf("done view: %q", report)
	}
	u.noteStatusOutcome("error", "model failed")
	report, _ = u.statusView(time.Unix(5, 0))
	if !strings.Contains(report, "state=error") {
		t.Fatalf("error view: %q", report)
	}
}

func TestSyncStatusWritesOnce(t *testing.T) {
	var buf bytes.Buffer
	old := statusOut
	statusOut = &buf
	defer func() { statusOut = old }()
	u := &app{opts: options{dir: "/tmp/project"}}
	u.status.enabled, u.status.started = true, true
	u.syncStatus(time.Unix(10, 0))
	first := buf.String()
	if !strings.Contains(first, "]7501;state=idle:app=gohand") || !strings.Contains(first, "]0;project | project (gohand)") {
		t.Fatalf("first report: %q", first)
	}
	u.syncStatus(time.Unix(10, 0))
	if buf.String() != first {
		t.Fatalf("repeated unchanged status: %q", buf.String())
	}
	u.stopStatus()
	if !strings.Contains(buf.String(), "]7501;state=clear") {
		t.Fatalf("status was not cleared: %q", buf.String())
	}
}

func TestStatusTitle(t *testing.T) {
	u := &app{opts: options{dir: "/tmp/pro\aject\x1b\u009c"}}
	u.s.ID, u.s.Title = "current", "Title\a\x1b\x7f"
	u.status.generatedID, u.status.generatedTitle = "old", "Generated"
	check := func(want string) {
		t.Helper()
		_, got := u.statusView(time.Now())
		if got != want+" | project (gohand)" {
			t.Fatalf("title: %q", got)
		}
	}
	check("Title")
	u.status.generatedID = u.s.ID
	check("Generated")
	u.s.Named, u.s.Title = true, "Renamed"
	check("Renamed")
}

func TestStatusIgnoresPassiveInput(t *testing.T) {
	u := &app{}
	u.screen.Mouse = true
	u.noteStatusOutcome("error", "failed")
	u.handleKeys([]string{termui.FocusOut, "\x1b[<35;1;1M", termui.FocusIn})
	if u.status.outcome != "error" {
		t.Fatal("passive input cleared outcome")
	}
	u.key("x")
	if u.status.outcome != "" {
		t.Fatal("keypress did not clear outcome")
	}
}
