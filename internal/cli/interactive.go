package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/session"
	"gohand/internal/shell"
	"gohand/internal/termui"
	"gohand/internal/update"
)

type choice = termui.Choice
type event struct {
	origin *agent.Agent
	kind   string
	data   Item
	done   func()
}
type queuedMessage struct {
	Draft string
	agent.QueuedInput
	following []agent.ShellOutput // shared shell results waiting behind this draft
}

type app struct {
	pendingPlanWindow         bool
	modelRefresh              map[string]func([]string, error)
	hover                     *paragraph
	blurred                   bool
	workerMu                  sync.Mutex
	workerEvents              []event
	view                      *workerView
	retire                    context.CancelFunc
	agents                    []Item
	jobs                      []string
	jobData                   map[string]*liveJob
	jobView, toolView         disclosure
	running                   string
	preview                   Item
	phase                     time.Time
	streamed                  int
	replyBuffer, reasonBuffer strings.Builder
	headingDone               bool
	titling, generatedTitle   string
	outcome                   string
	signIn                    string
	estimate                  int
	viewport, bodyLines       int
	activityRow, jobsRow      int
	reminderView              reminderView
	agentView                 disclosure
	match, matches            int
	moving                    bool
	hit                       searchHit
	ctx                       context.Context
	opts                      options
	screen                    termui.Terminal
	thumbnails                map[string]*previewImage
	sentImages                map[int][]*previewImage
	loadingThumbnail          bool
	imageTemp                 string
	placements                []termui.Placement
	markdown                  markdownCache
	layoutCache               layoutCache
	outputs                   outputCache
	commandKinds              map[string]int
	commandToggles            map[commandNode]bool // exceptions to the Ctrl+O default
	commandAnchor             int                  // clicked transcript row + 1
	agentOutcomes             map[agentBlock]agentResult
	editor                    termui.Editor
	draftLayout               draftLayout
	panel                     *termui.Panel
	a                         *agent.Agent
	// The worker has exclusive access to mutable Agent state until it posts
	// its completion. Rendering and non-blocking commands use this snapshot.
	c         config.Config
	efforts   []string
	levelSave func() error
	s         session.Session
	events    chan event
	foreground
	checking, updated                       bool
	quitting, remindersPaused               bool
	reminderRetry                           time.Time
	log                                     []Item
	live, reasoning, activity, tail, output string
	started, lastEsc, flashUntil            time.Time
	scroll                                  int
	expanded, shortcuts, searching          bool
	page, pages                             int
	find                                    termui.Editor
	flash                                   string
	history                                 []string
	historyImages                           map[int][]Item
	savedDraft                              string
	historyAt                               int
	historyGap                              bool // selected paste was rejected; Down visits its successor
	pastes, images                          map[string]string
	nextPaste, nextImage                    int
	commands                                []choice
	menu                                    []choice
	menuAt, replace                         int
	queued                                  []queuedMessage // current turn and steering
	turns                                   []queuedMessage // future turns, never in the agent inbox
	turnsPaused                             bool
	uploads                                 []*imageUpload
	imagesReady                             chan struct{}
	starting                                bool // preparing the first prompt of an idle turn
	leadingShell                            []agent.ShellOutput
	files                                   []string
	topics                                  topicIndex
	rows                                    []string
	selection                               selection
}

func terminal(ctx context.Context, o options) int {
	if !term.IsTerminal(0) {
		return problem(errors.New(`The interactive session needs a terminal; use gohand -p "<task>" for scripts.`))
	}
	s, err := o.earlier()
	if err != nil {
		return problem(err)
	}
	u := &app{ctx: ctx, opts: o, events: make(chan event, 512)}
	u.screen.Mouse = o.settings["mouse"] != false
	if err := u.screen.Start(); err != nil {
		return problem(err)
	}
	defer u.screen.Close()
	u.appearance()
	u.open(s, o.fork, true)
	u.run()
	u.screen.Close()
	if u.a != nil {
		u.closeAgent()
		u.flushWorkers() // include job completions queued while joining
		lines := u.conversation()
		for _, line := range lines[max(0, len(lines)-5000):] {
			fmt.Println(line + reset)
		}
		m := u.s.State
		used := ""
		if m.Input > 0 {
			used = fmt.Sprintf("%s in · %s out · ", count(m.Input), count(m.Output))
			if m.Known {
				used += u.s.Cost() + " · "
			}
		}
		fmt.Printf("Session saved · %sgohand --resume %s\n", used, u.s.ID)
	} else if u.flash != "" {
		return problem(errors.New(u.flash))
	}
	return 0
}

func (u *app) open(s session.Session, fork, initial bool) {
	if s.ID == "" {
		if _, known := config.Trust(u.opts.settings, u.opts.dir); !known {
			u.choose("Do you trust this folder?", u.opts.dir+"\nGoHand runs commands here with your permissions, without asking each time.\nTrust also loads the folder's AGENTS.md, project skills, commands and MCP servers.", []choice{{Label: "Yes, trust this folder"}, {Label: "Use it without its instructions"}, {Label: "Leave"}}, 0, func(i int, _ string) {
				if i < 0 || i == 2 {
					u.quitting = u.a == nil
					return
				}
				if err := config.SetTrust(u.opts.dir, i == 0); err != nil {
					u.error(err)
					return
				}
				u.opts.settings, _ = config.Load()
				u.open(s, fork, initial)
			})
			return
		}
	}
	o := u.opts
	o.fork = false
	if !initial && s.ID != "" {
		o.flags = Item{}
	}
	if fork && s.ID != "" {
		branch, err := s.Fork()
		if err != nil {
			u.error(err)
			return
		}
		s = branch
	}
	c, err := o.resolved(s)
	if err != nil {
		u.error(err)
		return
	}
	var warnings []string
	if s.ID == "" {
		warnings = c.UseInstructionDefaults()
	}
	a, err := o.start(s, c)
	if err != nil {
		u.error(err)
		return
	}
	if u.a != nil {
		u.closeAgent()
		if u.s.Empty() && u.s.ID != a.Session.ID {
			_ = u.s.DiscardEmpty()
		}
	}
	// Startup levels and window apply only to the initial session. /new
	// uses the personal defaults, even after changing the active session.
	delete(u.opts.flags, "window")
	delete(u.opts.flags, "speed")
	delete(u.opts.flags, "reasoning_effort")
	u.resetWorkers()
	u.a, u.s = a, a.Session
	u.outcome = ""
	u.remindersPaused = false
	u.reminderRetry = time.Time{}
	u.useModel(c)
	u.estimate, u.bodyLines = a.Estimate, 0
	u.signIn = signInLabel(c)
	u.reloadHistory()
	u.resetStreams()
	u.output, u.tail, u.flash = "", "", ""
	u.queued, u.turns, u.turnsPaused = nil, nil, false
	u.uploads = nil
	u.panel = nil
	u.searching = false
	u.find.Set("")
	u.editor = termui.Editor{Vim: u.opts.settings["editor_mode"] == "vim"}
	u.nextPaste, u.nextImage = 0, 0
	u.pastes = map[string]string{}
	u.images = map[string]string{}
	u.thumbnails = map[string]*previewImage{}
	u.files = nil
	u.resetMenu()
	u.scroll = 0
	sessionCtx, retire := context.WithCancel(u.ctx)
	u.retire = retire
	a.Notify = func(k string, d Item) {
		// The UI joins workers synchronously on rewind and endpoint changes.
		// Never block their final notifications on the bounded UI queue.
		switch k {
		case "job_start":
			// Root handoff is synchronous with tool_start, before the next
			// call. Keep that ordering even if interruption skips tool_end.
			if d["agent_id"] == "root" {
				break
			}
			fallthrough
		case "job_end", "agent_progress":
			if k == "job_end" {
				d = d.Pick("job_id", "agent_id", "result", "results", "save_error")
			}
			u.workerMu.Lock()
			u.workerEvents = append(u.workerEvents, event{kind: k, data: d})
			if len(u.workerEvents) == 1 {
				select {
				case u.events <- event{origin: a, done: func() { u.flushWorkers() }}:
				default: // A full queue is already waking the event loop.
				}
			}
			u.workerMu.Unlock()
			return
		}
		select {
		case u.events <- event{origin: a, kind: k, data: d}:
		case <-sessionCtx.Done():
		}
	}
	a.Start(u.ctx)
	u.hover = nil
	for _, warning := range warnings {
		u.say(warning)
	}
	if s.ID != "" {
		u.push("resume", fmt.Sprintf("Resumed · %d model calls so far · %s · %s", u.s.State.Turn, c.Model, c.Effort))
	}
	if fork {
		u.say("Forked into " + u.s.ID + " · the original is untouched.")
	}
	if initial {
		go func() {
			tag, err := update.Check(u.ctx, config.Version)
			if err == nil && tag != "" {
				select {
				case u.events <- event{done: func() {
					if !u.updated {
						u.say("New version " + tag + " available. Run /changelog for details or /update to install.")
					}
				}}:
				case <-u.ctx.Done():
				}
			}
		}()
	}
	if initial && u.opts.first != "" {
		u.submit(u.opts.first)
	} else if auth.Problem(c) != nil {
		u.auth()
	}
}

func (u *app) run() {
	defer func() {
		if u.imageTemp != "" {
			os.RemoveAll(u.imageTemp)
		}
	}()
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	dirty := true
	var lastTail time.Time
	var shownSecond, x, y int
	for !u.quitting || u.busy() {
		if u.ctx.Err() != nil || u.quitting {
			u.quit()
		}
		select {
		case <-resize:
			u.screen.Size()
			dirty = true
		default:
		}
		for n := len(u.events); n > 0; n-- {
			v := <-u.events
			if v.origin != nil && v.origin != u.a {
				continue
			}
			if v.done != nil {
				v.done()
			} else {
				u.observe(v.kind, v.data)
			}
			dirty = true
		}
		// Late worker notifications can change the number of status rows.
		if u.flushWorkers() {
			dirty = true
		}
		if u.quitting && !u.busy() {
			break
		}
		if !u.busy() && u.a != nil && u.a.ApplyCatalog(u.ctx, false) {
			u.c = u.a.Config
			dirty = true
		}
		if u.startReminders() {
			dirty = true
		}
		if (u.output != "" || len(u.jobs) > 0) && time.Since(lastTail) > 200*time.Millisecond {
			lastTail = time.Now()
			if u.refreshJobs() {
				dirty = true
			}
			if u.output != "" {
				if tail := strings.TrimPrefix(readTail(u.output), "$ "+u.running+"\n"); tail != u.tail {
					u.tail = tail
					dirty = true
				}
			}
		}
		if u.flash != "" && time.Now().After(u.flashUntil) {
			u.flash = ""
			dirty = true
		}
		if u.busy() && (accent == "" || u.running != "") {
			if sec := int(time.Since(u.started) / time.Second); sec != shownSecond {
				shownSecond = sec
				dirty = true
			}
		}
		if u.scrollSelection(time.Now()) {
			dirty = true
		}
		if dirty || u.busy() || len(u.agents)+len(u.jobs) > 0 {
			u.screen.Status(u.terminalStatus(time.Now()))
		}
		if dirty {
			u.rows, x, y = u.frame()
		} else if (u.activityRow >= 0 || u.jobsRow >= 0 || u.agentView.row >= 0) && accent != "" {
			dirty = u.refreshActivity(time.Now())
		}
		if dirty {
			u.screen.Paint(u.rows, x, y, u.cursorStyle(), u.placements)
			dirty = u.finishLevelSave()
		}
		timeout := 25
		if (u.activityRow >= 0 || u.jobsRow >= 0 || u.agentView.row >= 0) && accent != "" {
			timeout = 1000 / 30
		}
		nativeStatus := u.screen.NativeStatus
		keys, err := u.screen.Read(timeout)
		if nativeStatus != u.screen.NativeStatus {
			dirty = true
		}
		if err != nil {
			u.quit()
			continue
		}
		if len(keys) > 0 {
			u.handleKeys(keys)
			dirty = true
		}
	}
}

func (u *app) quit() {
	u.finishLevelSave()
	u.quitting = true
	u.interrupt()
}

func (u *app) error(err error) {
	if err == nil {
		return
	}
	if u.a == nil {
		u.flash = err.Error()
		u.quit()
		return
	}
	u.push("error", err.Error())
}

func (u *app) reloadHistory() {
	u.selection = selection{}
	u.log, u.history = u.s.VisibleWithPrompts()
	// Saved prompts are model input, not the commands in live CLI history.
	for i, prompt := range u.history {
		u.history[i] = literalDraft(prompt)
	}
	u.topics = topicIndex{}
	u.historyImages = make(map[int][]Item)
	index := 0
	for _, e := range u.log {
		if e["type"] != "user" || e.Bool("context_only") {
			continue
		}
		if imageMarker.MatchString(e.String("text")) {
			u.historyImages[index] = e.Objects("attachments")
		}
		index++
	}
	u.historyAt, u.historyGap = len(u.history), false
	u.savedDraft = ""
	u.sentImages = nil
	u.layoutCache = layoutCache{}
	u.markdown = markdownCache{}
	u.outputs = outputCache{}
	u.commandKinds = nil
	u.commandToggles = nil
	u.reminderView = reminderView{}
	u.agentView = disclosure{row: -1}
	u.toolView, u.jobView = disclosure{row: -1}, disclosure{row: -1}
	u.toolPos = 0
	u.commandAnchor = 0
	u.agentOutcomes = nil
}

func (u *app) push(kind, text string) { u.log = append(u.log, Item{"type": kind, "text": text}) }
func (u *app) say(text string)        { u.push("notice", text) }
func (u *app) show(text string)       { u.flash = text; u.flashUntil = time.Now().Add(3 * time.Second) }
func (u *app) choose(title, sub string, choices []choice, index int, done func(int, string)) {
	p := &termui.Panel{Title: title, Subtitle: sub, Choices: choices, Index: max(index, 0)}
	p.Complete = func(i int, s string) { u.panel = nil; done(i, s) }
	u.selection = selection{}
	u.panel = p
}

func (u *app) ask(title, sub, initial string, secret bool, done func(string)) {
	parent := u.panel
	u.choose(title, sub, nil, 0, func(i int, s string) {
		if i < 0 {
			u.panel = parent
		} else {
			done(s)
		}
	})
	u.panel.Prompt = true
	u.panel.Secret = secret
	u.panel.Input.Set(initial)
}

func (u *app) startReminders() bool {
	// Only the idle UI owns the agent. RunTurn rechecks the deadline under
	// the writer lock, in case another terminal already handled it.
	if u.busy() || u.a == nil || u.quitting || u.ctx.Err() != nil || u.remindersPaused || u.levelSave != nil ||
		u.panel != nil || u.view != nil || u.searching || time.Now().Before(u.reminderRetry) || len(u.queued) != 0 {
		return false
	}
	if !u.a.Session.State.Due(time.Now()) {
		return false
	}
	turn := cliTurn(u.c, agent.Message{})
	turn.Reminders = true
	scroll := u.scroll
	u.runTurn(turn)
	u.scroll = scroll
	return true
}

func (u *app) startTurn(m agent.Message) {
	if len(m.Images) > 0 {
		u.imagePrompt = len(u.log)
	}
	u.runTurn(cliTurn(u.c, m))
}

func (u *app) runTurn(turn agent.Turn) {
	a, c := u.a, u.c
	u.work("Thinking", func(ctx context.Context) completion {
		result := a.RunTurn(ctx, turn)
		if result.Status == "deferred" {
			return func() queueAction { u.reminderRetry = time.Now().Add(5 * time.Second); return sendQueued }
		}
		if result.Status == "silent" {
			return func() queueAction { return sendQueued }
		}
		shell.Hook(ctx, "post_turn", c.Dir, a.Session.ID, Item{"status": result.Status, "summary": result.Summary})
		return func() queueAction {
			// A failed preflight can leave the same reminder due every frame.
			// Wait for a user turn or a reopen before trying it again.
			u.remindersPaused = turn.Reminders && !result.OK() && u.a.Session.State.Due(u.started)
			took := time.Since(u.started)
			switch {
			case result.OK():
				u.autoTitle()
				u.push("receipt", "Worked for "+elapsed(took))
				u.outcome = "done"
			case result.Status == "interrupted":
				if u.live != "" {
					u.push("assistant", u.live)
					u.replyBuffer.Reset()
					u.live = ""
				}
				u.push("interrupt", "Interrupted · tell the model what to do instead")
				u.outcome = ""
			default:
				u.push("error", result.Summary)
				u.outcome = "error"
			}
			if took >= 30*time.Second && u.opts.settings["notify"] != "off" {
				if runtime.GOOS == "darwin" && u.opts.settings["notify"] == "system" {
					go exec.Command("osascript", "-e", `display notification "Turn finished" with title "GoHand"`).Run()
				} else {
					fmt.Print("\a")
				}
			}
			if result.OK() {
				return sendQueued
			}
			return restoreDraft
		}
	})
}

func (u *app) resetStreams() {
	u.replyBuffer.Reset()
	u.reasonBuffer.Reset()
	u.live, u.reasoning = "", ""
	u.headingDone = false
}

func (u *app) observe(kind string, d Item) {
	// Previews are transient. Never put a draft command in the timeline,
	// including when a stream fails or a provider changes transports.
	if u.checking {
		switch kind {
		case "retry", "transport_fallback", "compaction", "compaction_failed":
			before := len(u.log)
			defer func() {
				for _, e := range u.log[before:] {
					e["check_notice"] = true
				}
			}()
		}
	}
	switch kind {
	case "tool_preview":
		u.preview = d
		return
	case "model_call", "text", "reasoning", "usage", "tool_start", "retry", "transport_fallback", "compaction_start":
		u.preview = nil
	}
	switch kind {
	case "login_url":
		u.say("Open this link to continue with ChatGPT:\n" + d.String("url"))
	case "context_window":
		u.c.Window = d.Int("window")
	case "usage":
		if total, ok := d["usage"].(session.Usage); ok {
			u.s.State.Usage = total
			if w, ok := d["workers"].(session.WorkerUsage); ok {
				u.s.State.Workers = w
			}
		}
		if last, ok := d["last_response"].(session.ResponseStats); ok {
			u.s.State.LastResponse = last
		}
		u.s.State.Context = d.Int("context")
		u.s.State.Cost = d.Number("cost")
		u.s.State.Known = d.Bool("known")
		u.s.State.Auth = d.String("auth")
		u.estimate = d.Int("estimate")
	case "reminders":
		u.s.State.Reminders, _ = d["pending"].([]session.Reminder)
		u.reminderView.offset = 0
		if len(u.s.State.Reminders) == 0 {
			u.reminderView = reminderView{}
		}
	case "reminder_start", "finish":
		u.checking = kind == "reminder_start"
		u.log = append(u.log, d.With(Item{"type": kind}))
	case "model_call":
		u.resetStreams()
		u.activity = "Thinking"
	case "text":
		if u.replyBuffer.Len() != len(u.live) {
			u.replyBuffer.Reset()
			u.replyBuffer.WriteString(u.live)
		}
		u.replyBuffer.WriteString(d.String("delta"))
		u.live = u.replyBuffer.String()
		u.stream(d.String("delta"))
		u.activity = "Writing"
	case "reasoning":
		delta := d.String("delta")
		u.reasonBuffer.WriteString(delta)
		u.reasoning = u.reasonBuffer.String()
		u.stream(delta)
		// Only a new '*' can complete the first heading. Check across
		// fragment boundaries without searching the entire growing reply.
		if !u.headingDone {
			heading := strings.TrimPrefix(u.reasoning, "**")
			start := max(0, len(heading)-len(delta)-1)
			if i := strings.Index(heading[start:], "**"); i >= 0 {
				u.headingDone = true
				if title := heading[:start+i]; !strings.Contains(title, "\n") {
					u.activity = title
				}
			} else if strings.Contains(delta, "\n") {
				u.headingDone = true
			}
		}
	case "assistant":
		u.checking = false
		u.replyBuffer.Reset()
		u.live = ""
		u.log = append(u.log, d.With(Item{"type": "assistant"}))
		if d.Bool("anchored") {
			u.refreshOpenMentions()
		}
	case "job_start", "job_end":
		u.jobEvent(kind, d)
		if kind == "job_end" && u.view != nil && d["agent_id"] == u.view.id {
			u.view.refresh(u.view.status)
		}
		if msg := d.String("save_error"); msg != "" {
			u.say("Could not save result for job " + d.String("job_id") + ": " + msg)
		}
	case "agent_progress":
		if w, ok := d["workers"].(session.WorkerUsage); ok {
			u.s.State.IncludeWorkers(w)
		}
		if u.view != nil && d["id"] == u.view.id {
			u.view.refresh(d.String("status"))
		}
		i := slices.IndexFunc(u.agents, func(v Item) bool { return v["id"] == d["id"] })
		switch {
		case d["status"] != "running":
			u.log = append(u.log, Item{"type": "notice", "text": agentLine(d), "agent_completion": d.Pick("id", "status", "task", "usage")})
			if i >= 0 {
				u.agents = slices.Delete(u.agents, i, i+1)
				if len(u.agents) == 0 {
					u.agentView = disclosure{row: -1}
				}
			}
		case i >= 0:
			u.agents[i] = d
		default:
			u.agents = append(u.agents, d)
		}
	case "tool_start":
		u.log = append(u.log, d.With(Item{"type": "tool_call"}))
		u.toolPos = len(u.log)
		u.toolView = disclosure{row: -1}
		u.activity = "Running"
		u.phase = time.Now()
		u.running, _, _ = strings.Cut(strings.TrimSpace(d.Get("args").String("command")), "\n")
		u.output = d.String("output")
		if d["name"] == "parallel" {
			u.activity = "Running in parallel"
		} else if d["name"] != "bash" {
			cancellations := 0
			if cancelReminder(d) {
				cancellations++
			}
			u.activity = toolGroupLabel(d.String("name"), 1, cancellations, true)
		}
	case "parallel_progress":
		if call := u.currentTool(); call["name"] == "parallel" && call.String("id") == d.String("id") {
			call["progress"] = d["results"]
			u.activity = fmt.Sprintf("Running in parallel · %d/%d done", d.Int("done"), len(d.Objects("results")))
		}
	case "tool_end":
		u.running = ""
		u.activity = "Thinking"
		// Root job_start already reserved the result slot.
		if d.String("job_id") == "" {
			u.log = append(u.log, d.With(Item{"type": "tool_result"}))
		}
		u.toolPos = 0
		u.toolView = disclosure{row: -1}
		u.output = ""
		u.tail = ""
	case "context_edit":
		u.estimate = d.Int("tokens_after_est")
		u.log = append(u.log, d.With(Item{"type": "context_edit"}))
	case "retry":
		u.resetStreams()
		u.activity = "Retrying · " + d.String("reason")
		u.say(u.activity)
	case "transport_fallback":
		u.resetStreams()
		u.activity = "Thinking"
		u.say(d.String("message"))
	case "steer_queued":
		for i := range u.queued {
			if u.queued[i].ID == d.Int("queue_id") {
				u.queued[i].Forwarded = false
				break
			}
		}
	case "prompt_attachments":
		u.savedImages(u.imagePrompt-1, d.Objects("attachments"))
		u.imagePrompt = 0
	case "delivered", "user":
		u.checking = false
		msg := d.Without("queue_id")
		if id := d.Int("queue_id"); id != 0 {
			if i := slices.IndexFunc(u.queued, func(q queuedMessage) bool { return q.ID == id }); i >= 0 {
				// Transfer the prepared draft thumbnail, even though the
				// saved message now uses a session-local reference.
				if images := u.queued[i].Images; len(images) != 0 {
					msg["attachments"] = images
				}
				u.queued = slices.Delete(u.queued, i, i+1)
			}
		}
		u.addUser(msg)
		u.savedImages(len(u.log)-1, d.Objects("attachments"))
	case "compaction_start":
		if d.String("method") == "trim" {
			u.activity = "Trimming older tool results…"
		} else {
			u.activity = "Summarizing earlier messages…"
		}
	case "compaction":
		u.estimate = d.Int("estimated_tokens_after")
		label := "Summarized earlier messages"
		if d.String("method") == "trim" {
			label = "Trimmed older tool results"
		}
		u.say(label + " · " + count(d.Int("tokens_before")) + " → ≈" + count(d.Int("estimated_tokens_after")) + " tokens")
	case "compaction_failed":
		verb := "summarize"
		if d.String("method") == "trim" {
			verb = "trim"
		}
		u.say("Could not " + verb + ": " + d.String("error"))
	case "reasoning_summary":
		u.push("reasoning", d.String("text"))
		u.reasonBuffer.Reset()
		u.reasoning = ""
		u.headingDone = false
	}
}

func readTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var b [16384]byte
	if info, err := f.Stat(); err == nil {
		n, _ := f.ReadAt(b[:], max(0, info.Size()-int64(len(b))))
		return string(b[:n])
	}
	return ""
}

func (u *app) save(key string, value any) {
	u.opts.settings[key] = value
	u.error(config.Save(Item{key: value}))
}

// Efforts reads the on-disk catalog. Resolve it when the model or provider
// changes, not on every keystroke or animation frame.
func (u *app) useModel(c config.Config) {
	if !u.c.KeepsWorkers(c) {
		u.flushWorkers()
		u.resetWorkers()
	}
	u.c, u.efforts = c, c.Efforts()
}

func (u *app) effort(step int) {
	if u.busy() {
		u.show("Change reasoning effort once the model is done")
		return
	}
	offered := u.efforts
	at := slices.Index(offered, u.c.Effort)
	switch {
	case len(offered) == 0:
		u.show("The reasoning effort of " + u.c.Model + " cannot be set.")
	case at < 0:
		u.show("Choose a supported reasoning effort with /effort")
	case at+step >= len(offered):
		u.show("Already at maximum reasoning effort for this model")
	case at+step < 0:
		u.show("Already at minimum reasoning effort for this model")
	default:
		u.setEffort(offered[at+step])
		u.show("Reasoning effort: " + effortLabel(u.c.Effort, offered))
	}
}

var effortIcons = map[string]string{
	"none": "⊘", "low": "◔", "medium": "◑", "high": "◕",
	"xhigh": "●", "max": "◉", "persistent": "∞",
}

func (u *app) effortIcon(level string) string {
	if len(u.efforts) < 2 || !slices.Contains(u.efforts, level) {
		return ""
	}
	return effortIcons[level]
}

func effortLabel(e string, offered []string) string {
	if e == "none" {
		return "off"
	}
	if slices.Equal(offered, []string{"none", "high"}) && e == "high" {
		return "on"
	}
	return e
}

func (u *app) autoTitle() {
	// Title generation is outside the metered turn. Never charge it against a capped session.
	if u.c.MaxCost != nil || u.s.Named || u.titling == u.s.ID || u.opts.settings["session_titles"] == "off" {
		return
	}
	s, generate := u.s, u.a.TitleRequest()
	u.titling, u.generatedTitle = s.ID, ""
	go func() {
		ctx, cancel := context.WithTimeout(u.ctx, 60*time.Second)
		defer cancel()
		if title := generate(ctx); title != "" {
			if err := s.Append("auto_title", Item{"title": title}); err != nil {
				return
			}
			select {
			case u.events <- event{done: func() {
				if u.titling == s.ID {
					u.generatedTitle = title
				}
			}}:
			case <-u.ctx.Done():
			}
		}
	}()
}

// Paint retains the last frame. Only replace visible status rows between events.
func (u *app) refreshActivity(now time.Time) bool {
	primary, jobs, agents := u.activityLines(now)
	changed := false
	update := func(row int, line string) {
		if row < 0 || u.rows[row] == line {
			return
		}
		if !changed {
			u.rows = slices.Clone(u.rows)
			changed = true
		}
		u.rows[row] = line
	}
	update(u.activityRow, primary)
	update(u.jobsRow, jobs)
	update(u.agentView.row, agents)
	return changed
}
