package agent

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// One team per top-level turn. Each agent owns its session and direct children.
// Only the spending limit, initial environment and progress stream are shared.
type agentTeam struct {
	root    session.Session // immutable snapshot for appending usage rows
	initial func() (string, error)
	notify  model.Listener
	mu      sync.Mutex
	cost    float64
	known   bool
}

func (g *agentTeam) charge(cost float64, known bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cost = math.RoundToEven((g.cost+cost)*1e6) / 1e6
	g.known = g.known && known
}

func (g *agentTeam) spent() (float64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cost, g.known
}

type subagent struct {
	id, task, path string
	cancel         context.CancelFunc
	done           chan struct{}
	// Serialize queuing with the last inbox check. No successful send can
	// land between the final check and the worker's exit.
	mu     sync.Mutex
	worker *Agent
	// Published by close(done). Only the parent sets collected.
	result    Outcome
	state     session.State
	collected bool
}

// Fork the accepted model input, not the editable file or the unpaired tool
// batch currently being dispatched. A steer can add user input during a call.
// Persist before New so neither the slice nor any nested maps are shared.
func (a *Agent) forkChild(s session.Session, c config.Config) error {
	end := a.Session.State.Count
	if end < 0 || end > len(a.items) {
		return fmt.Errorf("invalid fork boundary: %d items in a %d-item transcript", end, len(a.items))
	}
	for i := end; i < len(a.items); i++ {
		if a.items[i]["role"] == "user" {
			end = i + 1
		}
	}
	items := a.items[:end]
	if c.Model != a.Config.Model {
		items, _ = model.StripReasoning(items)
	}
	if err := model.CopySnapshots(a.Session.Path, s.Path, items); err != nil {
		return fmt.Errorf("copying fork attachments: %w", err)
	}
	return files.WriteJSON(s.File(session.TranscriptFile), Item{"items": items})
}

func (a *Agent) spawn(ctx context.Context, args Item) string {
	task := args.String("task")
	if strings.TrimSpace(task) == "" || len(args.Without("task", "model", "effort", "context")) != 0 {
		return "spawn_agent: provide a task and optional context, model and effort"
	}
	mode := args.String("context")
	if args["context"] == nil {
		mode = "fresh"
	}
	if mode != "fresh" && mode != "fork" {
		return "spawn_agent: context must be fresh or fork"
	}
	c := a.Config
	for _, key := range []string{"model", "effort"} {
		if _, ok := args[key].(string); !ok && args[key] != nil {
			return "spawn_agent: expected a string for " + key
		}
	}
	if name := strings.TrimSpace(args.String("model")); name != "" && name != "inherit" && name != c.Model {
		if err := c.SetModel(name); err != nil {
			return "spawn_agent: " + err.Error()
		}
	}
	if effort := strings.TrimSpace(args.String("effort")); effort != "" && effort != "inherit" {
		if err := c.SetEffort(effort); err != nil {
			return "spawn_agent: " + err.Error()
		}
	}
	if err := c.Check(); err != nil {
		return "spawn_agent: " + err.Error()
	}
	if stop := a.costStop(); stop != "" {
		return "spawn_agent: " + stop
	}
	// Resolve lazily on the parent goroutine, including on a resumed turn.
	if mode == "fresh" && a.team.initial != nil {
		if _, err := a.team.initial(); err != nil {
			return "spawn_agent: " + err.Error()
		}
	}
	s, err := a.Session.CreateChild(c)
	if err != nil {
		return "spawn_agent: " + err.Error()
	}
	turn := Turn{Message: Message{Text: task}, InitialContext: a.team.initial, HeadlessTask: true}
	if mode == "fork" {
		if err := a.forkChild(s, c); err != nil {
			os.RemoveAll(s.Path)
			return "spawn_agent: " + err.Error()
		}
		s.State.PersistentPrefix = a.Session.State.PersistentPrefix && c.Model == a.Config.Model
		turn.InitialContext = func() (string, error) {
			return "[harness] You are a subagent. The conversation above is a snapshot from your parent, not a request to repeat its work. Agent IDs belong to the parent. Complete only this delegated task and report the result:\n\n", nil
		}
	}
	worker, err := New(s, c)
	if err != nil {
		os.RemoveAll(s.Path)
		return "spawn_agent: " + err.Error()
	}
	worker.Terminal, worker.team = a.Terminal, a.team
	worker.Client.Credentials = a.Client.Credentials
	worker.Client.HTTP = a.Client.HTTP
	if a.Client.Trace != nil {
		worker.EnableTracing()
	}
	run, cancel := context.WithCancel(ctx)
	child := &subagent{id: s.ID, task: task, path: s.Path, cancel: cancel, done: make(chan struct{}), worker: worker}
	a.children = append(a.children, child)
	go child.run(run, worker, turn)
	return obj.Compact(Item{"id": s.ID, "status": "started", "context": mode, "model": c.Model, "effort": c.Effort, "session": s.Path})
}

func (j *subagent) run(ctx context.Context, a *Agent, turn Turn) {
	defer close(j.done)
	defer j.cancel()
	defer a.Client.Close()
	progress := func(status, activity string) {
		a.team.notify("agent_progress", Item{"id": j.id, "task": j.task, "status": status, "activity": activity, "usage": a.Session.State.UsageFields()})
	}
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "model_call":
			progress("running", "Thinking")
		case "tool_start":
			label := d.Get("args").String("description")
			if label == "" {
				label = d.String("name")
			}
			progress("running", label)
		}
	}
	progress("running", "Starting")
	for {
		j.result = a.RunTurn(ctx, turn)
		j.mu.Lock()
		pending := a.TakePending()
		if len(pending) == 0 || !j.result.OK() || ctx.Err() != nil {
			j.worker = nil
			j.mu.Unlock()
			break
		}
		j.mu.Unlock()
		// The last response ended without a tool call or a committed steer.
		// Continue the same conversation with any late follow-up messages.
		var messages []string
		for _, m := range pending {
			messages = append(messages, m.Text)
		}
		turn.Message.Text = strings.Join(messages, "\n\n")
	}
	if j.result.Status == "interrupted" {
		j.result = Outcome{"cancelled", "Agent cancelled"}
	}
	j.state = a.Session.State
	progress(j.result.Status, "")
}

func (j *subagent) send(message string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.worker == nil {
		return "send_message: agent has already stopped"
	}
	j.worker.Queue(Message{Text: message})
	return "Message queued for " + j.id
}

func (j *subagent) info() Item {
	info := Item{"id": j.id, "task": j.task, "status": "running", "session": j.path}
	select {
	case <-j.done:
		info["status"], info["usage"] = j.result.Status, j.state.UsageFields()
	default:
	}
	return info
}

// Only the parent joins a child, including on cancellation, before releasing
// its writer lock. Don't replace the parent's context or last-response stats.
func (a *Agent) collect(j *subagent) Item {
	<-j.done
	if !j.collected {
		j.collected = true
		m, s := &a.Session.State, j.state
		m.Input += s.Input
		m.Output += s.Output
		m.Cached += s.Cached
		m.Written += s.Written
		m.Reasoning += s.Reasoning
		m.Calls += s.Calls
		m.Tools += s.Tools
		m.Bash += s.Bash
		m.Cost = math.RoundToEven((m.Cost+s.Cost)*1e6) / 1e6
		m.Known = m.Known && s.Known
		m.MissingTokens = m.MissingTokens || s.MissingTokens
		m.MissingCache = m.MissingCache || s.MissingCache
	}
	info := j.info()
	info["result"] = obj.Truncate(j.result.Summary, a.Config.OutputLimit, "\n…[full result in "+j.path+"/session.jsonl]…\n")
	return info
}

// Like clock.sleep, yield to a new instruction instead of blocking the parent
// until a long-running child finishes. The agent remains available to message,
// wait for or cancel. Ignore stale wakes from previously delivered input.
func (a *Agent) waitAgent(j *subagent) Item {
	for !a.hasPending() {
		select {
		case <-j.done:
			return a.collect(j)
		case <-a.wake:
		}
	}
	select {
	case <-j.done:
		return a.collect(j)
	default:
		return j.info()
	}
}

func (a *Agent) collectPending(cancel bool) []Item {
	if cancel {
		for _, j := range a.children {
			j.cancel()
		}
	}
	var reports []Item
	for _, j := range a.children {
		if j.collected {
			continue
		}
		if cancel {
			a.collect(j)
		} else {
			reports = append(reports, a.waitAgent(j))
		}
	}
	return reports
}

func (a *Agent) child(id string) *subagent {
	for _, j := range a.children {
		if j.id == id {
			return j
		}
	}
	return nil
}

func (a *Agent) agentTool(ctx context.Context, name string, args Item) string {
	switch name {
	case "spawn_agent":
		return a.spawn(ctx, args)
	case "list_agents":
		if len(args) != 0 {
			return "list_agents: expected no arguments"
		}
		list := make([]Item, 0, len(a.children))
		for _, j := range a.children {
			list = append(list, j.info())
		}
		return obj.Compact(list)
	case "wait_agent":
		selected := a.children
		if len(args) > 0 {
			ids, ok := args["ids"].([]any)
			if len(args) != 1 || !ok || len(ids) == 0 {
				return "wait_agent: expected ids, a nonempty array of agent IDs, or no arguments"
			}
			selected = nil
			for _, v := range ids {
				id, _ := v.(string)
				j := a.child(id)
				if j == nil || slices.Contains(selected, j) {
					return fmt.Sprintf("wait_agent: unknown or duplicate agent %q", id)
				}
				selected = append(selected, j)
			}
		}
		reports := make([]Item, 0, len(selected))
		for _, j := range selected {
			reports = append(reports, a.waitAgent(j))
		}
		return obj.Compact(reports)
	case "cancel_agent", "send_message":
		j := a.child(args.String("id"))
		if j == nil {
			return name + ": unknown agent; use list_agents"
		}
		if name == "cancel_agent" {
			if len(args) != 1 {
				return "cancel_agent: expected only id"
			}
			j.cancel()
			return obj.Compact(a.collect(j))
		}
		if len(args) != 2 || strings.TrimSpace(args.String("message")) == "" {
			return "send_message: expected id and message"
		}
		return j.send(args.String("message"))
	default:
		return "unknown tool " + name
	}
}
