package agent

import (
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func TestWindowPresetCompaction(t *testing.T) {
	// Leave 10K of the default window for context so a small local
	// transcript crosses the threshold only with the smaller preset.
	for _, tc := range []struct {
		name    string
		compact bool
	}{{"default", true}, {"extended", false}, {"maximum", false}} {
		t.Run(tc.name, func(t *testing.T) {
			a, requests := conversation(t, Item{"model": config.PersistentModel, "model_options": Item{config.PersistentModel: Item{"context_presets": []int{272000, 500000, 872000}}}, "compaction": Item{"reserve_tokens": 262000, "keep_recent_tokens": 1}}, []Item{say("ok")}, []Item{say("answer")})
			c := a.Config
			if err := c.SetWindow(tc.name); err != nil {
				t.Fatal(err)
			}
			if err := a.Update(c); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != 0 {
				t.Fatal("selecting a preset called the model")
			}
			if err := a.AddContext(strings.Repeat("older ", 10000)); err != nil {
				t.Fatal(err)
			}
			submit(t, a, "current question")
			if (len(*requests) == 2) != tc.compact || (len((*requests)[0].Objects("tools")) == 0) != tc.compact {
				t.Fatalf("unexpected summary for %s: %d calls", tc.name, len(*requests))
			}
			for _, req := range *requests {
				if req["window"] != nil || req["context_window"] != nil {
					t.Fatal("local window sent to provider")
				}
			}
		})
	}
}

func TestWindowShrinkAfterCompaction(t *testing.T) {
	a, req := conversation(t, Item{"model": config.PersistentModel, "model_options": Item{config.PersistentModel: Item{"context_presets": []int{272000, 500000, 872000}}}, "compaction": Item{"keep_recent_tokens": 1}},
		[]Item{say(strings.Repeat("earlier ", 1500))}, []Item{say("recent")}, []Item{say("short summary")}, []Item{say("prefix summary")})
	c := a.Config
	if err := c.SetWindow("maximum"); err != nil {
		t.Fatal(err)
	}
	if err := a.Update(c); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "first")
	submit(t, a, "second")
	// Use realistic measured input without building a 490K-token fixture.
	a.Session.State.Context = 490000
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	before := files.Text(a.Session.File(session.TranscriptFile))
	if err := c.SetWindow("extended"); err != nil {
		t.Fatal(err)
	}
	if err := a.Update(c); err == nil || !strings.Contains(err.Error(), "/compact") || !strings.Contains(err.Error(), "16,384") {
		t.Fatal(err)
	}
	if len(*req) != 2 || a.Config.Window != 872000 || before != files.Text(a.Session.File(session.TranscriptFile)) {
		t.Fatal("rejected shrink changed the conversation or called the model")
	}
	if err := a.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(*req) != 4 || a.Estimate <= 0 || a.Estimate >= 272000 || a.Session.State.Context != 490000 {
		t.Fatal(a.Estimate, a.Session.State.Context, len(*req))
	}
	// The previous usage record predates the summary. Even after restart
	// the check must use the active transcript, not the older request.
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Config()
	if err != nil || saved.Window != 872000 {
		t.Fatal(saved.Window, err)
	}
	restarted, err := New(s, saved)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Estimate != a.Estimate {
		t.Fatal(restarted.Estimate, a.Estimate)
	}
	if err := restarted.Update(c); err != nil {
		t.Fatal(err)
	}
	if saved, err = s.Config(); err != nil || saved.Window != 500000 || len(*req) != 4 {
		t.Fatal(saved.Window, err, len(*req))
	}
}

func TestWindowGuardIncludesOfflineEdit(t *testing.T) {
	a, req := conversation(t, Item{"model": config.PersistentModel, "model_options": Item{config.PersistentModel: Item{"context_presets": []int{272000, 500000, 872000}}}, "context_window": 500000, "compaction": Item{"reserve_tokens": 262000}})
	if err := a.AddContext("small"); err != nil {
		t.Fatal(err)
	}
	path := a.Session.File(session.TranscriptFile)
	if err := files.WriteJSON(path, Item{"items": []Item{say(strings.Repeat("new context ", 5000))}}); err != nil {
		t.Fatal(err)
	}
	before := files.Text(path)
	c := a.Config
	if err := c.SetWindow("default"); err != nil {
		t.Fatal(err)
	}
	if err := a.Update(c); err == nil || !strings.Contains(err.Error(), "/compact") {
		t.Fatal(err)
	}
	if len(*req) != 0 || a.Config.Window != 500000 || a.Session.State.Pending || before != files.Text(path) {
		t.Fatal("window check changed the offline edit")
	}
}

func TestWindowChangeChecksSavedLimit(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "context_window": 272000})
	other := a.Config
	if err := other.SetWindow("872000"); err != nil {
		t.Fatal(err)
	}
	if err := a.Session.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	a.Session.State.Context = 490000
	a.Queue(Message{Text: "wait for approval"})
	if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "500000", Speed: "standard"}); err != nil {
		t.Fatal(err)
	}
	r := a.FinishSettings()
	saved, err := a.Session.Config()
	if err != nil || r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") || saved.Window != 872000 || saved.Tier != "default" {
		t.Fatal("saved reduction not validated independently", err, r.Err, saved.Window, saved.Tier)
	}
}

func TestSwitchSavesThePreviewedWindow(t *testing.T) {
	a, _ := conversation(t, Item{"model": "gpt-6.2-sol", "model_options": Item{config.PersistentModel: Item{"context_window": 872000}}})
	other := a.Config
	if err := other.SetModel(config.PersistentModel); err != nil {
		t.Fatal(err)
	}
	if err := other.SetWindow("272000"); err != nil {
		t.Fatal(err)
	}
	if err := a.Session.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	a.Session.State.Context = 300000
	p, err := a.QueueSettings(a.Config, Settings{Model: config.PersistentModel, Switch: true})
	if err != nil {
		t.Fatal(err)
	}
	r := a.FinishSettings()
	saved, err := a.Session.Config()
	if err != nil || r.Err != nil || saved.Window != p.Preview.Window || saved.Window != 872000 || r.Config.Window != saved.Window {
		t.Fatal("switch saved a different window", err, r.Err, p.Preview.Window, saved.Window, r.Config.Window)
	}
}

func TestEditedContextFitsBothWindowChecks(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "context_window": 500000, "compaction": Item{"reserve_tokens": 262000}})
	if err := a.AddContext(strings.Repeat("old ", 16000)); err != nil {
		t.Fatal(err)
	}
	if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "272000"}); err != nil {
		t.Fatal(err)
	}
	if r := a.FinishSettings(); r.Err != nil {
		t.Fatal(r.Err)
	}
	a.Queue(Message{Text: "short"})
	if q := a.TakePending(); len(q) != 1 || q[0].Restore {
		t.Fatal("rechecked against the old transcript", q)
	}
}

func TestTemporaryModelPromotionChecksRuntimeWindow(t *testing.T) {
	const mini = "gpt-5.4-mini"
	a, requests := conversation(t, Item{"context_window": 500000, "model_options": Item{mini: Item{"context_window": 272000}}})
	other := a.Config
	if err := a.Config.SetModel(mini); err != nil {
		t.Fatal(err)
	}
	if err := a.ResumeWindow(""); err != nil {
		t.Fatal(err)
	}
	// Another terminal increases Mini's budget and switches back to Sol.
	if err := other.SetModel(mini); err != nil {
		t.Fatal(err)
	}
	other.SetWindowTokens(500000)
	if err := other.SetModel(config.DefaultModel); err != nil {
		t.Fatal(err)
	}
	if err := a.Session.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	a.Session.State.Context = 250000
	a.Queue(Message{Text: strings.Repeat("word ", 10000)})
	change := Settings{Model: mini, Effort: "low"}
	if _, err := a.QueueSettings(a.Config, change); err != nil {
		t.Fatal(err)
	}
	r := a.FinishSettings()
	if r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") || !a.TemporaryModel() || len(*requests) != 0 {
		t.Fatal("promotion ignored the smaller runtime window", r.Err, a.Config.Window)
	}
	a.AcknowledgeSettings(true)
	if q := a.TakePending(); len(q) != 1 || !q[0].Restore {
		t.Fatal("oversized input was released")
	}
	if _, err := a.QueueSettings(a.Config, change); err != nil {
		t.Fatal(err)
	}
	r = a.FinishSettings()
	saved, err := a.Session.Config()
	if err != nil || r.Err != nil || saved.Model != mini || saved.Window != 272000 || saved.Window != a.Config.Window {
		t.Fatal("promotion saved a different budget", err, r.Err, saved.Window)
	}
}

func TestWindowShrinkDuringTranscriptEdit(t *testing.T) {
	a, requests := conversation(t, Item{"context_window": 200000, "compaction": Item{"keep_recent_tokens": 1}}, []Item{say("answer")}, []Item{say("unexpected")})
	if err := a.AddContext(strings.Repeat("older ", 17000)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Effort: "low"}); err != nil {
		t.Fatal(err)
	}
	var checked bool
	a.Notify = func(kind string, d Item) {
		if kind != "settings" {
			return
		}
		r := d["result"].(SettingsResult)
		if r.Change.Window != "" {
			checked = true
			if r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") {
				t.Errorf("window ignored the larger live request: %v", r.Err)
			}
			return
		}
		// The worker already loaded its request. A second edit must not
		// authorize a summary using a different snapshot of the conversation.
		if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{say("shorter")}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "30000"}); err != nil {
			t.Fatal(err)
		}
	}
	submit(t, a, "question")
	if !checked || len(*requests) != 1 || a.Config.Window != 200000 || len((*requests)[0].Objects("tools")) == 0 {
		t.Fatal("requested a paid summary after a concurrent edit", checked, len(*requests), a.Config.Window)
	}
}
