package agent

import (
	"errors"
	"os"
	"slices"

	"gohand/internal/session"
	"gohand/internal/snapshot"
)

// Both picker screens refer to this one history. Manual transcript edits have
// no event until the next turn, so their file version is part of the preview.
type RewindPreview struct {
	id, transcript string
	timeline       session.Timeline
}

func (a *Agent) PreviewRewind() (RewindPreview, error) {
	t, err := a.Session.Timeline()
	if err != nil {
		return RewindPreview{}, err
	}
	p := RewindPreview{id: a.Session.ID, timeline: t}
	raw, err := os.ReadFile(a.Session.File(session.TranscriptFile))
	if err == nil {
		p.transcript = sum(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return RewindPreview{}, err
	}
	return p, nil
}

func (p RewindPreview) Turns() []session.Turn { return slices.Clone(p.timeline.Turns) }

func (p RewindPreview) files(index int) []snapshot.Pair {
	// A headless turn or a failed capture leaves no inverse patch. Do not
	// offer or commit a partial restoration, even if both endpoints exist.
	if index < 0 || index >= len(p.timeline.Turns) {
		return nil
	}
	for _, turn := range p.timeline.Turns[index:] {
		if !turn.FileCheckpoint {
			return nil
		}
	}
	for i, pair := range p.timeline.Snapshots {
		if pair.User == index {
			return p.timeline.Snapshots[i:]
		}
	}
	return nil
}

func (p RewindPreview) HasFiles(index int) bool { return len(p.files(index)) > 0 }

type RewindMode int

const (
	ConversationOnly RewindMode = iota
	FilesOnly
	FilesAndConversation
)

func (a *Agent) Rewind(index int) error {
	return a.withWriter(func() error {
		_, err := a.rewind(nil, index, ConversationOnly)
		return err
	})
}

func (a *Agent) RewindChecked(shown RewindPreview, index int, mode RewindMode) ([]string, error) {
	var paths []string
	err := a.withWriter(func() error {
		var err error
		paths, err = a.rewind(&shown, index, mode)
		return err
	})
	return paths, err
}

func (a *Agent) rewind(shown *RewindPreview, index int, mode RewindMode) ([]string, error) {
	current, err := a.PreviewRewind()
	if err != nil {
		return nil, err
	}
	if shown != nil && (shown.id != current.id || shown.transcript != current.transcript || !shown.timeline.SameConversation(current.timeline)) {
		return nil, errors.New("conversation changed since the preview; try again")
	}
	if index < 0 || index >= len(current.timeline.Turns) {
		return nil, errors.New("no such message")
	}
	var pairs []snapshot.Pair
	switch mode {
	case FilesOnly, FilesAndConversation:
		pairs = current.files(index)
		if len(pairs) == 0 || shown == nil || !slices.Equal(pairs, shown.files(index)) {
			return nil, errChangedSnapshots
		}
		if mode == FilesOnly {
			return undo(a.Session, pairs, nil)
		}
	case ConversationOnly:
	default:
		return nil, errors.New("unknown rewind mode")
	}
	// Resolve the entire checkpoint chain before applying any file patch.
	point, err := a.restoreContext(current.timeline.Turns[index].Checkpoint)
	if err != nil {
		return nil, err
	}
	commit := func() error { return a.restoreTurn(index, point, current.transcript, len(pairs) != 0) }
	if len(pairs) == 0 {
		return nil, commit()
	}
	return snapshot.New(a.Session.Dir).Apply(pairs, nil, commit)
}

// Do not publish a new active context until both transcripts and the log have
// been written. Rewind clears the context estimate, never the usage counters.
func (a *Agent) restoreTurn(index int, point rewindPoint, hash string, withFiles bool) error {
	s := a.Session
	s.Status = "idle"
	s.State.Fresh = index == 0
	s.State.Prefix = ""
	s.State.Context = 0
	s.State.LastResponse = session.ResponseStats{}
	s.State.Deadline = 0
	s.State.Pending = point.Recovery != nil
	t := transcript{items: point.Items, hash: hash}
	err := s.WithTranscriptBackup(func() error {
		if err := t.persist(s, a.Config, point.Recovery); err != nil {
			return err
		}
		s.State.Hash = t.hash
		return s.RecordRewind(index, withFiles)
	})
	if err != nil {
		return err
	}
	a.Session, a.transcript = s, t
	a.notes, a.Estimate = nil, 0
	return nil
}

var errChangedSnapshots = errors.New("checkpoints changed since the preview; try again")

type UndoPreview struct {
	id    string
	pair  snapshot.Pair
	paths []string
}

func (p UndoPreview) Label() string   { return p.pair.Label }
func (p UndoPreview) Paths() []string { return slices.Clone(p.paths) }

func (a *Agent) PreviewUndo() (*UndoPreview, error) {
	s := a.Session
	t, err := s.Timeline()
	if err != nil || len(t.Snapshots) == 0 {
		return nil, err
	}
	last := t.Snapshots[len(t.Snapshots)-1:]
	paths, err := snapshot.New(s.Dir).Restore(last, true)
	if err != nil {
		return nil, err
	}
	return &UndoPreview{id: s.ID, pair: last[0], paths: paths}, nil
}

func (a *Agent) Undo(shown UndoPreview) error {
	return a.Session.WithWriter(func(s session.Session) error {
		t, err := s.Timeline()
		if err != nil {
			return err
		}
		if shown.id != s.ID || len(t.Snapshots) == 0 || t.Snapshots[len(t.Snapshots)-1] != shown.pair {
			return errChangedSnapshots
		}
		_, err = undo(s, []snapshot.Pair{shown.pair}, &shown.paths)
		return err
	})
}

// Both /undo and files-only rewind consume snapshots but leave the prompts.
func undo(s session.Session, pairs []snapshot.Pair, confirmed *[]string) ([]string, error) {
	return snapshot.New(s.Dir).Apply(pairs, confirmed, func() error {
		return s.Append("undo", Item{"index": pairs[0].User})
	})
}
