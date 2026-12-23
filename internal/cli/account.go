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

func target(names, env []string) (service, error) {
	if len(names) > 1 {
		return service{}, errors.New("API keys are read privately, never as an argument")
	}
	if len(names)+len(env) != 1 {
		return service{}, errors.New("specify exactly one service or --key-env NAME")
	}
	if len(env) == 1 {
		if !envName.MatchString(env[0]) {
			return service{}, errors.New("expected an environment variable name")
		}
		return service{label: env[0], env: env[0]}, nil
	}
	for _, s := range services {
		if strings.EqualFold(names[0], s.label) {
			return s, nil
		}
	}
	return service{}, errors.New("choose chatgpt, openai or openrouter")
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
			o["auth"] = "chatgpt" // Keep this endpoint's key name for /model.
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
	if err := auth.SetKey(s.env, key); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Saved in %s (only your account can read it). It is used when %s is not set in the environment.", config.Path("auth.json"), s.env)
	if s.provider == "" {
		return msg + fmt.Sprintf("\nName it in the settings that use it: \"key_env\": %q under \"api\".", s.env), nil
	}
	if makeDefault {
		if err := s.defaults(); err != nil {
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
	return fmt.Sprintf("Signed in with ChatGPT as %s.\nChatGPT plan available. Check your usage at %s", identity(a), auth.UsageURL), err
}

func accountCommand(ctx context.Context, o options) int {
	f := flags(o.command)
	port := f.Int("port", 1455, "local callback port")
	other := f.Bool("new-account", false, "add a different account")
	no := f.Bool("no-browser", false, "print the link without opening it")
	def := f.Bool("default", false, "use for new sessions")
	env := f.StringArray("key-env", nil, "key variable")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	if len(o.args) == 0 {
		return credentialStatus(o)
	}
	names := f.Args()
	forget := false
	if len(names) > 0 && strings.EqualFold(names[0], "forget") {
		names, forget = names[1:], true
	}
	s, err := target(names, *env)
	if err != nil {
		return problem(err)
	}
	if f.Changed("default") && (forget || s.provider == "") {
		return problem(errors.New("--default requires adding a service"))
	}
	if (forget || s.env != "") && (f.Changed("port") || f.Changed("new-account") || f.Changed("no-browser")) {
		return problem(errors.New("--port, --new-account and --no-browser require signing in with ChatGPT"))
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
		if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
			fmt.Fprintf(os.Stderr, "%s API key (not shown): ", s.label)
			b, e := term.ReadPassword(fd)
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
	keys := walletKeys(store, o.settings.String("api_key_env"), o.flags.String("api_key_env"))
	for _, k := range keys {
		fmt.Printf("API key %s: %s\n", k, keySource(store, k))
	}
	if len(keys) == 0 {
		fmt.Println("No API keys (`gohand auth openai`, `gohand auth openrouter`, or the environment).")
	}
	fmt.Println("Provider of new sessions: " + safe(config.Provider(o.settings.String("provider"))))
	fmt.Println("Credentials: " + safe(config.Path("auth.json")))
	if signed || len(keys) > 0 || o.command == "auth" {
		return 0
	}
	return 1
}

// Only inspect known credential names, never enumerate the process environment.
func walletKeys(store auth.Store, names ...string) []string {
	keys := slices.Collect(maps.Keys(store.Keys))
	keys = append(keys, services[1].env, services[2].env)
	keys = append(keys, names...)
	slices.Sort(keys)
	return slices.DeleteFunc(slices.Compact(keys), func(k string) bool {
		return !envName.MatchString(k) || store.Key(k) == ""
	})
}

func keySource(store auth.Store, name string) string {
	if os.Getenv(name) != "" {
		if store.Keys[name] != "" {
			return "environment overrides saved key"
		}
		return "environment"
	}
	return "saved"
}

// Before changing credentials, pin the current payer only if auto could
// otherwise select a different one. Keep key names and session pins intact.
func (u *app) pinWallet(s service, adding bool) error {
	c := u.c
	if modelProvider(c) != "openai" || c.Auth != "auto" && c.Auth != "" {
		return nil
	}
	if s.env != "" && (s.env != c.APIKeyEnv() || os.Getenv(s.env) != "") {
		return nil
	}
	store, err := auth.Read()
	if err != nil {
		return err
	}
	kind := store.Kind(c)
	if kind == "none" {
		return nil // No active wallet on first run.
	}
	plan, key := store.HasPlan(), store.Key(c.APIKeyEnv()) != ""
	if s.env == "" {
		plan = adding
	} else {
		key = adding
	}
	if c.UsesChatGPT(plan, key) == (kind == "chatgpt") {
		return nil
	}
	// Never adopt a different payer selected by another process.
	if err := c.CheckScope(); err != nil {
		return err
	}
	c.Auth = kind
	if err := u.a.Update(c); err != nil {
		return err
	}
	u.useModel(c)
	return nil
}

func (u *app) walletChanged(msg string, err error) queueAction {
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	u.a.Client.Close()
	u.signIn = signInLabel(u.c)
	u.say(safe(msg) + "\nChoose a wallet and model with /model.")
	if auth.Problem(u.c) != nil || u.c.CheckScope() != nil {
		u.auth()
	}
	return restoreDraft
}

func (u *app) auth() {
	store, err := auth.Read()
	if err != nil {
		u.error(err)
		return
	}
	var rows []choice
	var act []func()
	add := func(label, hint string, run func()) {
		rows = append(rows, choice{Label: label, Hint: hint})
		act = append(act, run)
	}
	add("Continue with ChatGPT", "uses your ChatGPT plan", func() { u.addWallet(0) })
	if a := store.Account(); a != nil && a.Refresh != "" {
		hint := "plan not enabled"
		if store.HasPlan() {
			hint = "plan available"
		}
		add("Sign out of ChatGPT", safe(identity(a))+" · "+hint, func() { u.removeWallet(services[0]) })
	}
	for i := 1; i < len(services); i++ {
		add("Save an "+services[i].label+" API key", "billed per token to your credits", func() { u.addWallet(i) })
	}
	names := []string{u.c.APIKeyEnv(), u.opts.settings.String("api_key_env")}
	for _, binding := range u.c.ProviderAuth {
		names = append(names, binding.KeyEnv)
	}
	keys := walletKeys(store, names...)
	for _, k := range keys {
		if store.Keys[k] == "" {
			add(k, "environment · unset in your shell", func() { u.say("Unset " + k + " in your shell to remove it.") })
			continue
		}
		svc := service{label: k, env: k}
		add("Forget the saved "+k, keySource(store, k), func() { u.removeWallet(svc) })
	}
	index := len(rows)
	if store.HasPlan() || len(keys) != 0 {
		add("Choose a wallet and model", "/model", u.modelPicker)
		if auth.Problem(u.c) == nil && u.c.CheckScope() == nil {
			index++
		}
	}
	add("Keep everything", "", func() {})
	u.choose("Manage wallets", "Credentials are shared. Use /model to select a wallet for this session.", rows, index, func(i int, _ string) {
		if i >= 0 && i < len(act) {
			act[i]()
		}
	})
}

func (u *app) addWallet(i int) {
	svc := services[i]
	if i > 0 {
		u.ask(svc.label+" API key", "Saved privately in "+config.Path("auth.json"), "", true, func(key string) {
			if err := u.pinWallet(svc, true); err != nil {
				u.error(err)
				return
			}
			u.walletChanged(svc.save(key, false))
		})
		return
	}
	if err := u.pinWallet(svc, true); err != nil {
		u.error(err)
		return
	}
	u.work("Waiting for ChatGPT", func(ctx context.Context) completion {
		msg, err := signIn(ctx, 1455, false, false, func(url string) { u.events <- event{kind: "login_url", data: Item{"url": url}}; browser(url) })
		return func() queueAction { return u.walletChanged(msg, err) }
	})
}

func (u *app) removeWallet(svc service) {
	if err := u.pinWallet(svc, false); err != nil {
		u.error(err)
		return
	}
	u.work("Removing", func(ctx context.Context) completion {
		msg, err := svc.logout(ctx)
		return func() queueAction { return u.walletChanged(msg, err) }
	})
}
