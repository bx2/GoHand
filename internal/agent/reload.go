package agent

import (
	"errors"
	"os"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
)

// Reload publishes the new prompt, settings and context together. Never edit
// an earlier user message: it may have been summarized or edited by hand.
func (a *Agent) Reload(settings Item, block string) error {
	return a.withWriter(func() error {
		if err := a.Config.CheckScope(); err != nil {
			return err
		}
		c, err := a.Config.ReloadPolicy(settings)
		if err != nil {
			return err
		}
		// Resume flags apply to the live agent, not the saved session.
		saved, err := a.Session.Config()
		if err != nil {
			return err
		}
		saved, err = saved.ReloadPolicy(settings)
		if err != nil {
			return err
		}
		prompt, err := sessionPrompt(c, a.Session.Interactive)
		if err != nil {
			return err
		}
		next := &Agent{Anchors: a.Anchors, Session: a.Session, Config: c, tools: a.tools, team: a.team}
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
		if err := checkFit(c, next.tokens()); err != nil {
			return err
		}
		err = next.Session.WithTranscriptBackup(true, func() error {
			if err := files.Write(next.Session.File("prompt.md"), []byte(prompt)); err != nil {
				return err
			}
			if err := next.Session.SaveConfig(saved); err != nil {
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
		// Running workers keep their own config. Publish only the shared
		// limits, once the new session snapshot has committed.
		a.team.mu.Lock()
		a.team.maxCost, a.team.shell = c.MaxCost, c.Shell
		a.team.mu.Unlock()
		a.Estimate = a.tokens()
		a.Client.Close()
		return nil
	})
}
