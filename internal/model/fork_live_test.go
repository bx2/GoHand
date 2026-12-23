package model

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

// Probe GoHand's fork boundary with synthetic input. Drive one exchange at
// a time: no tool execution, automatic retries, or implicit history replay.
// Set GOHAND_FORK_REPLAY_FIRST=1 on alternate runs to reverse the order.
//
// GOHAND_LIVE_FORKS=chatgpt go test ./internal/model -run '^TestLiveForkStreams$' -count=1 -v
// GOHAND_LIVE_FORKS=api_key go test ./internal/model -run '^TestLiveForkStreams$' -count=1 -v
func TestLiveForkStreams(t *testing.T) {
	mode := os.Getenv("GOHAND_LIVE_FORKS")
	if mode != "chatgpt" && mode != "api_key" {
		t.Skip("GOHAND_LIVE_FORKS=chatgpt uses plan quota; api_key uses paid API tokens")
	}
	c, err := config.New(t.TempDir(), false, nil, Item{
		"model": "gpt-6.1-sol", "auth": mode, "reasoning_effort": "medium", "max_output_tokens": 256,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	token, kind, err := auth.Token(ctx, c, "")
	if err != nil || kind != mode {
		t.Fatalf("need %s authentication: %v", mode, err)
	}
	r := Request{Config: c, ID: files.UUIDHex(), Prompt: "Follow the last instruction. Use tools only when asked.", Tools: Tools("tester")}
	endpoint, headers := requestTarget(c, r.ID, token)
	scope := handshakeScope(endpoint, r.ID, kind, headers)
	open := func() *socketSession {
		t.Helper()
		s, err := dialSocket(ctx, socketKey{socketScope: scope}, headers, idle(c), 0)
		if err != nil {
			t.Fatal(err)
		}
		context.AfterFunc(ctx, s.close)
		t.Cleanup(s.close)
		return s
	}
	type reply struct {
		Result
		id  string
		err error
	}
	shared := open()
	named := true
	run := func(s *socketSession, label, previous string, input ...Item) reply {
		t.Helper()
		r.Items = input
		create, _, err := r.socketCreate(scope)
		if err != nil {
			t.Fatal(err)
		}
		if named && s == shared {
			create["stream_id"] = label
		}
		if previous != "" {
			create["previous_response_id"] = previous
		}
		payload, err := obj.JSON(create, "")
		if err != nil {
			t.Fatal(err)
		}
		cl := NewClient()
		cl.Kind = kind
		cl.Listen = func(k string, e Item) {
			if k != "error" && e["stream_id"] != create["stream_id"] {
				t.Fatalf("%s: %s routed to %v", label, k, e["stream_id"])
			}
		}
		result, err := cl.exchange(r, s, payload)
		if err != nil {
			return reply{err: err}
		}
		if s.previous == "" {
			t.Fatalf("%s: no usable response ID (status %s)", label, result.Status)
		}
		u := result.Usage
		t.Logf("%s %s %s: bytes=%d input=%v cached=%v output=%v", kind, result.Model, label, len(payload), u["input_tokens"], u.Get("input_tokens_details")["cached_tokens"], u["output_tokens"])
		return reply{Result: result, id: s.previous}
	}
	rejected := func(label string, err error) bool {
		var f *Failure
		if errors.As(err, &f) && (f.Code == "previous_response_not_found" || f.Detail == "Invalid `previous_response_id`.") {
			t.Logf("%s %s: previous_response_id rejected (%s)", kind, label, f.Code)
			return true
		}
		return false
	}
	user := func(text string) Item { return User(c.Provider, []Item{Input(text)}) }
	check := func(res reply, want string) {
		t.Helper()
		if res.err != nil {
			t.Fatal(res.err)
		}
		if strings.TrimSpace(res.Text) != want || len(res.Calls) != 0 {
			t.Fatalf("expected %q, got %q and %d calls", want, res.Text, len(res.Calls))
		}
	}
	project, turn := files.ID(4), files.ID(4)
	prefix := user("The project code is " + project + ".\n" + strings.Repeat("Example project: independent modules share a common interface.\n", 320) + "Reply only READY.")
	base := run(shared, "base", "", prefix)
	var f *Failure
	if errors.As(base.err, &f) && strings.Contains(f.Detail, "Unsupported parameter: stream_id") {
		t.Logf("%s: %s; probing the default stream separately", kind, f.Detail)
		shared.close()
		named = false
		shared = open()
		base = run(shared, "base", "", prefix)
	}
	check(base, "READY")
	delta := user("The turn code is " + turn + ". Call spawn_agent once with context fork and task 'Report the project and turn codes'.")
	// Vary the first token so the second request can't reuse the entire task.
	task := func(tag string) Item {
		return user(tag + ": Reply only with the project code, a colon, then the turn code. Do not call tools.")
	}
	want := project + ":" + turn
	other := open()
	if res := run(other, "other socket", base.id, delta, task("A")); !rejected("other socket", res.err) {
		check(res, want)
	}
	other.close()

	// Keep the base on its own stream when possible. The response containing
	// spawn_agent is too late to use as the child's checkpoint (unpaired call).
	spawn := run(shared, "parent", base.id, delta)
	if spawn.err != nil {
		t.Fatal(spawn.err)
	}
	if len(spawn.Calls) != 1 || spawn.Calls[0].Name != "spawn_agent" {
		t.Fatal("expected a single spawn_agent call")
	}
	if args, err := spawn.Calls[0].Arguments(); err != nil || args["context"] != "fork" {
		t.Fatal("expected a fork")
	}

	var child reply
	fork := func(tag string) {
		t.Helper()
		child = run(shared, "child", base.id, delta, task(tag))
		if !named && rejected("child", child.err) {
			return // Still run the control if the default stream lost the checkpoint.
		}
		check(child, want)
	}
	replay := func(tag string) {
		t.Helper()
		full := slices.Concat([]Item{prefix}, base.Items, []Item{delta, task(tag)})
		check(run(open(), "replay", "", full...), want)
	}
	if os.Getenv("GOHAND_FORK_REPLAY_FIRST") == "1" {
		replay("B")
		fork("C")
	} else {
		fork("B")
		replay("C")
	}
	if child.err != nil {
		return // Expected rejection; there is no child branch to continue.
	}

	// Both branches must still continue from their own response.
	private := files.ID(4)
	answer := ToolResult(c.Provider, spawn.Calls[0].ID, "Worker started. Parent code: "+private)
	check(run(shared, "parent", spawn.id, answer, user("Reply only with the parent code.")), private)
	check(run(shared, "child", child.id, user("Repeat your last answer exactly.")), want)
}
