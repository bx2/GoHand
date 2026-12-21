package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/session"
)

// A protocol check, not a timed replay. The controller releases the worker
// only after the parent has replied. A forced end-of-turn wait cannot pass.
func TestLiveSessionWorker(t *testing.T) {
	if os.Getenv("GOHAND_LIVE_WORKER") != "chatgpt" {
		t.Skip("explicit opt-in only: uses a ChatGPT subscription and executes commands")
	}
	b := newReplayBox(t, "")
	if err := os.Mkdir(b.src, 0700); err != nil {
		t.Fatal(err)
	}
	a := b.liveAgent(t, replayToken(t), "autonomous")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run := func(prompt string) {
		t.Helper()
		out := a.Submit(ctx, Message{Text: prompt}, false)
		if !out.OK() {
			t.Fatalf("root: %s", out.Status)
		}
	}
	run(`This is a background worker lifecycle test. First spawn exactly one fresh agent with this task: "Use the parallel tool with two commands. First command: printf alpha > child1. Second command: while [ ! -f release ]; do sleep 0.2; done; printf beta > child2. Only the test controller creates release. When both commands finish, reply only ORCHID." In the parent, use parallel with two commands: printf red > root1 and printf blue > root2. End your turn immediately after that, without waiting or creating release. The test controller releases the worker after your reply.`)
	workers := a.Workers()
	if len(workers) != 1 || workers[0]["status"] != "running" || workers[0]["context"] != "fresh" {
		t.Fatalf("expected one running fresh agent, got %d workers", len(workers))
	}
	check := func(file, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(b.src, file))
		if err != nil || string(data) != want {
			t.Fatalf("missing or incorrect %s", file)
		}
	}
	check("root1", "red")
	check("root2", "blue")
	if _, err := os.Stat(filepath.Join(b.src, "release")); !os.IsNotExist(err) {
		t.Fatal("gate bypassed")
	}
	t.Log("root replied while worker running")
	if err := os.WriteFile(filepath.Join(b.src, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.Drain(ctx)
	check("child1", "alpha")
	check("child2", "beta")
	id := workers[0].String("id")
	if !a.hasPending() || a.Workers()[0]["status"] != "done" {
		t.Fatal("missing automatic completion")
	}
	run(`Send the same worker a follow-up via send_message: "Using bash, write your preceding one-word answer, with no newline, into child3. Then reply only LILY." Use wait_agent for the result. No new workers or parent shell calls.`)
	a.Drain(ctx)
	check("child3", "ORCHID")
	if len(a.Workers()) != 1 || a.Workers()[0]["id"] != id || a.Workers()[0]["status"] != "done" {
		t.Fatal("worker was not reused")
	}
	for _, s := range []session.Session{a.Session, {Path: workers[0].String("session")}} {
		events, err := s.Events()
		if err != nil {
			t.Fatal(err)
		}
		var tools []string
		for _, e := range events {
			if e["type"] == "tool_call" {
				tools = append(tools, e.String("name"))
			}
		}
		t.Logf("tools: %s", strings.Join(tools, ", "))
		want := "parallel,bash"
		if s.ID == a.Session.ID {
			want = "spawn_agent,parallel,send_message,wait_agent"
		}
		if strings.Join(tools, ",") != want {
			t.Errorf("expected %s", want)
		}
	}
	t.Logf("verified all five files and worker reuse across two parent turns, %d model calls", a.Session.State.Calls)
}
