package cli

import (
	"maps"

	"gohand/internal/config"
	"gohand/internal/session"
	"testing"
)

func TestScopeSpeedAndProviderSwitch(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	key := "openai:" + config.DefaultModel
	u.opts.settings["model_options"] = Item{
		config.DefaultModel:                Item{"service_tier": "fast"},
		key:                                Item{"max_output_tokens": 555},
		"openrouter:" + config.RouterModel: Item{"max_output_tokens": 777},
	}
	u.open(session.Session{}, false, true)
	u.submit("/speed standard")
	u.finishLevelSave()
	saved, err := u.s.Config()
	if err != nil || saved.ModelOptions.Get(key).String("service_tier") != "default" || saved.ModelOptions.Get(config.DefaultModel).String("service_tier") != "fast" || saved.MaxOutput != 555 {
		t.Fatal(saved.ModelOptions, err)
	}
	if err := saved.SetModel(config.DefaultModel); err != nil || saved.Speed() != "standard" {
		t.Fatal(saved.Speed(), err)
	}
	dst, err := u.modelEndpoint("openrouter")
	if err != nil || dst.MaxOutput != 777 || dst.ModelOptions[config.DefaultModel] != nil {
		t.Fatal(dst.ModelOptions, err)
	}
}

func TestWildcardSpeedStaysLocalOnResume(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["model_options"] = Item{
		"openai:*":     Item{"service_tier": "fast", "mid_turn_steering": false, "prompt_cache_key": false},
		"openrouter:*": Item{"send_reasoning": false, "max_output_tokens": 450},
	}
	u.open(session.Session{}, false, true)
	u.submit("/speed standard")
	u.finishLevelSave()
	saved, err := u.s.Config()
	if err != nil || saved.ModelOptions.Get(saved.OptionKey()).String("service_tier") != "default" || saved.Cache || saved.Steering != false {
		t.Fatal(saved.ModelOptions, err)
	}
	if err := saved.SetModel(config.PersistentModel); err != nil || saved.Speed() != "fast" {
		t.Fatal(saved.Speed(), err)
	}
	dst, err := u.modelEndpoint("openrouter")
	if err != nil || !dst.Cache || dst.Steering != nil || dst.SendReasoning != false || dst.MaxOutput != 450 {
		t.Fatal(dst.Options(), err)
	}
}

func TestWildcardSpeedSurvivesProviderRoundTrip(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	t.Setenv("OPENROUTER_API_KEY", "router")
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["model_options"] = Item{"openai:*": Item{"service_tier": "fast"}}
	u.open(session.Session{}, false, true)
	if u.c.Speed() != "fast" {
		t.Fatal(u.c.Speed())
	}
	u.submit("/speed standard")
	u.finishLevelSave()
	u.open(u.a.Session, false, false)
	u.submit("/model openrouter:vendor/model")
	if u.c.Provider != config.Chat || u.c.Tier != "" {
		t.Fatal(u.c.Tier, u.flash)
	}
	u.open(u.a.Session, false, false)
	u.submit("/model openai:" + config.DefaultModel)
	if u.c.Provider != config.Responses || u.c.Speed() != "standard" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	u.submit("/model " + config.PersistentModel)
	if u.c.Speed() != "fast" {
		t.Fatal(u.c.Speed(), u.flash)
	}
}

func TestTemporarySpeedDoesNotSurviveProviderRoundTrip(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	t.Setenv("OPENROUTER_API_KEY", "router")
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["model_options"] = Item{"openai:" + config.DefaultModel: Item{"service_tier": "default"}}
	u.open(session.Session{}, false, true)
	u.opts.flags = Item{"speed": "fast"}
	u.open(u.s, false, true)
	if u.c.Speed() != "fast" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	u.submit("/model openrouter:vendor/model")
	if u.c.Provider != config.Chat {
		t.Fatal(u.flash)
	}
	u.open(u.s, false, false)
	u.submit("/model openai:" + config.DefaultModel)
	if u.c.Provider != config.Responses || u.c.Tier != "default" {
		t.Fatal(u.c.Tier, u.flash)
	}
}

func TestStartupSpeedOutlivesModelSwitches(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	t.Setenv("OPENROUTER_API_KEY", "router")
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["service_tier"] = "fast"
	u.open(session.Session{}, false, true)
	u.opts.flags = Item{"speed": "standard"}
	u.open(u.s, false, true)
	if u.c.Speed() != "standard" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	u.submit("/model " + config.PersistentModel)
	if u.c.Speed() != "standard" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	u.submit("/model " + config.DefaultModel)
	if u.c.Speed() != "standard" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	saved, err := u.s.Config()
	if err != nil || saved.Speed() != "fast" {
		t.Fatal("startup speed leaked into the saved session", saved.Speed(), err)
	}
	u.submit("/model openrouter:vendor/model")
	if u.c.Provider != config.Chat {
		t.Fatal(u.flash)
	}
	u.submit("/model openai:" + config.DefaultModel)
	if u.c.Provider != config.Responses || u.c.Speed() != "standard" {
		t.Fatal("provider round trip lost the conversation's startup speed", u.c.Speed(), u.flash)
	}
	u.open(u.s, false, false)
	if u.c.Speed() != "fast" {
		t.Fatal("resume kept an unsaved startup override", u.c.Speed())
	}
}

func TestColdStartSpeedIsNeverSaved(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	u := sessionApp(t, config.OpenAI)
	// The UI consumes and removes startup flags; keep an independent copy.
	flags := Item{"speed": "ultrafast"}
	u.opts.flags = maps.Clone(flags)
	u.open(session.Session{}, false, true)
	if u.c.Speed() != "ultrafast" {
		t.Fatal(u.c.Speed(), u.flash)
	}
	saved, err := u.s.Config()
	if err != nil || saved.Speed() != "standard" || len(saved.ModelOptions) > 0 {
		t.Fatal("startup speed persisted into the session file", saved.Options(), err)
	}
	fresh, err := config.New(u.c.Dir, true, u.opts.settings, flags)
	if err != nil || fresh.Speed() != "ultrafast" || len(fresh.ModelOptions) != 0 {
		t.Fatal(fresh.Options(), err)
	}
	u.submit("/model " + config.PersistentModel)
	if u.c.Speed() != "standard" || u.a.Config.Speed() != "standard" {
		t.Fatal("unsupported models must keep their own tier", u.c.Speed(), u.flash)
	}
	u.submit("/model " + config.DefaultModel)
	if u.c.Speed() != "ultrafast" {
		t.Fatal("switching back lost the startup speed", u.c.Speed(), u.flash)
	}
}
