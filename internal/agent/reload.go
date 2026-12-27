package agent

import (
	"errors"
	"os"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
)

// Reload publishes the new prompt, settings and context together. Never edit
// an earlier user message: it may have been summarized or edited by hand.
func (a *Agent) Reload(c config.Config, block string) error {
	return a.withWriter(func() error {
		if !a.Config.KeepsWorkers(c) || c.Dir != a.Config.Dir {
			return errors.New("reload cannot move a conversation")
		}
		if err := c.CheckScope(); err != nil {
			return err
		}
		if err := a.checkWindow(a.Config.Window, c); err != nil {
			return err
		}
		prompt, err := sessionPrompt(c, a.Session.Interactive)
		if err != nil {
			return err
		}
		next := &Agent{Session: a.Session, Config: c, tools: a.tools, team: a.team}
		if err := next.load(a.Session); err != nil {
			return err
		}
		next.setPrompt(next.Session, prompt)
		if !next.First() {
			// readTranscript can fall back to recovery for offline edits. Never
			// overwrite the editable file with that fallback during a reload.
			raw, err := os.ReadFile(next.Session.File(session.TranscriptFile))
			if err != nil {
				return err
			}
			if sum(raw) != next.hash {
				return errors.New("transcript has unprocessed edits; send a message before reloading")
			}
			next.appendUser([]Item{model.Input("[harness] /reload: this context replaces all previous environment, instruction file, skill and MCP server lists, including removed entries.\n" + block)})
		}
		err = next.Session.WithTranscriptBackup(true, func() error {
			if err := files.Write(next.Session.File("prompt.md"), []byte(prompt)); err != nil {
				return err
			}
			if err := next.Session.SaveConfig(c); err != nil {
				return err
			}
			if next.First() {
				return nil
			}
			return next.save("idle")
		})
		if err != nil {
			return err
		}
		a.Config, a.Session, a.transcript, a.prompt = c, next.Session, next.transcript, next.prompt
		a.Estimate = a.tokens()
		a.Client.Close()
		return nil
	})
}
