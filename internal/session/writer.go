package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gohand/internal/files"
)

const (
	TranscriptFile = "transcript.json"
	RecoveryFile   = ".last-good.json"
)

// Lock alone is for maintenance that does not depend on session state.
// Read-modify-write operations must use WithWriter, not cached metadata.
func (s Session) Lock() (*os.File, error) { return files.Lock(s.File(".lock"), false) }

// WithWriter reads the current session after acquiring the non-blocking lock.
// The callback owns it through the last write, including any error cleanup.
func (s Session) WithWriter(fn func(Session) error) error {
	lock, err := s.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	fresh, err := s.refresh("", false)
	if err != nil {
		return err
	}
	return fn(fresh)
}

// EditTranscript holds the writer lock through the external editor's exit.
// Never replace a missing saved transcript with a new, empty conversation.
func (s Session) EditTranscript(edit func(string) error) error {
	return s.WithWriter(func(fresh Session) error {
		path := fresh.File(TranscriptFile)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if fresh.State.Hash != "" {
				return errors.New("saved transcript.json is missing; restore it before editing")
			}
			if err := files.WriteNew(path, []byte("{\"items\": []}\n")); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		return edit(path)
	})
}

// RecordRewind keeps the checkpoint and history boundary in one append. The
// checkpoint includes cumulative charges, even when returning to turn zero.
func (s Session) RecordRewind(index int) error {
	checkpoint := s.record("checkpoint", Event{"state": s.State, "status": s.Status})
	boundary := s.record("rewind", Event{"users": index, "index": index, "first": s.State.Fresh})
	return appendEvent(s.File(HistoryFile), checkpoint, boundary)
}

// RecordSwitch commits any between-turn edit and the converted checkpoint together.
func (s Session) RecordSwitch(edit Event) error {
	checkpoint := s.record("checkpoint", Event{"state": s.State, "status": s.Status})
	if edit != nil {
		return appendEvent(s.File(HistoryFile), s.record("context_edit", edit), checkpoint)
	}
	return appendEvent(s.File(HistoryFile), checkpoint)
}

// WithTranscriptBackup protects rewind, reload and provider changes. The writer replaces
// files by rename, so hard links retain the originals without copying a long
// transcript. Roll back only entries that actually changed.
func (s Session) WithTranscriptBackup(includeConfig bool, write func() error) error {
	backup, err := os.MkdirTemp(s.Path, ".transcript-*")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(backup)
		}
	}()
	names := []string{TranscriptFile, RecoveryFile}
	if includeConfig {
		names = append(names, "config.json", "prompt.md")
	}
	for _, name := range names {
		if err := os.Link(s.File(name), filepath.Join(backup, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err = write(); err == nil {
		return nil
	}
	for _, name := range names {
		old, current := filepath.Join(backup, name), s.File(name)
		restoreErr := os.Rename(old, current)
		if errors.Is(restoreErr, os.ErrNotExist) {
			restoreErr = os.Remove(current)
			if errors.Is(restoreErr, os.ErrNotExist) {
				restoreErr = nil
			}
		}
		if restoreErr != nil {
			keep = true
			err = errors.Join(err, fmt.Errorf("transcript rollback failed (backup %s): %w", backup, restoreErr))
		}
	}
	return err
}
