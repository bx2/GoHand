package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func sessionApp(t *testing.T, base string) *app {
	t.Helper()
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	settings := Item{"projects": Item{config.ProjectKey(dir): "untrusted"}, "session_titles": "off"}
	if err := config.Save(settings); err != nil {
		t.Fatal(err)
	}
	u := &app{ctx: t.Context(), events: make(chan event, 32), opts: options{dir: dir, settings: settings, flags: Item{"auth": "none", "api_base": base}}}
	u.open(session.Session{}, false, true)
	t.Cleanup(func() { u.finishLevelSave() })
	if u.a == nil || u.panel != nil {
		t.Fatal("could not open session", u.flash, u.panel)
	}
	return u
}

func TestSessionSwitchAfterAnotherWriter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "saved reply"}}}}, "usage": Item{"input_tokens": 120, "output_tokens": 20}})
	}))
	defer server.Close()
	for _, cmd := range []string{"/new", "/fork"} {
		t.Run(cmd[1:], func(t *testing.T) {
			u := sessionApp(t, server.URL)
			parent := u.s
			writer, err := agent.New(parent, u.c)
			if err != nil {
				t.Fatal(err)
			}
			if result := writer.Submit(t.Context(), agent.Message{Text: "saved prompt"}, false); !result.OK() {
				t.Fatal(result)
			}
			u.slash(cmd, "")
			if u.s.ID == parent.ID {
				t.Fatal("did not switch sessions")
			}
			if cmd == "/fork" && (!reflect.DeepEqual(u.s.State, writer.Session.State) || u.s.Title != "saved prompt (branch)" || !strings.Contains(u.s.Report(false), "saved reply")) {
				t.Errorf("fork calls=%d, parent calls=%d, title=%q", u.s.State.Calls, writer.Session.State.Calls, u.s.Title)
			}
			saved, err := session.Open(parent.Path)
			if err != nil || saved.State.Calls != 1 || !strings.Contains(saved.Report(false), "saved reply") {
				t.Fatalf("%s lost parent conversation: calls=%d err=%v", cmd, saved.State.Calls, err)
			}
		})
	}
}

func TestNewDiscardsOnlyUnusedSessions(t *testing.T) {
	for _, kind := range []string{"empty", "busy", "edited"} {
		t.Run(kind, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			s := u.s
			switch kind {
			case "busy":
				lock, err := s.Lock()
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "edited":
				if err := files.Write(s.File("transcript.json"), []byte(`{"items":[{"text":"draft"}]}`)); err != nil {
					t.Fatal(err)
				}
			}
			u.slash("/new", "")
			if u.s.ID == s.ID {
				t.Fatal("did not open new session")
			}
			_, err := os.Stat(s.Path)
			if kind == "empty" {
				if !os.IsNotExist(err) || !files.Exists(config.Path("trash", s.ID, session.HistoryFile)) {
					t.Fatal("unused session was not retired to trash")
				}
			} else if err != nil {
				t.Fatalf("discarded %s session: %v", kind, err)
			}
		})
	}
}

func TestMissingOverridesDoNotInterruptStartup(t *testing.T) {
	u := sessionApp(t, "http://localhost:1")
	original := files.Text(u.s.File("prompt.md"))
	if err := files.Write(config.Path("AGENTS.md"), []byte("default personal instructions")); err != nil {
		t.Fatal(err)
	}
	u.opts.settings["system_prompt_path"] = "missing-system.md"
	u.opts.settings["global_agents_path"] = "missing-global.md"
	before := u.s.ID
	u.open(session.Session{}, false, false)
	if u.s.ID == before || u.panel != nil || original == "" || files.Text(u.s.File("prompt.md")) != original {
		t.Fatal("expected new session with built-in prompt", u.flash)
	}
	for _, key := range []string{"system_prompt_path", "global_agents_path"} {
		count := 0
		for _, entry := range u.log {
			if entry["type"] == "notice" && strings.Contains(entry.String("text"), u.opts.settings.String(key)) {
				count++
			}
		}
		if count != 1 {
			t.Fatal(key, count, u.log)
		}
	}
	block, err := firstContext(u.c)
	if err != nil || !strings.Contains(block, "default personal instructions") {
		t.Fatal(block, err)
	}
}
