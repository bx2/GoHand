package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func windowApp(t *testing.T, base string) *app {
	t.Helper()
	return windowModelApp(t, base, config.PersistentModel)
}

func windowModelApp(t *testing.T, base, name string) *app {
	t.Helper()
	u := sessionApp(t, base)
	models := Item{config.PersistentModel: Item{"context_presets": []int{272000, 500000, 872000}}, "gpt-6.2-sol": Item{"context_presets": []int{500000, 872000}}}
	u.opts.settings["model"] = name
	u.opts.settings["model_options"] = models
	if err := config.Save(u.opts.settings); err != nil {
		t.Fatal(err)
	}
	u.open(session.Session{}, false, true)
	return u
}

func TestWindowControls(t *testing.T) {
	u := windowApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 120, 30
	if err := files.WriteJSON(config.Path("models.json"), Item{"models": Item{config.PersistentModel: Item{"context_window": 272000}, "gpt-6.2-sol": Item{"context_window": 500000}}}); err != nil {
		t.Fatal(err)
	}
	u.submit("/model " + config.PersistentModel + " persistent")
	u.submit("/speed fast")
	u.editor.Set("draft")
	u.s.State.Context = 136000
	check := func(want int, notice string) {
		t.Helper()
		u.finishLevelSave()
		saved, err := u.s.Config()
		if err != nil || saved.Window != want || u.c.Window != want || u.a.Config.Window != want || !u.c.Persistent() || u.c.Speed() != "fast" || u.editor.Text != "draft" {
			t.Fatalf("wanted %d; saved=%d UI=%d agent=%d effort=%s speed=%s draft=%q err=%v", want, saved.Window, u.c.Window, u.a.Config.Window, u.c.Effort, u.c.Speed(), u.editor.Text, err)
		}
		if !strings.Contains(ansi.Strip(u.footer()), notice) {
			t.Fatalf("want %q in %q", notice, ansi.Strip(u.footer()))
		}
	}
	check(272000, "50%")
	u.key("\x1b-")
	check(272000, "Already at smallest configured preset")
	u.key("\x1b=")
	check(500000, "27%/500k")
	u.submit("/window")
	if u.panel == nil || !u.panel.Window || u.panel.Index != 1 || len(u.panel.Choices) != 3 || !strings.Contains(u.panel.Choices[1].Hint, "500K tokens · current") {
		t.Fatal(u.panel)
	}
	u.key(termui.Faster)
	u.key(termui.Lower)
	if u.panel.Index != 1 {
		t.Fatal("wrong shortcuts moved window picker")
	}
	u.key(termui.Smaller)
	if u.panel.Index != 0 {
		t.Fatal("smaller did not move picker")
	}
	u.key(termui.Esc)
	check(500000, "27%")
	u.submit("/window")
	u.key(termui.Larger)
	u.key(termui.Enter)
	check(872000, "16%/872k")
	u.key(termui.Larger)
	check(872000, "Already at largest configured preset")
	u.cancel = func() {}
	u.key(termui.Smaller)
	if u.c.Window != 500000 || u.a.Config.Window != 872000 || !strings.Contains(ansi.Strip(u.footer()), "pending") {
		t.Fatal("expected only a preview", u.footer())
	}
	u.key(termui.Larger)
	u.cancel = nil
	u.finishWork(nil, false)
	u.s.State.Context = 136000
	u.submit("/window invalid")
	check(872000, "16%")
	u.submit("/status")
	if out := visibleLines(u.conversation()); !strings.Contains(out, "872.0K · maximum") || !strings.Contains(out, "invalid window") {
		t.Fatal(out)
	}
	u.key(termui.Smaller)
	check(500000, "27%")
	u.submit("/window default")
	check(272000, "50%")
	u.submit("/window maximum")
	u.submit("/model gpt-6.2-sol")
	u.submit("/window")
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[1].Label != "maximum" || u.c.Window != 500000 {
		t.Fatal(u.panel, u.c.Window)
	}
	u.key(termui.Esc)
	u.submit("/model " + config.PersistentModel)
	if u.c.Window != 872000 {
		t.Fatal("lost per-model preference", u.c.Window)
	}
	u.submit("/new")
	if u.c.Window != 872000 {
		t.Fatal("lost preference on /new", u.c.Window)
	}
	u.submit("/model " + config.DefaultModel)
	u.submit("/window")
	if u.panel != nil || !strings.Contains(u.flash, "unavailable") {
		t.Fatal(u.panel, u.flash)
	}
}

func TestWindowFromCustomSize(t *testing.T) {
	for _, tc := range []struct {
		from int
		key  string
		want int
	}{
		{0, termui.Larger, 500000}, {375000, termui.Larger, 500000}, {375000, termui.Smaller, 272000}, {650000, termui.Smaller, 500000}, {900000, termui.Smaller, 872000},
	} {
		u := windowApp(t, config.OpenAI)
		u.submit("/model " + config.PersistentModel)
		u.c.Window = tc.from
		u.key(tc.key)
		if u.c.Window != tc.want {
			t.Errorf("%d %q: got %d want %d", tc.from, tc.key, u.c.Window, tc.want)
		}
	}
}

func TestWindowFlagAndResume(t *testing.T) {
	u := windowApp(t, config.OpenAI)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window extended")
	for _, args := range [][]string{{"--window=huge"}, {"--window", ""}, {"--window", "status"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 500000},
		{[]string{"--window", "maximum", "-p", "task"}, 872000},
		{[]string{"--window=default", "--speed", "fast", "--persistent"}, 272000},
		{[]string{"--model", "gpt-6.2-sol", "--window", "extended"}, 0},
		{[]string{"--model", config.DefaultModel, "--window", "maximum"}, 0},
	} {
		o, err := parse(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		o.dir, o.settings = u.c.Dir, u.opts.settings
		for _, s := range []session.Session{{}, u.s} {
			c, err := o.resolved(s)
			if (err != nil) != (tc.want == 0) || err == nil && c.Window != tc.want {
				t.Errorf("%q resumed=%t got window=%d err=%v", tc.args, s.ID != "", c.Window, err)
			}
		}
	}
	u.opts.flags["window"] = "maximum"
	u.opts.flags["speed"] = "fast"
	u.open(u.s, false, true)
	if u.c.Window != 872000 || u.c.Speed() != "fast" {
		t.Fatal(u.c.Window, u.c.Speed())
	}
	if saved, err := u.s.Config(); err != nil || saved.Window != 872000 || saved.Speed() != "standard" {
		t.Fatal("resumed window must persist independently of temporary overrides", saved.Window, saved.Speed(), err)
	}
	u.submit("/new")
	if u.c.Window != 500000 {
		t.Fatal("startup flag replaced personal preference", u.c.Window)
	}
}

func TestWindowRestartAndDowngrade(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}],"usage":{"input_tokens":490000,"output_tokens":10}}`)
	}))
	defer srv.Close()
	u := windowApp(t, srv.URL)
	// This test exercises a personal preference, not an endpoint override.
	u.opts.settings["api_base"] = srv.URL
	u.opts.settings.Get("model_options")["small-no-presets"] = Item{"context_window": 272000}
	if err := config.Save(u.opts.settings); err != nil {
		t.Fatal(err)
	}
	// Include the custom model in the session snapshot, not just the UI.
	u.open(session.Session{}, false, true)
	u.screen.Width, u.screen.Height = 110, 30
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	// A second terminal grew the session after this one read it.
	other, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	if result := other.Submit(t.Context(), agent.Message{Text: "other terminal"}, false); !result.OK() {
		t.Fatal(result)
	}
	before := files.Text(u.s.File(session.TranscriptFile))
	u.key(termui.Smaller)
	u.submit("/window default")
	if out := visibleLines(u.conversation()); strings.Count(out, "/compact") != 2 || u.c.Window != 872000 || u.a.Config.Window != 872000 {
		t.Fatal(out, u.c.Window)
	}
	prefs, err := config.Load()
	if err != nil || prefs.Get("model_options").Get(config.PersistentModel).Int("context_window") != 872000 {
		t.Fatal(prefs, err)
	}
	// Personal settings and a refreshed plan catalog must not replace a
	// session's own window. Resume by ID as shown on exit.
	if err := config.Save(Item{"model_options": Item{config.PersistentModel: Item{"context_window": 272000}}}); err != nil {
		t.Fatal(err)
	}
	if err := files.WriteJSON(config.Path("models.json"), Item{"models": Item{config.PersistentModel: Item{"context_window": 272000}}}); err != nil {
		t.Fatal(err)
	}
	restart := func(args ...string) (*agent.Agent, error) {
		t.Helper()
		o, err := parse(append([]string{"--resume", u.s.ID}, args...))
		if err != nil {
			t.Fatal(err)
		}
		o.dir = u.c.Dir
		o.settings, err = config.Load()
		if err != nil {
			t.Fatal(err)
		}
		s, err := o.earlier()
		if err != nil || s.ID != u.s.ID {
			t.Fatal(s.ID, err)
		}
		c, err := o.resolved(s)
		if err != nil {
			t.Fatal(err)
		}
		return o.start(s, c)
	}
	if _, err := restart("--window", "extended"); err == nil || !strings.Contains(err.Error(), "/compact") {
		t.Fatal(err)
	}
	if _, err := restart("--model", "small-no-presets"); err == nil || !strings.Contains(err.Error(), "/compact") {
		t.Fatal("missing window guard without presets", err)
	}
	resumed, err := restart()
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Config.Window != 872000 || resumed.Session.State.Context != 490000 || requests.Load() != 1 || files.Text(u.s.File(session.TranscriptFile)) != before {
		t.Fatal("resume lost the original window or changed the conversation", resumed.Config.Window, requests.Load())
	}
}

func TestResumeWindowUsesSelectedTools(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit(strings.Repeat("a", 100000))
	request()
	reply(model.Assistant(config.Responses, "ok"), 12000)
	finishImageTurn(t, u)
	// Only unchanged tools can reuse the smaller provider measurement.
	for _, n := range []int{3, 0} {
		o := u.opts
		o.actors, o.flags = &n, Item{"window": "35000"}
		c, err := o.resolved(u.s)
		if err != nil {
			t.Fatal(err)
		}
		a, err := o.start(u.s, c)
		if a != nil {
			a.Close()
		}
		if n == 0 && err != nil || n > 0 && (err == nil || !strings.Contains(err.Error(), "/compact")) {
			t.Fatal("unexpected result for standby count", n, err)
		}
	}
}
