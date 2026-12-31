// Package config resolves personal settings and the settings fixed at session creation.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gohand/internal/files"
	"gohand/internal/obj"
)

// Version is set at link time.
var Version = "dev"

const (
	Responses  = "openai-responses"
	Chat       = "openai-chat"
	OpenAI     = "https://api.openai.com/v1"
	OpenRouter = "https://openrouter.ai/api/v1"
)

func userHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("HOME must be an absolute directory")
	}
	return home, nil
}

func personalPath(parts ...string) (string, error) {
	home := os.Getenv("GOHAND_HOME")
	if home == "" {
		dir, err := userHome()
		if err != nil {
			return "", fmt.Errorf("%w; set GOHAND_HOME to an absolute directory", err)
		}
		home = filepath.Join(dir, ".gohand")
	} else if !filepath.IsAbs(home) {
		return "", errors.New("GOHAND_HOME must be an absolute directory")
	}
	return filepath.Join(home, filepath.Join(parts...)), nil
}

func Home() string { return Path() }

// Init validates the personal directory before command dispatch. Never fall
// back to a relative path if the directory is unavailable.
func Path(parts ...string) string {
	path, _ := personalPath(parts...)
	return path
}

func Init() error {
	home, err := personalPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	// Only tighten our own application directory, never HOME or an arbitrary parent.
	if filepath.Base(home) == ".gohand" {
		return os.Chmod(home, 0700)
	}
	return nil
}

func Save(changes obj.Object) error {
	return Update(func(o obj.Object) error { maps.Copy(o, changes); return nil })
}

// A resumed session or command-line override can use a different model
// namespace than new sessions. Resolve omitted bases as in New.
func (c Config) MatchesEndpoint(settings obj.Object) bool {
	if Provider(settings.String("provider")) != c.Provider {
		return false
	}
	base := settings.String("api_base")
	if base == "" {
		base = OpenAI
		if c.Provider == Chat {
			base = OpenRouter
		}
	}
	return strings.TrimRight(base, "/") == strings.TrimRight(c.Base, "/")
}

// Check under the settings lock: another terminal can change the default
// provider while this conversation continues on its original endpoint.
func (c Config) updateEndpoint(edit func(obj.Object)) (bool, error) {
	other := errors.New("different default endpoint")
	err := Update(func(o obj.Object) error {
		if !c.MatchesEndpoint(o) {
			return other
		}
		edit(o)
		return nil
	})
	if errors.Is(err, other) {
		return false, nil
	}
	return err == nil, err
}

type ShellPolicy struct {
	Inherit       string         `json:"inherit"`
	IgnoreDefault *bool          `json:"ignore_default_excludes"`
	Exclude       []string       `json:"exclude"`
	Only          []string       `json:"include_only"`
	Set           map[string]any `json:"set"`
}

// EndpointAuth remembers a session's auth choice, never the credential itself.
type EndpointAuth struct {
	Auth   string `json:"auth"`
	KeyEnv string `json:"api_key_env"`
}

type Config struct {
	ProviderAuth map[string]EndpointAuth `json:"provider_auth,omitempty"`
	SessionTiers obj.Object              `json:"session_tiers,omitempty"`

	Model          string       `json:"model"`
	Provider       string       `json:"provider"`
	Base           string       `json:"api_base"`
	KeyEnv         string       `json:"api_key_env"`
	Auth           string       `json:"auth"`
	Dir            string       `json:"workdir"`
	Project        bool         `json:"project_instructions"`
	Effort         string       `json:"reasoning_effort"`
	Summary        string       `json:"reasoning_summary,omitempty"`
	Tier           string       `json:"service_tier,omitempty"`
	Progress       bool         `json:"progress_updates"`
	MaxTurns       int          `json:"max_turns"`
	MaxCost        *float64     `json:"max_cost_usd,omitempty"`
	Pricing        obj.Object   `json:"pricing_per_token,omitempty"`
	Window         int          `json:"context_window"`
	MaxOutput      int          `json:"max_output_tokens,omitempty"`
	ImageLimit     int          `json:"image_max_bytes"`
	OutputLimit    int          `json:"tool_output_max_chars"`
	BashTimeout    int          `json:"bash_timeout_s"`
	Shell          *ShellPolicy `json:"shell_environment_policy,omitempty"`
	StatusLine     bool         `json:"status_line"`
	Stream         bool         `json:"stream"`
	Cache          bool         `json:"prompt_cache_key"`
	Parallel       bool         `json:"parallel_tool_calls"`
	KeepReasoning  bool         `json:"keep_reasoning_items"`
	SendReasoning  any          `json:"send_reasoning,omitempty"`
	Extra          obj.Object   `json:"request_extra,omitempty"`
	RequestRetries int          `json:"request_max_retries"`
	StreamRetries  int          `json:"stream_max_retries"`
	Unbounded      bool         `json:"unbounded_connection_retries"`
	Budget         *float64     `json:"retry_budget_s,omitempty"`
	IdleMS         int          `json:"stream_idle_timeout_ms"`
	Steering       any          `json:"mid_turn_steering,omitempty"`
	Compaction     obj.Object   `json:"compaction,omitempty"`
	OptionScope    string       `json:"model_option_scope,omitempty"`
	// speedOverride remembers a startup speed choice for this
	// conversation without writing it to files or personal defaults.
	speedOverride string     `json:"-"`
	baseTier      string     `json:"-"`
	ModelOptions  obj.Object `json:"model_options,omitempty"`
	Defaults      obj.Object `json:"model_defaults,omitempty"`

	SystemPromptPath string `json:"system_prompt_path,omitempty"`
	GlobalAgentsPath string `json:"global_agents_path,omitempty"`
}

// SaveView hides a startup speed choice from the saved session file.
func (c Config) SaveView() Config {
	if c.speedOverride != "" {
		c.Tier = c.baseTier
	}
	return c
}

// KeepSpeedOverride carries a conversation-scoped startup choice onto a
// configuration rebuilt for another provider.
func (c *Config) KeepSpeedOverride(from Config) {
	c.speedOverride, c.baseTier = from.speedOverride, from.baseTier
}

func defaults() Config {
	return Config{Model: DefaultModel, Provider: Responses, Base: OpenAI, Auth: "auto", Effort: "high", MaxTurns: 1000, ImageLimit: 4000000, OutputLimit: 40000, BashTimeout: 120, StatusLine: true, Stream: true, Cache: true, Parallel: true, KeepReasoning: true, RequestRetries: 4, StreamRetries: 5, Unbounded: true, IdleMS: 300000}
}

func Provider(name string) string {
	switch name {
	case "openai", "", Responses:
		return Responses
	case "openrouter", Chat:
		return Chat
	}
	return name
}

func (c Config) Persistent() bool { return c.Effort == "persistent" }

func (c Config) APIKeyEnv() string {
	if c.KeyEnv != "" {
		return c.KeyEnv
	}
	if c.Provider == Responses && strings.TrimRight(c.Base, "/") == OpenAI {
		return "OPENAI_API_KEY"
	}
	if c.Provider == Chat && strings.TrimRight(c.Base, "/") == OpenRouter {
		return "OPENROUTER_API_KEY"
	}
	return ""
}

// UsesChatGPT is shared with auth.Store.Kind so automatic sign-in and
// option lookup agree even when a custom key takes precedence over a plan.
func (c Config) UsesChatGPT(hasPlan, hasKey bool) bool {
	if c.Provider != Responses || strings.TrimRight(c.Base, "/") != OpenAI {
		return false
	}
	switch c.Auth {
	case "chatgpt":
		return true
	case "", "auto":
		return hasPlan && (c.APIKeyEnv() == "OPENAI_API_KEY" || !hasKey)
	}
	return false
}

func (c Config) optionScope() string {
	switch {
	case c.MatchesEndpoint(obj.Object{"provider": "openrouter"}):
		return "openrouter"
	case !c.MatchesEndpoint(obj.Object{"provider": "openai"}):
		return ""
	}
	// Read only the fields needed for automatic selection. auth imports
	// config, and no credentials should ever become part of a Config.
	var store struct {
		Active   string `json:"active"`
		Accounts map[string]struct {
			Plan    bool   `json:"plan_usage"`
			Refresh string `json:"refresh_token"`
		} `json:"accounts"`
		Keys map[string]string `json:"api_keys"`
	}
	if c.Auth == "auto" || c.Auth == "" {
		if c.OptionScope == "codex" || c.OptionScope == "openai" {
			return c.OptionScope
		}
		if err := files.ReadJSON(Path("auth.json"), &store); err != nil {
			return "openai"
		}
	}
	a := store.Accounts[store.Active]
	env := c.APIKeyEnv()
	if c.UsesChatGPT(a.Plan && a.Refresh != "", os.Getenv(env) != "" || store.Keys[env] != "") {
		return "codex"
	}
	return "openai"
}

// PinWallet freezes an already resolved OpenAI subscription or API-key
// choice. It never consults today's credentials to reinterpret that choice.
func (c *Config) PinWallet() {
	if c.Auth != "auto" && c.Auth != "" {
		return
	}
	switch c.OptionScope {
	case "codex":
		c.Auth = "chatgpt"
	case "openai":
		c.Auth = "api_key"
	}
}

// KeepsWorkers reports whether an existing team can continue on its original
// endpoint and payer. Pinning the wallet already selected by auto is not a
// switch. Writer validation still compares the exact persisted binding.
func (c Config) KeepsWorkers(next Config) bool {
	if c.Provider != next.Provider || c.Base != next.Base || c.APIKeyEnv() != next.APIKeyEnv() {
		return false
	}
	if c.Auth == next.Auth {
		return true
	}
	c.PinWallet()
	return c.OptionScope == next.OptionScope && c.Auth == next.Auth
}

// CheckScope protects writes from an auto-auth change in another terminal.
func (c Config) CheckScope() error {
	previous := c.OptionScope
	c.OptionScope = ""
	if previous != "" && previous != c.optionScope() {
		return errors.New("the session login changed; reopen the session before continuing")
	}
	return nil
}

func (c Config) OptionKey() string {
	if scope := c.optionScope(); scope != "" {
		return scope + ":" + c.Model
	}
	if reservedPrefix(c.Model) {
		return ":" + c.Model
	}
	return c.Model
}

func (c Config) Check() error {
	if c.Provider != Responses && c.Provider != Chat {
		return fmt.Errorf("unsupported provider %q (choose openai-responses or openrouter)", c.Provider)
	}
	if c.Model == "" || c.Base == "" {
		return errors.New("a model and API base are required")
	}
	if strings.Contains(c.Model, "*") {
		return errors.New("choose a model ID; wildcards are only valid in models.overrides")
	}
	if c.Persistent() && !c.SupportsPersistent() {
		return errors.New(PersistentRequirement)
	}
	if c.Auth == "chatgpt" && (c.Provider != Responses || strings.TrimRight(c.Base, "/") != OpenAI) {
		return errors.New("ChatGPT sign-in is only available at the OpenAI Responses API")
	}
	if !slices.Contains([]string{"", "auto", "none", "api_key", "chatgpt"}, c.Auth) {
		return fmt.Errorf("unknown auth mode: %s", c.Auth)
	}
	return validateCompaction(c.Compaction)
}

func (c *Config) Apply(changes obj.Object) error {
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, c)
}

func Read(path string) (Config, error) {
	c := defaults()
	err := files.ReadJSON(path, &c)
	if err != nil {
		return c, err
	}
	c.Provider = Provider(c.Provider)
	previous := c.OptionScope
	c.OptionScope = ""
	c.OptionScope = c.optionScope()
	if previous != "" && previous != c.OptionScope {
		if err := c.SetModel(c.Model); err != nil {
			return c, err
		}
	} else {
		c.RefreshWindow()
	}
	return c, c.Check()
}

var policyKeys = []string{"system_prompt_path", "global_agents_path", "max_cost_usd", "bash_timeout_s", "shell_environment_policy", "retry_budget_s", "request_max_retries", "stream_max_retries", "unbounded_connection_retries", "stream_idle_timeout_ms", "compaction", "progress_updates"}

// ReloadPolicy refreshes the non-model settings of an interactive session.
// Start from defaults so removing a key or a nested policy takes effect.
func (c Config) ReloadPolicy(settings obj.Object) (Config, error) {
	d := defaults()
	c.SystemPromptPath, c.GlobalAgentsPath = "", ""
	c.Progress = true
	c.MaxCost, c.Shell, c.Budget, c.Compaction = nil, nil, nil, nil
	c.BashTimeout, c.IdleMS = d.BashTimeout, d.IdleMS
	c.RequestRetries, c.StreamRetries, c.Unbounded = d.RequestRetries, d.StreamRetries, d.Unbounded
	trusted, _ := Trust(settings, c.Dir)
	c.Project = c.Project && trusted
	if err := c.Apply(settings.Pick(policyKeys...)); err != nil {
		return c, err
	}
	return c, c.Check()
}

func New(dir string, interactive bool, settings, flags obj.Object) (Config, error) {
	c := defaults()
	name := Provider(settings.String("provider"))
	if v := flags.String("provider"); v != "" {
		name = Provider(v)
	}
	c.Provider = name
	if name == Chat {
		c.Base = OpenRouter
		c.Model = RouterModel
	}
	keys := append(policyKeys, "reasoning_effort")
	if Provider(settings.String("provider")) == name {
		keys = append(keys, "api_base", "auth", "api_key_env", "model", "request_extra", "max_output_tokens", "context_window", "image_max_bytes", "model_options", "service_tier", "mid_turn_steering", "prompt_cache_key", "send_reasoning")
	} else {
		c.ModelOptions = ScopedOptions(settings.Get("model_options"))
	}
	if interactive {
		c.MaxTurns = 0
		c.Progress = true
		c.Summary = "auto"
	}
	if err := c.Apply(settings.Pick(keys...)); err != nil {
		return c, err
	}
	// Don't send the configured endpoint's key, reasoning or request
	// preferences to another address supplied on the command line.
	if base := flags.String("api_base"); base != "" && strings.TrimRight(base, "/") != strings.TrimRight(c.Base, "/") {
		c.KeyEnv = ""
		if c.Auth == "chatgpt" {
			c.Auth = "auto" // The subscription belongs only to the OpenAI endpoint.
		}
		c.Extra, c.SendReasoning, c.Steering, c.Cache = nil, nil, nil, defaults().Cache
		if c.Tier != "default" {
			c.Tier = ""
		}
		c.ModelOptions = optionsForNewBase(c.ModelOptions)
	}
	if err := c.Apply(flags.Without("provider")); err != nil {
		return c, err
	}
	c.Dir = dir
	c.Defaults = obj.Object{
		"reasoning_effort": c.Effort, "context_window": c.Window, "max_output_tokens": c.MaxOutput,
		"image_max_bytes": c.ImageLimit, "service_tier": c.Tier, "request_extra": c.Extra,
		"send_reasoning": c.SendReasoning, "mid_turn_steering": c.Steering, "prompt_cache_key": c.Cache,
	}
	if err := c.SetModel(c.Model); err != nil {
		return c, err
	}
	if effort := flags.String("reasoning_effort"); effort != "" {
		if err := c.SetEffort(effort); err != nil {
			return c, err
		}
	}
	if speed := flags.String("speed"); speed != "" {
		// A startup flag belongs to this conversation only; never write
		// it into model preferences restored after switching models.
		if err := c.OverrideSpeed(speed); err != nil {
			return c, err
		}
	}
	if preset := flags.String("window"); preset != "" {
		if err := c.SetWindow(preset); err != nil {
			return c, err
		}
	}
	c.KeyEnv = c.APIKeyEnv()
	return c, c.Check()
}

func (c *Config) SetModel(name string) error {
	c.Model = name
	c.OptionScope = ""
	c.OptionScope = c.optionScope()
	c.Window = c.Defaults.Int("context_window")
	if c.speedOverride != "" && c.Defaults["service_tier"] == nil {
		// Keep the original top-level tier as the fallback across model switches.
		c.Defaults = c.Defaults.With(obj.Object{"service_tier": c.baseTier})
	}
	if c.Defaults["service_tier"] != nil {
		c.Tier = c.Defaults.String("service_tier")
	}
	if len(c.ModelOptions) > 0 {
		// Sessions saved before these became per-model preferences have
		// their original values at the top level only.
		if _, ok := c.Defaults["prompt_cache_key"]; !ok {
			c.Defaults = obj.Object{"prompt_cache_key": c.Cache, "mid_turn_steering": c.Steering, "send_reasoning": c.SendReasoning}.With(c.Defaults)
		}
		opts := c.options(c.Defaults).Pick(
			"reasoning_effort", "context_window", "max_output_tokens", "image_max_bytes", "service_tier",
			"send_reasoning", "mid_turn_steering", "prompt_cache_key", "request_extra",
		)
		// Null means automatic for these two options. For scalar limits and
		// booleans, unmarshalling null would retain the previous model's value.
		for k, v := range opts {
			if v == nil && k != "send_reasoning" && k != "mid_turn_steering" {
				opts[k] = c.Defaults[k]
			}
		}
		c.Extra = nil
		if err := c.Apply(opts); err != nil {
			return err
		}
	}
	if c.Window == 0 {
		c.Window = c.catalogWindow()
	}
	// Never substitute another paid tier on a model change. Keep the
	// preference in Defaults so switching back restores it.
	if c.Accelerated() && !slices.Contains(c.Speeds(), c.Speed()) {
		c.Tier = ""
	}
	if c.speedOverride != "" {
		// Save the destination's supported tier even if the override is unavailable.
		c.baseTier = c.Tier
		c.ReapplySessionSpeed()
	}
	c.Effort = Fit(c.Effort, c.Efforts())
	return nil
}

func (c *Config) SetEffort(effort string) error {
	return c.SetOfferedEffort(effort, c.Efforts())
}

func (c *Config) SetOfferedEffort(effort string, offered []string) error {
	if !slices.Contains(offered, effort) {
		if effort == "persistent" {
			return errors.New(PersistentRequirement)
		}
		if len(offered) == 0 {
			return fmt.Errorf("The reasoning effort of %s cannot be set.", c.Model)
		}
		return fmt.Errorf("%s takes the reasoning effort %s.", c.Model, strings.Join(offered, ", "))
	}
	c.Effort = effort
	return nil
}

func validateCompaction(value any) error {
	if value == nil {
		return nil
	}
	m := obj.As(value)
	if m == nil {
		if _, ok := value.(obj.Object); ok {
			return nil
		}
		return errors.New("compaction must be a JSON object")
	}
	budgets := func(o obj.Object) error {
		for key, v := range o {
			if !slices.Contains([]string{"threshold_tokens", "reserve_tokens", "keep_recent_tokens"}, key) {
				return errors.New("unknown compaction setting")
			}
			if key == "threshold_tokens" && v == nil {
				continue
			}
			n, ok := v.(float64)
			if i, isInt := v.(int); isInt {
				ok = true
				n = float64(i)
			}
			if !ok || n < 0 || math.Trunc(n) != n || n > 1<<53-1 || key == "threshold_tokens" && n == 0 {
				return fmt.Errorf("compaction.%s must be a %s safe integer", key, map[bool]string{true: "positive", false: "non-negative"}[key == "threshold_tokens"])
			}
		}
		return nil
	}
	if v, ok := m["enabled"]; ok {
		if _, ok := v.(bool); !ok {
			return errors.New("compaction.use_custom_threshold must be true or false")
		}
	}
	if v, ok := m["model_overrides"]; ok {
		if obj.As(v) == nil {
			return errors.New("compaction.model_overrides must be an object")
		}
		for k, p := range obj.As(v) {
			if !strings.Contains(k, "/") || obj.As(p) == nil {
				return errors.New("compaction.model_overrides uses provider/model keys and object values")
			}
			if err := budgets(obj.As(p)); err != nil {
				return err
			}
		}
	}
	return budgets(m.Without("enabled", "model_overrides"))
}

func (c Config) Budgets() (enabled bool, threshold, reserve, keep int) {
	s := obj.Object{"reserve_tokens": 16384, "keep_recent_tokens": 20000}.With(c.Compaction).With(c.Compaction.Get("model_overrides").Get(c.Provider + "/" + c.Model))
	return s.Bool("enabled"), s.Int("threshold_tokens"), s.Int("reserve_tokens"), s.Int("keep_recent_tokens")
}
