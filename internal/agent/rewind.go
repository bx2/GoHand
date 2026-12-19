package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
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
		items, err := recoveryContext(a.Session)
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
	return a.RewindChecked(users, RewindOptions{})
}

// A manual edit does not produce a history event until the next turn.
// Compare the actual file as well as the visible events at confirmation.
type RewindPreview struct {
	History    []Item
	transcript string
}

func (a *Agent) PreviewRewind() (RewindPreview, error) {
	raw, err := os.ReadFile(a.Session.File(session.TranscriptFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return RewindPreview{}, err
	}
	preview := RewindPreview{History: a.Session.Visible()}
	if err == nil {
		preview.transcript = sum(raw)
	}
	return preview, nil
}

type RewindOptions struct {
	Preview      *RewindPreview
	RestoreFiles func() error
	FilesOnly    bool
}

// Check the visible history from the first picker under the same lock as
// both restores. A new turn, shared input, or replacement at the same index
// invalidates even a files-only choice. Renames and auto-titles do not.
func (a *Agent) RewindChecked(users int, opts RewindOptions) error {
	return a.withWriter(func() error { return a.rewind(users, opts) })
}

func (a *Agent) rewind(users int, opts RewindOptions) error {
	current, err := a.PreviewRewind()
	if err != nil {
		return err
	}
	if shown := opts.Preview; shown != nil {
		sameEvent := func(x, y Item) bool {
			return x.String("type") == y.String("type") && x.String("timestamp") == y.String("timestamp") && x.String("checkpoint") == y.String("checkpoint")
		}
		if shown.transcript != current.transcript || !slices.EqualFunc(shown.History, current.History, sameEvent) {
			return errors.New("conversation changed since the preview; try again")
		}
	}
	history := slices.DeleteFunc(current.History, func(e Item) bool { return e["type"] != "user" || e.Bool("context_only") || e.Bool("queued") })
	if users < 0 || users >= len(history) {
		return errors.New("no such message")
	}
	if opts.FilesOnly {
		if opts.RestoreFiles == nil {
			return errors.New("missing file restore operation")
		}
		return opts.RestoreFiles()
	}
	// Validate the full context chain before touching any files.
	point, err := a.restoreContext(history[users].String("checkpoint"))
	if err != nil {
		return err
	}
	if opts.RestoreFiles != nil {
		if err := opts.RestoreFiles(); err != nil {
			return err
		}
	}
	if point.Recovery != nil {
		if err := files.WriteJSON(a.Session.File(session.RecoveryFile), Item{"items": point.Recovery}); err != nil {
			return err
		}
	}
	a.hash = current.transcript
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
