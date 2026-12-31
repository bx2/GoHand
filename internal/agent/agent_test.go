package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func say(s string) Item {
	return Item{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": s}}}
}

func call(n, cmd string) Item {
	return Item{"type": "function_call", "name": "bash", "call_id": n, "arguments": obj.Compact(Item{"command": cmd})}
}

func conversation(t *testing.T, settings Item, script ...[]Item) (*Agent, *[]Item) {
	t.Helper()
	t.Setenv("GOHAND_HOME", t.TempDir())
	var requests []Item
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		i := len(requests)
		requests = append(requests, req)
		mu.Unlock()
		if i >= len(script) {
			t.Errorf("unexpected request #%d", i+1)
			http.Error(w, "no more replies", 403)
			return
		}
		if script[i] == nil {
			http.Error(w, "invalid input", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "id": fmt.Sprintf("r%d", i), "output": script[i], "usage": Item{"input_tokens": 120, "output_tokens": 20}})
	}))
	t.Cleanup(srv.Close)
	// The supplied settings belong to the mock server, not another endpoint.
	c, err := config.New(t.TempDir(), true, settings.With(Item{"api_base": srv.URL, "auth": "none"}), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := CreateSession(c, true)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(s, c)
	if err != nil {
		t.Fatal(err)
	}
	a.Terminal = true
	return a, &requests
}

func submit(t *testing.T, a *Agent, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if result := a.Submit(ctx, Message{Text: text}, false); !result.OK() {
		t.Fatalf("submit: %+v", result)
	}
}

func TestEditAndResume(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("old answer")}, []Item{say("new answer")})
	a.EnableTracing()
	submit(t, a, "old question")
	s := a.Session
	prior := files.Text(s.File(session.HistoryFile))
	if err := os.WriteFile(s.File("transcript.json"), []byte(`{"items":[{"type":"message","role":"user","content":"changed context"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := session.Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := New(loaded, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	other.EnableTracing()
	other.Terminal = true
	submit(t, other, "new question")
	got := obj.Compact((*req)[1]["input"])
	if !strings.Contains(got, "changed context") || strings.Contains(got, "old answer") {
		t.Fatal(got)
	}
	for _, html := range []bool{false, true} {
		export := s.Report(html)
		if !strings.Contains(export, "old answer") || !strings.Contains(export, "new answer") || strings.Contains(export, "changed context") {
			t.Fatal(export)
		}
	}
	if err = other.Rewind(1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files.Text(s.File("transcript.json")), "changed context") || strings.Contains(s.Report(false), "new answer") {
		t.Fatal("rewind rebuilt context from history or retained a later answer")
	}
	if !strings.HasPrefix(files.Text(s.File(session.HistoryFile)), prior) {
		t.Fatal("overwrote history")
	}
	if err = other.Rewind(0); err != nil || !other.First() || len(other.items) != 0 {
		t.Fatal(err, other.items)
	}
	n := 0
	edits, err := s.WalkTrace(func(e session.TraceEntry) {
		if !e.Verified() || obj.Compact(e.Body()) != obj.Compact((*req)[n]) {
			t.Errorf("trace %d did not match request", n)
		}
		n++
	})
	if n != 2 || err != nil || edits != 1 {
		t.Fatal(n, edits, err)
	}
}

func TestBadEditRollback(t *testing.T) {
	cmd := `echo '{"items":[{"type":"bad_edit"}]}' > "$GOHAND_SESSION/transcript.json"`
	a, req := conversation(t, nil, []Item{call("c1", `echo once >> count; echo first`), call("c2", cmd)}, nil, []Item{say("fixed")})
	submit(t, a, "question")
	after, restored := (*req)[1].Objects("input"), (*req)[2].Objects("input")
	if after[0].String("type") != "bad_edit" || !strings.Contains(obj.Compact(restored), "question") || !strings.Contains(obj.Compact(restored), "last accepted") {
		t.Fatal(after, restored)
	}
	// The command itself contains the rejected JSON; check actual items,
	// not substrings of the shell script in its arguments.
	var ids []string
	for _, it := range restored {
		if it.String("type") == "bad_edit" {
			t.Fatal("rejected edit survived")
		}
		if id := it.String("call_id"); id != "" {
			ids = append(ids, id)
		}
		if model.AnswerID(it) == "c1" && !strings.Contains(it.String("output"), "first") {
			t.Fatal(it)
		}
	}
	if strings.Join(ids, ",") != "c1,c2,c1,c2" || len(model.Open(restored)) != 0 {
		t.Fatalf("missing tool pairs on retry: %v", restored)
	}
	if !strings.Contains(a.Session.Report(false), "count") || files.Text(a.Config.Dir+"/count") != "once\n" {
		t.Fatal("missing tool in history or command rerun")
	}
}

func TestContextFork(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("before fork")})
	submit(t, a, "test")
	b, err := a.Session.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if b.CacheID == a.Session.CacheID || !strings.Contains(b.Report(false), "before fork") {
		t.Fatal(b)
	}
	files.Write(b.File("transcript.json"), []byte(`{"items":[]}`))
	if !strings.Contains(files.Text(a.Session.File("transcript.json")), "before fork") {
		t.Fatal("shared transcript")
	}
}

func TestCompaction(t *testing.T) {
	a, req := conversation(t, Item{"compaction": Item{"enabled": false, "keep_recent_tokens": 1}}, []Item{say(strings.Repeat("older ", 1500))}, []Item{say("last answer")}, []Item{say("short summary")}, []Item{say("prefix summary")})
	submit(t, a, "old")
	submit(t, a, "new")
	last := a.Session.State.LastResponse
	if last.FirstTextMS != last.DurationMS || last.DurationMS == 0 || last.CacheReported {
		t.Fatal(last)
	}
	if err := a.Compact(t.Context()); err != nil {
		t.Fatal(a.Session.Events())
	}
	if len(*req) != 4 || len((*req)[2].Objects("tools")) != 0 || len((*req)[3].Objects("tools")) != 0 {
		t.Fatal("unexpected summary request")
	}
	context := obj.Compact(a.items)
	if !strings.Contains(context, "short summary") || strings.Contains(context, "older older") || !strings.Contains(a.Session.Report(false), "older older") {
		t.Fatalf("failed to compact independently of history: %.300s", context)
	}
	if a.Session.State.Calls != 4 || a.Session.State.LastResponse != last {
		t.Fatal(a.Session.State)
	}
	events, err := a.Session.Events()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range events {
		if ev.String("purpose") == "compaction" {
			n++
			if ev.Int("duration_ms") == 0 || ev["cached_tokens"] != nil {
				t.Fatal(ev)
			}
		}
	}
	if n != 2 {
		t.Fatal(n)
	}
}

type transport func(r *http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestSubscriptionClock(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "reasoning_effort": "persistent"})
	c := a.Config
	c.Base, c.Steering = config.OpenAI, false
	if err := a.Update(c); err != nil {
		t.Fatal(err)
	}
	a.Client.Credentials = func(context.Context, config.Config, string) (string, string, error) {
		return "subscription-token", "chatgpt", nil
	}
	var requests []Item
	a.Client.HTTP.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer subscription-token" {
			t.Fatal("missing subscription token")
		}
		var d Item
		json.NewDecoder(r.Body).Decode(&d)
		requests = append(requests, d)
		output := []Item{say("done")}
		if len(requests) == 1 {
			output = []Item{{"type": "function_call", "namespace": "clock", "name": "curr_time", "call_id": "c1", "arguments": "{}"}, {"type": "function_call", "namespace": "clock", "name": "sleep", "call_id": "c2", "arguments": `{"duration_ms":1}`}}
		}
		raw := "data: " + obj.Compact(Item{"type": "response.completed", "response": Item{"status": "completed", "output": output}}) + "\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(raw))}, nil
	})
	submit(t, a, "work")
	if len(requests) != 2 {
		t.Fatal(len(requests))
	}
	items := requests[1].Objects("input")
	text := obj.Compact(items)
	if requests[0].Get("reasoning").String("effort") != "disabled" || !strings.Contains(text, "It is ") || !strings.Contains(text, "UTC.") || !strings.Contains(text, "Waited ") || strings.Contains(text, "unknown tool") || strings.Contains(files.Text(a.Session.File(session.HistoryFile)), "subscription-token") {
		t.Fatalf("clock call: %s", text)
	}
	for _, r := range requests {
		if !strings.Contains(obj.Compact(r["input"]), model.UTC(time.Unix(a.Session.State.Deadline, 0))) {
			t.Fatal("changing task deadline")
		}
	}
}

func TestWakeOnQueuedMessage(t *testing.T) {
	a, _ := conversation(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	a.Session.State.Deadline = time.Now().Add(time.Hour).Unix()
	done := make(chan string, 1)
	go func() { done <- a.Wait(ctx, 60000) }()
	a.Queue(Message{Text: "wake"})
	if msg := <-done; !strings.Contains(msg, "user") {
		t.Fatal(msg)
	}
}

func TestCancellation(t *testing.T) {
	a, _ := conversation(t, nil, []Item{call("a", "sleep 60")})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	res := a.Submit(ctx, Message{Text: "stop"}, false)
	if res.Status != "interrupted" || time.Since(start) > 4*time.Second || len(model.Open(a.items)) != 0 {
		t.Fatal(res, a.items)
	}
}

func TestSessionCostCeiling(t *testing.T) {
	for _, tt := range []struct {
		name   string
		budget float64
		known  bool
		cost   float64
	}{
		{"zero", 0, true, 0}, {"unknown", 10, false, 0}, {"exhausted", 1, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, req := conversation(t, Item{"max_cost_usd": tt.budget})
			a.Session.State.Known = tt.known
			a.Session.State.Cost = tt.cost
			result := a.Submit(t.Context(), Message{Text: "don't spend"}, false)
			if result.Status != "stopped_max_cost" || len(*req) != 0 {
				t.Fatalf("%+v, requests %d", result, len(*req))
			}
		})
	}
}

func TestSessionCostBetweenSummaries(t *testing.T) {
	a, req := conversation(t, Item{"max_cost_usd": 0.000001, "compaction": Item{"keep_recent_tokens": 1}}, []Item{say("small")})
	a.items = []Item{model.User(a.Config.Provider, []Item{model.Input(strings.Repeat("older ", 200))}), say("ok"), model.User(a.Config.Provider, []Item{model.Input("current")}), say(strings.Repeat("long ", 200))}
	if a.compact(t.Context(), "manual") || len(*req) != 1 || a.costStop() == "" || len(a.items) != 4 {
		t.Fatalf("requests: %d; state: %+v; items: %d", len(*req), a.Session.State, len(a.items))
	}
}

func TestRewindDeltaAfterFork(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say(strings.Repeat("older ", 1500))}, []Item{say("middle answer")}, []Item{say("last answer")})
	submit(t, a, "begin")
	submit(t, a, "middle")
	before := obj.Compact(a.items)
	submit(t, a, "last")
	var ids []string
	for _, e := range a.Session.Visible() {
		if e["type"] == "user" {
			ids = append(ids, e.String("checkpoint"))
		}
	}
	if len(ids) != 3 {
		t.Fatal(ids)
	}
	latest := files.Text(a.Session.File(".checkpoints/" + ids[2]))
	if strings.Contains(latest, "older older") || !strings.Contains(latest, ids[1]) {
		t.Fatal("the third checkpoint duplicated the first reply or lost its base")
	}
	branch, err := a.Session.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Session.Remove(false); err != nil {
		t.Fatal(err)
	}
	child, err := New(branch, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Rewind(2); err != nil {
		t.Fatal(err)
	}
	if obj.Compact(child.items) != before || strings.Join(branch.Prompts(), ",") != "begin,middle" {
		t.Fatal("fork did not restore its own pre-turn context and history")
	}
}

func TestExpiredClockAfterRestart(t *testing.T) {
	a, req := conversation(t, Item{"model": config.PersistentModel, "reasoning_effort": "persistent"})
	a.Session.State.Deadline = time.Now().Add(-1 * time.Second).Unix()
	if err := a.save("running"); err != nil {
		t.Fatal(err)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if result := b.Wait(ctx, 43200000); !strings.HasPrefix(result, "Waited ") {
		t.Fatal("expired clock did not end sleep:", result)
	}
	if result := b.loop(ctx, false); result.Status != "error" || !strings.Contains(result.Summary, "deadline") || len(*req) != 0 {
		t.Fatal(result, *req)
	}
}

func TestPersistentSummary(t *testing.T) {
	for _, kind := range []string{"api_key", "chatgpt"} {
		t.Run(kind, func(t *testing.T) {
			a, req := conversation(t, Item{"model": config.PersistentModel, "reasoning_effort": "persistent", "compaction": Item{"enabled": true, "threshold_tokens": 2000, "keep_recent_tokens": 200}}, []Item{say("summary")}, []Item{say("done")})
			a.Client.Credentials = func(context.Context, config.Config, string) (string, string, error) { return "test", kind, nil }
			a.items = []Item{model.User(a.Config.Provider, []Item{model.Input("first")})}
			deadline := time.Now().Add(2 * time.Minute).Unix()
			if kind == "chatgpt" {
				a.Session.State.Deadline = deadline
			} else {
				a.items = append(a.items, Item{"type": "reasoning_deadline", "deadline": deadline})
			}
			a.items = append(a.items, say(strings.Repeat("old", 5000)), model.User(a.Config.Provider, []Item{model.Input(strings.Repeat("next", 250))}))
			if err := a.save("running"); err != nil {
				t.Fatal(err)
			}
			a.Estimate = 4000
			if result := a.loop(t.Context(), true); !result.OK() || len(*req) != 2 {
				t.Fatal(result, len(*req))
			}
			summary, continuation := (*req)[0], (*req)[1]
			if len(summary.Objects("tools")) != 0 || summary.Get("reasoning").String("effort") != "low" {
				t.Fatal("summary inherited persistent settings")
			}
			data := obj.Compact(continuation["input"])
			if kind == "chatgpt" {
				if !strings.Contains(data, model.UTC(time.Unix(deadline, 0))) || continuation.Get("reasoning").String("effort") != "disabled" {
					t.Fatal("compaction changed subscription deadline")
				}
			} else if strings.Count(data, "reasoning_deadline") != 1 {
				t.Fatal("compaction dropped or duplicated the hosted deadline")
			}
		})
	}
}

func TestEditWithoutRecoveryFile(t *testing.T) {
	const edit = `{"items":[{"type":"bad_edit"}]}`
	writeEdit := func(path string) error { return files.Write(path, []byte(edit)) }

	for _, setup := range []string{"first prompt", "trim and reopen", "retry initial context"} {
		t.Run(setup, func(t *testing.T) {
			a, requests := conversation(t, nil, nil, []Item{say("recovered")})
			if err := a.Session.EditTranscript(writeEdit); err != nil {
				t.Fatal(err)
			}
			switch setup {
			case "retry initial context":
				turn := Turn{Message: Message{Text: "first prompt"}, InitialContext: func() (string, error) {
					return "", fmt.Errorf("initial context unavailable")
				}}
				if result := a.RunTurn(t.Context(), turn); result.OK() || !strings.Contains(result.Summary, "initial context unavailable") || len(*requests) != 0 {
					t.Fatal(result, *requests)
				}
			case "trim and reopen":
				if err := a.Trim(t.Context()); err != nil {
					t.Fatal(err)
				}
				saved, err := session.Open(a.Session.Path)
				if err != nil {
					t.Fatal(err)
				}
				a, err = New(saved, a.Config)
				if err != nil {
					t.Fatal(err)
				}
				a.Terminal = true
			}
			submit(t, a, "first prompt")
			if len(*requests) != 2 || !strings.Contains(obj.Compact((*requests)[0]["input"]), "bad_edit") {
				t.Fatal("expected the edit to be tried and rejected")
			}
			if got := obj.Compact((*requests)[1]["input"]); strings.Contains(got, "bad_edit") || strings.Count(got, "first prompt") != 1 {
				t.Fatal(got)
			}
		})
	}

	afterEdit := func(t *testing.T) (*Agent, *[]Item, []byte) {
		t.Helper()
		a, requests := conversation(t, nil, []Item{say("accepted")}, nil, []Item{say("retried")})
		submit(t, a, "original instructions")
		original, err := os.ReadFile(a.Session.File(session.TranscriptFile))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(a.Session.File(session.RecoveryFile)); err != nil {
			t.Fatal(err)
		}
		if err := a.Session.EditTranscript(writeEdit); err != nil {
			t.Fatal(err)
		}
		return a, requests, original
	}

	t.Run("retry after accepted turn", func(t *testing.T) {
		a, requests, original := afterEdit(t)
		for range 2 {
			result := a.Submit(t.Context(), Message{Text: "next"}, false)
			if result.Status != "error" || !strings.Contains(result.Summary, session.RecoveryFile) || len(*requests) != 1 {
				t.Fatalf("result=%+v requests=%d last input=%s", result, len(*requests), obj.Compact((*requests)[len(*requests)-1]["input"]))
			}
			if files.Text(a.Session.File(session.TranscriptFile)) != edit || files.Exists(a.Session.File(session.RecoveryFile)) {
				t.Fatal("overwrote or promoted the unverified edit")
			}
		}
		if err := files.Write(a.Session.File(session.RecoveryFile), original); err != nil {
			t.Fatal(err)
		}
		submit(t, a, "replacement")
		if len(*requests) != 3 || !strings.Contains(obj.Compact((*requests)[2]["input"]), "original instructions") {
			t.Fatal("retry did not use the restored baseline")
		}
	})

	t.Run("reopen after accepted turn", func(t *testing.T) {
		a, _, original := afterEdit(t)
		saved, err := session.Open(a.Session.Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := New(saved, a.Config); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected a missing baseline error, got %v", err)
		}
		if err := files.Write(saved.File(session.TranscriptFile), original); err != nil {
			t.Fatal(err)
		}
		if _, err := New(saved, a.Config); err != nil {
			t.Fatalf("could not reopen the restored transcript: %v", err)
		}
	})
}

func TestRejectedEditKeepsNewUserInputs(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			a, requests := conversation(t, nil, []Item{say("old answer")}, nil, []Item{say("recovered")})
			submit(t, a, "original prompt")
			path := a.Session.File("transcript.json")
			if err := files.Write(path, []byte(`{"items":[{"type":"bad_edit"}]}`)); err != nil {
				t.Fatal(err)
			}
			want := []string{"original prompt", "old answer"}
			if restart {
				if err := a.AddContext("added context"); err != nil {
					t.Fatal(err)
				}
				want = append(want, "added context")
				s, err := session.Open(a.Session.Path)
				if err != nil {
					t.Fatal(err)
				}
				a, err = New(s, a.Config)
				if err != nil {
					t.Fatal(err)
				}
			}
			a.Queue(Message{Text: "queued request"})
			submit(t, a, "latest prompt")
			want = append(want, "latest prompt", "queued request")
			if len(*requests) != 3 || !strings.Contains(obj.Compact((*requests)[1]["input"]), "bad_edit") {
				t.Fatal("expected rejection and one retry")
			}
			for _, got := range []string{obj.Compact((*requests)[2]["input"]), files.Text(path)} {
				if strings.Contains(got, "bad_edit") {
					t.Fatal(got)
				}
				prev := -1
				for _, part := range want {
					pos := strings.Index(got, part)
					if pos <= prev || strings.Count(got, part) != 1 {
						t.Fatalf("lost, reordered or duplicated %q: %s", part, got)
					}
					prev = pos
				}
			}
		})
	}
}

func TestRejectedCompactionKeepsQueuedInput(t *testing.T) {
	a, requests := conversation(t, nil, []Item{say(strings.Repeat("older ", 1500))}, []Item{say("temporary summary")}, nil, []Item{say("recovered")})
	submit(t, a, "first prompt")
	a.Config.Compaction = Item{"enabled": true, "threshold_tokens": 1, "keep_recent_tokens": 1}
	a.Queue(Message{Text: "additional question"})
	submit(t, a, "main question")
	if len(*requests) != 4 || !strings.Contains(obj.Compact((*requests)[2]["input"]), "temporary summary") {
		t.Fatalf("expected one summary, one rejection and one retry, got %d calls", len(*requests))
	}
	for _, got := range []string{obj.Compact((*requests)[3]["input"]), files.Text(a.Session.File("transcript.json"))} {
		if strings.Contains(got, "temporary summary") || strings.Count(got, "additional question") != 1 || strings.Count(got, "main question") != 1 {
			t.Fatal("compaction recovery lost or duplicated user messages")
		}
	}
}

func TestRewindDoesNotResetCostForAnotherWriter(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("one")}, []Item{say("two")}, []Item{say("over budget")})
	submit(t, a, "first")
	original := a.Session.State
	other, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	other.Terminal = true
	submit(t, other, "second")
	if err = other.Rewind(1); err != nil {
		t.Fatal(err)
	}
	charged := other.Session.State
	if original.Hash != charged.Hash || !charged.Known || charged.Cost <= original.Cost {
		t.Fatalf("invalid fixture: before=%+v after=%+v", original, charged)
	}
	limit := charged.Cost
	other.Config.MaxCost = &limit
	if err := other.Session.SaveConfig(other.Config); err != nil {
		t.Fatal(err)
	}
	result := a.Submit(t.Context(), Message{Text: "must not spend"}, false)
	if result.Status != "stopped_max_cost" || len(*req) != 2 || a.Session.State.Calls != 2 {
		t.Fatalf("after rewind: status=%q requests=%d recorded calls=%d, cost=%g (limit %g)", result.Status, len(*req), a.Session.State.Calls, a.Session.State.Cost, limit)
	}
}

func TestFailedWriterRefreshCannotOverwriteMissingTranscript(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("one")}, []Item{say("unexpected")})
	other, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	submit(t, other, "saved by other writer")
	if err = os.Remove(a.Session.File("transcript.json")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if result := a.Submit(t.Context(), Message{Text: "retry"}, false); result.Status != "error" {
			t.Fatalf("missing transcript was replaced; status=%s requests=%d", result.Status, len(*req))
		}
	}
	if !strings.Contains(files.Text(a.Session.File(".last-good.json")), "saved by other writer") {
		t.Fatal("lost recovery transcript")
	}
}

func TestAccountUsesServedTier(t *testing.T) {
	a, _ := conversation(t, Item{"service_tier": "fast"})
	for _, tc := range []struct {
		served string
		want   float64
	}{
		{"default", .2}, {"", .6}, {"priority", 1},
	} {
		a.account(Item{"input_tokens": 100000, "output_tokens": 0, "service_tier": tc.served}, "")
		if !a.Session.State.Known || a.Session.State.Cost != tc.want || a.Config.Tier != "fast" {
			t.Fatalf("served=%q total=%g requested=%s", tc.served, a.Session.State.Cost, a.Config.Tier)
		}
	}
}

func TestMidTurnRecoveryUsesNewlyAcceptedEdit(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("old")}, []Item{call("edit", `echo '{"items":[{"type":"bad_edit"}]}' > "$GOHAND_SESSION/transcript.json"`)}, nil, []Item{say("recovered")})
	submit(t, a, "before")
	if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{say("accepted edit")}}); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "next")
	restored := obj.Compact((*req)[3]["input"])
	if !strings.Contains(restored, "accepted edit") || strings.Count(restored, "function_call_output") != 1 || strings.Count(restored, "next") != 1 || strings.Contains(restored, "before") {
		t.Fatal(restored)
	}
}

func TestUnreportedUsageAndProviderCost(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage Item
		known bool
		cost  float64
	}{
		{"no counters", Item{}, false, 0},
		{"served tier only", Item{"service_tier": "default"}, false, 0},
		{"partial counters", Item{"input_tokens": 42000}, false, 0},
		{"explicit zero", Item{"input_tokens": 0, "output_tokens": 0}, true, 0},
		{"provider cost", Item{"cost_usd": 0.125}, true, 0.125},
		{"invalid counter", Item{"input_tokens": "unknown", "output_tokens": 0}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := conversation(t, nil)
			a.account(tc.usage, "")
			if a.Session.State.Known != tc.known || a.Session.State.Cost != tc.cost {
				t.Errorf("known=%v cost=%g", a.Session.State.Known, a.Session.State.Cost)
			}
		})
	}
}

func TestInteractiveInstructionFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	system, personal := filepath.Join(home, "system"), filepath.Join(home, "personal")
	const template = "Custom {image_part}: {transcript_path}\nTool: bash.\n"
	if err := files.Write(system, []byte(template)); err != nil {
		t.Fatal(err)
	}
	if err := files.Write(personal, []byte("before startup")); err != nil {
		t.Fatal(err)
	}
	a, requests := conversation(t, Item{"system_prompt_path": system, "global_agents_path": personal}, []Item{say("ok")})
	if got := files.Text(a.Session.File("prompt.md")); got != template+prompts["interactive"] {
		t.Fatalf("saved prompt: %q", got)
	}
	turn := Turn{Message: Message{Text: "question"}, InitialContext: func() (string, error) { return config.ContextBlock(a.Config, "") }}
	if err := os.Remove(personal); err != nil {
		t.Fatal(err)
	}
	if result := a.RunTurn(t.Context(), turn); result.OK() || !strings.Contains(result.Summary, "globals.agents_path") || !a.First() || len(*requests) != 0 {
		t.Fatal("missing file did not stop the first turn", result)
	}
	if err := files.Write(personal, []byte("at submission")); err != nil {
		t.Fatal(err)
	}
	if result := a.RunTurn(t.Context(), turn); !result.OK() {
		t.Fatal(result)
	}
	req := (*requests)[0]
	want := "Custom an input_image part: " + a.Session.File(session.TranscriptFile) + "\nTool: bash.\n" + prompts["interactive"] + prompts["progress"]
	if req.String("instructions") != want || !strings.Contains(obj.Compact(req["input"]), "at submission") {
		t.Fatal("incorrect prompt or stale first-turn instructions")
	}
}

func TestPersistentPrefixResumeAndRewind(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "reasoning_effort": "high"},
		[]Item{say("ordinary")}, []Item{say("persistent").With(Item{"phase": "final_answer"})},
		[]Item{say("after").With(Item{"phase": "commentary"}), {"type": "function_call", "name": "curr_time", "namespace": "clock", "call_id": "blocked", "arguments": "{}"}},
		[]Item{say("done")})
	usePlan := func(a *Agent) {
		a.Client.Credentials = func(context.Context, config.Config, string) (string, string, error) {
			return "fixture-key", "chatgpt", nil
		}
	}
	effort := func(e string) {
		t.Helper()
		c := a.Config
		c.Steering = false
		c.Effort = e
		if err := a.Update(c); err != nil {
			t.Fatal(err)
		}
	}
	usePlan(a)
	effort("high")
	submit(t, a, "ordinary first")
	check := func(want bool) {
		t.Helper()
		body := a.request().Body(true, false)
		if got := body.Get("tool_choice")["type"] == "allowed_tools"; got != want || a.Session.State.PersistentPrefix != want {
			t.Fatalf("want preserved prefix %v, got %v, state %+v", want, got, a.Session.State)
		}
	}
	check(false)
	effort("persistent")
	effort("high")
	check(false)
	effort("persistent")
	submit(t, a, "use persistent")
	effort("high")
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	a, err = New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	a.Terminal = true
	usePlan(a)
	check(true)
	submit(t, a, "now high")
	check(true)
	text := obj.Compact(a.request().Body(true, false)["input"])
	if !strings.Contains(text, "unknown tool clock.curr_time") || strings.Contains(text, "<persistent_mode>") || a.Session.State.Deadline != 0 {
		t.Fatal("ordinary mode enabled persistent features:", text)
	}
	if !strings.Contains(text, `"phase":"final_answer"`) || !strings.Contains(text, `"phase":"commentary"`) {
		t.Fatal(text)
	}
	if err := a.Rewind(2); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := a.Rewind(1); err != nil {
		t.Fatal(err)
	}
	check(false)
}
