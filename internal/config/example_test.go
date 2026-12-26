package config_test

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/shell"
)

func TestExamplePreservesDefaults(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	example, err := os.ReadFile("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Write(config.Path("config.json"), example); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s["trace_requests"] != false {
		t.Fatal("example must not enable request tracing")
	}
	if s["preconnect"] != true {
		t.Fatal("example must opt in to the handshake only")
	}
	for _, interactive := range []bool{false, true} {
		dir := t.TempDir()
		want, err := config.New(dir, interactive, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := config.New(dir, interactive, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		// The example spells out defaults otherwise represented by nil maps
		// and policies. Compare their effects before normalizing the structs.
		budgets := func(c config.Config) [4]any {
			on, threshold, reserve, keep := c.Budgets()
			return [4]any{on, threshold, reserve, keep}
		}
		if budgets(got) != budgets(want) || len(got.Compaction.Get("model_overrides")) != 0 {
			t.Fatal("compaction defaults changed")
		}
		gotEnv, wantEnv := shell.Env(got.Shell, ""), shell.Env(want.Shell, "")
		slices.Sort(gotEnv)
		slices.Sort(wantEnv)
		if !slices.Equal(gotEnv, wantEnv) {
			t.Fatal("shell defaults changed")
		}
		if len(got.Extra) != 0 {
			t.Fatal("example overrides requests")
		}
		wantOverrides := obj.Object{
			"codex:gpt-6.3-astra":    obj.Object{"context_window": 272000, "context_presets": []any{float64(272000), float64(500000), float64(872000)}},
			"codex:gpt-6.2-sol":      obj.Object{"context_window": 500000, "context_presets": []any{float64(500000), float64(872000)}},
			"openrouter:anthropic/*": obj.Object{"request_extra": obj.Object{"cache_control": obj.Object{"type": "ephemeral"}}},
		}
		g, w := obj.Compact(got.ModelOptions), obj.Compact(wantOverrides)
		if g != w {
			t.Errorf("example overrides changed: %s, want %s", g, w)
		}
		got.Compaction, got.Shell, got.Extra, got.ModelOptions = nil, nil, nil, nil
		got.Defaults["request_extra"] = want.Defaults["request_extra"]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("interactive=%v: example resolves to %+v, want %+v", interactive, got, want)
		}
	}
}

func TestGroupedDefaults(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	path := config.Path("config.json")
	if err := files.Write(path, []byte(`{"provider":"openai-responses","model":"old","reasoning_effort":"medium","defaults":{"provider":"openrouter","model":"new","service_tier":"default","future":true}}`)); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s["provider"] != "openrouter" || s["model"] != "new" || s["reasoning_effort"] != "medium" || s["service_tier"] != "default" {
		t.Fatal(s)
	}
	if err := config.Save(obj.Object{"model": "changed"}); err != nil {
		t.Fatal(err)
	}
	raw, err := files.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	d := raw.Get("defaults")
	if len(raw) != 1 || d["model"] != "changed" || d["reasoning_effort"] != "medium" || !d.Bool("future") {
		t.Fatal(raw)
	}
}

func TestGroupedGlobals(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	path := config.Path("config.json")
	if err := files.Write(path, []byte(`{"system_prompt_path":"old","global_agents_path":"personal.md","globals":{"system_prompt_path":"system.md","future":true}}`)); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(t.TempDir(), false, s, nil)
	if err != nil || c.SystemPromptPath != "system.md" || c.GlobalAgentsPath != "personal.md" {
		t.Fatal(s, err)
	}
	if err := config.Save(map[string]any{"model": "changed"}); err != nil {
		t.Fatal(err)
	}
	raw, err := files.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	g := raw.Get("globals")
	if len(raw) != 2 || raw.Get("defaults")["model"] != "changed" || g["system_prompt_path"] != "system.md" || g["agents_path"] != "personal.md" || !g.Bool("future") {
		t.Fatal(raw)
	}
}

func TestMigratePersonalSettings(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	path := config.Path("config.json")
	if err := files.Write(path, []byte(`{
  "globals":{"global_agents_path":"personal.md"},
  "api_base":"https://example.org", "send_reasoning":true, "api":{"resend_reasoning":null,"future":true},
  "image_max_bytes":12345, "unbounded_connection_retries":true,"network":{"retry_until_connected":false},
  "thinking":"full", "notify":"bell", "session_titles":"off", "bash_timeout_s":40,
  "model_options":{"xyz":{"image_max_bytes":5678,"request_extra":{"custom":1}}},
  "compaction":{"enabled":true,"use_custom_threshold":false},"trace_requests":true,
  "custom":true
 }`)); err != nil {
		t.Fatal(err)
	}
	before, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if before["send_reasoning"] != nil || before["unbounded_connection_retries"] != false || before.Get("compaction")["enabled"] != false || before["global_agents_path"] != "personal.md" {
		t.Fatal(before)
	}
	if err := config.Save(nil); err != nil {
		t.Fatal(err)
	}
	raw, err := files.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"globals.agents_path": "personal.md", "api.base_url": "https://example.org", "api.future": true, "api.resend_reasoning": nil,
		"limits.max_image_bytes": float64(12345), "network.retry_until_connected": false, "terminal.reasoning_display": "full", "terminal.notifications": "bell",
		"sessions.auto_titles": "off", "shell.timeout_s": float64(40), "debug.trace_requests": true, "compaction.use_custom_threshold": false,
	}
	for key, v := range want {
		group, name, _ := strings.Cut(key, ".")
		if got, ok := raw.Get(group)[name]; !ok || got != v {
			t.Errorf("%s: got %v, want %v", key, got, v)
		}
	}
	model := raw.Get("models").Get("overrides").Get("xyz")
	if model.Int("max_image_bytes") != 5678 || model.Get("extra_params").Int("custom") != 1 || !raw.Bool("custom") || len(raw) != 11 {
		t.Fatal(raw)
	}
	after, err := config.Load()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(before, after, err)
	}
}

func TestGroupedSubagents(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	path := config.Path("config.json")
	if err := files.Write(path, []byte(`{"actors":3,"private_lines":true,"subagents":{"actors":0,"private_lines":false,"future":true}}`)); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load()
	if err != nil || s["actors"] != float64(0) || s["private_lines"] != false {
		t.Fatal(s, err)
	}
	if err := config.Update(func(o obj.Object) error { o["actors"] = 64; o["private_lines"] = true; return nil }); err != nil {
		t.Fatal(err)
	}
	raw, err := files.Object(path)
	group := raw.Get("subagents")
	if err != nil || len(raw) != 1 || group.Int("actors") != 64 || !group.Bool("private_lines") || !group.Bool("future") {
		t.Fatal(raw, err)
	}
	s, err = config.Load()
	if err != nil || s.Int("actors") != 64 || !s.Bool("private_lines") {
		t.Fatal(s, err)
	}
	for _, bad := range []string{`"actors":-1`, `"actors":65`, `"actors":0.5`, `"actors":"1"`, `"private_lines":"true"`, `"private_lines":1`} {
		if err := files.Write(path, []byte(`{"subagents":{`+bad+`}}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "subagents.") {
			t.Fatal(bad, err)
		}
	}
}

func TestBackgroundCompactionSetting(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	for _, v := range []any{true, false, "yes", 1, nil} {
		if err := files.WriteJSON(config.Path("config.json"), obj.Object{"compaction": obj.Object{"background": v}}); err != nil {
			t.Fatal(err)
		}
		s, err := config.Load()
		want, valid := v.(bool)
		if (err == nil) != valid || valid && s.Get("compaction")["background"] != want {
			t.Fatal(v, s, err)
		}
	}
}
