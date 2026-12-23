// Package agent runs one conversation. Only the goroutine executing Submit
// mutates the session; a terminal may queue input and settings concurrently.
package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"slices"
	"strings"
	"sync"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
)

type Item = obj.Object

//go:embed prompt.md
var basePrompt string

//go:embed prompts.json
var promptsData []byte
var prompts map[string]string

func init() {
	if err := json.Unmarshal(promptsData, &prompts); err != nil {
		panic(err)
	}
}

func CreateSession(c config.Config, interactive bool) (session.Session, error) {
	prompt, err := c.SessionPrompt()
	if err != nil {
		return session.Session{}, err
	}
	if prompt == "" {
		prompt = basePrompt
	}
	if interactive {
		prompt += prompts["interactive"]
	}
	return session.Create(c, interactive, prompt)
}

type Message struct {
	Text         string
	Images       []Item
	ImageMarkers []Item // local history only; never part of a provider image
}
type Outcome struct{ Status, Summary string }

func (o Outcome) OK() bool     { return o.Status == "replied" || o.Status == "done" }
func failed(err error) Outcome { return Outcome{"error", err.Error()} }

type Agent struct {
	team         *agentTeam
	standbys     int
	standingIDs  []string
	standbyTools []Item
	view         *callView
	self         *subagent
	initial      func() (string, error)
	notifyMu     sync.Mutex
	trace        session.Recorder
	timer        responseTimer
	transcript
	Session            session.Session
	Config             config.Config
	Client             *model.Client
	Notify             model.Listener
	Terminal           bool
	tools              []Item
	prompt             string
	notes              []string
	Estimate           int
	issue              error
	inboxMu            sync.Mutex
	inbox              []QueuedInput
	guardShrink        bool // recheck late input until the first request with the smaller window
	rejected           bool // terminal must reconcile pending previews before delivery
	settings           *PendingSettings
	committed          *config.Config // worker selection not yet acknowledged by the UI
	resumeFrom         string         // saved model behind an explicit --model override
	nextInputID        int
	wake               chan struct{}
	reasoning, partial strings.Builder
	compacting         bool
	catalogReady       <-chan struct{}
}

func New(s session.Session, c config.Config) (*Agent, error) {
	userName := os.Getenv("LOGNAME")
	if userName == "" {
		userName = os.Getenv("USER")
	}
	if userName == "" {
		if u, e := user.Current(); e == nil {
			userName = u.Username
		} else {
			userName = "the current user"
		}
	}
	a := &Agent{Session: s, Config: c, Client: model.NewClient(), tools: model.Tools(userName), wake: make(chan struct{}, 1)}
	a.Client.Listen = a.listen
	if err := a.load(s); err != nil {
		return nil, err
	}
	a.initTeam()
	return a, nil
}

// EnableTracing opts this agent into request recording. Leave the callback
// nil otherwise so the client skips hashing and snapshotting request bodies.
func (a *Agent) EnableTracing() {
	a.Client.Trace = func(body Item, status string) {
		if body != nil {
			entry := a.trace.Request(a.Session.Path, body)
			a.record("trace_request", entry)
			a.Session.LastRequest = entry.String("sha256")
		} else {
			a.record("trace_response", Item{"status": status})
		}
	}
}

const builtInTools = "Tools: bash, parallel, spawn_agent, send_message, list_agents, wait_agent and stop_agent."

// Publish the prompt, editable transcript and matching session metadata together.
// On failure a retry must still see the previous hash and try the full load again.
func (a *Agent) load(s session.Session) error {
	raw, err := os.ReadFile(s.File("prompt.md"))
	if err != nil {
		return err
	}
	t, err := readTranscript(s)
	if err != nil {
		return err
	}
	// Keep the saved prefix length so a mid-tool edit still replaces only
	// the editable input. If persist already published a newer recovery
	// file before the process stopped, don't append the same output twice.
	if s.HasToolProgress() && t.hash == s.State.Hash {
		tail, err := s.ToolProgress(a.Config.Provider)
		if err != nil {
			return err
		}
		t.items = append(t.items, tail...)
	}
	a.setPrompt(s, string(raw))
	a.Session, a.transcript = s, t
	if s.State.Pending && s.State.Prefix == "" {
		// A manual summary may be the last operation before a restart.
		// The previous request's measured input predates that summary.
		a.Estimate = a.tokens()
	}
	return nil
}

func (a *Agent) setPrompt(s session.Session, prompt string) {
	part := "an input_image part"
	if a.Config.Provider == config.Chat {
		part = "an image_url part"
	}
	if a.Config.SystemPromptPath == "" {
		// Older sessions keep a copy of their original tool list.
		for _, old := range []string{"Tool: bash.", "Tools: bash and parallel.", "Tools: bash, parallel, spawn_agent, send_message, list_agents, wait_agent and cancel_agent."} {
			prompt = strings.ReplaceAll(prompt, "\n"+old+"\n", "\n"+builtInTools+"\n")
		}
	}
	a.prompt = strings.NewReplacer("{transcript_path}", s.File(session.TranscriptFile), "{image_part}", part).Replace(prompt)
	if a.Config.Progress {
		a.prompt += prompts["progress"]
	}
}

func (a *Agent) Start(ctx context.Context) {
	a.RefreshModels(ctx)
	shell.Hook(ctx, "on_session_start", a.Config.Dir, a.Session.ID, nil)
}

func (a *Agent) RefreshModels(ctx context.Context) {
	a.catalogReady = model.DiscoverPlanModels(ctx, a.Config)
}

// ApplyCatalog runs only on the current owner of the agent. The background
// lookup writes the cache, never the active session or its configuration.
func (a *Agent) ApplyCatalog(ctx context.Context, wait bool) bool {
	if a.catalogReady == nil {
		return false
	}
	if wait {
		select {
		case <-ctx.Done():
			return false
		case <-a.catalogReady:
		}
	} else {
		select {
		case <-a.catalogReady:
		default:
			return false
		}
	}
	a.catalogReady = nil
	previous := a.Config.Window
	a.Config.RefreshWindow()
	return previous != a.Config.Window
}

func (a *Agent) Items() []Item { return slices.Clone(a.items) }
func (a *Agent) notify(kind string, d Item) {
	if a.Notify != nil {
		// Child progress can arrive while the parent is streaming.
		a.notifyMu.Lock()
		defer a.notifyMu.Unlock()
		a.Notify(kind, d)
	}
}

func (a *Agent) record(kind string, d Item) {
	if a.issue == nil {
		a.issue = a.Session.Append(kind, d)
	}
}

func (a *Agent) event(kind string, d Item) { a.record(kind, d); a.notify(kind, d) }
func (a *Agent) listen(kind string, d Item) {
	a.timer.observe(kind, d)
	switch kind {
	case "attempt":
		a.Session.State.Auth = d.String("auth")
		a.reasoning.Reset()
		a.partial.Reset()
		if a.Config.Persistent() && !a.compacting && d.String("auth") == "chatgpt" && a.Session.State.Deadline == 0 {
			a.Session.State.Deadline = int64(d.Int("deadline"))
		}
	case "retry", "transport_fallback":
		a.partial.Reset()
		a.event(kind, d)
	default:
		if a.compacting {
			return
		}
		switch kind {
		case "tool_preview":
			if a.Terminal {
				a.notify(kind, d)
			}
		case "response.output_text.delta":
			if a.Terminal {
				a.partial.WriteString(d.String("delta"))
			}
			a.notify("text", d.Pick("delta"))
		case "response.reasoning_summary_text.delta":
			a.reasoning.WriteString(d.String("delta"))
			a.notify("reasoning", d.Pick("delta"))
		case "response.output_item.done", "response.completed", "response.reasoning_summary_part.done":
			a.notify("boundary", nil)
		}
	}
}

func (a *Agent) note(text string) { a.items = append(a.items, model.Note(a.Config.Provider, text)) }
func (a *Agent) flush() {
	if len(a.notes) > 0 {
		a.note(strings.Join(a.notes, "\n"))
		a.notes = nil
	}
}

func (a *Agent) repair() {
	var n int
	a.items, n = model.Pair(a.Config.Provider, a.items, "[harness] this tool call has no result: the agent process stopped before it returned")
	if n > 0 {
		a.notes = append(a.notes, fmt.Sprintf("[harness] %d tool call(s) had no result because the agent process stopped before they returned; each got an error result. Re-run them if still needed.", n))
		a.record("tool_result_repair", Item{"added": n})
	}
}

func (a *Agent) withWriter(fn func() error) error {
	write := func(fresh session.Session) error {
		if err := a.refresh(fresh); err != nil {
			return err
		}
		a.issue = nil
		return fn()
	}
	if a.self != nil || a.team == nil {
		return a.Session.WithWriter(write)
	}
	return a.team.withWriter(write)
}

func (a *Agent) checkBinding(fresh session.Session) error {
	// Model and effort can be overridden on resume. The endpoint and
	// native transcript format, however, belong to the saved session.
	saved, err := fresh.Config()
	if err != nil {
		return err
	}
	if saved.Provider != a.Config.Provider || saved.Base != a.Config.Base {
		return errors.New("the session provider changed; reopen the session before continuing")
	}
	// A different terminal can replace the login for the next provider
	// without moving this conversation. Never write back the stale binding.
	if saved.Auth != a.Config.Auth || saved.KeyEnv != a.Config.KeyEnv || !maps.Equal(saved.ProviderAuth, a.Config.ProviderAuth) {
		return errors.New("the session login changed; reopen the session before continuing")
	}
	return nil
}

func (a *Agent) refresh(fresh session.Session) error {
	if a.self != nil || a.team == nil {
		if err := a.checkBinding(fresh); err != nil {
			return err
		}
	}
	previous := a.Session
	if fresh.State.Hash != previous.State.Hash || fresh.HasToolProgress() || previous.HasToolProgress() {
		a.Estimate = 0
		if err := a.load(fresh); err != nil {
			return err
		}
	} else if fresh.State.Hash != "" || !fresh.Empty() {
		// Rewind can restore identical context without undoing later charges.
		a.Session = fresh
	}
	if fresh.LastRequest != previous.LastRequest {
		// Trace deltas refer to the preceding request on disk.
		a.trace = session.Recorder{}
	}
	return nil
}

// Preconnect is called by the idle terminal, never from a running turn.
func (a *Agent) Preconnect(ctx context.Context) {
	if a.Terminal {
		a.Client.Preconnect(ctx, a.Config, a.Session.CacheID, a.bytes)
	}
}

func (a *Agent) request() model.Request {
	r := model.Request{
		Config: a.Config, ID: a.Session.CacheID, Prompt: a.prompt, Home: a.Session.Path,
		Items: a.items, Tools: a.tools, Steerable: a.Terminal, PersistentPrefix: a.Session.State.PersistentPrefix,
	}
	if a.team != nil && a.team.jobs != nil && a.Config.SystemPromptPath == "" && strings.Contains(r.Prompt, builtInTools) {
		names := make([]string, len(a.tools))
		for i, tool := range a.tools {
			names[i] = tool.String("name")
		}
		r.Prompt = strings.Replace(r.Prompt, builtInTools, "Tools: "+strings.Join(names, ", ")+".", 1)
	}
	if a.Session.State.Deadline > 0 {
		r.Deadline = time.Unix(a.Session.State.Deadline, 0)
	}
	return r
}

func (a *Agent) checkUpdate(c config.Config, explicitModel bool) error {
	if err := c.CheckScope(); err != nil {
		return err
	}
	if err := c.Check(); err != nil {
		return err
	}
	old := a.Config
	// Login may have started before another writer sent the first message.
	switching := old.Provider != c.Provider || old.Base != c.Base
	if switching && !explicitModel && a.HasProviderContext() {
		return errors.New("this conversation stays on its current provider; switch with /model or start a new one with /new")
	}
	return a.checkWindow(old, c)
}

func (a *Agent) update(c config.Config, explicitModel bool) error {
	if err := a.checkUpdate(c, explicitModel); err != nil {
		return err
	}
	old := a.Config
	switching := old.Provider != c.Provider || old.Base != c.Base
	// Stage the editable context separately. Neither a rejected write nor a
	// failed checkpoint should change what the next turn sees.
	next := &Agent{Session: a.Session, Config: c, tools: a.tools, Estimate: a.Estimate, notes: slices.Clone(a.notes)}
	var edit Item
	if switching {
		next.Config, next.transcript = old, a.transcript
		edit = next.reloadEdit("between turns")
		if !explicitModel && len(next.items) != 0 {
			return errors.New("the edited conversation stays on its current provider; switch with /model or start a new one with /new")
		}
		if err := next.switchProvider(c, edit); err != nil {
			return err
		}
	} else {
		if err := next.load(a.Session); err != nil {
			return err
		}
		if err := next.Session.SaveConfig(c); err != nil {
			return err
		}
	}
	bindingChanged := switching || old.Auth != c.Auth || old.KeyEnv != c.KeyEnv
	if bindingChanged || old.Model != c.Model {
		a.Client.Close()
	}
	a.Config, a.Session, a.transcript = c, next.Session, next.transcript
	a.resumeFrom = ""
	if bindingChanged {
		a.retireWorkers()
	}
	a.prompt, a.notes, a.Estimate = next.prompt, next.notes, next.Estimate
	if edit != nil {
		a.notify("context_edit", edit)
	}
	return nil
}

func (a *Agent) switchProvider(c config.Config, edit Item) error {
	raw, err := os.ReadFile(a.Session.File("prompt.md"))
	if err != nil {
		return err
	}
	convert := func(items []Item) []Item {
		return model.Convert(model.Capture(a.Config, a.Session.Path, items), c.Provider)
	}
	var fallback []Item
	if a.Session.State.Pending {
		good, err := recoveryContext(a.Session)
		if err != nil {
			return err
		}
		fallback = convert(good)
	}
	a.items = convert(a.items)
	if len(a.items) > 0 {
		a.notes = append(a.notes, fmt.Sprintf("[harness] the person switched the model from %s to %s. %s was converted to the %s API format; earlier reasoning could not be carried over.", a.Config.Model, c.Model, a.Session.File(session.TranscriptFile), c.Provider))
	}
	a.Config = c
	a.setPrompt(a.Session, string(raw))
	a.previousPoint = rewindBase{}
	a.Session.Status = "idle"
	return a.Session.WithTranscriptBackup(true, func() error {
		if err := a.persist(a.Session, c, fallback); err != nil {
			return err
		}
		a.Session.State.Hash = a.hash
		if err := a.Session.SaveConfig(c); err != nil {
			return err
		}
		return a.Session.RecordSwitch(edit)
	})
}

func (a *Agent) Update(c config.Config) error {
	return a.withWriter(func() error { return a.update(c, false) })
}

// SelectModel allows only an explicit /model choice to move a live conversation.
// withWriter still rejects a stale terminal after another writer switches.
func (a *Agent) SelectModel(c config.Config) error {
	return a.withWriter(func() error { return a.update(c, true) })
}

// UpdateAuth saves only the session’s credential bindings. A full Update
// would promote temporary resume flags and overwrite other writers' choices.
func (a *Agent) UpdateAuth(c config.Config) error {
	return a.withWriter(func() error {
		saved, err := a.Session.Config()
		if err != nil {
			return err
		}
		previous := saved
		if saved.OptionScope != a.Config.OptionScope {
			// Config already applied the new automatic login. Compare against
			// the saved budget before that lookup, not the temporary model's.
			raw, err := files.Object(a.Session.File("config.json"))
			if err != nil {
				return err
			}
			previous.Window = raw.Int("context_window")
		}
		// Resolve both selections independently. The running session may be
		// using a temporary model or speed which must not be written to disk.
		next := a.Config
		for _, target := range []*config.Config{&next, &saved} {
			target.Auth, target.KeyEnv, target.ProviderAuth = c.Auth, c.KeyEnv, c.ProviderAuth
			if target.CheckScope() != nil {
				if err := target.SetModel(target.Model); err != nil {
					return err
				}
			}
		}
		if err := a.checkUpdate(next, false); err != nil {
			return err
		}
		if err := saved.Check(); err != nil {
			return err
		}
		if err := a.checkWindow(previous, saved); err != nil {
			return err
		}
		if err := a.Session.SaveConfig(saved); err != nil {
			return err
		}
		changed := a.Config.Auth != c.Auth || a.Config.KeyEnv != c.KeyEnv || a.Config.OptionScope != next.OptionScope
		a.Config = next
		if changed {
			a.Client.Close()
			a.retireWorkers()
		}
		return nil
	})
}

// ResumeWindow checks a startup model/window change against fresh session
// state. An explicit preset belongs to this session on the next restart too.
// Don't save unrelated startup overrides such as --speed or --effort.
func (a *Agent) ResumeWindow(preset string) error {
	return a.withWriter(func() error {
		if preset != "" {
			return a.saveLevelsLocked(a.Config, true, "context_window")
		}
		saved, err := a.Session.Config()
		if err != nil {
			return err
		}
		if err := a.checkWindow(saved, a.Config); err != nil {
			return err
		}
		if saved.Model != a.Config.Model {
			a.resumeFrom = saved.Model
		}
		return nil
	})
}

func (a *Agent) Wait(ctx context.Context, ms any) string {
	val, ok := ms.(float64)
	if n, is := ms.(int); is {
		val, ok = float64(n), true
	}
	if !ok || val < 1 || val > 43200000 || val != float64(int(val)) {
		return "clock.sleep requires an integer duration_ms from 1 to 43200000."
	}
	start := time.Now()
	timer := time.NewTimer(min(time.Duration(val)*time.Millisecond, time.Until(time.Unix(a.Session.State.Deadline, 0))))
	defer timer.Stop()
	for {
		if a.hasPending() {
			return "Sleep interrupted by a user message."
		}
		select {
		case <-a.wake:
		case <-ctx.Done():
			return ""
		case <-timer.C:
			return fmt.Sprintf("Waited %.3f seconds.", time.Since(start).Seconds())
		}
	}
}
