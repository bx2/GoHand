package cli

import (
	"strings"
	"testing"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
)

func TestDoctorInstructions(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", config.Home())
	check := func(c config.Config, system, agents string) {
		t.Helper()
		got := map[string]string{}
		doctorInstructions(c, func(mark, label, detail string) { got[label] = mark + " " + detail })
		if got["SYSTEM.md"] != system || got["global AGENTS.md"] != agents {
			t.Fatal(got)
		}
	}
	check(config.Config{}, "✓ built-in system prompt", "✓ no global instructions")
	for _, name := range []string{"AGENTS.md", "system", "personal"} {
		if err := files.Write(config.Path(name), []byte("private")); err != nil {
			t.Fatal(err)
		}
	}
	check(config.Config{}, "✓ built-in system prompt", "✓ default: "+config.Path("AGENTS.md"))
	check(config.Config{SystemPromptPath: "system", GlobalAgentsPath: "~/personal"}, "✓ override: "+config.Path("system"), "✓ override: "+config.Path("personal"))
	var failures int
	doctorInstructions(config.Config{SystemPromptPath: "missing", GlobalAgentsPath: "missing"}, func(mark, label, detail string) {
		if mark != "✗" || !strings.Contains(detail, "missing") || !strings.Contains(detail, "; using ") {
			t.Fatal(label, detail)
		}
		failures++
	})
	if failures != 2 {
		t.Fatal(failures)
	}
}

func TestDoctorWallets(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "private-api")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("WORK_KEY", "private-work")
	seedWalletPlan(t, true)
	if err := auth.SetKey("OPENROUTER_API_KEY", "private-router"); err != nil {
		t.Fatal(err)
	}
	check := func(settings Item) map[string]string {
		t.Helper()
		c, err := config.New(t.TempDir(), true, settings, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		doctorWallets(c, func(mark, label, detail string) {
			if strings.Contains(detail, "private") {
				t.Fatal("credential leaked")
			}
			got[label] = mark + " " + detail
		})
		return got
	}
	got := check(nil)
	if len(got) != 3 || got["Codex subscription"] != "✓ configured · default" || got["OpenAI API"] != "✓ configured · environment" || got["OpenRouter"] != "✓ configured · saved" {
		t.Fatal(got)
	}
	t.Setenv("OPENAI_API_KEY", "")
	got = check(Item{"api_key_env": "WORK_KEY"})
	if got["OpenAI API"] != "✓ configured · environment · default" || got["Codex subscription"] != "✓ configured" {
		t.Fatal(got)
	}
	got = check(Item{"provider": "openrouter"})
	if got["OpenRouter"] != "✓ configured · saved · default" || got["OpenAI API"] != "– not configured" || got["credentials"] != "" {
		t.Fatal(got)
	}
	got = check(Item{"auth": "api_key"})
	if !strings.HasPrefix(got["OpenAI API"], "✗") || !strings.Contains(got["OpenAI API"], "gohand auth openai") {
		t.Fatal(got)
	}
	got = check(Item{"api_base": "https://example.test/v1", "api_key_env": "WORK_KEY"})
	if got["credentials"] != "✓ custom endpoint · environment" || got["OpenAI API"] != "– not configured" {
		t.Fatal(got)
	}
}

func TestUpdateRequiresExplicitCommand(t *testing.T) {
	for _, args := range [][]string{{"-p", "task", "update"}, {"update", "extra"}, {"--resume", "abc", "update"}} {
		if _, err := parse(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	if o, err := parse([]string{"update"}); err != nil || o.command != "update" {
		t.Fatalf("update: %q, %v", o.command, err)
	}
}
