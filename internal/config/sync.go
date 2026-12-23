package config

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"gohand/internal/files"
	"gohand/internal/obj"
)

// SyncCatalog updates public model capabilities. This is separate from listing
// the models an account can use: never send credentials to a catalog URL.
func SyncCatalog(ctx context.Context, address string) (int, error) {
	if address == "" {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return 0, fmt.Errorf("catalog returned HTTP %d", res.StatusCode)
	}
	var data obj.Object
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&data); err != nil {
		return 0, err
	}
	updates := parseCatalog(data)
	if len(updates.Models) == 0 {
		return 0, nil
	}
	err = files.Update(Path("models.json"), func(cache obj.Object) error {
		all := cache.Get("models")
		if all == nil {
			all = obj.Object{}
		}
		PlanWindows(cache)
		for id, entry := range updates.Models {
			all[id] = all.Get(id).With(entry)
		}
		cache["models"] = all
		cache["provider_windows"] = updates.ProviderWindows
		if len(updates.Efforts) > 0 || cache["efforts"] == nil {
			cache["efforts"] = updates.Efforts
		}
		now := time.Now().Unix()
		cache["fetched"], cache["catalog_synced"] = now, now
		return nil
	})
	return len(updates.Models), err
}

// Where several hosts publish the same ID, use the limits, input types
// and reasoning options they all support. Exact IDs win over bare aliases.
func parseCatalog(data obj.Object) Catalog {
	result := Catalog{ProviderWindows: map[string]int{}, Models: map[string]obj.Object{}, Efforts: map[string]map[string]string{}}
	aliases := map[string]obj.Object{}
	details := map[string]obj.Object{}
	for _, name := range slices.Sorted(maps.Keys(data)) {
		provider := data.Get(name)
		service := name
		if u, err := url.Parse(provider.String("api")); err == nil && u.Hostname() != "" {
			service = strings.ToLower(u.Hostname())
		}
		models := provider.Get("models")
		for _, id := range slices.Sorted(maps.Keys(models)) {
			info := models.Get(id)
			if info == nil || id == "" {
				continue
			}
			bare := id[strings.LastIndexByte(id, '/')+1:]
			mergeCapabilities(result.Models, id, info)
			// Keep exact provider windows alongside conservative cross-host defaults.
			if name == "openai" || name == "openrouter" {
				if n := info.Get("limit").Number("context"); n > 0 && n <= 100000000 && n == float64(int(n)) {
					result.ProviderWindows[name+":"+id] = int(n)
				}
			}
			if bare != "" && bare != id {
				mergeCapabilities(aliases, bare, info)
			}
			meta := obj.Object{}
			if title := info.String("name"); title != "" {
				meta["display_name"] = title
			}
			cost := info.Get("cost")
			in, iok := cost["input"].(float64)
			out, ook := cost["output"].(float64)
			if iok && ook {
				// Missing cache prices are not a free tier. Match account
				// discovery while preserving an explicitly published zero.
				read, ok := cost["cache_read"].(float64)
				if !ok {
					read = in
				}
				write, ok := cost["cache_write"].(float64)
				if !ok {
					write = in
				}
				meta["pricing"] = obj.Object{"input": in / 1e6, "output": out / 1e6, "cached_input": read / 1e6, "cache_write": write / 1e6}
			}
			if len(meta) > 0 {
				details[id] = details[id].With(meta)
				details[bare] = details[bare].With(meta)
			}
			if levels, ok := effortOptions(info["reasoning_options"]); ok {
				supported := result.Efforts[service]
				if supported == nil {
					supported = map[string]string{}
					result.Efforts[service] = supported
				}
				if prev, exists := supported[id]; exists {
					levels = intersect(levels, strings.Fields(prev))
				}
				supported[id] = strings.Join(levels, " ")
			}
		}
	}
	for id, alias := range aliases {
		if result.Models[id] == nil {
			result.Models[id] = alias
		}
	}
	for id, detail := range details {
		result.Models[id] = result.Models[id].With(detail)
	}
	for _, entry := range result.Models {
		if values, ok := entry["input_modalities"].([]string); ok && len(values) == 0 {
			delete(entry, "input_modalities")
		}
	}
	return result
}

func intersect(a, b []string) []string {
	return slices.DeleteFunc(a, func(v string) bool { return !slices.Contains(b, v) })
}

func mergeCapabilities(models map[string]obj.Object, id string, info obj.Object) {
	entry := models[id]
	if entry == nil {
		entry = obj.Object{}
	}
	for key, field := range map[string]string{"context": "context_window", "output": "max_output_tokens"} {
		n := info.Get("limit").Number(key)
		if n > 0 && n <= 100000000 && n == float64(int(n)) && (entry[field] == nil || int(n) < entry.Int(field)) {
			entry[field] = int(n)
		}
	}
	if value, ok := info["reasoning"].(bool); ok {
		entry["reasoning"] = value && (entry["reasoning"] == nil || entry.Bool("reasoning"))
	}
	if v, ok := info.Get("modalities")["input"].([]any); ok && len(v) > 0 {
		var inputs []string
		for _, raw := range v {
			s, _ := raw.(string)
			if s == "" {
				inputs = nil
				break
			}
			inputs = append(inputs, s)
		}
		if inputs != nil {
			slices.Sort(inputs)
			inputs = slices.Compact(inputs)
			if prev, ok := entry["input_modalities"].([]string); ok {
				inputs = intersect(inputs, prev)
			}
			entry["input_modalities"] = inputs
		}
	}
	if len(entry) > 0 {
		models[id] = entry
	}
}

func effortOptions(raw any) ([]string, bool) {
	options, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	known, toggle := len(options) == 0, false
	allowed := map[string]bool{}
	for _, raw := range options {
		option := obj.As(raw)
		switch option.String("type") {
		case "toggle":
			known, toggle = true, true
		case "effort":
			if list, ok := option["values"].([]any); ok {
				known = true
				for _, v := range list {
					if s, ok := v.(string); ok && slices.Contains(Levels, s) {
						allowed[s] = true
					}
				}
			}
		}
	}
	if toggle {
		allowed["none"] = true
		if len(allowed) == 1 {
			allowed["high"] = true
		}
	}
	levels := slices.DeleteFunc(slices.Clone(Levels), func(v string) bool { return !allowed[v] })
	return levels, known
}

// PlanWindows migrates the whole legacy cache before either discovery path
// updates it. A partial plan response must not expose omitted GPT windows to API users.
func PlanWindows(cache obj.Object) obj.Object {
	if windows := cache.Get("plan_windows"); windows != nil {
		return windows
	}
	windows := obj.Object{}
	if cache.Int("plan_fetched") > 0 && cache.Int("catalog_synced") <= cache.Int("plan_fetched") {
		all := cache.Get("models")
		for id := range all {
			if n := all.Get(id).Int("context_window"); n > 0 && strings.HasPrefix(id, "gpt-") {
				windows[id] = n
				delete(all.Get(id), "context_window")
			}
		}
	}
	cache["plan_windows"] = windows
	return windows
}
