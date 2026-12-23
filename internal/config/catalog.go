package config

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"gohand/internal/files"
	"gohand/internal/obj"
)

//go:embed catalog.json
var catalogData []byte

type Catalog struct {
	ProviderWindows map[string]int               `json:"provider_windows,omitempty"`
	CatalogSynced   int64                        `json:"catalog_synced,omitempty"`
	PlanWindows     map[string]int               `json:"plan_windows,omitempty"`
	PlanFetched     int64                        `json:"plan_fetched,omitempty"`
	Models          map[string]obj.Object        `json:"models"`
	Efforts         map[string]map[string]string `json:"efforts"`
}

var catalog Catalog

func init() {
	if err := json.Unmarshal(catalogData, &catalog); err != nil {
		panic(err)
	}
}

func Cached() Catalog { var c Catalog; _ = files.ReadJSON(Path("models.json"), &c); return c }
func BaseModel(name string) string {
	name, _, _ = strings.Cut(name, "@")
	slug, _, _ := strings.Cut(name[strings.LastIndex(name, "/")+1:], ":")
	low := strings.ToLower(slug)
	if catalog.Models[low].Get("pricing") != nil {
		return low
	}
	for _, family := range []string{"claude-", "gemini-", "deepseek-", "kimi-", "qwen", "glm-", "minimax-", "grok-"} {
		if i := strings.Index(low, family); i >= 0 {
			return low[i:]
		}
	}
	best := ""
	for key, data := range catalog.Models {
		if len(key) > len(best) && strings.HasSuffix(low, "-"+key) && data.Get("pricing") != nil {
			best = key
		}
	}
	if best != "" {
		return best
	}
	return slug
}

func Window(name string) int {
	c := defaults()
	c.Model = name
	return c.catalogWindow()
}

func (c Config) catalogWindow() int {
	name := c.Model
	cache := Cached()
	plan := c.optionScope() == "codex"
	if n := cache.PlanWindows[name]; plan && n > 0 {
		return n
	}
	if n := cache.ProviderWindows[c.OptionKey()]; n > 0 {
		return n
	}
	if plan {
		if n := cache.ProviderWindows["openai:"+name]; n > 0 {
			return n
		}
	}
	// Older caches merged plan limits into public entries without provenance.
	legacy := cache.PlanWindows == nil && cache.PlanFetched > 0 && cache.CatalogSynced <= cache.PlanFetched && strings.HasPrefix(name, "gpt-")
	if n := cache.Models[name].Int("context_window"); n > 0 && (plan || !legacy) {
		return n
	}
	base := BaseModel(name)
	for _, k := range []string{name, base, strings.ToLower(base)} {
		if n := catalog.Models[k].Int("context_window"); n > 0 {
			return n
		}
	}
	return 0
}

// RefreshWindow picks up catalog changes without overwriting a configured
// window. A saved session predating model_defaults may have an explicit limit.
func (c *Config) RefreshWindow() {
	if c.Window > 0 {
		if c.Defaults == nil {
			return
		}
		limit := c.Defaults.Int("context_window")
		if opts := c.Options(); opts["context_window"] != nil {
			limit = opts.Int("context_window")
		}
		if limit > 0 {
			return
		}
	}
	if window := c.catalogWindow(); window > 0 {
		c.Window = window
	}
}

func (c Config) Rates(in int) obj.Object {
	rate := c.Pricing
	if len(rate) == 0 && c.Accelerated() {
		return c.acceleratedRates(in)
	}
	base := BaseModel(c.Model)
	if len(rate) == 0 {
		rate = catalog.Models[base].Get("pricing")
	}
	if len(rate) == 0 {
		cached := Cached()
		for _, key := range []string{c.Model, base, strings.ToLower(base)} {
			if rate = cached.Models[key].Get("pricing"); len(rate) > 0 {
				break
			}
		}
	}
	above := rate.Int("long_above")
	if above == 0 {
		above = 272000
	}
	if in > above && rate.Get("long") != nil {
		return rate.Get("long")
	}
	return rate
}

var Levels = []string{"none", "low", "medium", "high", "xhigh", "max"}

func (c Config) Efforts() []string {
	plain, _, _ := strings.Cut(c.Model, "@")
	levels := slices.Clone(Levels[1:])
	u, err := url.Parse(c.Base)
	if err == nil {
		host := strings.ToLower(u.Hostname())
		services := []string{host}
		if host == "api.openai.com" || host == "chatgpt.com" {
			services = []string{"openai", host}
		}
	outer:
		for _, table := range []Catalog{Cached(), catalog} {
			for _, service := range services {
				for _, name := range []string{c.Model, plain, plain[strings.LastIndex(plain, "/")+1:], plain + "@default"} {
					if s, ok := table.Efforts[service][name]; ok {
						levels = strings.Fields(s)
						break outer
					}
				}
			}
		}
	}
	if c.SupportsPersistent() {
		levels = append(levels, "persistent")
	}
	return levels
}

func Fit(effort string, offered []string) string {
	if slices.Contains(offered, effort) {
		return effort
	}
	if effort == "persistent" {
		effort = "high"
	}
	at := slices.Index(Levels, effort)
	if at < 0 {
		at = 3
	}
	best, dist := "", 100
	for _, level := range offered {
		if level == "persistent" || level == "none" && len(offered) > 1 {
			continue
		}
		d := slices.Index(Levels, level) - at
		if d < 0 {
			d = -d
		}
		if d <= dist {
			best, dist = level, d
		}
	}
	if best == "" {
		return effort
	}
	return best
}

// ModelNames provides an offline fallback for the picker. OpenRouter also
// accepts a model id not present in the catalog.
func ModelNames(c Config) []string {
	names := []string{c.Model}
	if c.Provider == Responses {
		names = append(names, DefaultModel, PersistentModel)
	}
	var rest []string
	for id := range catalog.Efforts["openai"] {
		if strings.HasPrefix(id, "gpt-") && !strings.Contains(id, "healthcare") {
			if c.Provider == Chat {
				id = "openai/" + id
			}
			rest = append(rest, id)
		}
	}
	for id := range Cached().Models {
		if c.Provider == Responses && strings.HasPrefix(id, "gpt-") || c.Provider == Chat && strings.Contains(id, "/") {
			rest = append(rest, id)
		}
	}
	slices.Sort(rest)
	slices.Reverse(rest)
	for _, id := range rest {
		if !slices.Contains(names, id) {
			names = append(names, id)
		}
	}
	return names
}

func (c Config) Cost(in, cached, written, out int) (float64, bool) {
	rate := c.Rates(in)
	if len(rate) == 0 {
		return 0, false
	}
	write := rate.Number("cache_write")
	if rate["cache_write"] == nil {
		write = rate.Number("input")
	}
	return float64(max(in-cached-written, 0))*rate.Number("input") + float64(cached)*rate.Number("cached_input") + float64(written)*write + float64(out)*rate.Number("output"), true
}
