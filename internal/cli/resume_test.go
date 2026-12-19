package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/session"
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

func TestResumeAndForkRecheckTrust(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	c := u.c
	c.Project = true
	if err := config.SetTrust(c.Dir, true); err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, agent.Prompt(true))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Append("user", Item{"text": "saved"}); err != nil {
		t.Fatal(err)
	}
	u.opts.settings, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The saved session belongs to a different project than the current cwd.
	u.opts.dir = t.TempDir()
	if got, err := u.opts.resolved(s); err != nil || !got.Project {
		t.Fatal("still-trusted session lost access", err)
	}
	if err = config.SetTrust(c.Dir, false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.Dir, ".gohand", "commands")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "project-only.md"), []byte("new local instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fork := range []bool{false, true} {
		u.open(s, fork, false)
		if (u.s.ID != s.ID) != fork || u.c.Dir != c.Dir {
			t.Fatal("session did not open", u.flash)
		}
		if got, ok := config.Expand(u.c, "/project-only"); ok || u.c.Project || u.a.Config.Project {
			t.Errorf("fork=%t: loaded revoked project command: %s", fork, got)
		}
	}
}

func TestNewRechecksProjectTrust(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	if err := config.SetTrust(u.c.Dir, true); err != nil {
		t.Fatal(err)
	}
	u.submit("/new")
	if !u.c.Project {
		t.Fatal("expected trusted project")
	}
	old := u.s.ID
	if err := config.SetTrust(u.c.Dir, false); err != nil {
		t.Fatal(err)
	}
	u.submit("/new")
	if old == u.s.ID || u.c.Project || u.a.Config.Project {
		t.Fatal("/new did not open an untrusted session after trust was revoked")
	}
}
