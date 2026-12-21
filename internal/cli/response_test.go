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
		stats session.ResponseStats
		full  string
	}{
		{session.ResponseStats{}, ""},
		{session.ResponseStats{Input: 512, CacheReported: true}, "0 of 512 input tokens cached (0.0%)"},
		{session.ResponseStats{Input: 512, DurationMS: 93}, "cache not reported · total 93ms"},
		{session.ResponseStats{Input: 40000, Cached: 30000, CacheReported: true, FirstPreviewMS: 904, FirstTextMS: 1401, DurationMS: 2350, Attempts: 2}, "30,000 of 40,000 input tokens cached (75.0%) · TTFT 1.40s · TTFP 904ms · total 2.35s · 2 attempts"},
		{session.ResponseStats{FirstTextMS: 900, FirstPreviewMS: 1000, DurationMS: 8800}, "cache not reported · TTFT 900ms · TTFP 1.00s · total 8.80s"},
	} {
		if s := responseLabel(tc.stats); s != tc.full {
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
	if got := ansi.Strip(u.footer()); !strings.HasSuffix(got, "15%/272k · TTFT 250ms · 75.0% cached · ≈$0.42") {
		t.Fatal(got)
	}
	for _, cmd := range []string{"/usage", "/session", "/status"} {
		u.log = nil
		u.submit(cmd)
		out := visibleLines(u.conversation())
		if strings.Contains(out, "Resume: gohand --resume ") != (cmd != "/usage") {
			t.Fatal(cmd, out)
		}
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
		if w >= 30 && !strings.Contains(got, "15%/272k") {
			t.Fatalf("metrics displaced context: %q", got)
		}
	}
}

func TestCompactResponseFooter(t *testing.T) {
	u := screenApp(t)
	u.c.Window = 272000
	u.s.State.Context = 190400
	u.s.State.LastResponse = session.ResponseStats{Input: 10000, Cached: 9690, CacheReported: true, FirstPreviewMS: 983, FirstTextMS: 1420}
	for w := 10; w <= 180; w++ {
		u.screen.Width = w
		got := ansi.Strip(u.footer())
		if ansi.StringWidth(got) > w || strings.Contains(got, "━") {
			t.Fatalf("width %d: %q", w, got)
		}
		if w >= 30 && !strings.Contains(got, "70%/272k") {
			t.Fatalf("missing context at %d: %q", w, got)
		}
		if w >= 50 && !strings.Contains(got, "70%/272k · TTFT 1.42s") {
			t.Fatalf("missing timing at %d: %q", w, got)
		}
		if w >= 65 && !strings.HasSuffix(got, "70%/272k · TTFT 1.42s · 96.9% cached") {
			t.Fatalf("missing metrics at %d: %q", w, got)
		}
	}
	u.s.State.LastResponse.FirstTextMS = 0
	u.screen.Width = 65
	if got := ansi.Strip(u.footer()); !strings.HasSuffix(got, "70%/272k · TTFP 983ms · 96.9% cached") {
		t.Fatal(got)
	}
	u.c.Window = 0
	if got := ansi.Strip(u.footer()); !strings.HasSuffix(got, "TTFP 983ms · 96.9% cached") || strings.Contains(got, "%/") {
		t.Fatal(got)
	}
}

func TestCompactFooterKeepsActiveHints(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 100
	u.c.Window = 272000
	u.s.State.Context = 190400
	u.s.State.LastResponse = session.ResponseStats{Input: 10000, Cached: 9690, CacheReported: true, FirstTextMS: 1420}
	check := func(hint string) {
		t.Helper()
		line := ansi.Strip(u.footer())
		if !strings.Contains(line, hint) || !strings.Contains(line, "70%/272k") || ansi.StringWidth(line) > u.screen.Width {
			t.Fatalf("want %q and context in %q", hint, line)
		}
	}
	u.editor.Set("! echo test")
	check("the model sees the output")
	u.screen.Width = 80
	check("! model sees output · !! private")
	u.editor.Set("")
	u.editor.Vim, u.editor.Normal = true, true
	check("-- NORMAL --")
	u.screen.Width = 90
	u.searching = true
	check("type to search")
	u.searching = false
	u.flash = "Saved"
	check("Saved")
}

func TestSessionViewWhileBusy(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 240, 30
	u.s.Title = "Review notes"
	u.cancel = func() {}
	u.log = nil
	u.submit("/session")
	out := visibleLines(u.conversation())
	for _, want := range []string{u.s.Title, u.s.Created.Local().Format("2006-01-02 15:04 MST"), u.c.Model, u.c.Dir, u.s.Path, "gohand --resume " + u.s.ID} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}
