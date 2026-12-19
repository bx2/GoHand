package cli

import (
	"os"
	"strings"
	"testing"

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
	got := strings.Join(strings.Fields(string(b)), " ")
	if strings.Count(got, "GoHand ·") != 2 || !strings.Contains(got, "GoHand · first-model 1 1 0.01M 25% 0.001M $0.25") || !strings.Contains(got, "GoHand · last-model 2 2 0.02M 25% 0.002M $1.25") {
		t.Fatal(string(b))
	}
}
