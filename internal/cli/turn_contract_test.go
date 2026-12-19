package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	t.Setenv("HOME", t.TempDir())
	const marker = "instructions for this test"
	if err := files.Write(config.Path("AGENTS.md"), []byte(marker)); err != nil {
		t.Fatal(err)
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
	o.id, o.task, o.flags = s.ID, "second task", nil
	if code := headless(t.Context(), o); code != 0 {
		t.Fatal(code)
	}
	if len(requests) != 2 {
		t.Fatal("requests", len(requests))
	}
	for _, want := range [][]string{{task}, {task, "second task"}} {
		var got []string
		for _, m := range (<-requests).Objects("input") {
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
