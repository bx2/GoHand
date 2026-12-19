package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/snapshot"
)

func TestTurnOwnsSessionThroughFinalSnapshot(t *testing.T) {
	// Pause Git on the first snapshot operation after the model replied.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	barrier := t.TempDir()
	t.Setenv("TEST_GIT", git)
	t.Setenv("BARRIER", barrier)
	t.Setenv("PATH", barrier+":"+os.Getenv("PATH"))
	script := `#!/bin/sh
if [ -f "$BARRIER/replied" ] && [ ! -f "$BARRIER/resume" ]; then
  touch "$BARRIER/paused"
  while [ ! -f "$BARRIER/resume" ]; do sleep 0.02; done
fi
exec "$TEST_GIT" "$@"
`
	if err = os.WriteFile(filepath.Join(barrier, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := files.Write(filepath.Join(barrier, "replied"), nil); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "ok"}}}}})
	}))
	defer server.Close()
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, Item{"auth": "none", "api_base": server.URL})
	if err != nil {
		t.Fatal(err)
	}
	a, err := (options{}).start(session.Session{}, c)
	if err != nil {
		t.Fatal(err)
	}
	u := &app{ctx: t.Context(), events: make(chan event, 32), a: a, s: a.Session, c: c, opts: options{settings: Item{"session_titles": "off"}}}
	u.startTurn(agent.Message{Text: "first"})
	defer files.Write(filepath.Join(barrier, "resume"), nil)
	until := time.Now().Add(5 * time.Second)
	for !files.Exists(filepath.Join(barrier, "paused")) {
		if time.Now().After(until) {
			t.Fatal("did not reach second snapshot")
		}
		time.Sleep(10 * time.Millisecond)
	}
	other, err := agent.New(u.s, c)
	if err != nil {
		t.Fatal(err)
	}
	result := other.Submit(t.Context(), agent.Message{Text: "second"}, false)
	if result.Summary != files.ErrBusy.Error() {
		t.Errorf("concurrent submission: %+v", result)
	}
	if err = files.Write(filepath.Join(barrier, "resume"), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-u.events:
		e.done()
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not finish")
	}
	if got := snapshot.Entries(u.s); len(got) != 1 || got[0].User != 0 {
		t.Fatal(got)
	}
}
