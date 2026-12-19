package cli

import (
	"strings"
	"testing"
)

func TestResumeRequiresID(t *testing.T) {
	for _, args := range [][]string{
		{"-c"}, {"--continue"}, {"--continue=false"}, {"-c", "-p", "task"},
		{"--resume"}, {"--resume="}, {"--resume", ""}, {"--resume", " "},
		{"--resume", "--fork"}, {"--resume", "-p", "task"}, {"--resume", "sessions"},
		{"--resume=", "--resume", "20261219"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if !strings.Contains(help, "--resume ID") || strings.Contains(help, "--continue") || strings.Contains(help, "--resume [") {
		t.Error("help still offers implicit resume")
	}
}

func TestResumeOnlyByID(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	if err := u.s.Append("user", Item{"text": "saved"}); err != nil {
		t.Fatal(err)
	}
	o, err := parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	o.dir = u.s.Dir
	if s, err := o.earlier(); err != nil || s.ID != "" {
		t.Fatal("selected a session without an ID", s.ID, err)
	}
	for _, args := range [][]string{{"--resume", u.s.ID, "follow up"}, {"--resume=" + u.s.ID, "--fork"}, {"--json", "--resume", u.s.ID, "-p", "task"}} {
		o, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := o.earlier(); err != nil || s.ID != u.s.ID {
			t.Fatal(args, s.ID, err)
		}
	}
	if _, err := (options{dir: u.s.Dir, id: "not-found"}).earlier(); err == nil {
		t.Error("missing session silently fell back")
	}
}

func TestNoResumeSlashCommand(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.submit("/help")
	if strings.Contains(u.log[len(u.log)-1].String("text"), "/resume") {
		t.Fatal("removed command listed in help")
	}
	u.editor.Set("/res")
	u.refreshMenu()
	for _, row := range u.menu {
		if row.Label == "/resume" {
			t.Fatal("removed command offered in completion")
		}
	}
	for _, text := range []string{"/resume", "/resume " + u.s.ID} {
		u.submit(text)
		if u.busy() || u.panel != nil || u.editor.Text != text || !strings.Contains(u.log[len(u.log)-1].String("text"), "No command /resume") {
			t.Errorf("expected unknown command for %q", text)
		}
	}
}
