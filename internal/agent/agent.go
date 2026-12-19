// Package agent runs one conversation. Only the goroutine executing Submit
// mutates the session; a terminal may queue messages and cancel concurrently.
package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"slices"
	"strings"
	"sync"
	"time"

	"gohand/internal/config"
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

func Prompt(interactive bool) string {
	if interactive {
		return basePrompt + prompts["interactive"]
	}
	return basePrompt
}

type Message struct {
	Text   string
	Images []Item
	// Prefix is for the model only. Resolve it after refreshing the session
	// under the writer lock, never from a terminal's cached first-turn state.
	Prefix func(first bool) string
}
type Outcome struct{ Status, Summary string }

func (o Outcome) OK() bool     { return o.Status == "replied" || o.Status == "done" }
func failed(err error) Outcome { return Outcome{"error", err.Error()} }

type Agent struct {
	trace                  session.Recorder
	checkpointID           string
	previousPoint          rewindBase
	Session                session.Session
	Config                 config.Config
	Client                 *model.Client
	Notify                 model.Listener
	Terminal               bool
	BeginSnapshot          func() (finish func())
	items                  []Item
	recoveryInputs         []Item
	tools                  []Item
	prompt                 string
	notes                  []string
	saved, bytes, Estimate int
	hash                   string
	issue                  error
	inboxMu                sync.Mutex
	inbox                  []Message
	wake                   chan struct{}
	reasoning, partial     strings.Builder
	compacting             bool
	catalogReady           <-chan struct{}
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
	a.Client.Trace = func(body Item, status string) {
		if body != nil {
			entry := a.trace.Request(body)
			a.record("trace_request", entry)
			a.Session.LastRequest = entry.String("sha256")
		} else {
			a.record("trace_response", Item{"status": status})
		}
	}
	if err := a.load(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Agent) load() error {
	raw, err := os.ReadFile(a.Session.File("prompt.md"))
	if err != nil {
		return err
	}
	part := "an input_image part"
	if a.Config.Provider == config.Chat {
		part = "an image_url part"
	}
	a.prompt = strings.NewReplacer(
		"{transcript_path}", a.Session.File("transcript.json"), "{image_part}", part,
		// Sessions created before parallel keep a copy of the old tool list.
		"\nTool: bash.\n", "\nTools: bash and parallel.\n",
	).Replace(string(raw))
	if a.Config.Progress {
		a.prompt += prompts["progress"]
	}
	return a.loadTranscript()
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

func (a *Agent) Queue(m Message) {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	a.inbox = append(a.inbox, m)
	select {
	case a.wake <- struct{}{}:
	default:
	}
	for _, msg := range a.inbox {
		if len(msg.Images) != 0 {
			return
		}
	}
	a.Client.Steering.Send(m.Text)
}

func (a *Agent) TakePending() []Message {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	in := a.inbox
	a.inbox = nil
	return in
}

func (a *Agent) steered(texts []string) {
	for _, t := range texts {
		a.inboxMu.Lock()
		for i, m := range a.inbox {
			if m.Text == t && len(m.Images) == 0 {
				a.inbox = slices.Delete(a.inbox, i, i+1)
				break
			}
		}
		a.inboxMu.Unlock()
		a.event("user", Item{"text": t, "steered": true, "queued": true})
	}
}

func (a *Agent) note(text string) { a.items = append(a.items, model.Note(a.Config.Provider, text)) }
func (a *Agent) flush() {
	if len(a.notes) > 0 {
		a.note(strings.Join(a.notes, "\n"))
		a.notes = nil
	}
}

func (a *Agent) add(m Message, queued bool) {
	input := m.Text
	if m.Prefix != nil {
		first := a.First()
		input = m.Prefix(first) + input
		if first {
			m.Text = strings.TrimSuffix(m.Text, "\n")
		}
	}
	parts := append([]Item{model.Input(input)}, m.Images...)
	a.appendUser(parts)
	d := Item{"text": m.Text, "images": len(m.Images), "queued": queued}
	if len(m.Images) > 0 {
		d["attachments"] = m.Images
	}
	if !queued && a.checkpointID != "" {
		d["checkpoint"] = a.checkpointID
		a.checkpointID = ""
	}
	a.record("user", d)
	if queued {
		a.notify("delivered", d)
	}
	a.Session.Asked = time.Now()
}

func (a *Agent) repair() {
	var n int
	a.items, n = model.Pair(a.Config.Provider, a.items, "[harness] this tool call has no result: the agent process stopped before it returned")
	if n > 0 {
		a.notes = append(a.notes, fmt.Sprintf("[harness] %d tool call(s) had no result because the agent process stopped before they returned; each got an error result. Re-run them if still needed.", n))
		a.record("tool_result_repair", Item{"added": n})
	}
}

func (a *Agent) lock() (*os.File, error) {
	f, err := a.Session.Lock()
	if err != nil {
		return nil, err
	}
	a.issue = nil
	fresh, err := session.Open(a.Session.Path)
	if err == nil {
		// Model and effort can be overridden on resume. The endpoint and
		// native transcript format, however, belong to the saved session.
		var saved config.Config
		saved, err = fresh.Config()
		if err == nil && (saved.Provider != a.Config.Provider || saved.Base != a.Config.Base) {
			err = errors.New("the session provider changed; reopen the session before continuing")
		}
	}
	if err == nil && fresh.LastRequest != a.Session.LastRequest {
		// Trace deltas refer to the preceding request on disk, which may
		// belong to a different process even after a conversation rewind.
		a.trace = session.Recorder{}
	}
	if err == nil && fresh.State.Hash != a.Session.State.Hash {
		previous := a.Session
		a.Session = fresh
		if err = a.load(); err != nil {
			// A failed refresh must not mark the new hash as loaded. Otherwise
			// the next attempt can save an empty transcript over recovery data.
			a.Session = previous
		} else {
			a.Estimate = 0
		}
	} else if err == nil && (fresh.State.Hash != "" || !fresh.Empty()) {
		// Rewind can restore identical context without undoing later charges.
		a.Session = fresh
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (a *Agent) AddContext(text string) error {
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	a.reload("between turns")
	a.appendUser([]Item{model.Input(text)})
	a.record("user", Item{"text": text, "context_only": true})
	return a.save("idle")
}

// Submit holds the writer lock through cancellation cleanup. A new -p task
// ends in "done"; later submissions to the same session end in "replied".
func (a *Agent) Submit(ctx context.Context, m Message, headlessTask bool) Outcome {
	f, err := a.lock()
	if err != nil {
		return failed(err)
	}
	defer f.Close()
	if err = a.Config.Check(); err != nil {
		return failed(err)
	}
	if ctx.Err() != nil {
		return Outcome{"interrupted", "interrupted by the user"}
	}
	a.reload("between turns")
	a.repair()
	a.flush()
	a.Session.State.Deadline = 0
	a.partial.Reset()
	if a.Terminal {
		a.checkpointID, err = a.checkpoint()
		if err != nil {
			return failed(err)
		}
	}
	a.add(m, false)
	a.Session.State.Fresh = false
	if err = a.save("running"); err != nil {
		return failed(err)
	}
	// Keep both captures and the history entry under this turn's lock. A
	// second writer must not change the files or the snapshot's user index.
	if a.BeginSnapshot != nil {
		if finish := a.BeginSnapshot(); finish != nil {
			defer finish()
		}
	}
	result := a.loop(ctx, headlessTask)
	if ctx.Err() != nil {
		a.items, _ = model.Pair(a.Config.Provider, a.items, "[interrupted by the user before this finished]")
		if cut := strings.TrimSpace(a.partial.String()); cut != "" {
			a.record("assistant", Item{"text": cut, "partial": true})
			a.items = append(a.items, model.Assistant(a.Config.Provider, cut))
		}
		a.notes = append(a.notes, "[harness] the user interrupted your previous turn.")
		a.record("interrupt", nil)
		result = Outcome{"interrupted", "interrupted by the user"}
	}
	status := result.Status
	if !headlessTask && (result.OK() || status == "interrupted") {
		status = "idle"
	}
	if err = a.save(status); err != nil {
		return failed(err)
	}
	a.record("finish", Item{"status": status, "outcome": result.Status, "summary": result.Summary, "state": a.Session.State})
	if a.issue != nil {
		return failed(a.issue)
	}
	return result
}

func (a *Agent) request() model.Request {
	r := model.Request{Config: a.Config, ID: a.Session.CacheID, Prompt: a.prompt, Home: a.Session.Path, Items: a.items, Tools: a.tools, Steerable: a.Terminal}
	if a.Session.State.Deadline > 0 {
		r.Deadline = time.Unix(a.Session.State.Deadline, 0)
	}
	return r
}

func (a *Agent) update(c config.Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	old := a.Config
	// Login may have started before another writer sent the first message.
	if !a.Session.Empty() && (old.Provider != c.Provider || old.Base != c.Base) {
		return errors.New("this conversation stays on its current provider; start a new one with /new")
	}
	if old.Provider != c.Provider {
		a.reload("between turns")
		a.items = model.Convert(model.Capture(old, a.Session.Path, a.items), c.Provider)
		if len(a.items) > 0 {
			a.notes = append(a.notes, fmt.Sprintf("[harness] the person switched the model from %s to %s. %s was converted to the %s API format; earlier reasoning could not be carried over.", old.Model, c.Model, a.Session.File("transcript.json"), c.Provider))
		}
		a.Session.State.Pending = false
		a.Config = c
		if err := a.save("idle"); err != nil {
			return err
		}
	}
	if err := a.Session.SaveConfig(c); err != nil {
		return err
	}
	a.Config = c
	return a.load()
}

func (a *Agent) Update(c config.Config) error {
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return a.update(c)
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
		a.inboxMu.Lock()
		pending := len(a.inbox) > 0
		a.inboxMu.Unlock()
		if pending {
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

var errBadTranscript = errors.New(`expected {"items": [ {...}, ... ]}`)

// Unqueue retracts the last matching message, unless the transport could
// already have sent it to the model. A shared shell result may follow it.
func (a *Agent) Unqueue(text string) bool {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	if a.Client.Steering.Active() {
		return false
	}
	for i, m := range slices.Backward(a.inbox) {
		if m.Text == text && len(m.Images) == 0 {
			a.inbox = slices.Delete(a.inbox, i, i+1)
			return true
		}
	}
	return false
}

// Inform adds a harness notice at the next model boundary, not a user turn.
func (a *Agent) Inform(text string) { a.notes = append(a.notes, "[harness] "+text) }
