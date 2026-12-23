package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"gohand/internal/auth"
	"gohand/internal/config"
)

type service struct{ label, provider, env string }

var services = []service{{"ChatGPT", config.Responses, ""}, {"OpenAI", config.Responses, "OPENAI_API_KEY"}, {"OpenRouter", config.Chat, "OPENROUTER_API_KEY"}}
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func target(name, env string) (service, error) {
	if env != "" {
		if !envName.MatchString(env) {
			return service{}, errors.New("expected an environment variable name")
		}
		return service{env, "", env}, nil
	}
	if name == "" {
		return services[0], nil
	}
	for _, s := range services {
		if strings.EqualFold(name, s.label) {
			return s, nil
		}
	}
	return service{}, fmt.Errorf("unknown service %q (choose chatgpt, openai or openrouter)", name)
}

func (s service) defaults() error {
	if s.provider == "" {
		return nil
	}
	return config.Update(func(o Item) error {
		endpoint := config.Config{Provider: s.provider, Base: config.OpenAI}
		if s.provider == config.Chat {
			endpoint.Base = config.OpenRouter
		}
		// Rotating credentials on the same endpoint must not reset model preferences.
		if !endpoint.MatchesEndpoint(o) {
			if scoped := config.ScopedOptions(o.Get("model_options")); len(scoped) > 0 {
				o["model_options"] = scoped
			} else {
				delete(o, "model_options")
			}
			for _, k := range []string{"model", "api_base", "api_key_env", "request_extra", "max_output_tokens", "context_window", "service_tier", "send_reasoning", "auth"} {
				delete(o, k)
			}
		}
		o["provider"] = s.provider
		if s.provider == config.Chat {
			o["api_base"] = config.OpenRouter
			o["api_key_env"] = s.env
			delete(o, "auth")
			if o.String("model") == "" {
				o["model"] = config.RouterModel
			}
		} else if s.env != "" {
			o["auth"] = "api_key"
			delete(o, "api_key_env") // Use the provider default, not a previous custom key.
		} else {
			delete(o, "auth")
			delete(o, "api_key_env")
		}
		return nil
	})
}

func (s service) save(key string, makeDefault bool) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("No key given; nothing was saved.")
	}
	if strings.ContainsAny(key, "\n\r") {
		return "", errors.New("expected a single line")
	}
	store, err := auth.Read()
	if err != nil {
		return "", err
	}
	others := store.HasPlan() || store.Key(services[1].env) != "" || store.Key(services[2].env) != ""
	if err = auth.SetKey(s.env, key); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Saved in %s (only your account can read it). It is used when %s is not set in the environment.", config.Path("auth.json"), s.env)
	if s.provider == "" {
		return msg + fmt.Sprintf("\nName it in the settings that use it: \"key_env\": %q under \"api\".", s.env), nil
	}
	if makeDefault || !others {
		if err = s.defaults(); err != nil {
			return "", err
		}
		msg += "\nNew sessions use " + s.label + "."
	}
	return msg, nil
}

func (s service) logout(ctx context.Context) (string, error) {
	store, err := auth.Read()
	if err != nil {
		return "", err
	}
	if s.env != "" {
		if store.Keys[s.env] == "" {
			return "No " + s.label + " API key is saved.", nil
		}
		return "Removed the saved " + s.label + " API key.", auth.SetKey(s.env, "")
	}
	if a := store.Account(); a == nil || a.Refresh == "" {
		return "Not signed in.", nil
	}
	revoked, err := auth.Logout(ctx)
	if err != nil {
		return "", err
	}
	if !revoked {
		return "Signed out locally, but revocation could not be confirmed. Disconnect GoHand in ChatGPT Settings > Security and login > Sign in with ChatGPT.", nil
	}
	return "Signed out; the refresh token was revoked.", nil
}

func browser(url string) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return
	}
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	go exec.Command(name, url).Run()
}

func identity(a *auth.Account) string {
	if a.Email != "" {
		return a.Email
	}
	return a.Subject
}

func signIn(ctx context.Context, port int, other, makeDefault bool, open func(string)) (string, error) {
	a, err := auth.Login(ctx, port, other, open)
	if err != nil {
		return "", fmt.Errorf("Sign-in failed: %w", err)
	}
	if !a.Plan {
		return "", errors.New("Plan usage was not granted. Run `gohand login` again and allow it, or use `gohand login openai`.")
	}
	if makeDefault {
		err = services[0].defaults()
	}
	return fmt.Sprintf("Signed in with ChatGPT as %s.\nYou're using your ChatGPT plan. Check your usage at %s", identity(a), auth.UsageURL), err
}

func accountCommand(ctx context.Context, o options) int {
	f := flags(o.command)
	port := f.Int("port", 1455, "local callback port")
	other := f.Bool("new-account", false, "add a different account")
	no := f.Bool("no-browser", false, "print the link without opening it")
	def := f.Bool("default", false, "use for new sessions")
	env := f.String("key-env", "", "key variable")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	if f.NArg() > 1 {
		return problem(errors.New("API keys are read privately, never as an argument"))
	}
	s, err := target(f.Arg(0), *env)
	if err != nil {
		return problem(err)
	}
	var msg string
	switch {
	case o.command == "logout":
		msg, err = s.logout(ctx)
	case s.env == "":
		if os.Getenv("SSH_CONNECTION") != "" {
			fmt.Fprintf(os.Stderr, "Forward port %d from your own computer first (ssh -L %d:127.0.0.1:%d <this host>).\n", *port, *port, *port)
		}
		msg, err = signIn(ctx, *port, *other, *def, func(link string) {
			fmt.Println("Open this link to continue with ChatGPT:\n" + link)
			if !*no {
				browser(link)
			}
		})
	default:
		var key string
		if term.IsTerminal(0) {
			fmt.Fprintf(os.Stderr, "%s API key (not shown): ", s.label)
			b, e := term.ReadPassword(0)
			fmt.Fprintln(os.Stderr)
			if e != nil {
				return failure(e)
			}
			key = string(b)
		} else {
			key, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		msg, err = s.save(key, *def)
	}
	if err != nil {
		return failure(err)
	}
	fmt.Println(safe(msg))
	return 0
}

func credentialStatus(o options) int {
	store, err := auth.Read()
	if err != nil {
		return failure(err)
	}
	signed := false
	if a := store.Account(); a != nil && a.Refresh != "" {
		signed = true
		fmt.Println("Signed in with ChatGPT as " + safe(identity(a)))
		if a.Plan {
			fmt.Println("ChatGPT plan · " + auth.UsageURL)
		} else {
			fmt.Println("Plan usage is not enabled for this sign-in; run `gohand login` again and allow it.")
		}
		mins := time.Until(time.Unix(int64(a.Expires), 0))
		left := "expired"
		if mins > 0 {
			left = fmt.Sprintf("valid for %d min", int(mins.Minutes()))
		}
		fmt.Println("Access token: " + left + " (refreshed automatically)")
	} else {
		fmt.Println("Not signed in with ChatGPT (`gohand login`).")
	}
	keys := slices.Collect(maps.Keys(store.Keys))
	keys = append(keys, services[1].env, services[2].env)
	slices.Sort(keys)
	found := false
	for _, k := range slices.Compact(keys) {
		if store.Key(k) == "" {
			continue
		}
		where := "saved"
		if os.Getenv(k) != "" {
			where = "environment"
		}
		fmt.Printf("API key %s: %s\n", safe(k), where)
		found = true
	}
	if !found {
		fmt.Println("No API keys (`gohand login openai`, `gohand login openrouter`, or the environment).")
	}
	fmt.Println("Provider of new sessions: " + safe(config.Provider(o.settings.String("provider"))))
	fmt.Println("Credentials: " + config.Path("auth.json"))
	if signed || found {
		return 0
	}
	return 1
}

// Saving credentials is not consent to send existing context to a new endpoint.
func (u *app) connected(s service, msg string, err error) queueAction {
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	u.a.Client.Close() // Credentials can change without changing the configured auth mode.
	u.say(msg)
	settings, err := config.Load()
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	u.opts.settings = settings
	c, err := config.New(u.c.Dir, true, settings, nil)
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	changed := u.c.Provider != c.Provider || u.c.Base != c.Base
	if changed && (!u.s.Empty() || u.a.HasProviderContext()) {
		// An explicit login replaces an earlier key override for this endpoint,
		// but must not move the conversation or change its active credentials.
		provider := modelProvider(c)
		if _, remembered := u.c.ProviderAuth[provider]; remembered {
			current := u.c
			current.ProviderAuth = maps.Clone(current.ProviderAuth)
			current.ProviderAuth[provider] = config.EndpointAuth{Auth: c.Auth, KeyEnv: c.KeyEnv}
			if err := u.a.UpdateAuth(current); err != nil {
				u.error(err)
				return restoreDraft
			}
			u.useModel(current)
		}
		u.say("New sessions use " + s.label + ". This session stays on " + u.c.Model + ". Switch with /model or start a new session with /new.")
		return restoreDraft
	}
	if changed {
		c.Project = u.c.Project
		err = u.a.Update(c)
	} else {
		current := u.c
		current.Auth, current.KeyEnv = c.Auth, c.KeyEnv
		err = u.a.UpdateAuth(current)
		c = u.a.Config
	}
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	scopeChanged := u.c.OptionScope != c.OptionScope
	u.useModel(c)
	u.signIn = signInLabel(c)
	u.a.RefreshModels(u.ctx)
	u.opts.flags = Item{}
	if changed || scopeChanged {
		u.reviewLoginChange()
		return restoreDraft
	}
	return sendQueued
}

// Even on the same endpoint, signing in can replace the selected speed,
// effort and window. Never send prompts confirmed under the previous scope.
func (u *app) reviewLoginChange() {
	u.a.AcknowledgeSettings(true)
	u.flash = ""
	u.say("Sign-in changed. Check the model, speed, effort and window before sending.")
}

func (u *app) login() {
	u.choose("How do you want to use GoHand?", "", []choice{{Label: "Continue with ChatGPT", Hint: "uses your ChatGPT plan"}, {Label: "OpenAI API key"}, {Label: "OpenRouter API key"}}, 0, func(i int, _ string) {
		if i < 0 {
			return
		}
		s := services[i]
		connect := func(msg string, err error) queueAction { return u.connected(s, msg, err) }
		if i > 0 {
			u.ask(s.label+" API key", "Saved privately in "+config.Path("auth.json"), "", true, func(key string) { connect(s.save(key, true)) })
			return
		}
		u.work("Waiting for ChatGPT", func(ctx context.Context) completion {
			msg, err := signIn(ctx, 1455, false, true, func(url string) { u.events <- event{kind: "login_url", data: Item{"url": url}}; browser(url) })
			return func() queueAction { return connect(msg, err) }
		})
	})
}

func (u *app) logout() {
	store, err := auth.Read()
	if err != nil {
		u.error(err)
		return
	}
	var saved []service
	var rows []choice
	for _, s := range services {
		if s.env == "" {
			if a := store.Account(); a == nil || a.Refresh == "" {
				continue
			}
			rows = append(rows, choice{Label: "Sign out of ChatGPT"})
		} else if store.Keys[s.env] != "" {
			rows = append(rows, choice{Label: "Remove the saved " + s.label + " API key"})
		} else {
			continue
		}
		saved = append(saved, s)
	}
	if len(saved) == 0 {
		u.say("Nothing saved here to sign out of. Keys in the environment are yours to unset.")
		return
	}
	rows = append(rows, choice{Label: "Keep everything"})
	u.choose("Sign out", "This applies to all sessions. Keys in the environment are not affected.", rows, len(saved), func(i int, _ string) {
		if i < 0 || i >= len(saved) {
			return
		}
		u.work("Signing out", func(ctx context.Context) completion {
			msg, err := saved[i].logout(ctx)
			return func() queueAction {
				if err != nil {
					u.error(err)
				} else {
					u.a.Client.Close()
					// Auto auth can fall back to an API key after plan logout.
					c := u.c
					if c.Auth == "auto" || c.Auth == "" {
						if err := c.SetModel(c.Model); err != nil {
							u.error(err)
							return restoreDraft
						}
						if c.OptionScope != u.c.OptionScope {
							if err := u.a.UpdateAuth(c); err != nil {
								u.error(err)
								return restoreDraft
							}
							u.useModel(u.a.Config)
							u.reviewLoginChange()
						}
					}
					u.say(msg)
				}
				return restoreDraft
			}
		})
	})
}
