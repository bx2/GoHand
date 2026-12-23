package cli

import (
	"gohand/internal/config"
	"gohand/internal/session"
	"testing"
)

func TestScopeSpeedAndProviderSwitch(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	const key = "openai:" + config.DefaultModel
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
