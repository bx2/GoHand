package agent

import (
	"os"
	"path/filepath"
	"testing"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestHandoffBashUsage(t *testing.T) {
	group := agentCall("parallel", "bg", Item{"background": true, "commands": []Item{
		{"command": "echo blocked"},
		{"command": "until test -e release; do sleep .01; done; exit 7", "timeout_s": 5},
	}})
	a, _ := conversation(t, nil, []Item{group}, []Item{say("started")})
	defer a.Close()
	if err := a.EnableActors(0); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(Item{"hooks": Item{"pre_bash": `if grep -q 'echo blocked'; then echo denied >&2; exit 1; fi`}}); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "start")
	if got := a.Session.State.Bash; got != 0 {
		t.Errorf("before completion: got %d Bash calls, want 0", got)
	}
	if err := os.WriteFile(filepath.Join(a.Config.Dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.Drain(t.Context())
	if got := a.Session.State.Bash; got != 1 {
		t.Errorf("after Drain: got %d Bash calls, want 1", got)
	}
	saved, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.State.Bash; got != 1 {
		t.Errorf("after reopen: got %d Bash calls, want 1", got)
	}
}
