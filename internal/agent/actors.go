package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// EnableActors opts one unopened team into the experiment. No worker starts
// inference until spawn_agent or the first message to a standby conversation.
func (a *Agent) EnableActors(standbys int) error {
	if a.self != nil || a.team.jobs != nil || len(a.team.children) != 0 || standbys < 0 {
		return errors.New("actors must be configured once before starting workers")
	}
	a.team.jobs = make(map[string]*backgroundJob)
	a.standbys = standbys
	a.tools = actorTools(a.tools, nil)
	return nil
}

// Called on the owner's goroutine, after resolving this turn's project context.
func (a *Agent) prepareStandbys(ctx context.Context) error {
	if a.standbys == 0 {
		return nil
	}
	if a.initial != nil {
		if _, err := a.initial(); err != nil {
			return err
		}
	}
	var ids []string
	var ready []*subagent
	for range a.standbys {
		j, err := a.prepareWorker(a.Config, "", "fresh", nil)
		if err != nil || ctx.Err() != nil || (j != nil && slices.Contains(ids, j.id)) {
			if j != nil {
				ready = append(ready, j)
			}
			for _, unused := range ready {
				unused.discard()
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			return errors.New("duplicate standby ID")
		}
		j.run = &agentRun{cancel: func() {}, done: make(chan struct{}), report: j.info("idle")}
		close(j.run.done)
		ready = append(ready, j)
		ids = append(ids, j.id)
	}
	a.standbys = 0
	a.standingIDs = ids
	a.standbyTools = a.tools
	a.tools = actorTools(a.tools, ids)
	for _, j := range ready {
		j.worker.tools = slices.Clip(a.tools)
	}
	a.team.mu.Lock()
	a.team.children = append(a.team.children, ready...)
	a.team.mu.Unlock()
	return nil
}

// A window check can run before the first turn creates the standbys.
// Reserve the same space as their eight-character IDs, without starting
// workers or reusing measured usage for a different tool list.
func (a *Agent) upcomingTools() []Item {
	if a.standbys == 0 {
		return a.tools
	}
	return actorTools(a.tools, slices.Repeat([]string{"????????"}, a.standbys))
}

func actorTools(tools []Item, ids []string) []Item {
	tools = slices.Clone(tools)
	for i, t := range tools {
		switch t.String("name") {
		case "bash", "parallel":
			if ids != nil {
				continue
			}
			desc, _, _ := strings.Cut(t.String("description"), " For a job that should keep running")
			params := t.Get("parameters")
			props := params.Get("properties").With(Item{"background": Item{"type": "boolean", "description": "Return a job ID immediately instead of waiting for output."}})
			tools[i] = t.With(Item{"strict": false, "parameters": params.With(Item{"properties": props}), "description": desc + " User and agent messages release the final wait in a batch without stopping this command. Background output arrives once in your inbox at a model step; it does not start a turn."})
		case "send_message":
			if len(ids) > 0 {
				tools[i] = t.With(Item{"description": t.String("description") + " Precreated worker IDs: " + strings.Join(ids, ", ") + ". Each starts with the environment and its first message, not your history."})
			}
		}
	}
	if ids != nil {
		return tools
	}
	return slices.Clip(append(tools,
		Item{"type": "function", "name": "wait_event", "description": "Suspend until your inbox has input (person, agent or background command), or the timeout expires. Pending input returns immediately. Input is delivered separately at your next model step.", "strict": false, "parameters": Item{"type": "object", "properties": Item{"timeout_s": Item{"type": "integer", "minimum": 1, "maximum": 86400, "description": "Default: 30 seconds."}}, "additionalProperties": false}},
		Item{"type": "function", "name": "cancel_job", "description": "Cancel one of your running background command groups by job ID. Edits remain.", "parameters": Item{"type": "object", "properties": Item{"id": Item{"type": "string"}}, "required": []string{"id"}, "additionalProperties": false}},
	))
}

func (a *Agent) waitEvent(ctx context.Context, args Item) string {
	seconds := 30
	if len(args) != 0 {
		seconds = args.Int("timeout_s")
		if len(args) != 1 || seconds < 1 || seconds > maxBashSeconds || args.Number("timeout_s") != float64(seconds) {
			return "wait_event: expected timeout_s from 1 to 86400"
		}
	}
	delay := time.Duration(seconds) * time.Second
	if deadline := a.Session.State.Deadline; deadline > 0 {
		delay = min(delay, time.Until(time.Unix(deadline, 0)))
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for !a.hasPending() {
		select {
		case <-ctx.Done():
			return "interrupted"
		case <-timer.C:
			return "timed out"
		case <-a.wake:
		}
	}
	return "input available"
}

type backgroundJob struct {
	owner  *Agent
	cancel context.CancelFunc
	done   chan struct{}
}

func (a *Agent) cancelJob(id string) string {
	g := a.team
	g.mu.Lock()
	defer g.mu.Unlock()
	if j := g.jobs[id]; j != nil && j.owner == a {
		j.cancel()
		return "cancellation requested"
	}
	return "cancel_job: no such running job in this conversation"
}

// The caller holds the team lock. A handed-off command belongs to its
// conversation, not the turn context that is cancelled on every normal return.
func (g *agentTeam) cancelJobs(owner *Agent) []<-chan struct{} {
	var done []<-chan struct{}
	for _, j := range g.jobs {
		if owner == nil || j.owner == owner {
			j.cancel()
			done = append(done, j.done)
		}
	}
	return done
}

func (a *Agent) handoff(ctx context.Context, cancel context.CancelFunc, batch *commandBatch, info Item, background bool) bool {
	g := a.team
	id := files.ID(6)
	j := &backgroundJob{a, cancel, make(chan struct{})}
	g.mu.Lock()
	if g.stopping || ctx.Err() != nil || g.jobs[id] != nil {
		g.mu.Unlock()
		return false
	}
	g.jobs[id] = j
	g.mu.Unlock()
	info["job_id"] = id
	event := Item{"job_id": id, "agent_id": a.agentID(), "background": background, "name": info.String("name")}
	turn := a.Session.State.Turn
	start := time.Now()
	g.activity("job_started", event)
	g.notify("job_start", event)
	// Only the owner writes the transcript. The collector has exclusive
	// access to the batch from here and never reads the mutable Session.
	go func() {
		defer cancel()
		var delta session.WorkerUsage
		for batch.left > 0 {
			if batch.accept(<-batch.ready) {
				delta.Bash++
			}
		}
		// Headless callers can finish their last model step before Drain.
		// Report the result to listeners without putting it in the activity log.
		finished := event.With(nil)
		result := batch.output(finished)
		if delta.Bash > 0 {
			if err := g.appendUsage(turn, "worker_usage", Item{"agent_id": a.agentID(), "job_id": id}, delta); err != nil {
				result += "\nFailed to save job usage: " + err.Error()
			}
		}
		finished["result"] = result
		text := "[job] " + obj.Compact(Item{"id": id, "result": result})
		g.activity("job_finished", event.With(Item{"duration_us": time.Since(start).Microseconds()}))
		a.enqueue(QueuedInput{Message: Message{Text: text}, mail: &agentMail{job: true}, incoming: a.route("job", "result", Item{"job_id": id})})
		g.notify("job_end", finished)
		g.mu.Lock()
		delete(g.jobs, id)
		close(j.done)
		g.releaseIdle()
		g.mu.Unlock()
	}()
	return true
}

func jobReceipt(id string) string {
	return fmt.Sprintf("Running job %s. Output will arrive in your inbox. wait_event suspends until input arrives.", id)
}
