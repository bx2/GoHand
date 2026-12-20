package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/snapshot"
)

func TestHeadlessTaskMatchesFirstRequest(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	shared := filepath.Join(home, ".agents")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	const system, marker = "custom system prompt", "personal instructions"
	for path, text := range map[string]string{
		filepath.Join(shared, "SYSTEM.md"): system,
		filepath.Join(shared, "AGENTS.md"): marker,
		config.Path("AGENTS.md"):           "unused default",
	} {
		if err := files.Write(path, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	requests := make(chan Item, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request Item
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		requests <- request
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "reply"}}}}})
	}))
	defer srv.Close()
	o := options{dir: t.TempDir(), print: true, task: "first task", flags: Item{"auth": "none", "api_base": srv.URL}}
	o.settings = Item{"system_prompt_path": "~/.agents/SYSTEM.md", "global_agents_path": "~/.agents/AGENTS.md"}
	if code := headless(t.Context(), o); code != 0 {
		t.Fatal(code)
	}
	all := session.List(o.dir, false)
	if len(all) != 1 {
		t.Fatal("expected exactly one session", len(all))
	}
	s := all[0]
	task := files.Text(s.File("task.md"))
	if !strings.HasSuffix(task, "first task\n") || strings.Count(task, marker) != 1 {
		t.Fatal("task.md did not contain exactly one context and a newline-terminated task")
	}
	if !strings.Contains(task, `<user_instructions path="`+filepath.Join(shared, "AGENTS.md")+`">`) || strings.Contains(task, "unused default") || strings.Contains(task, system) {
		t.Fatal("wrong personal instructions in user context")
	}
	if err := os.Rename(shared, shared+"-moved"); err != nil {
		t.Fatal(err)
	}
	o.id, o.task, o.flags = s.ID, "second task", nil
	if code := headless(t.Context(), o); code != 0 {
		t.Fatal(code)
	}
	if len(requests) != 2 {
		t.Fatal("requests", len(requests))
	}
	for _, want := range [][]string{{task}, {task, "second task"}} {
		request := <-requests
		if request.String("instructions") != system {
			t.Fatalf("unexpected system prompt: %q", request.String("instructions"))
		}
		var got []string
		for _, m := range request.Objects("input") {
			if m.String("role") == "user" {
				got = append(got, model.Text(m["content"]))
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got model input %q, want %q", got, want)
		}
	}
	if !slices.Equal(s.Prompts(), []string{"first task", "second task"}) || len(snapshot.Entries(s)) != 0 || files.Text(s.File("task.md")) != task {
		t.Fatal("headless resume changed task.md, captured files, or leaked instructions to history", s.Prompts())
	}
}
