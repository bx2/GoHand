package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// A team belongs to one open session. Each worker owns a conversation;
// only its current run owns a cancellable execution context. The team lock
// protects the directory, run transitions, inbox handoff and spending meter.
// Never wait for a worker or invoke the UI listener while holding it.
type agentTeam struct {
	root             session.Session // immutable snapshot for appending usage rows
	owner            *Agent
	notify           model.Listener
	mu               sync.Mutex
	lease            *os.File
	writing          bool
	active, stopping bool
	lines            bool
	events           teamActivity
	jobs             map[string]*backgroundJob
	children         []*subagent // all depths, in spawn order
	workers          session.WorkerUsage
	cost             float64
	known            bool
}

type subagent struct {
	id, task, path, mode string
	target               string
	parent               *Agent
	worker               *Agent
	run                  *agentRun
	charged              session.WorkerUsage // only touched by the worker
}

// Waiters keep their generation even if another agent immediately sends a
// follow-up. Once done is closed, report is immutable.
type agentRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	report Item
	id     string

	waiting []*agentRun // selected generations, protected by the team lock
}

func (a *Agent) initTeam() {
	m := a.Session.State
	a.team = &agentTeam{owner: a, root: a.Session, notify: a.notify, workers: m.Workers, cost: m.Cost, known: m.Known}
}

func (g *agentTeam) setActive(active bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active = active
}

func (a *Agent) agentID() string {
	if a.self == nil {
		return "root"
	}
	return a.self.id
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
	return writeFork(a.Session, s, items)
}

func writeFork(src, s session.Session, items []Item) error {
	if err := model.CopySnapshots(src.Path, s.Path, items); err != nil {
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
	if mode == "fresh" && a.initial != nil {
		if _, err := a.initial(); err != nil {
			return "spawn_agent: " + err.Error()
		}
	}
	j, err := a.prepareWorker(c, task, mode, nil)
	if err != nil {
		return "spawn_agent: " + err.Error()
	}
	turn := Turn{Message: Message{Text: task}, InitialContext: a.initial, HeadlessTask: true}
	if mode == "fork" {
		turn.InitialContext = func() (string, error) {
			return "[harness] The preceding conversation is a snapshot of the parent before delegation. Your independent task:\n\n", nil
		}
	}
	return a.launch(ctx, j, turn, "spawn_agent")
}

func (a *Agent) launch(ctx context.Context, j *subagent, turn Turn, tool string) string {
	g := a.team
	g.mu.Lock()
	if ctx.Err() != nil || g.stopping || g.find(j.id) != nil {
		g.mu.Unlock()
		j.discard()
		return tool + ": session interrupted or duplicate id"
	}
	c := j.worker.Config
	g.children = append(g.children, j)
	meta := Item{"context": j.mode}
	if j.target != "" {
		meta["target_id"] = j.target
	}
	turn.incoming = j.worker.route(a.agentID(), tool, meta)
	j.start(turn)
	g.mu.Unlock()
	return obj.Compact(Item{"id": j.id, "status": "started", "context": j.mode, "model": c.Model, "effort": c.Effort, "session": j.path})
}

func (a *Agent) prepareWorker(c config.Config, task, mode string, view *callView) (*subagent, error) {
	// A child can outlive a change to the shared credential store.
	c.PinWallet()
	s, err := a.Session.CreateChild(c)
	if err != nil {
		return nil, err
	}
	if view != nil {
		if err := writeFork(view.session, s, view.items); err != nil {
			os.RemoveAll(s.Path)
			return nil, err
		}
		s.State.PersistentPrefix = view.session.State.PersistentPrefix
	} else if mode == "fork" {
		if err := a.forkChild(s, c); err != nil {
			os.RemoveAll(s.Path)
			return nil, err
		}
		s.State.PersistentPrefix = a.Session.State.PersistentPrefix && c.Model == a.Config.Model
	}
	worker, err := New(s, c)
	if err != nil {
		os.RemoveAll(s.Path)
		return nil, err
	}
	worker.Terminal, worker.team, worker.initial = a.Terminal, a.team, a.initial
	worker.Client.Credentials = a.Client.Credentials
	worker.Client.HTTP = a.Client.HTTP
	if a.team.jobs != nil {
		worker.tools = a.tools
	}
	if a.Client.Trace != nil {
		worker.EnableTracing()
	}
	j := &subagent{id: s.ID, task: task, path: s.Path, mode: mode, parent: a, worker: worker}
	worker.self = j
	worker.Notify = j.observe
	return j, nil
}

func (j *subagent) discard() {
	j.worker.Client.Close()
	os.RemoveAll(j.path)
}

// Called under the team lock. A foreground turn's context is cancelled even
// on normal return, so only explicit stop, interrupt and session close cancel
// a worker. There is at most one writer for a conversation at a time.
func (j *subagent) start(turn Turn) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &agentRun{ctx: ctx, cancel: cancel, done: make(chan struct{}), id: files.ID(8)}
	previous := j.run
	j.run = r
	go func() {
		// Finish publishing the previous run's last progress event before
		// the next generation starts writing the same transcript.
		if previous != nil {
			<-previous.done
		}
		j.execute(r, turn)
	}()
}

func (j *subagent) progress(status, activity string) {
	a := j.worker
	a.team.notify("agent_progress", Item{"workers": a.WorkerUsage(), "id": j.id, "parent": j.parent.agentID(), "context": j.mode, "task": j.task, "status": status, "activity": activity, "usage": a.Session.State.UsageFields()})
}

func (j *subagent) observe(kind string, d Item) {
	switch kind {
	case "model_call":
		j.progress("running", "Thinking")
	case "tool_start":
		label := d.Get("args").String("description")
		if label == "" {
			label = d.String("name")
		}
		j.progress("running", label)
	}
}

func (j *subagent) execute(r *agentRun, turn Turn) {
	a := j.worker
	g := a.team
	start := time.Now()
	run := Item{"agent_id": j.id, "parent": j.parent.agentID(), "run_id": r.id, "context": j.mode}
	g.activity("worker_started", run)
	j.progress("running", "Starting")
	for {
		out := a.RunTurn(r.ctx, turn)
		a.publishUsage(nil) // tools since the last call, including interrupted work
		if a.issue != nil {
			out = failed(a.issue)
		}
		g.mu.Lock()
		// Synchronize the final check with send_message. A late message
		// either continues this run or starts the next, never both.
		if out.OK() && r.ctx.Err() == nil && a.hasDirectMessage() {
			g.mu.Unlock()
			turn = Turn{mailOnly: true, HeadlessTask: true}
			continue
		}
		if r.ctx.Err() != nil {
			out = Outcome{"stopped", "Agent stopped"}
		}
		r.cancel()
		result := obj.Truncate(out.Summary, a.Config.OutputLimit, "\n…[full result in "+j.path+"/session.jsonl]…\n")
		r.report = j.info(out.Status).With(Item{"result": result, "usage": a.Session.State.UsageFields()})
		g.activity("worker_finished", run.With(Item{"status": out.Status, "duration_us": time.Since(start).Microseconds()}))
		j.parent.post(j.id, Item{"status": out.Status, "result": result}, r)
		g.mu.Unlock()
		j.progress(out.Status, "")
		g.mu.Lock()
		close(r.done)
		g.releaseIdle()
		g.mu.Unlock()
		return
	}
}

func (j *subagent) info(status string) Item {
	return Item{"id": j.id, "parent": j.parent.agentID(), "context": j.mode, "task": j.task, "status": status, "session": j.path}
}

// The following directory helpers are called only under the team lock.
func (g *agentTeam) find(id string) *subagent {
	for _, j := range g.children {
		if j.id == id {
			return j
		}
	}
	return nil
}

func (j *subagent) visibleTo(a *Agent) bool {
	return j.mode != "line" || j.parent == a || j.worker == a
}

func (j *subagent) running() bool {
	select {
	case <-j.run.done:
		return false
	default:
		return true
	}
}

// InterruptWorkers requests cancellation without blocking the editor reader.
func (a *Agent) InterruptWorkers() {
	g := a.team
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cancelJobs(nil)
	for _, j := range g.children {
		j.run.cancel()
	}
}

func (g *agentTeam) stopAll(closeSession bool) {
	g.mu.Lock()
	g.stopping = true
	jobs := g.cancelJobs(nil)
	children := g.children
	for _, j := range children {
		j.run.cancel()
	}
	g.mu.Unlock()
	for _, done := range jobs {
		<-done
	}
	for _, j := range children {
		<-j.run.done
		if closeSession {
			j.worker.Client.Close()
		}
	}
	g.mu.Lock()
	g.stopping = closeSession
	g.mu.Unlock()
}

// FoldWorkers is called only after the terminal checks for active work.
// A completed directory or unread result still belongs to this agent.
// Keep those in memory while folded, but not the idle connections.
func (a *Agent) FoldWorkers() bool {
	g := a.team
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.children) == 0 && !a.hasPending() {
		return false
	}
	a.Client.Close()
	for _, j := range g.children {
		j.worker.Client.Close()
	}
	return true
}

// A parked team keeps the original project permissions and endpoint. Only
// restore it if the freshly resolved session still permits both.
func (a *Agent) UnfoldWorkers(s session.Session, c config.Config) bool {
	return s.ID == a.Session.ID && s.State.RewindID == a.Session.State.RewindID &&
		a.Config.Dir == c.Dir && a.Config.Project == c.Project && a.Config.OptionScope == c.OptionScope &&
		a.Config.KeepsWorkers(c) && a.checkBinding(s) == nil && a.refresh(s) == nil
}

// Close is called by the owner after the last foreground operation. It joins
// all generations still writing files before disposing of the session.
func (a *Agent) Close() {
	if a.team != nil && a.self == nil {
		a.team.stopAll(true)
		a.syncWorkers()
	}
	a.Client.Close()
}

// Drain waits for all work, including any subsequently spawned descendants,
// without another parent model request. Used only when a one-shot caller
// needs a stable filesystem (headless exit and external grading).
func (a *Agent) Drain(ctx context.Context) {
	g := a.team
	if g == nil || a.self != nil {
		return
	}
	defer a.syncWorkers()
	for {
		g.mu.Lock()
		var done <-chan struct{}
		for _, job := range g.jobs {
			done = job.done
			break
		}
		for _, j := range g.children {
			if j.running() {
				done = j.run.done
				break
			}
		}
		g.mu.Unlock()
		if done == nil {
			return
		}
		select {
		case <-done:
		case <-ctx.Done():
			g.stopAll(false)
			return
		}
	}
}
