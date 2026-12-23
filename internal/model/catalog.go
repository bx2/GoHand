package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
)

type Model struct {
	ID, Name string
	Meta     Item
}

// Do not echo the discovery URL, response body or transport error: those
// can contain credentials. Normal generation errors are handled separately.
func DiscoveryError(err error) string {
	var failure *Failure
	if errors.As(err, &failure) {
		switch failure.Status {
		case 401, 403:
			return fmt.Sprintf("The service refused to list models (HTTP %d). Check your credentials and that they allow listing models.", failure.Status)
		case 404, 405:
			return fmt.Sprintf("This address does not list models (HTTP %d). Check the API base, or enter a model ID manually.", failure.Status)
		default:
			return fmt.Sprintf("The service could not list models (HTTP %d). Try again, or enter a model ID manually.", failure.Status)
		}
	}
	return "Could not get the list of models. Check the API address and your connection, or enter a model ID manually."
}

// DiscoverPlanModels keeps account discovery separate from public catalog
// sync. Never automatically probe API-key providers or custom endpoints.
func DiscoverPlanModels(ctx context.Context, c config.Config) <-chan struct{} {
	if c.Provider != config.Responses || strings.TrimRight(c.Base, "/") != config.OpenAI {
		return nil
	}
	store, err := auth.Read()
	if err != nil || !store.HasPlan() || store.Kind(c) != "chatgpt" {
		return nil
	}
	if age := time.Since(time.Unix(config.Cached().PlanFetched, 0)); age >= 0 && age < 24*time.Hour {
		return nil
	}
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _ = Models(ctx, c) // Best effort: offline sessions retain their cached limits.
	}()
	return ready
}

func Models(ctx context.Context, c config.Config) ([]Model, error) {
	cl := NewClient()
	cl.HTTP.Timeout = 10 * time.Second
	var rejected string
	for {
		token, kind, err := auth.Token(ctx, c, rejected)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Base, "/")+"/models", nil)
		if err != nil {
			return nil, err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("User-Agent", "gohand/"+config.Version)
		res, err := cl.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 && kind == "chatgpt" && rejected == "" {
			res.Body.Close()
			rejected = token
			continue
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return nil, statusError(res)
		}
		var data Item
		if err = json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&data); err != nil {
			return nil, err
		}
		rows := data.Objects("data")
		if rows == nil {
			rows = data.Objects("models")
		}
		if rows == nil {
			return nil, fmt.Errorf("unrecognized model list")
		}
		result := make([]Model, 0, len(rows))
		for _, row := range rows {
			id := row.String("id")
			name := id
			if row["slug"] != nil {
				id = row.String("slug")
				name = row.String("display_name")
			}
			if id == "" || row["visibility"] != nil && row["visibility"] != "list" {
				continue
			}
			if name == "" {
				name = id
			}
			meta := Item{}
			window := row.Int("context_window")
			if window <= 0 {
				window = row.Int("context_length")
			}
			if window > 0 {
				meta["context_window"] = window
			}
			p := row.Get("pricing")
			price := Item{}
			for k, dest := range map[string]string{"prompt": "input", "completion": "output", "input_cache_read": "cached_input", "input_cache_write": "cache_write"} {
				v, e := strconv.ParseFloat(fmt.Sprint(p[k]), 64)
				if e == nil && v >= 0 {
					price[dest] = v
				}
			}
			if price["input"] != nil && price["output"] != nil {
				if price["cached_input"] == nil {
					price["cached_input"] = price["input"]
				}
				meta["pricing"] = price
			}
			result = append(result, Model{id, name, meta})
		}
		if kind == "chatgpt" && len(result) > 0 {
			_ = cachePlanModels(result)
		}
		return result, nil
	}
}

func cachePlanModels(models []Model) error {
	return files.Update(config.Path("models.json"), func(o Item) error {
		m := o.Get("models")
		if m == nil {
			m = Item{}
			o["models"] = m
		}
		windows := o.Get("plan_windows")
		legacy := windows == nil && o.Int("plan_fetched") > 0 && o.Int("catalog_synced") <= o.Int("plan_fetched")
		if windows == nil {
			windows = Item{}
			o["plan_windows"] = windows
		}
		for _, r := range models {
			// Only entries also listed by the plan may have been overwritten by
			// legacy discovery. Keep newer public syncs and unrelated IDs intact.
			if legacy {
				if n := m.Get(r.ID).Int("context_window"); n > 0 {
					windows[r.ID] = n
					delete(m.Get(r.ID), "context_window")
				}
			}
			if n := r.Meta.Int("context_window"); n > 0 {
				windows[r.ID] = n
			}
			m[r.ID] = m.Get(r.ID).With(r.Meta.Without("context_window"))
		}
		o["plan_fetched"] = time.Now().Unix()
		return nil
	})
}

// CheckReasoning tests whether plan responses round-trip their opaque reasoning
// through the next request. Neither call can use tools.
func CheckReasoning(ctx context.Context, c config.Config) (int, error) {
	c.Effort = "high"
	c.Cache = false
	c.Summary = ""
	c.MaxOutput = 0
	user := func(t string) Item { return User(c.Provider, []Item{Input(t)}) }
	r := Request{Config: c, Prompt: "You are a careful assistant.", Items: []Item{user("A train leaves at 09:47 and arrives at 14:12; a second leg takes 2h55m after a 38-minute wait. At what time does the trip end? Answer with the time only.")}}
	cl := NewClient()
	res, err := cl.Do(ctx, r)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, it := range res.Items {
		if it.String("encrypted_content") != "" {
			count++
		}
		if slices.Contains([]string{"message", "reasoning"}, it.String("type")) {
			r.Items = append(r.Items, it)
		}
	}
	if count == 0 {
		return 0, fmt.Errorf("no encrypted reasoning item was returned")
	}
	r.Items = append(r.Items, user("Add 1 hour 5 minutes to that. Time only."))
	res, err = cl.Do(ctx, r)
	if err == nil && res.Status != "completed" {
		err = fmt.Errorf("second response was not completed")
	}
	return count, err
}
