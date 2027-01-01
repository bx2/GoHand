package cli

import (
	"crypto/sha256"
	"fmt"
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

// Wallets sharing an endpoint can have different catalogs. Keep both the
// credential and the potentially sensitive endpoint out of the filename.
func modelListPath(store auth.Store, c config.Config) string {
	kind := store.Kind(c)
	var identity string
	switch kind {
	case "chatgpt":
		identity = store.Active
	case "api_key":
		identity = store.Key(c.APIKeyEnv())
	}
	key := sha256.Sum256([]byte(c.Base + "\x00" + string(c.Provider) + "\x00" + kind + "\x00" + identity))
	return config.Path(fmt.Sprintf("model-list-%x.json", key))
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
		path := modelListPath(store, dst)
		var cached modelList
		if files.ReadJSON(path, &cached) == nil && len(cached.IDs) > 0 {
			lists[i] = cached.IDs
			if age := time.Since(cached.Fetched); age >= 0 && age < 24*time.Hour {
				continue
			}
		} else {
			lists[i] = config.ModelNames(dst)
		}
		if dst.Provider != config.Chat && store.Kind(dst) == "none" && dst.Auth != "none" {
			continue
		}
		u.refreshModels(path, dst, func(ids []string, err error) {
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
			if store.Kind(dst) == "chatgpt" && !u.busy() && store.Kind(u.c) == "chatgpt" {
				u.a.Config.RefreshWindow()
				u.c = u.a.Config
			}
			lists[i] = ids
			panel.ReplaceChoices(rows())
		})
	}
	panel.Choices = rows()
	panel.Index = max(0, slices.IndexFunc(panel.Choices, func(row choice) bool { return row.Label == current }))
}

// Only the latest picker needs the result if the user reopens it mid-fetch.
func (u *app) refreshModels(path string, dst config.Config, apply func([]string, error)) {
	if u.modelRefresh == nil {
		u.modelRefresh = make(map[string]func([]string, error))
	}
	_, running := u.modelRefresh[path]
	u.modelRefresh[path] = apply
	if running {
		return
	}
	ctx, events := u.ctx, u.events
	go func() {
		rows, err := model.Models(ctx, dst)
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) > 0 {
			_ = files.WriteJSON(path, modelList{time.Now(), ids})
		}
		select {
		case events <- event{done: func() {
			notify := u.modelRefresh[path]
			delete(u.modelRefresh, path)
			notify(ids, err)
		}}:
		case <-ctx.Done():
		}
	}()
}
