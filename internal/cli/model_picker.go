package cli

import (
	"slices"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
)

type modelList struct {
	Fetched time.Time
	IDs     []string
}

func modelListPath(key string) string { return config.Path("model-list-" + key + ".json") }

func (u *app) applyPlanWindow() {
	u.pendingPlanWindow = u.busy()
	if !u.pendingPlanWindow && u.a != nil && u.a.Config.OptionScope == "codex" {
		u.a.Config.RefreshWindow()
		u.c = u.a.Config
	}
}

func (u *app) showModelPicker(store auth.Store, wallets []config.Config) {
	lists := make([][]string, len(wallets))
	rows := func() []choice {
		var result []choice
		for i, ids := range lists {
			prefix := walletName(wallets[i]) + ":"
			for _, id := range ids {
				result = append(result, choice{Label: prefix + id})
			}
		}
		return result
	}
	current := walletName(u.c) + ":" + u.c.Model
	u.choose("Model", "Filter or enter wallet:model. Switching shares context with that provider.", nil, 0, func(i int, s string) {
		if i >= 0 {
			u.setModel(s)
		}
	})
	panel := u.panel
	panel.Filter, panel.AllowNew = true, true
	for i, dst := range wallets {
		key := store.CatalogKey(dst)
		path := modelListPath(key)
		plan := store.Kind(dst) == "chatgpt"
		var cached modelList
		if files.ReadJSON(path, &cached) == nil && len(cached.IDs) > 0 {
			lists[i] = cached.IDs
			if age := time.Since(cached.Fetched); age >= 0 && age < 24*time.Hour {
				if plan {
					u.applyPlanWindow()
				}
				continue
			}
		} else {
			lists[i] = config.ModelNames(dst)
		}
		if dst.Provider != config.Chat && store.Kind(dst) == "none" && dst.Auth != "none" {
			continue
		}
		u.refreshModels(key, dst, func(ids []string, err error) {
			if plan && len(ids) > 0 {
				u.applyPlanWindow()
			}
			if u.panel != panel {
				return
			}
			if err != nil {
				u.say(walletName(dst) + ": " + model.DiscoveryError(err))
				return
			}
			if len(ids) == 0 {
				return
			}
			lists[i] = ids
			panel.ReplaceChoices(rows(), current)
		})
	}
	panel.Choices = rows()
	panel.Index = max(0, slices.IndexFunc(panel.Choices, func(row choice) bool { return row.Label == current }))
}

// Only the latest picker needs the result if the user reopens it mid-fetch.
func (u *app) refreshModels(key string, dst config.Config, apply func([]string, error)) {
	if u.modelRefresh == nil {
		u.modelRefresh = make(map[string]func([]string, error))
	}
	_, running := u.modelRefresh[key]
	u.modelRefresh[key] = apply
	if running {
		return
	}
	ctx, events := u.ctx, u.events
	go func() {
		rows, err := model.ModelsForCatalog(ctx, dst, key)
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) > 0 {
			_ = files.WriteJSON(modelListPath(key), modelList{time.Now(), ids})
		}
		select {
		case events <- event{done: func() {
			notify := u.modelRefresh[key]
			delete(u.modelRefresh, key)
			notify(ids, err)
		}}:
		case <-ctx.Done():
		}
	}()
}
