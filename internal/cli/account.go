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
		return "", errors.New("Plan usage was not granted. Run `gohand auth chatgpt` again and allow it, or use `gohand auth openai`.")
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
	names := f.Args()
	forget := false
	if len(names) > 0 && strings.EqualFold(names[0], "forget") {
		names, forget = names[1:], true
	}
	if len(names) > 1 {
		return problem(errors.New("API keys are read privately, never as an argument"))
	}
	arg := ""
	if len(names) == 1 {
		arg = names[0]
	}
	s, err := target(arg, *env)
	if err != nil {
		return problem(err)
	}
	var msg string
	switch {
	case forget:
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
			fmt.Println("Plan usage is not enabled for this sign-in; run `gohand auth chatgpt` again and allow it.")
		}
		mins := time.Until(time.Unix(int64(a.Expires), 0))
		left := "expired"
		if mins > 0 {
			left = fmt.Sprintf("valid for %d min", int(mins.Minutes()))
		}
		fmt.Println("Access token: " + left + " (refreshed automatically)")
	} else {
		fmt.Println("Not signed in with ChatGPT (`gohand auth chatgpt`).")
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
		fmt.Println("No API keys (`gohand auth openai`, `gohand auth openrouter`, or the environment).")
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
	if !u.s.Empty() && (u.c.Provider != c.Provider || u.c.Base != c.Base) {
		// An explicit login replaces an earlier key override for this endpoint,
		// but must not move the conversation or change its active credentials.
		provider := modelProvider(c)
		if _, remembered := u.c.ProviderAuth[provider]; remembered {
			current := u.c
			current.ProviderAuth = maps.Clone(current.ProviderAuth)
			current.ProviderAuth[provider] = config.EndpointAuth{Auth: c.Auth, KeyEnv: c.KeyEnv}
			if err := u.a.Update(current); err != nil {
				u.error(err)
				return restoreDraft
			}
			u.useModel(current)
		}
		u.say("New sessions use " + s.label + ". This session stays on " + u.c.Model + ". Switch with /model or start a new session with /new.")
		return restoreDraft
	}
	c.Project = u.c.Project
	if u.c.Base == c.Base && u.c.Provider == c.Provider {
		// Keep an explicitly selected model and effort when only the auth changes.
		current := u.c
		current.Auth, current.KeyEnv = c.Auth, c.KeyEnv
		if current.OptionScope != c.OptionScope {
			if err := current.SetModel(current.Model); err != nil {
				u.error(err)
				return restoreDraft
			}
		}
		c = current
	}
	if err = u.a.Update(c); err != nil {
		u.error(err)
		return restoreDraft
	}
	u.useModel(c)
	u.signIn = signInLabel(c)
	u.a.RefreshModels(u.ctx)
	u.opts.flags = Item{}
	return sendQueued
}

// /auth manages the wallets GoHand can use: ChatGPT sign-ins and saved API
// keys. Adding replaces what this harness uses; removal never touches keys
// that live only in the environment.
func (u *app) auth() {
	store, err := auth.Read()
	if err != nil {
		u.error(err)
		return
	}
	var rows []choice
	var act []func()
	hints := [...]string{"uses your ChatGPT plan", "billed per token to your credits", "billed per token to your credits"}
	labels := [...]string{"Continue with ChatGPT", "Save an OpenAI API key", "Save an OpenRouter API key"}
	for i := range services {
		idx := i
		rows = append(rows, choice{Label: labels[idx], Hint: hints[idx]})
		act = append(act, func() { u.addWallet(idx) })
		svc := services[idx]
		if svc.env == "" {
			if a := store.Account(); a != nil && a.Refresh != "" {
				rows = append(rows, choice{Label: "Sign out of ChatGPT", Hint: identity(a)})
				act = append(act, func() { u.removeWallet(svc) })
			}
			continue
		}
		if store.Keys[svc.env] != "" {
			rows = append(rows, choice{Label: "Forget the saved " + svc.label + " API key"})
			act = append(act, func() { u.removeWallet(svc) })
		}
	}
	rows = append(rows, choice{Label: "Keep everything"})
	act = append(act, func() {})
	u.choose("Manage wallets", "Changes apply to all sessions. Keys in the environment are yours to unset.", rows, len(rows)-1, func(i int, _ string) {
		if i < 0 || i >= len(act) {
			return
		}
		act[i]()
	})
}

func (u *app) addWallet(i int) {
	svc := services[i]
	connect := func(msg string, err error) queueAction { return u.connected(svc, msg, err) }
	if i > 0 {
		u.ask(svc.label+" API key", "Saved privately in "+config.Path("auth.json"), "", true, func(key string) { connect(svc.save(key, true)) })
		return
	}
	u.work("Waiting for ChatGPT", func(ctx context.Context) completion {
		msg, err := signIn(ctx, 1455, false, true, func(url string) { u.events <- event{kind: "login_url", data: Item{"url": url}}; browser(url) })
		return func() queueAction { return connect(msg, err) }
	})
}

func (u *app) removeWallet(svc service) {
	u.work("Removing", func(ctx context.Context) completion {
		msg, err := svc.logout(ctx)
		return func() queueAction {
			if err != nil {
				u.error(err)
				return restoreDraft
			}
			u.a.Client.Close()
			// Auto auth can fall back to an API key after the plan goes away.
			c := u.c
			if c.Auth == "auto" || c.Auth == "" {
				if err := c.SetModel(c.Model); err != nil {
					u.error(err)
					return restoreDraft
				}
				if c.OptionScope != u.c.OptionScope {
					if err := u.a.Update(c); err != nil {
						u.error(err)
						return restoreDraft
					}
					u.useModel(c)
				}
			}
			u.say(msg)
			return restoreDraft
		}
	})
}
