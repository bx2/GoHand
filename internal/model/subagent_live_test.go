package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

// Deliberately bypass retries and full-history fallback: they would mask a
// rejected continuation. Only synthetic input; no tool execution or session log.
func TestLiveSubagentConnections(t *testing.T) {
	if os.Getenv("GOHAND_LIVE_SUBAGENTS") != "chatgpt" {
		t.Skip("opt in with GOHAND_LIVE_SUBAGENTS=chatgpt; uses plan quota")
	}
	c, err := config.New(t.TempDir(), false, nil, Item{"model": config.PersistentModel, "auth": "chatgpt", "reasoning_effort": "high"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	token, kind, err := auth.Token(ctx, c, "")
	if err != nil || kind != "chatgpt" {
		t.Fatalf("ChatGPT sign-in required: %v", err)
	}
	id := files.UUIDHex()
	marker := files.ID(4)
	prefix := Note(c.Provider, "The marker is "+marker+".\n"+strings.Repeat("Example project: independent modules share a common interface.\n", 240)+"Reply only with the marker.")
	parent := Request{Config: c, ID: id, Prompt: "Follow the last instruction. Don't use tools.", Items: []Item{prefix}, Tools: Tools("tester")}
	type sample struct {
		start, first, end time.Duration
		result            Result
		err               error
		previous          string
	}
	run := func(r Request, previous string, zero time.Time, keepOpen bool) sample {
		x := sample{start: time.Since(zero)}
		cl := NewClient()
		cl.Kind = kind
		cl.Listen = func(k string, d Item) {
			if x.first == 0 && k == "response.output_text.delta" && strings.TrimSpace(d.String("delta")) != "" {
				x.first = time.Since(zero)
			}
		}
		endpoint, h := requestTarget(c, r.ID, token)
		create, key, err := r.socketCreate(handshakeScope(endpoint, r.ID, kind, h))
		if err != nil {
			return sample{err: err}
		}
		if previous != "" {
			create["previous_response_id"] = previous
		}
		payload, err := obj.JSON(create, "")
		if err != nil {
			return sample{err: err}
		}
		s, err := dialSocket(ctx, key, h, idle(c), len(payload))
		if err != nil {
			return sample{err: err}
		}
		if keepOpen {
			t.Cleanup(s.close)
		} else {
			defer s.close()
		}
		stop := context.AfterFunc(ctx, s.close)
		defer stop()
		x.result, x.err = cl.exchange(r, s, payload)
		x.end = time.Since(zero)
		x.previous = s.previous
		return x
	}
	report := func(label string, x sample) {
		if x.err != nil {
			var f *Failure
			code := ""
			if errors.As(x.err, &f) {
				code = f.Code
			}
			t.Logf("%s error=%s %v", label, code, x.err)
			return
		}
		u := x.result.Usage
		in, cached, out := u.Int("input_tokens"), u.Get("input_tokens_details").Int("cached_tokens"), u.Int("output_tokens")
		cost, known := c.Cost(in, cached, 0, out)
		t.Logf("%s first=%dms end=%dms ttft=%dms in=%d cached=%v out=%d cost=%.6f known=%v correct=%v", label, x.first.Milliseconds(), x.end.Milliseconds(), (x.first - x.start).Milliseconds(), in, u.Get("input_tokens_details")["cached_tokens"], out, cost, known, strings.HasPrefix(strings.TrimSpace(x.result.Text), marker))
	}
	seed := run(parent, "", time.Now(), true)
	report("seed", seed)
	if seed.previous == "" || strings.TrimSpace(seed.result.Text) != marker {
		t.Fatal("no valid seed response")
	}
	child := parent
	child.Items = []Item{Note(c.Provider, "Repeat the marker.")}
	report("other socket with previous_response_id", run(child, seed.previous, time.Now(), false))
	for _, n := range []int{1, 2, 4, 8} {
		samples := make([]sample, n)
		var wg sync.WaitGroup
		zero := time.Now()
		for i := range n {
			wg.Go(func() {
				r := parent
				if i%2 == 1 {
					r.Config.Effort = "medium"
				}
				if n >= 4 && i >= n/2 {
					r.ID = files.UUIDHex()
				}
				r.Items = append([]Item{prefix}, seed.result.Items...)
				r.Items = append(r.Items, Note(c.Provider, fmt.Sprintf("Task %d-%d. Output the marker, then count from 1 to 30 separated by spaces.", n, i)))
				samples[i] = run(r, "", zero, false)
			})
		}
		wg.Wait()
		var latest, earliest time.Duration
		for i, x := range samples {
			latest = max(latest, x.first)
			if i == 0 || earliest > x.end {
				earliest = x.end
			}
			report(fmt.Sprintf("%d/%d %s same-key=%v", i+1, n, []string{"high", "medium"}[i%2], n < 4 || i < n/2), x)
			if x.err != nil || x.first == 0 || x.result.Status != "completed" || !strings.HasPrefix(strings.TrimSpace(x.result.Text), marker) {
				t.Fail()
			}
		}
		t.Logf("batch=%d all streams overlapped=%t", n, !t.Failed() && latest < earliest)
		if t.Failed() {
			return
		}
	}
}
