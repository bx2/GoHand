package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gohand/internal/files"
	"gohand/internal/model"
)

// A rewind can cross an edit or compaction. Snapshot the actual context,
// never the messages shown in the UI. Consecutive checkpoints usually only
// need to store the latest turn. An edit or a restart starts a new chain.
type rewindBase struct {
	id, hash string
	count    int
}
type rewindPoint struct {
	Provider         string `json:"provider"`
	APIBase          string `json:"api_base"`
	PersistentPrefix bool   `json:"persistent_prefix,omitempty"`
	Base             string `json:"base,omitempty"`
	Items            []Item `json:"items"`
	// Only an unverified edit needs a separate rollback context. An empty
	// list is a valid fallback; null (or absent in older files) means none.
	Recovery []Item `json:"recovery"`
}

func (a *Agent) checkpoint() (string, error) {
	dir := a.Session.File(".checkpoints")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	point := rewindPoint{Provider: a.Config.Provider, APIBase: a.Config.Base, Items: a.items, PersistentPrefix: a.Session.State.PersistentPrefix}
	if a.Session.State.Pending {
		items, err := a.recoveryContext(a.Session)
		if err != nil {
			return "", err
		}
		point.Recovery = items
	}
	prev := a.previousPoint
	if prev.count > 0 && prev.count <= len(a.items) && fingerprint(a.items[:prev.count]) == prev.hash {
		point.Base = prev.id
		point.Items = a.items[prev.count:]
	}
	id := files.ID(8)
	if err := files.WriteJSON(filepath.Join(dir, id), point); err != nil {
		return "", err
	}
	a.previousPoint = rewindBase{id, fingerprint(a.items), len(a.items)}
	return id, nil
}

func (a *Agent) restoreContext(id string) (rewindPoint, error) {
	var restored rewindPoint
	if id == "" {
		return rewindPoint{}, errors.New("there is no context checkpoint for this message")
	}
	var chain [][]Item
	seen := map[string]bool{}
	for id != "" {
		if !filepath.IsLocal(id) || filepath.Base(id) != id || seen[id] {
			return rewindPoint{}, errors.New("invalid context checkpoint")
		}
		seen[id] = true
		var point rewindPoint
		if err := files.ReadJSON(filepath.Join(a.Session.Path, ".checkpoints", id), &point); err != nil {
			return rewindPoint{}, err
		}
		if point.Items == nil {
			return rewindPoint{}, fmt.Errorf("missing context checkpoint %s", id)
		}
		if len(chain) == 0 {
			restored = point
		}
		chain = append(chain, point.Items)
		id = point.Base
	}
	items := []Item{}
	for _, tail := range slices.Backward(chain) {
		items = append(items, tail...)
	}
	// Legacy checkpoints have no endpoint identity; never replay their reasoning.
	if restored.Provider != a.Config.Provider || restored.APIBase == "" || restored.APIBase != a.Config.Base {
		items = model.Convert(items, a.Config.Provider)
		if restored.Recovery != nil {
			restored.Recovery = model.Convert(restored.Recovery, a.Config.Provider)
		}
	}
	restored.Items = items
	return restored, nil
}

func (a *Agent) First() bool { return a.Session.State.Fresh || a.Session.Empty() }
