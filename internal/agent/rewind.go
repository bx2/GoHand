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
	Provider string `json:"provider"`
	Base     string `json:"base,omitempty"`
	Items    []Item `json:"items"`
	// Only an unverified edit needs a separate rollback context. An empty
	// list is a valid fallback; null (or absent in older files) means none.
	Recovery []Item `json:"recovery"`
}

func (a *Agent) checkpoint() (string, error) {
	dir := a.Session.File(".checkpoints")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	point := rewindPoint{Provider: a.Config.Provider, Items: a.items}
	if a.Session.State.Pending {
		items, err := a.recoveryContext()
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
			restored.Provider, restored.Recovery = point.Provider, point.Recovery
		}
		chain = append(chain, point.Items)
		id = point.Base
	}
	items := []Item{}
	for _, tail := range slices.Backward(chain) {
		items = append(items, tail...)
	}
	if restored.Provider != a.Config.Provider {
		items = model.Convert(items, a.Config.Provider)
		if restored.Recovery != nil {
			restored.Recovery = model.Convert(restored.Recovery, a.Config.Provider)
		}
	}
	restored.Items = items
	return restored, nil
}

// Rewind appends a boundary to history without rewriting any old event. Keep
// cumulative usage: rewinding messages doesn't undo charges on the account.
func (a *Agent) Rewind(users int) error {
	return a.RewindChecked(users, nil, nil)
}

// RewindChecked validates the exact messages offered in the picker. Load the
// full context chain before touching files, and hold the session lock across
// both restores so a new turn cannot slip between them.
func (a *Agent) RewindChecked(users int, checkpoints []string, restoreFiles func() error) error {
	f, err := a.lock()
	if err != nil {
		return err
	}
	defer f.Close()
	history := slices.DeleteFunc(a.Session.Visible(), func(e Item) bool { return e["type"] != "user" || e.Bool("context_only") || e.Bool("queued") })
	if checkpoints != nil && !slices.EqualFunc(history, checkpoints, func(e Item, id string) bool { return e.String("checkpoint") == id }) {
		return errors.New("conversation changed since the preview; try again")
	}
	if users < 0 || users >= len(history) {
		return errors.New("no such message")
	}
	point, err := a.restoreContext(history[users].String("checkpoint"))
	if err != nil {
		return err
	}
	if restoreFiles != nil {
		if err := restoreFiles(); err != nil {
			return err
		}
	}
	if point.Recovery != nil {
		if err := files.WriteJSON(a.Session.File(".last-good.json"), Item{"items": point.Recovery}); err != nil {
			return err
		}
	}
	a.items = point.Items
	// Shared context may already exist before the first actual prompt.
	a.Session.State.Fresh = users == 0
	a.notes = nil
	a.Estimate = 0
	s := &a.Session.State
	s.Prefix = ""
	s.Context = 0
	s.Deadline = 0
	s.Pending = point.Recovery != nil
	if err = a.save("idle"); err != nil {
		return err
	}
	return a.Session.Append("rewind", Item{"users": users, "index": users, "first": a.Session.State.Fresh})
}

func (a *Agent) First() bool { return a.Session.State.Fresh || a.Session.Empty() }
