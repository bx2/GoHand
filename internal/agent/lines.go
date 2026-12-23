package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gohand/internal/config"
	"gohand/internal/session"
)

// A private line forks a recipient's last complete request, never its
// unpaired tool calls, partial output or subsequently queued input.
type callView struct {
	session session.Session
	config  config.Config
	items   []Item
}

func (a *Agent) EnablePrivateLines() error {
	if a.self != nil || a.team.jobs == nil || a.team.lines || len(a.team.children) != 0 {
		return errors.New("enable private lines once after enabling actors and before starting workers")
	}
	a.team.lines = true
	a.tools = append(a.tools, Item{
		"name": "ask_agent", "type": "function",
		"description": "Open a separate private conversation from an active agent's latest model input, without interrupting or updating that agent. Starts a new paid branch with the recipient's model, tools and shared files. Returns a worker ID immediately. Its final text comes only to your inbox, like a worker report. The recipient must be active. Transcripts and commands are not secret.",
		"parameters": Item{"type": "object", "additionalProperties": false, "required": []string{"id", "message"}, "properties": Item{
			"id":      Item{"type": "string", "description": "Active agent ID, root or parent."},
			"message": Item{"type": "string"},
		}},
	})
	return nil
}

// Only the writer publishes views. Transcript items are immutable, but the
// slice itself can be reused. A branch gets its own on-disk copy before New.
func (a *Agent) publishView() {
	view := &callView{a.Session, a.Config, slices.Clone(a.items)}
	a.team.mu.Lock()
	a.view = view
	a.team.mu.Unlock()
}

func (a *Agent) clearView() {
	a.team.mu.Lock()
	a.view = nil
	a.team.mu.Unlock()
}

func (a *Agent) activeView(id string) *callView {
	g := a.team
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping {
		return nil
	}
	if id == "root" {
		return g.owner.view
	}
	if j := g.find(id); j != nil && j.visibleTo(a) && j.run.report == nil && j.run.ctx.Err() == nil {
		return j.worker.view
	}
	return nil
}

func (a *Agent) askAgent(ctx context.Context, args Item) string {
	id, text := args.String("id"), args.String("message")
	if id == "parent" && a.self != nil {
		id = a.self.parent.agentID()
	}
	if len(args) != 2 || id == "" || id == a.agentID() || strings.TrimSpace(text) == "" {
		return "ask_agent: provide another agent's ID and a message"
	}
	view := a.activeView(id)
	if view == nil {
		return "ask_agent: no active input for this agent; no branch started"
	}
	if stop := a.costStop(); stop != "" {
		return "ask_agent: " + stop
	}
	j, err := a.prepareWorker(view.config, text, "line", view)
	if err != nil {
		return "ask_agent: " + err.Error()
	}
	j.target = id
	j.worker.prompt += fmt.Sprintf("\nThis is a private line with %s from a snapshot of %s. The original conversation continues separately. Your final text goes only to %s. Your files and permissions are shared.\n", a.agentID(), id, a.agentID())
	return a.launch(ctx, j, Turn{Message: Message{Text: text}, HeadlessTask: true}, "ask_agent")
}
