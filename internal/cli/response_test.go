package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestResponseLabel(t *testing.T) {
	for _, tc := range []struct {
		stats       session.ResponseStats
		short, full string
	}{
		{session.ResponseStats{}, "", ""},
		{session.ResponseStats{Input: 512, CacheReported: true}, "0.0% cached", "0 of 512 input tokens cached (0.0%)"},
		{session.ResponseStats{Input: 512, DurationMS: 93}, "", "cache not reported · total 93ms"},
		{session.ResponseStats{Input: 40000, Cached: 30000, CacheReported: true, FirstPreviewMS: 904, FirstTextMS: 1401, DurationMS: 2350, Attempts: 2}, "75.0% cached · first preview 904ms", "30,000 of 40,000 input tokens cached (75.0%) · first text 1.40s · first preview 904ms · total 2.35s · 2 attempts"},
		{session.ResponseStats{FirstTextMS: 900, FirstPreviewMS: 1000, DurationMS: 8800}, "first text 900ms", "cache not reported · first text 900ms · first preview 1.00s · total 8.80s"},
	} {
		if s := responseLabel(tc.stats, true); s != tc.short {
			t.Errorf("short %q, want %q", s, tc.short)
		}
		if s := responseLabel(tc.stats, false); s != tc.full {
			t.Errorf("full %q, want %q", s, tc.full)
		}
	}
}

func TestResponseUsageView(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 160, 30
	u.c.Window = 272000
	last := session.ResponseStats{Input: 40000, Cached: 30000, CacheReported: true, FirstTextMS: 250, DurationMS: 1450, Attempts: 1}
	u.observe("usage", Item{"usage": session.Usage{Input: 100000, Cached: 90000, Calls: 3}, "last_response": last, "context": 40000, "auth": "chatgpt", "known": true, "cost": .42})
	if got := ansi.Strip(u.footer()); !strings.Contains(got, "75.0% cached · first text 250ms") || !strings.HasSuffix(got, "15%   ≈$0.42") {
		t.Fatal(got)
	}
	for _, cmd := range []string{"/usage", "/status"} {
		u.log = nil
		u.submit(cmd)
		out := visibleLines(u.conversation())
		if !strings.Contains(out, "3 model calls") || !strings.Contains(out, "30,000 of 40,000 input tokens cached (75.0%)") || !strings.Contains(out, "total 1.45s") {
			t.Fatal(cmd, out)
		}
	}
	if s := status(u.c, u.s); !strings.Contains(s, "last response: 30,000 of 40,000") {
		t.Fatal(s)
	}
	u.s.State.MissingCache = true
	u.log = nil
	u.submit("/usage")
	out := visibleLines(u.conversation())
	if !strings.Contains(out, "cache total unknown") || !strings.Contains(out, "75.0%") || !strings.Contains(status(u.c, u.s), "cache total unknown") {
		t.Fatal(out)
	}
	for _, w := range []int{24, 40, 55, 72, 80, 100, 120} {
		u.screen.Width = w
		got := u.footer()
		if ansi.StringWidth(got) > w {
			t.Fatalf("%d: %s", w, got)
		}
		if w <= 55 && strings.Contains(got, "cached") {
			t.Fatalf("metrics displaced context: %q", got)
		}
	}
}
