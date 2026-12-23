package agent

import (
	"errors"
	"os"
	"slices"

	"gohand/internal/files"
	"gohand/internal/session"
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

func (p RewindPreview) ForkTurn() int { return p.timeline.ForkTurn }

func (p RewindPreview) Turns() []session.Turn { return slices.Clone(p.timeline.Turns) }

func (a *Agent) Rewind(index int) error {
	return a.withWriter(func() error { return a.rewind(nil, index) })
}

func (a *Agent) RewindChecked(shown RewindPreview, index int) error {
	return a.withWriter(func() error { return a.rewind(&shown, index) })
}

func (a *Agent) rewind(shown *RewindPreview, index int) error {
	current, err := a.PreviewRewind()
	if err != nil {
		return err
	}
	if shown != nil && (shown.id != current.id || shown.transcript != current.transcript || !shown.timeline.SameConversation(current.timeline)) {
		return errors.New("conversation changed since the preview; try again")
	}
	if index < 0 || index >= len(current.timeline.Turns) {
		return errors.New("no such message")
	}
	point, err := a.restoreContext(current.timeline.Turns[index].Checkpoint)
	if err != nil {
		return err
	}
	return a.restoreTurn(index, point, current.transcript)
}

// Do not publish a new active context until both transcripts and the log have
// been written. Rewind clears the context estimate, never the usage counters.
func (a *Agent) restoreTurn(index int, point rewindPoint, hash string) error {
	s := a.Session
	s.Status = "idle"
	s.State.RewindID = files.ID(8)
	s.State.Fresh = index == 0
	s.State.Prefix = ""
	s.State.Context = 0
	s.State.LastResponse = session.ResponseStats{}
	s.State.Deadline = 0
	s.State.PersistentPrefix = point.PersistentPrefix
	s.State.Pending = point.Recovery != nil
	t := transcript{items: point.Items, hash: hash}
	err := s.WithTranscriptBackup(false, func() error {
		if err := t.persist(s, a.Config, point.Recovery); err != nil {
			return err
		}
		s.State.Hash = t.hash
		return s.RecordRewind(index)
	})
	if err != nil {
		return err
	}
	a.Session, a.transcript = s, t
	a.notes, a.Estimate = nil, 0
	a.retireWorkers()
	return nil
}
