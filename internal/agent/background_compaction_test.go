package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func nearLimit(t *testing.T) *Agent {
	t.Helper()
	a, _ := conversation(t, Item{"compaction": Item{"background": true, "keep_recent_tokens": 1, "enabled": true}})
	a.items = []Item{studyUser(strings.Repeat("older ", 5000)), say("historical response"), studyUser("retained question")}
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	a.Config.Compaction["threshold_tokens"] = a.tokens() + 100
	return a
}

// Neither provider request can finish until the other starts. The third
// request needs the edited prefix plus everything that arrived in the meantime.
func TestBackgroundCompactionOverlapsAndKeepsNewWork(t *testing.T) {
	a := nearLimit(t)
	started, release := make(chan struct{}), make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, _ string, results map[string]string) []Item {
		input := obj.Compact(req["input"])
		if len(req.Objects("tools")) == 0 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			if !strings.Contains(input, "older older") || strings.Contains(input, "continue now") {
				t.Error("wrong snapshot")
			}
			return []Item{say("earlier summary")}
		}
		if results["later"] == "" {
			select {
			case <-started:
			case <-ctx.Done():
				return nil
			}
			a.Queue(Message{Text: "correction while summarizing"})
			close(release)
			return []Item{call("later", "echo new-work")}
		}
		for _, key := range []string{"earlier summary", "continue now", "correction while summarizing", "new-work"} {
			if !strings.Contains(input, key) {
				t.Errorf("lost %s", key)
			}
		}
		if strings.Contains(input, "older older") || len(model.Open(req.Objects("input"))) != 0 {
			t.Error("summary not applied or broken call pairs")
		}
		return []Item{say("final answer")}
	})
	// The next request must wait for the in-flight job rather than run a
	// second summary. Our mock's measured prefix is only 100 tokens.
	a.Notify = func(kind string, _ Item) {
		if kind == "tool_end" {
			a.Session.State.Context = a.compactionLimit()
		}
	}
	submit(t, a, "continue now")
	m := a.Session.State
	if m.Calls != 3 || m.Input != 300 || m.Output != 30 || m.LastResponse.Input != 100 || m.Tools != 1 {
		t.Fatal(m)
	}
	changes := trimEvents(t, a, "compaction")
	if len(changes) != 1 || changes[0].String("reason") != "background" {
		t.Fatal(changes)
	}
	var archive struct{ Items []Item }
	if err := files.ReadJSON(changes[0].String("archive"), &archive); err != nil || !strings.Contains(obj.Compact(archive.Items), "correction while summarizing") {
		t.Fatal("wrong archive", err)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil || s.State.Calls != 3 || s.State.Cost != 0.03 {
		t.Fatal(s.State, err)
	}
}

func TestBackgroundCompactionDiscardAndCharge(t *testing.T) {
	for _, mode := range []string{"edit", "replaced prefix", "empty"} {
		t.Run(mode, func(t *testing.T) {
			a := nearLimit(t)
			a.Session.State.LastResponse.Input = 313
			teamProvider(t, a, func(context.Context, Item, string, map[string]string) []Item {
				if mode == "empty" {
					return []Item{say("")}
				}
				return []Item{say("stale summary")}
			})
			var b compactionLoop
			b.beforeCall(t.Context(), a)
			if b.job == nil {
				t.Fatal("not started")
			}
			<-b.job.done
			switch mode {
			case "edit":
				if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{studyUser("edited")}}); err != nil {
					t.Fatal(err)
				}
				a.reload("mid-turn")
			case "replaced prefix":
				a.items[0] = studyUser("edited")
			}
			if b.finish(t.Context(), a, true) || a.Session.State.Calls != 1 || a.Session.State.LastResponse.Input != 313 || len(trimEvents(t, a, "compaction")) != 0 {
				t.Fatal("published stale result or lost usage")
			}
			if mode != "empty" && !strings.Contains(obj.Compact(a.items), "edited") {
				t.Fatal("lost edit")
			}
		})
	}
}

func TestBackgroundCompactionStopsWithTurn(t *testing.T) {
	a := nearLimit(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, _ string, _ map[string]string) []Item {
		if len(req.Objects("tools")) == 0 {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil
		}
		select {
		case <-started:
		case <-ctx.Done():
			return nil
		}
		return []Item{say("finished first")}
	})
	submit(t, a, "go")
	select {
	case <-stopped:
	default:
		t.Fatal("summary outlived turn")
	}
	if a.Session.State.Calls != 1 || !strings.Contains(obj.Compact(a.items), "finished first") {
		t.Fatal("wrong final context")
	}
}

func TestBackgroundCompactionGuards(t *testing.T) {
	for _, mode := range []string{"default", "too early", "max cost", "trace", "pending", "trim first"} {
		t.Run(mode, func(t *testing.T) {
			a := nearLimit(t)
			switch mode {
			case "default":
				delete(a.Config.Compaction, "background")
			case "too early":
				a.Config.Compaction["threshold_tokens"] = a.tokens() * 2
			case "max cost":
				limit := 10.0
				a.Config.MaxCost = &limit
			case "trace":
				a.EnableTracing()
			case "pending":
				a.Session.State.Pending = true
			case "trim first":
				a.items, _ = migrations[0].history(t, 2000, false)
				a.Config.Compaction["threshold_tokens"] = a.tokens() + 100
			}
			var b compactionLoop
			defer b.stop(a)
			b.beforeCall(t.Context(), a)
			if b.job != nil || a.Session.State.Calls != 0 {
				t.Fatal("unexpected speculation")
			}
			if mode == "trim first" && !strings.Contains(obj.Compact(a.items), "characters trimmed") {
				t.Fatal("didn't trim")
			}
		})
	}
}

func TestBackgroundCompactionOverflow(t *testing.T) {
	for _, failFirst := range []bool{false, true} {
		a := nearLimit(t)
		var summaries, regular int
		a.Client.HTTP.Transport = transport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			var body Item
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return nil, err
			}
			response := func(status int, content string) (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(content))}, nil
			}
			reply := "done"
			if len(body.Objects("tools")) == 0 {
				summaries++
				reply = "recovered context"
				if failFirst && summaries == 1 {
					reply = ""
				}
			} else {
				regular++
				if regular == 1 {
					return response(400, `{"error":{"code":"context_length_exceeded","message":"context length exceeded"}}`)
				}
				if !strings.Contains(obj.Compact(body["input"]), "recovered context") {
					t.Error("retry didn't use summary")
				}
			}
			return response(200, obj.Compact(Item{"status": "completed", "output": []Item{say(reply)}, "usage": Item{"input_tokens": 20, "output_tokens": 2}}))
		})
		submit(t, a, "retry me")
		want := 1
		if failFirst {
			want++
		}
		if regular != 2 || summaries != want || a.Session.State.Calls != want+1 {
			t.Fatal(regular, summaries, a.Session.State)
		}
	}
}

func TestBackgroundCompactionSplitCancellation(t *testing.T) {
	a := nearLimit(t)
	// Force a split by retaining a call after the start of the active turn.
	a.items = append(a.items, call("id", "echo ok"), model.ToolResult(a.Config.Provider, "id", "ok"))
	second := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, _ Item, input string, _ map[string]string) []Item {
		if strings.Contains(input, "retained question") {
			close(second)
			<-ctx.Done()
			return nil
		}
		return []Item{say("complete first part")}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var b compactionLoop
	b.beforeCall(ctx, a)
	select {
	case <-second:
		cancel()
	case <-ctx.Done():
		t.Fatal("no second summary")
	}
	b.stop(a)
	if a.Session.State.Calls != 1 || len(trimEvents(t, a, "compaction")) != 0 || len(model.Open(a.items)) != 0 {
		t.Fatal("wrong accounting or applied partial work")
	}
}

func TestBackgroundCompactionCancelledAtThreshold(t *testing.T) {
	a := nearLimit(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	cancelNow := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, _ Item, _ string, _ map[string]string) []Item {
		close(started)
		select {
		case <-cancelNow:
			cancel()
		case <-ctx.Done():
		}
		return nil
	})
	var b compactionLoop
	b.beforeCall(ctx, a)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("summary didn't start")
	}
	a.items = append(a.items, studyUser(strings.Repeat("later ", 1000)))
	starts := 0
	a.Notify = func(kind string, _ Item) {
		if kind == "compaction_start" {
			starts++
		}
	}
	close(cancelNow)
	b.beforeCall(ctx, a)
	if b.job != nil || starts != 0 || a.Session.State.Calls != 0 {
		t.Fatal("unexpected blocking fallback after cancellation")
	}
}
