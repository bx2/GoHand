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
	"syscall"
	"time"

	"golang.org/x/term"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
	"gohand/internal/snapshot"
	"gohand/internal/termui"
)

type choice = termui.Choice
type event struct {
	kind string
	data Item
	done func()
}
type queuedMessage struct{ Draft, Text string }

type app struct {
	running             string
	phase               time.Time
	streamed            int
	titling             string
	signIn              string
	estimate            int
	viewport, bodyLines int
	activityRow         int
	match, matches      int
	moving              bool
	hit                 searchHit
	ctx                 context.Context
	opts                options
	screen              termui.Terminal
	markdown            markdownCache
	editor              termui.Editor
	panel               *termui.Panel
	a                   *agent.Agent
	// The worker has exclusive access to mutable Agent state until it posts
	// its completion. Rendering and non-blocking commands use this snapshot.
	c                                       config.Config
	s                                       session.Session
	events                                  chan event
	cancel                                  context.CancelFunc
	quitting, closing                       bool
	log                                     []Item
	live, reasoning, activity, tail, output string
	started, lastEsc, flashUntil            time.Time
	scroll                                  int
	expanded, shortcuts, searching          bool
	page, pages                             int
	find                                    termui.Editor
	flash                                   string
	history                                 []string
	savedDraft                              string
	historyAt                               int
	historyLoaded                           bool
	pastes, images                          map[string]string
	commands                                []choice
	menu                                    []choice
	menuAt, replace                         int
	queued                                  []queuedMessage
	files                                   []string
	rows                                    []string
	selection                               selection
}

func terminal(ctx context.Context, o options) int {
	if !term.IsTerminal(0) {
		return problem(errors.New(`The interactive session needs a terminal; use gohand -p "<task>" for scripts.`))
	}
	u := &app{ctx: ctx, opts: o, events: make(chan event, 512)}
	u.screen.Mouse = o.settings["mouse"] != false
	if err := u.screen.Start(); err != nil {
		return problem(err)
	}
	defer u.screen.Close()
	u.appearance()
	if o.resume && o.id == "" && !o.cont {
		u.pickSession(true)
	} else {
		s, err := o.earlier()
		if err != nil {
			u.screen.Close()
			return problem(err)
		}
		u.open(s, o.fork, true)
	}
	u.run()
	u.screen.Close()
	if u.a != nil {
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
		fmt.Printf("Session saved · %sgohand -c resumes it here (or --resume %s)\n", used, u.s.ID)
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
	a, err := o.start(s, c)
	if err != nil {
		u.error(err)
		return
	}
	if u.a != nil && u.s.Empty() && u.s.ID != a.Session.ID {
		_ = u.s.DiscardEmpty()
	}
	u.a, u.c, u.s = a, c, a.Session
	u.estimate, u.bodyLines = a.Estimate, 0
	u.signIn = signInLabel(c)
	u.reloadHistory()
	u.live, u.reasoning, u.output, u.tail, u.flash = "", "", "", "", ""
	u.queued = nil
	u.panel = nil
	u.searching = false
	u.find.Set("")
	u.closing = false
	u.editor = termui.Editor{Vim: u.opts.settings["editor_mode"] == "vim"}
	u.pastes = map[string]string{}
	u.images = map[string]string{}
	u.files = nil
	u.resetMenu()
	u.scroll = 0
	u.history = nil
	u.historyLoaded = false
	u.historyAt = len(u.history)
	a.Notify = func(k string, d Item) { u.events <- event{kind: k, data: d} }
	a.Start(u.ctx)
	if s.ID != "" {
		u.say(fmt.Sprintf("Resumed · %d model calls so far · %s · %s", u.s.State.Turn, c.Model, c.Effort))
	}
	if fork {
		u.say("Forked into " + u.s.ID + " · the original is untouched.")
	}
	if initial && u.opts.first != "" {
		u.submit(u.opts.first)
	} else if auth.Problem(c) != nil {
		u.login()
	}
}

// Opening a session should not scan every other conversation just in case
// a person later presses Up or searches their inputs.
func (u *app) loadHistory() {
	if u.historyLoaded {
		return
	}
	u.historyLoaded = true
	u.history = nil
	c := u.c
	history := session.List("", true)
	slices.SortStableFunc(history, func(a, b session.Session) int {
		if (a.Dir == c.Dir) == (b.Dir == c.Dir) {
			return 0
		}
		if a.Dir == c.Dir {
			return -1
		}
		return 1
	})
	for _, entry := range slices.Backward(history) {
		u.history = append(u.history, entry.Prompts()...)
	}
	u.historyAt = len(u.history)
}

func (u *app) run() {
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
			if v.done != nil {
				v.done()
			} else {
				u.observe(v.kind, v.data)
			}
			dirty = true
		}
		if u.quitting && !u.busy() {
			break
		}
		if !u.busy() && u.a != nil && u.a.ApplyCatalog(u.ctx, false) {
			u.c = u.a.Config
			dirty = true
		}
		if u.output != "" && time.Since(lastTail) > 200*time.Millisecond {
			lastTail = time.Now()
			if tail := strings.TrimPrefix(readTail(u.output), "$ "+u.running+"\n"); tail != u.tail {
				u.tail = tail
				dirty = true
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
		if dirty {
			u.rows, x, y = u.frame()
		} else if i := u.activityRow; i >= 0 && accent != "" {
			// Paint retains the last frame for comparison. Only replace the
			// status row between events, without laying out the transcript.
			if line := u.activityLine(time.Now()); line != u.rows[i] {
				u.rows = slices.Clone(u.rows)
				u.rows[i] = line
				dirty = true
			}
		}
		if dirty {
			u.screen.Paint(u.rows, x, y)
			dirty = false
		}
		timeout := 25
		if u.activityRow >= 0 && accent != "" {
			timeout = 1000 / 30
		}
		keys, err := u.screen.Read(timeout)
		if err != nil {
			u.quit()
			continue
		}
		for _, k := range keys {
			if u.quitting {
				break
			}
			u.key(k)
			dirty = true
		}
	}
}

func (u *app) busy() bool { return u.cancel != nil }
func (u *app) quit() {
	u.quitting = true
	if u.busy() {
		u.cancel()
	}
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
	u.log = u.s.Visible()
	u.markdown = markdownCache{}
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

// work's result is a closure executed by the UI goroutine, after all preceding
// stream events have been delivered. Ctrl-C, Esc and SIGTERM cancel the worker.
func (u *app) work(label string, work func(context.Context) func()) {
	if u.busy() {
		return
	}
	ctx, cancel := context.WithCancel(u.ctx)
	u.cancel = cancel
	u.activity = label
	u.started = time.Now()
	u.streamed = 0
	u.live = ""
	u.reasoning = ""
	u.scroll = 0
	go func() {
		done := work(ctx)
		u.events <- event{done: func() {
			cancel()
			u.cancel = nil
			u.closing = false
			u.activity = ""
			u.running = ""
			u.output = ""
			u.tail = ""
			u.s = u.a.Session
			u.estimate = u.a.Estimate
			u.c = u.a.Config
			if done != nil {
				done()
			}
			// A cancelled worker or one opening a picker may have no safe
			// next turn. Restore any unconsumed input rather than stranding it.
			if !u.busy() {
				u.pending(false)
			}
			u.live, u.reasoning = "", ""
		}}
	}()
}

func (u *app) startTurn(m agent.Message) {
	a, c := u.a, u.c
	label := m.Text
	u.work("Thinking", func(ctx context.Context) func() {
		if a.First() {
			m.Text = firstContext(c) + m.Text
		}
		store := snapshot.New(c.Dir)
		a.BeginSnapshot = func() func() {
			before, err := store.Capture()
			if err != nil {
				return nil
			}
			return func() {
				if after, err := store.Capture(); err == nil {
					a.Session.Append("snapshot", Item{"before": before, "after": after, "label": obj.Clip(label, 4000)})
				}
			}
		}
		result := a.Submit(ctx, m, false)
		a.BeginSnapshot = nil
		shell.Hook(ctx, "post_turn", c.Dir, a.Session.ID, Item{"status": result.Status, "summary": result.Summary})
		return func() {
			took := time.Since(u.started)
			switch {
			case result.OK():
				u.autoTitle()
				u.push("receipt", "Worked for "+elapsed(took))
			case result.Status == "interrupted":
				if u.live != "" {
					u.push("assistant", u.live)
					u.live = ""
				}
				u.push("interrupt", "Interrupted · tell the model what to do instead")
			default:
				u.push("error", result.Summary)
			}
			if took >= 30*time.Second && u.opts.settings["notify"] != "off" {
				if runtime.GOOS == "darwin" && u.opts.settings["notify"] == "system" {
					go exec.Command("osascript", "-e", `display notification "Turn finished" with title "GoHand"`).Run()
				} else {
					fmt.Print("\a")
				}
			}
			u.pending(result.OK())
		}
	})
}

func (u *app) pending(send bool) {
	pending := u.a.TakePending()
	u.queued = nil
	if len(pending) == 0 || u.quitting {
		return
	}
	var lines []string
	for _, m := range pending {
		lines = append(lines, m.Text)
	}
	text := strings.Join(lines, "\n\n")
	if !send {
		if u.editor.Text != "" {
			text += "\n\n" + u.editor.Text
		}
		u.editor.Set(text)
		return
	}
	u.push("user", text)
	u.startTurn(agent.Message{Text: text})
}

func (u *app) observe(kind string, d Item) {
	switch kind {
	case "login_url":
		u.say("Open this link to continue with ChatGPT:\n" + d.String("url"))
	case "context_window":
		u.c.Window = d.Int("window")
	case "usage":
		u.s.State.Context = d.Int("context")
		u.s.State.Cost = d.Number("cost")
		u.s.State.Known = d.Bool("known")
		u.s.State.Auth = d.String("auth")
		u.estimate = d.Int("estimate")
	case "model_call":
		u.live = ""
		u.reasoning = ""
		u.activity = "Thinking"
	case "text":
		u.live += d.String("delta")
		u.stream(d.String("delta"))
		u.activity = "Writing"
	case "reasoning":
		u.reasoning += d.String("delta")
		u.stream(d.String("delta"))
		if heading, _, ok := strings.Cut(strings.TrimPrefix(u.reasoning, "**"), "**"); ok && !strings.Contains(heading, "\n") {
			u.activity = heading
		}
	case "assistant":
		u.live = ""
		u.push("assistant", d.String("text"))
	case "tool_start":
		u.log = append(u.log, d.With(Item{"type": "tool_call"}))
		u.activity = "Running"
		u.phase = time.Now()
		u.running, _, _ = strings.Cut(strings.TrimSpace(d.Get("args").String("command")), "\n")
		u.output = d.String("output")
		if d["name"] == "parallel" {
			u.activity = "Running in parallel"
		}
	case "parallel_progress":
		if i, ok := linkCommands(u.log).pending[d.String("id")]; ok && u.log[i]["name"] == "parallel" {
			u.log[i]["progress"] = d["results"]
			u.activity = fmt.Sprintf("Running in parallel · %d/%d done", d.Int("done"), len(d.Objects("results")))
		}
	case "tool_end":
		u.running = ""
		u.activity = "Thinking"
		u.log = append(u.log, d.With(Item{"type": "tool_result"}))
		u.output = ""
		u.tail = ""
	case "context_edit":
		u.estimate = d.Int("tokens_after_est")
		u.log = append(u.log, d.With(Item{"type": "context_edit"}))
	case "retry":
		u.live = ""
		u.activity = "Retrying · " + d.String("reason")
		u.say(u.activity)
	case "transport_fallback":
		u.say(d.String("message"))
	case "delivered", "user":
		if len(u.queued) > 0 && u.queued[0].Text == d.String("text") {
			u.queued = u.queued[1:]
		}
		u.log = append(u.log, d.With(Item{"type": "user"}))
	case "compaction_start":
		u.activity = "Summarizing earlier messages…"
	case "compaction":
		u.estimate = d.Int("estimated_tokens_after")
		u.say("Summarized earlier messages · " + count(d.Int("tokens_before")) + " → ≈" + count(d.Int("estimated_tokens_after")) + " tokens")
	case "compaction_failed":
		u.say("Could not summarize: " + d.String("error"))
	case "reasoning_summary":
		u.push("reasoning", d.String("text"))
		u.reasoning = ""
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

func (u *app) effort(step int) {
	if u.busy() {
		u.show("Change reasoning effort once the model is done")
		return
	}
	offered := u.c.Efforts()
	at := slices.Index(offered, u.c.Effort)
	switch {
	case len(offered) == 0:
		u.show("The reasoning effort of " + u.c.Model + " cannot be set.")
	case at < 0:
		u.show("Choose a supported reasoning effort with /effort")
	case at+step < 0 || at+step >= len(offered):
		u.show("Already at " + effortLabel(u.c.Effort, offered))
	default:
		u.setEffort(offered[at+step])
		u.show("Reasoning effort: " + effortLabel(u.c.Effort, offered))
	}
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

func (u *app) setEffort(e string) {
	c := u.c
	if err := c.SetEffort(e); err != nil {
		u.error(err)
		return
	}
	if err := u.a.Update(c); err != nil {
		u.error(err)
		return
	}
	u.c = c
	u.save("reasoning_effort", e)
	if u.opts.flags["reasoning_effort"] != nil {
		u.opts.flags["reasoning_effort"] = e
	}
}

func (u *app) autoTitle() {
	if u.s.Named || u.titling == u.s.ID || u.opts.settings["session_titles"] == "off" {
		return
	}
	s, generate := u.s, u.a.TitleRequest()
	u.titling = s.ID
	go func() {
		ctx, cancel := context.WithTimeout(u.ctx, 60*time.Second)
		defer cancel()
		if title := generate(ctx); title != "" {
			s.Append("auto_title", Item{"title": title})
		}
	}()
}
