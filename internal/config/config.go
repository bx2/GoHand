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

const (
	Version               = "0.1.0"
	Responses             = "openai-responses"
	Chat                  = "openai-chat"
	OpenAI                = "https://api.openai.com/v1"
	OpenRouter            = "https://openrouter.ai/api/v1"
	DefaultModel          = "gpt-6.1-sol"
	RouterModel           = "anthropic/claude-opus-5.5"
	PersistentModel       = "gpt-6.3-astra"
	PersistentRequirement = "Persistent mode requires gpt-6.3-astra on the OpenAI Responses API."
)

func Home() string {
	if path := os.Getenv("GOHAND_HOME"); path != "" {
		return path
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gohand")
}

func Path(parts ...string) string { return filepath.Join(Home(), filepath.Join(parts...)) }
func Init() error {
	home := Home()
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	// Only tighten our own application directory, never HOME or an arbitrary parent.
	if filepath.Base(home) == ".gohand" {
		return os.Chmod(home, 0700)
	}
	return nil
}

var settingGroups = map[string][]string{
	"defaults": {"provider", "model", "reasoning_effort", "service_tier"},
	"globals":  {"system_prompt_path", "global_agents_path"},
}

// Only personal settings use groups. Grouped keys take precedence over legacy flat keys.
func flattenSettings(o obj.Object) error {
	for name, keys := range settingGroups {
		if _, ok := o[name]; !ok {
			continue
		}
		group := o.Get(name)
		if group == nil {
			return fmt.Errorf("%s must be an object", name)
		}
		maps.Copy(o, group.Pick(keys...))
		delete(o, name)
	}
	return nil
}

func Load() (obj.Object, error) {
	p := Path("config.json")
	s, err := files.Object(p)
	if err != nil {
		return nil, fmt.Errorf("%w. Fix it, or move the file away to start from the defaults.", err)
	}
	if err = flattenSettings(s); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if err = validateCompaction(s["compaction"]); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return s, nil
}

// Update edits the same flat view returned by Load under the settings lock.
func Update(edit func(obj.Object) error) error {
	return files.Update(Path("config.json"), func(o obj.Object) error {
		original := maps.Clone(o)
		if err := flattenSettings(o); err != nil {
			return err
		}
		if err := edit(o); err != nil {
			return err
		}
		for name, keys := range settingGroups {
			group := original.Get(name).Without(keys...).With(o.Pick(keys...))
			for _, key := range keys {
				delete(o, key)
			}
			if len(group) > 0 {
				o[name] = group
			}
		}
		return nil
	})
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

func (c Config) SaveDefaultModel() (bool, error) {
	return c.updateEndpoint(func(o obj.Object) { o["model"] = c.Model })
}

type ShellPolicy struct {
	Inherit       string         `json:"inherit"`
	IgnoreDefault *bool          `json:"ignore_default_excludes"`
	Exclude       []string       `json:"exclude"`
	Only          []string       `json:"include_only"`
	Set           map[string]any `json:"set"`
}

type Config struct {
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
	ModelOptions   obj.Object   `json:"model_options,omitempty"`
	Defaults       obj.Object   `json:"model_defaults,omitempty"`

	SystemPromptPath string `json:"system_prompt_path,omitempty"`
	GlobalAgentsPath string `json:"global_agents_path,omitempty"`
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
func (c Config) SupportsPersistent() bool {
	return c.Provider == Responses && BaseModel(c.Model) == PersistentModel
}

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

func (c Config) Check() error {
	if c.Provider != Responses && c.Provider != Chat {
		return fmt.Errorf("unsupported provider %q (choose openai-responses or openrouter)", c.Provider)
	}
	if c.Model == "" || c.Base == "" {
		return errors.New("a model and API base are required")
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
	c.RefreshWindow()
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
	keys := []string{"system_prompt_path", "global_agents_path", "reasoning_effort", "max_cost_usd", "bash_timeout_s", "shell_environment_policy", "retry_budget_s", "request_max_retries", "stream_max_retries", "unbounded_connection_retries", "stream_idle_timeout_ms", "compaction", "progress_updates", "send_reasoning"}
	if Provider(settings.String("provider")) == name {
		keys = append(keys, "api_base", "auth", "api_key_env", "model", "request_extra", "max_output_tokens", "context_window", "image_max_bytes", "model_options", "service_tier")
	}
	if interactive {
		c.MaxTurns = 0
		c.Progress = true
		c.Summary = "auto"
	}
	if err := c.Apply(settings.Pick(keys...)); err != nil {
		return c, err
	}
	// A key named in settings belongs to the configured endpoint, not to
	// a different address supplied on the command line.
	if base := flags.String("api_base"); base != "" && strings.TrimRight(base, "/") != strings.TrimRight(c.Base, "/") {
		c.KeyEnv = ""
	}
	if err := c.Apply(flags.Without("provider")); err != nil {
		return c, err
	}
	c.Dir = dir
	c.Defaults = obj.Object{"reasoning_effort": c.Effort, "context_window": c.Window, "max_output_tokens": c.MaxOutput, "image_max_bytes": c.ImageLimit, "service_tier": c.Tier, "request_extra": c.Extra}
	if err := c.SetModel(c.Model); err != nil {
		return c, err
	}
	if effort := flags.String("reasoning_effort"); effort != "" {
		if err := c.SetEffort(effort); err != nil {
			return c, err
		}
	}
	if speed := flags.String("speed"); speed != "" {
		if err := c.SetSpeed(speed); err != nil {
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
	c.Window = c.Defaults.Int("context_window")
	if c.Defaults["service_tier"] != nil {
		c.Tier = c.Defaults.String("service_tier")
	}
	if len(c.ModelOptions) > 0 {
		opts := maps.Clone(c.Defaults)
		if opts == nil {
			opts = obj.Object{}
		}
		for k, v := range c.ModelOptions.Get(name).Pick("reasoning_effort", "context_window", "max_output_tokens", "image_max_bytes", "service_tier", "request_extra") {
			if v != nil {
				opts[k] = v
			}
		}
		c.Extra = nil
		if err := c.Apply(opts); err != nil {
			return err
		}
	}
	if c.Window == 0 {
		c.Window = Window(name)
	}
	// Never substitute another paid tier on a model change. Keep the
	// preference in Defaults so switching back restores it.
	if c.Accelerated() && !slices.Contains(c.Speeds(), c.Speed()) {
		c.Tier = ""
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
			return errors.New("compaction.enabled must be true or false")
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
