// Installed as a config_test file in the disposable checkout only after the
// model is done. Exercise cli.Run, not private names in the reference patch.
package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/cli"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

func replaySettingsHome(t *testing.T, data string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "offline-test-placeholder")
	path := config.Path("config.json")
	if err := files.Write(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReplaySettingsEdits(t *testing.T) {
	const data = `{"api_base":"old","api":{"base_url":"new","future":true},"network":{"preconnect":false},"preconnect":true,"opaque":42}`
	path := replaySettingsHome(t, data)
	settings, err := config.Load()
	if err != nil || settings.String("api_base") != "new" || settings["preconnect"] != false || files.Text(path) != data {
		t.Fatal(settings, err)
	}
	abort := errors.New("abort")
	err = config.Update(func(o obj.Object) error { delete(o, "api_base"); return abort })
	if !errors.Is(err, abort) || files.Text(path) != data {
		t.Fatal("edited on error")
	}
	if err := config.Update(func(o obj.Object) error { delete(o, "api_base"); return nil }); err != nil {
		t.Fatal(err)
	}
	raw, err := files.Object(path)
	if err != nil || len(raw.Get("api")) != 1 || !raw.Get("api").Bool("future") || raw.Int("opaque") != 42 || raw.Get("network")["preconnect"] != false || len(raw) != 3 {
		t.Fatal(raw, err)
	}
	for _, bad := range []string{`{"api":false}`, `{"globals":null}`, `{"terminal":[]}`, `{"compaction":{"use_custom_threshold":1}}`} {
		if err := files.Write(path, []byte(bad)); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestReplaySettingsWrites(t *testing.T) {
	for _, writer := range []string{"trust", "mcp"} {
		path := replaySettingsHome(t, `{"thinking":"full","trace_requests":true,"future":true}`)
		key := "projects"
		if writer == "trust" {
			if err := config.SetTrust(t.TempDir(), true); err != nil {
				t.Fatal(err)
			}
		} else {
			key = "mcp_servers"
			if cli.Run(t.Context(), []string{"mcp", "add", "sample", "--", "echo"}) != 0 {
				t.Fatal("mcp add")
			}
		}
		raw, err := files.Object(path)
		if err != nil || len(raw.Get(key)) == 0 || raw.Get("terminal")["reasoning_display"] != "full" || !raw.Get("debug").Bool("trace_requests") || !raw.Bool("future") || len(raw) != 4 {
			t.Errorf("%s: %v, %v", writer, raw, err)
		}
	}
}

func replayDoctor(t *testing.T, fail bool, want ...string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "doctor")
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	os.Stdout, os.Stderr = f, f
	code := cli.Run(t.Context(), []string{"doctor"})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out := files.Text(f.Name())
	if (code != 0) != fail || strings.Contains(out, "private-replay-text") {
		t.Errorf("unexpected doctor status %d or private content", code)
	}
	for _, fragment := range append(want, "SYSTEM.md", "global AGENTS.md") {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(fragment)) {
			t.Errorf("doctor missing %q", fragment)
		}
	}
}

func TestReplayDoctorSources(t *testing.T) {
	path := replaySettingsHome(t, `{}`)
	replayDoctor(t, false, "built-in", "no global instructions")
	personal := filepath.Join(os.Getenv("HOME"), "personal.txt")
	for _, p := range []string{config.Path("AGENTS.md"), config.Path("base.txt"), personal} {
		if err := files.Write(p, []byte("private-replay-text")); err != nil {
			t.Fatal(err)
		}
	}
	replayDoctor(t, false, "built-in", config.Path("AGENTS.md"))
	if err := files.Write(path, []byte(`{"globals":{"system_prompt_path":"base.txt","agents_path":"~/personal.txt"}}`)); err != nil {
		t.Fatal(err)
	}
	replayDoctor(t, false, config.Path("base.txt"), personal)
}

func TestReplayDoctorMissing(t *testing.T) {
	replaySettingsHome(t, `{"globals":{"system_prompt_path":"absent-a","agents_path":"absent-b"}}`)
	if err := files.Write(config.Path("AGENTS.md"), []byte("private-replay-text")); err != nil {
		t.Fatal(err)
	}
	replayDoctor(t, true, config.Path("absent-a"), config.Path("absent-b"), "built-in", config.Path("AGENTS.md"))
	for _, name := range []string{"absent-a", "absent-b"} {
		if err := files.Write(config.Path(name), []byte(" \n")); err != nil {
			t.Fatal(err)
		}
	}
	replayDoctor(t, true, "absent-a", "absent-b")
}

func TestReplaySettingsDocs(t *testing.T) {
	raw, err := files.Object("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := raw.Get("limits")["max_cost_usd"]; !ok || v != nil {
		t.Error("example needs null cost cap")
	}
	for _, section := range []string{"defaults", "globals", "api", "limits", "network", "terminal", "sessions", "shell", "compaction", "models", "debug", "hooks", "mcp_servers", "projects"} {
		if raw.Get(section) == nil {
			t.Errorf("missing example section %s", section)
		}
	}
	for name, want := range map[string][]string{
		"guide.md":         {"network.preconnect", "terminal.image_previews", "debug.trace_requests"},
		"configuration.md": {"agents_path", "use_custom_threshold", "retry_until_connected", "overrides"},
	} {
		doc := files.Text("../../docs/" + name)
		for _, k := range want {
			if !strings.Contains(doc, k) {
				t.Errorf("missing %s in %s", k, name)
			}
		}
	}
}
