package session

import (
	"errors"
	"os"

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
	fresh, err := Open(s.Path)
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
