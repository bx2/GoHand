package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gohand/internal/obj"
)

func (a *Agent) agentTool(ctx context.Context, name string, args Item) string {
	switch name {
	case "session_search":
		cursor := args.Int("cursor")
		if _, ok := args["cursor"]; ok && (cursor < 1 || float64(cursor) != args.Number("cursor")) {
			return "session_search: expected a positive integer cursor"
		}
		if len(args.Without("query", "cursor")) != 0 {
			return "session_search: expected query and optional cursor"
		}
		page, err := a.Session.Search(args.String("query"), cursor)
		if err != nil {
			return "session_search: " + err.Error()
		}
		return obj.Compact(page)
	case "spawn_agent":
		return a.spawn(ctx, args)
	case "list_agents":
		if len(args) != 0 {
			return "list_agents: expected no arguments"
		}
		return obj.Compact(a.directory())
	case "send_message":
		if len(args) != 2 || args.String("id") == "" || strings.TrimSpace(args.String("message")) == "" {
			return "send_message: expected id and message"
		}
		return a.send(ctx, a.agentID(), args.String("id"), args.String("message"))
	case "ask_agent":
		if a.team.lines {
			return a.askAgent(ctx, args)
		}
	case "wait_event":
		if a.team.jobs != nil {
			return a.waitEvent(ctx, args)
		}
	case "cancel_job":
		if a.team.jobs != nil && len(args) == 1 {
			return a.cancelJob(args.String("id"))
		}
	}
	return "unknown tool " + name
}

func (a *Agent) directory() []Item {
	return a.workerDirectory(false)
}

func (a *Agent) workerDirectory(terminal bool) []Item {
	g := a.team
	g.mu.Lock()
	defer g.mu.Unlock()
	status := "idle"
	if g.active {
		status = "running"
	}
	list := []Item{{"id": "root", "status": status, "self": a.self == nil}}
	for _, j := range g.children {
		if !terminal && !j.visibleTo(a) {
			continue
		}
		info := j.info("running")
		if !j.running() {
			info = j.run.report.Without("result")
		}
		info["self"] = a.self == j
		list = append(list, info)
	}
	return list
}

func (a *Agent) send(ctx context.Context, from, id, message string) string {
	g := a.team
	if id == "parent" && a.self != nil {
		id = a.self.parent.agentID()
	}
	if id == a.agentID() {
		return "send_message: sender and recipient are the same"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if id == "root" {
		g.owner.post(from, Item{"message": message}, nil)
		return "Message queued for root"
	}
	j := g.find(id)
	// A child can ask its parent for clarification, even on a private
	// line. This exception grants no access to the parent's report.
	toParent := a.self != nil && id == a.self.parent.agentID()
	if j == nil || from != "user" && !toParent && !j.visibleTo(a) {
		return "send_message: unknown agent"
	}
	if g.stopping || ctx.Err() != nil || j.run.report == nil && j.run.ctx.Err() != nil {
		return "send_message: agent stopping"
	}
	if g.lease == nil {
		// The terminal can wake a worker without starting a root turn.
		fresh, err := g.acquireWriter()
		if err != nil {
			return "send_message: " + err.Error()
		}
		if fresh.State.RewindID != g.owner.Session.State.RewindID {
			g.releaseIdle()
			return "send_message: session rewound elsewhere; return to the parent conversation"
		}
	}
	if j.task == "" {
		j.task = message
		text := message
		if from != "user" {
			text = "[agent] " + obj.Compact(Item{"from": from, "message": message})
		}
		incoming := j.worker.route(from, "send_message", Item{"standby": true})
		msg := Message{Text: text}
		if from == "user" {
			msg.SubmittedAt = incoming.queued
		}
		j.start(Turn{Message: msg, incoming: incoming, InitialContext: j.worker.initial, HeadlessTask: true})
		return "Started " + id
	}
	j.worker.post(from, Item{"message": message}, nil)
	if j.run.report != nil {
		j.start(Turn{mailOnly: true, HeadlessTask: true})
		return "Resumed " + id
	}
	return "Message queued for " + id
}

func (a *Agent) waitTool(ctx context.Context, args Item) (string, func()) {
	ids, ok := args["ids"].([]any)
	if len(args) > 0 && (len(args) != 1 || !ok || len(ids) == 0) {
		return "wait_agent: expected ids, a nonempty array of agent IDs, or no arguments", nil
	}
	reports, completed, err := a.waitAgents(ctx, ids)
	if err != nil {
		return "wait_agent: " + err.Error(), nil
	}
	return obj.Compact(reports), func() { a.consumeReports(completed, "wait") }
}

func (a *Agent) stopTool(ctx context.Context, args Item) (string, func()) {
	id := args.String("id")
	if len(args) != 1 || id == "" {
		return "stop_agent: expected only id", nil
	}
	g := a.team
	g.mu.Lock()
	j := g.find(id)
	if j == nil || !j.visibleTo(a) {
		g.mu.Unlock()
		return "stop_agent: unknown worker", nil
	}
	r := j.run
	r.cancel()
	jobs := g.cancelJobs(j.worker)
	g.mu.Unlock()
	for _, done := range jobs {
		<-done
	}
	if a == j.worker {
		return "Stopping", nil
	}
	select {
	case <-r.done:
		return obj.Compact(r.report), func() { a.consumeReports([]*agentRun{r}, "stop") }
	case <-ctx.Done():
		return "stop_agent: interrupted", nil
	}
}

func (a *Agent) consumeReports(runs []*agentRun, via string) {
	consumed := a.takeInputs(func(q QueuedInput) bool { return q.mail != nil && slices.Contains(runs, q.mail.completion) })
	for _, q := range consumed {
		a.received(q.incoming, via)
	}
}

// Under the team lock, check whether any selected run already depends on caller.
func waitCycle(caller *agentRun, runs []*agentRun) bool {
	seen := make(map[*agentRun]bool)
	var reachesCaller func(*agentRun) bool
	reachesCaller = func(r *agentRun) bool {
		if r == caller {
			return true
		}
		if seen[r] {
			return false
		}
		seen[r] = true
		return slices.ContainsFunc(r.waiting, reachesCaller)
	}
	return slices.ContainsFunc(runs, reachesCaller)
}

// Snapshot the selected runs, not just worker IDs. A peer can wake an idle
// worker without changing the report returned to an earlier waiter.
func (a *Agent) waitAgents(ctx context.Context, ids []any) ([]Item, []*agentRun, error) {
	g := a.team
	g.mu.Lock()
	var selected []*subagent
	if len(ids) == 0 {
		for _, j := range g.children {
			if j.parent == a && j.task != "" {
				selected = append(selected, j)
			}
		}
	} else {
		for _, v := range ids {
			id, _ := v.(string)
			j := g.find(id)
			if j == nil || !j.visibleTo(a) || j == a.self || slices.Contains(selected, j) {
				g.mu.Unlock()
				return nil, nil, fmt.Errorf("invalid or duplicate worker %q", id)
			}
			selected = append(selected, j)
		}
	}
	var runs []*agentRun
	for _, j := range selected {
		runs = append(runs, j.run)
	}
	// Root cannot be a wait target. Check and publish worker waits atomically.
	if a.self != nil {
		caller := a.self.run
		if waitCycle(caller, runs) {
			g.mu.Unlock()
			return nil, nil, fmt.Errorf("waiting would create a cycle")
		}
		caller.waiting = runs
		defer func() {
			g.mu.Lock()
			caller.waiting = nil
			g.mu.Unlock()
		}()
	}
	g.mu.Unlock()
	for _, r := range runs {
		for !a.interruptWait(runs) && ctx.Err() == nil {
			select {
			case <-r.done:
				goto next
			case <-a.wake:
			case <-ctx.Done():
			}
		}
	next:
	}
	reports := make([]Item, 0, len(runs))
	var completed []*agentRun
	for i, r := range runs {
		select {
		case <-r.done:
			reports = append(reports, r.report)
			completed = append(completed, r)
		default:
			reports = append(reports, selected[i].info("running"))
		}
	}
	return reports, completed, nil
}

// Workers is a snapshot for the terminal. It never touches a running agent's
// mutable session. Only directory IDs can be addressed, never arbitrary paths.
func (a *Agent) Workers() []Item {
	if a.team == nil {
		return nil
	}
	return a.workerDirectory(true)[1:]
}

// MessageWorker delivers a terminal follow-up directly, without invoking the
// parent model. The same handoff handles active, finishing and idle workers.
func (a *Agent) MessageWorker(ctx context.Context, id, body string) string {
	if strings.TrimSpace(body) == "" {
		return "send_message: expected nonempty text"
	}
	return a.send(ctx, "user", id, body)
}

// StopWorker requests interruption without blocking the terminal event loop.
func (a *Agent) StopWorker(id string) {
	g := a.team
	g.mu.Lock()
	defer g.mu.Unlock()
	if j := g.find(id); j != nil {
		j.run.cancel()
		g.cancelJobs(j.worker)
	}
}
