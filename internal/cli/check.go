package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
)

func modelCommand(ctx context.Context, o options) int {
	f := flags(o.command)
	f.String("provider", o.flags.String("provider"), "")
	f.String("api-base", o.flags.String("api_base"), "")
	f.String("api-key-env", o.flags.String("api_key_env"), "")
	sync := f.Bool("sync", false, "")
	defaultURL := "https://models.dev/api.json"
	if _, ok := o.settings["model_catalog_url"]; ok {
		defaultURL = o.settings.String("model_catalog_url")
	}
	catalogURL := f.String("catalog-url", defaultURL, "")
	name := f.String("model", o.flags.String("model"), "")
	effort := f.String("effort", "low", "")
	speed := f.String("speed", o.flags.String("speed"), "")
	window := f.String("window", o.flags.String("window"), "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	if o.command == "models" && *sync {
		n, err := config.SyncCatalog(ctx, *catalogURL)
		if err != nil {
			return failure(fmt.Errorf("Could not sync model catalog: %w", err))
		}
		if n == 0 {
			fmt.Println("Catalog sync is disabled (`models.catalog_url` is empty/null) or returned no entries.")
		} else {
			fmt.Printf("Synced %d model entries into %s.\n", n, config.Path("models.json"))
		}
		return 0
	}
	switch f.Arg(0) {
	case "openrouter":
		o.flags["provider"] = "openrouter"
		o.flags["api_base"] = config.OpenRouter
		o.flags["api_key_env"] = "OPENROUTER_API_KEY"
	case "openai":
		o.flags["provider"] = config.Responses
		o.flags["api_base"] = config.OpenAI
		o.flags["api_key_env"] = "OPENAI_API_KEY"
		o.flags["auth"] = "api_key"
	case "":
	default:
		return problem(errors.New("expected openai or openrouter"))
	}
	for _, k := range []string{"provider", "api-base", "api-key-env"} {
		if f.Changed(k) {
			if k == "api-base" {
				delete(o.flags, "api_key_env")
			}
			o.flags[strings.ReplaceAll(k, "-", "_")], _ = f.GetString(k)
		}
	}
	if *name != "" {
		o.flags["model"] = *name
	}
	if o.command == "check" {
		o.flags["reasoning_effort"] = *effort
		o.flags["speed"] = *speed
		o.flags["window"] = *window
	}
	c, err := config.New(o.dir, false, o.settings, o.flags)
	if err != nil {
		return problem(err)
	}
	store, err := auth.Read()
	if err != nil {
		return failure(err)
	}
	if err = auth.Problem(c); err != nil {
		return failure(err)
	}
	if o.command == "models" {
		rows, err := model.Models(ctx, c)
		if err != nil {
			return failure(errors.New(model.DiscoveryError(err)))
		}
		for _, m := range rows {
			label := ""
			if m.Name != m.ID {
				label = "  (" + safe(m.Name) + ")"
			}
			fmt.Println(safe(m.ID) + label)
		}
		return 0
	}
	plan := store.Kind(c) == "chatgpt"
	if plan {
		fmt.Println("GoHand check: Sign in with ChatGPT\n  This sends a few small requests on your ChatGPT plan.")
		rows, err := model.Models(ctx, c)
		if err != nil {
			return failure(errors.New(model.DiscoveryError(err)))
		}
		if len(rows) == 0 {
			return failure(errors.New("no models listed"))
		}
		if *name == "" && *speed == "" && *window == "" {
			id := rows[0].ID
			if slices.ContainsFunc(rows, func(m model.Model) bool { return m.ID == config.DefaultModel }) {
				id = config.DefaultModel
			}
			c.SetModel(id)
		}
	} else {
		fmt.Printf("GoHand %s check: %s (%s) at %s\n", config.Version, safe(c.Model), c.Provider, safe(c.Base))
	}
	tmp, err := os.MkdirTemp("", "gohand-check-*")
	if err != nil {
		return failure(err)
	}
	defer os.RemoveAll(tmp)
	c.Dir = tmp
	c.MaxTurns = 6
	token := files.ID(6)
	if err = files.Write(filepath.Join(tmp, "check_token.txt"), []byte(token+"\n")); err != nil {
		return failure(err)
	}
	c.SystemPromptPath, c.GlobalAgentsPath = "", ""
	s, err := agent.CreateSession(c, false)
	if err != nil {
		return failure(err)
	}
	defer s.Remove(false)
	a, err := agent.New(s, c)
	if err != nil {
		return failure(err)
	}
	result := a.Submit(ctx, agent.Message{Text: "This is a GoHand connectivity check. Call the bash tool with command 'echo gohand-check && cat check_token.txt' right now, then reply with its output."}, true)
	if !result.OK() {
		return failure(errors.New(result.Summary))
	}
	if a.Session.State.Bash == 0 || !strings.Contains(result.Summary, token) {
		return failure(errors.New("the reply did not contain the token from the bash tool"))
	}
	fmt.Printf("  ✓ Harness finished (%d model calls, %d tool calls)\n  ✓ Reply contains the token read by the bash tool\n", a.Session.State.Calls, a.Session.State.Tools)
	if plan {
		count, err := model.CheckReasoning(ctx, c)
		if err != nil {
			return failure(err)
		}
		fmt.Printf("  ✓ Encrypted reasoning: %d item(s) returned and accepted on the next request\n", count)
	}
	fmt.Println("All checks passed.")
	return 0
}
