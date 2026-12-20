package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestStatsUsesLocalCallsByTimeAndModel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, Item{"model": "last-model"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, "test")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.File(session.HistoryFile), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"model_call","model":"expired","timestamp":"2001-01-01T00:00:00Z","input_tokens":10000,"cost_usd":1}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	add := func(s *session.Session, m string, cost float64) {
		t.Helper()
		s.State.Turn++
		s.State.Calls++
		s.State.Input += 10000
		s.State.Cost += cost
		if err := s.Append("model_call", Item{"model": m, "input_tokens": 10000, "cached_tokens": 2500, "output_tokens": 1000, "cost_usd": cost}); err != nil {
			t.Fatal(err)
		}
		if err := s.Append("checkpoint", Item{"state": s.State, "status": "idle"}); err != nil {
			t.Fatal(err)
		}
	}
	add(&s, "first-model", 0.25)
	add(&s, "last-model", 0.50)
	fork, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	add(&fork, "last-model", 0.75)
	if _, err = fork.Fork(); err != nil {
		t.Fatal(err)
	}
	got := statsByModel(t)
	if strings.Count(got, "GoHand ·") != 2 || !strings.Contains(got, "GoHand · first-model 1 1 0.01M 25% 0.001M $0.25") || !strings.Contains(got, "GoHand · last-model 2 2 0.02M 25% 0.002M $1.25") {
		t.Fatal(got)
	}
}

func TestStatsDoNotTreatMissingCacheAsZero(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []bool{false, true} {
		e := Item{"model": "example", "input_tokens": 10000, "cached_tokens": 5000, "output_tokens": 500, "cost_usd": .10}
		if absent {
			e["cached_tokens"] = nil
			e["missing_cache"] = true
		}
		if err := s.Append("model_call", e); err != nil {
			t.Fatal(err)
		}
	}
	s.State.Turn = 2
	s.State.Calls = 2
	s.State.Input = 20000
	s.State.MissingCache = true
	if err := s.Append("checkpoint", Item{"state": s.State, "status": "idle"}); err != nil {
		t.Fatal(err)
	}
	if got := statsByModel(t); !strings.Contains(got, "GoHand · example 1 2 0.02M - 0.001M $0.20") {
		t.Fatal(got)
	}
}

func statsByModel(t *testing.T) string {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stats")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	old := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = old }()
	if code := stats(options{args: []string{"--by-model"}}); code != 0 {
		t.Fatal(code)
	}
	b, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func TestStatsFiltersExternalCallsByTimeAndModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOHAND_HOME", t.TempDir())
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		data = strings.ReplaceAll(data, "TODAY", time.Now().UTC().Format(time.RFC3339Nano))
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".codex/sessions/rollout-example.jsonl", `{"type":"turn_context","payload":{"model":"expired"}}
{"timestamp":"2001-01-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5000000,"cached_input_tokens":1000000,"output_tokens":10000}}}}
{"type":"turn_context","payload":{"model":"first"}}
{"timestamp":"TODAY","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":6000000,"cached_input_tokens":1250000,"output_tokens":12000}}}}
{"type":"turn_context","payload":{"model":"second"}}
{"timestamp":"TODAY","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":6000000,"cached_input_tokens":1250000,"output_tokens":12000}}}}
{"timestamp":"TODAY","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":6500000,"cached_input_tokens":1250000,"output_tokens":15000}}}}`)
	write(".claude/projects/project/example.jsonl", `{"type":"assistant","timestamp":"2001-01-01T00:00:00Z","message":{"id":"a","model":"expired","usage":{"input_tokens":5000000}}}
{"type":"assistant","timestamp":"TODAY","message":{"id":"b","model":"current","usage":{"input_tokens":500000,"cache_read_input_tokens":500000}}}
{"type":"assistant","timestamp":"TODAY","message":{"id":"b","model":"current","usage":{"input_tokens":500000,"cache_read_input_tokens":500000}}}`)
	got := statsByModel(t)
	if strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	for _, want := range []string{"Codex · first 1 1 1.00M 25% 0.002M", "Codex · second 1 1 0.50M 0% 0.003M", "Claude Code · current 1 1 1.00M 50%"} {
		if !strings.Contains(got, want) {
			t.Fatalf("want %q in %s", want, got)
		}
	}
}
