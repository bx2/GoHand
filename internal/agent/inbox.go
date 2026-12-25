package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gohand/internal/model"
)

// A shared ! result can reach the model at the same boundaries as typed
// input, but it is never a prompt, a draft or a reason to start a turn.
type ShellOutput struct {
	Command, Output string
	Exit            int
}

func (r ShellOutput) Event() Item {
	return Item{"command": r.Command, "output": r.Output, "exit": r.Exit}
}

func (r ShellOutput) text() string {
	return fmt.Sprintf("I ran this command myself:\n$ %s\n%s\n[exit %d]", r.Command, strings.TrimRight(r.Output, " \r\n\t"), r.Exit)
}

type QueuedInput struct {
	mail     *agentMail
	incoming *transfer
	Message
	InitialContext func() (string, error) // lazy first-prompt prefix, shared with the eventual turn
	Shell          *ShellOutput
	ID             int
	Forwarded      bool
	Restore        bool  // hold for review in the editor
	ImageErr       error // a captured attachment could not be prepared for delivery
	OverBudget     bool  // arrived after validation and no longer fits the new window
}

func (m QueuedInput) isPrompt() bool { return m.Shell == nil && m.mail == nil }

func (a *Agent) Queue(m Message) QueuedInput { return a.enqueue(QueuedInput{Message: m}) }

func (a *Agent) QueueTurn(t Turn) QueuedInput {
	return a.enqueue(QueuedInput{Message: t.Message, InitialContext: t.InitialContext})
}

func (a *Agent) QueueShell(result ShellOutput) QueuedInput {
	return a.enqueue(QueuedInput{Message: Message{Text: result.text()}, Shell: &result})
}

// HasProviderContext is for the current agent owner. Session.Empty only
// counts prompts, not shared shell results or other context-only inputs.
func (a *Agent) HasProviderContext() bool {
	if !a.Session.Empty() || len(a.items) != 0 {
		return true
	}
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	return slices.ContainsFunc(a.inbox, func(m QueuedInput) bool { return m.Shell != nil })
}

func (a *Agent) enqueue(m QueuedInput) QueuedInput {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	a.nextInputID++
	m.ID = a.nextInputID
	// A steer inherits the in-flight model and tier. Keep input behind a
	// pending settings change or any earlier message waiting for the next call.
	steerable := m.mail == nil || !m.mail.job && m.mail.completion == nil
	if steerable && a.settings == nil && !a.inputHeld() && !slices.ContainsFunc(a.inbox, func(q QueuedInput) bool { return !q.Forwarded }) {
		m.Forwarded = a.Client.Steering.Send(model.Steer{ID: m.ID, Text: m.Text, Images: m.Images})
	}
	a.inbox = append(a.inbox, m)
	select {
	case a.wake <- struct{}{}:
	default:
	}
	return m
}

// A rejection must block terminal input until the terminal sees it, even
// if the inbox was empty when the worker rejected the change.
// Called with inboxMu held.
func (a *Agent) inputHeld() bool {
	return a.rejected || slices.ContainsFunc(a.inbox, func(q QueuedInput) bool { return q.Restore })
}

// InputHeld lets the terminal distinguish queued messages from drafts that
// will need confirmation, including messages submitted after the rejection.
func (a *Agent) InputHeld() bool {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	return a.inputHeld()
}

// AcknowledgeSettings is called only after the terminal settles its latest
// preview. Hold all input submitted under a rejected or superseded preview
// until then. Retracting those drafts frees subsequent messages.
func (a *Agent) AcknowledgeSettings(failed bool) {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	a.committed = nil
	if !failed && !a.rejected {
		return
	}
	a.rejected = false
	for i, m := range a.inbox {
		if m.isPrompt() {
			a.inbox[i].Restore = true
		}
	}
}

// Only terminal input belongs to a settings preview. Workers and jobs can
// still reach the next model step while drafts await confirmation.
// Called with inboxMu held.
func (a *Agent) eligibleInputs() func(QueuedInput) bool {
	if a.inputHeld() {
		return isMail
	}
	return allInputs
}

// A smaller window must also fit the follow-ups waiting at this boundary.
// Estimate the same user items as addPendingInput without draining the queue,
// snapshotting images to disk or blocking new edits during the estimate.
func (a *Agent) pendingTokens(provider string) int {
	a.inboxMu.Lock()
	match, pending := a.budgetedInputs(), slices.Clone(a.inbox)
	a.inboxMu.Unlock()
	return queuedTokens(provider, pending, match) + a.firstPromptTokens(pending, match)
}

// A prompt queued behind a foreground command may start the session. Count
// its environment and instructions once, never for a tool continuation.
// Resolve the CLI's memoized context outside the inbox lock.
func (a *Agent) firstPromptTokens(pending []QueuedInput, match func(QueuedInput) bool) int {
	if !a.First() {
		return 0
	}
	for _, q := range pending {
		if !q.isPrompt() || !match(q) {
			continue
		}
		if q.InitialContext != nil {
			initial, err := q.InitialContext()
			if err == nil {
				return estimate(initial)
			}
		}
		break
	}
	return 0
}

// A held prompt returns to the editor, but shared shell results are saved
// at settlement even when only mail can reach the next inference.
func (a *Agent) budgetedInputs() func(QueuedInput) bool {
	if a.inputHeld() {
		return func(q QueuedInput) bool { return !q.isPrompt() }
	}
	return allInputs
}

func queuedTokens(provider string, pending []QueuedInput, match func(QueuedInput) bool) int {
	n := 0
	for _, m := range pending {
		if !match(m) {
			continue
		}
		parts := append([]Item{model.Input(m.Text)}, m.Images...)
		n += estimate(model.User(provider, parts))
	}
	return n
}

// Check the batch about to be drained with inboxMu held. Late input cannot
// force a summary under the just-reduced window or turn mail into a draft.
func (a *Agent) guardInput(used int) func(QueuedInput) bool {
	if !a.guardShrink || a.Config.Window <= 0 || len(a.inbox) == 0 {
		return a.eligibleInputs()
	}
	remaining := inputLimit(a.Config) - used
	if n := queuedTokens(a.Config.Provider, a.inbox, a.budgetedInputs()); n == 0 || n <= remaining {
		return a.eligibleInputs()
	}
	// Hold terminal prompts and shell output for review or persistence.
	// Deliver mail separately if it fits, otherwise leave it in the inbox.
	for i, m := range a.inbox {
		if !isMail(m) {
			a.inbox[i].Restore, a.inbox[i].OverBudget = true, true
		}
	}
	if queuedTokens(a.Config.Provider, a.inbox, isMail) <= remaining {
		return isMail
	}
	return nil
}

// FitImages leaves the editor and an uncommitted steer on the original
// bytes. Don't replace any part of the message if a later image fails.
func (m *Message) FitImages(limit int) error {
	var images []Item
	for i, part := range m.Images {
		ref := part.String("image_url")
		ready, err := model.FitInline(ref, limit)
		if err != nil {
			return fmt.Errorf("could not prepare image %d: %w", i+1, err)
		}
		if ready != ref {
			if images == nil {
				images = slices.Clone(m.Images)
			}
			images[i] = part.With(Item{"image_url": ready})
		}
	}
	if images != nil {
		m.Images = images
	}
	return nil
}

func (m *QueuedInput) PrepareImages(limit int) {
	if !m.Restore {
		m.ImageErr = m.FitImages(limit)
		m.Restore = m.ImageErr != nil
	}
}

// Settle settings and prepare images at the same boundary. A second edit
// can arrive during a save or a resize; never deliver a stale batch.
func (a *Agent) preparePendingInputLocked(ctx context.Context) {
	for ctx.Err() == nil {
		if a.settings != nil {
			a.inboxMu.Unlock() // Never hold the inbox lock during I/O or notification.
			a.applyPendingSettings()
			a.inboxMu.Lock()
			continue
		}
		if !slices.ContainsFunc(a.inbox, func(m QueuedInput) bool { return len(m.Images) != 0 }) || a.inputHeld() {
			return
		}
		// Resizing can be slow. Leave the queue retractable and restart if
		// the destination or the queued messages change in the meantime.
		pending := slices.Clone(a.inbox)
		a.inboxMu.Unlock()
		failed := -1
		for i := range pending {
			pending[i].PrepareImages(a.Config.ImageLimit)
			if pending[i].ImageErr != nil || ctx.Err() != nil {
				failed = i
				break
			}
		}
		a.inboxMu.Lock()
		if a.settings != nil || !slices.EqualFunc(a.inbox, pending, func(x, y QueuedInput) bool { return x.ID == y.ID }) {
			continue
		}
		if ctx.Err() != nil || a.inputHeld() {
			return
		}
		if failed >= 0 {
			// Hold the batch without replacing any earlier captured bytes.
			a.inbox[failed] = pending[failed]
		} else {
			a.inbox = pending
		}
		return
	}
}

func (a *Agent) addPendingInput(ctx context.Context) bool {
	a.inboxMu.Lock()
	a.preparePendingInputLocked(ctx)
	var used int
	if a.guardShrink && len(a.inbox) > 0 {
		used = a.contextTokens(a.items, a.Config, !a.Session.State.Pending)
	}
	match := a.guardInput(used)
	if ctx.Err() != nil || match == nil {
		a.inboxMu.Unlock()
		return false
	}
	messages := a.takeInputsLocked(match)
	a.inboxMu.Unlock()
	for _, msg := range messages {
		if !msg.isPrompt() {
			a.appendContext(msg.Text, msg.Shell)
			a.received(msg.incoming, "context")
		} else {
			a.add(prompt{Message: msg.Message, input: msg.Text, queueID: msg.ID})
		}
	}
	return len(messages) > 0
}

func (a *Agent) TakePending() []QueuedInput {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	if a.guardShrink && len(a.inbox) > 0 {
		pending, match := slices.Clone(a.inbox), a.budgetedInputs()
		a.inboxMu.Unlock()
		used, err := a.windowUsage(a.Config)
		if err != nil {
			used = a.Config.Window // don't release prompts on an unreadable edit
		}
		used += a.firstPromptTokens(pending, match)
		a.inboxMu.Lock()
		a.guardInput(used)
	}
	// A final response can leave the new window unused. Keep guarding
	// model switches and late input until the loop starts the next request.
	return a.takeInputsLocked(func(q QueuedInput) bool { return q.mail == nil })
}

// A successor can be interrupted or retried after committing a steer. Its
// successful result already includes those inputs interleaved with output;
// preserve inputs from interrupted attempts separately, without partial tools.
func (a *Agent) call(ctx context.Context) (model.Result, error) {
	r := a.request()
	var committed []model.Steer
	r.OnSteer = func(m model.Steer) {
		committed = append(committed, m)
		a.steered(m.ID)
	}
	r.OnSteerFailed = a.requeue
	result, err := a.generate(ctx, r)
	a.requeue(0) // The exchange ended. Any uncommitted steers are local again.
	if len(committed) != 0 {
		result.Items = model.SnapshotImages(a.Session.Path, result.Items)
	}
	for _, m := range committed {
		if !result.Refused && slices.Contains(result.Steered, m.ID) {
			continue
		}
		a.appendUser(append([]Item{model.Input(m.Text)}, model.SnapshotParts(a.Session.Path, m.Images)...))
	}
	return result, err
}

// Captions can be identical even when the screenshots differ.
func (a *Agent) steered(id int) {
	a.inboxMu.Lock()
	i := slices.IndexFunc(a.inbox, func(m QueuedInput) bool { return m.ID == id })
	if i < 0 {
		a.inboxMu.Unlock()
		return
	}
	m := a.inbox[i]
	a.inbox = slices.Delete(a.inbox, i, i+1)
	a.inboxMu.Unlock()
	a.received(m.incoming, "steer")
	if !m.isPrompt() {
		a.recordContext(m.Text, m.Shell)
	} else {
		m.Images = model.SnapshotParts(a.Session.Path, m.Images)
		a.recordPrompt(prompt{Message: m.Message, queueID: m.ID}, true)
	}
}

// A rejection releases one message. Retiring the socket at a tool
// boundary releases all remaining messages (id == 0). Never notify the
// terminal while holding the inbox lock: it can be busy enqueueing input.
func (a *Agent) requeue(id int) {
	var ids []int
	a.inboxMu.Lock()
	for i, m := range a.inbox {
		if m.Forwarded && (id == 0 || m.ID == id) {
			a.inbox[i].Forwarded = false
			if m.isPrompt() {
				ids = append(ids, m.ID)
			}
		}
	}
	a.inboxMu.Unlock()
	for _, id := range ids {
		a.notify("steer_queued", Item{"queue_id": id})
	}
}

// A forwarded message could already be on the wire, even before its
// acknowledgement. Don't offer it for retraction or confuse two captions.
// Return the current inbox entry, including any rejection after enqueue.
func (a *Agent) Unqueue(id int) (QueuedInput, bool) {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	for i, m := range a.inbox {
		if m.ID == id && m.isPrompt() && !m.Forwarded {
			a.inbox = slices.Delete(a.inbox, i, i+1)
			m.Restore = m.Restore || a.rejected
			return m, true
		}
	}
	return QueuedInput{}, false
}

func (a *Agent) recordContext(text string, shell *ShellOutput) {
	a.record("user", Item{"text": text, "context_only": true})
	if shell != nil {
		a.record("shell", shell.Event())
	}
}

func (a *Agent) appendContext(text string, shell *ShellOutput) {
	a.appendUser([]Item{model.Input(text)})
	a.recordContext(text, shell)
}

func (a *Agent) AddContext(text string) error { return a.saveContext(text, nil) }

func (a *Agent) ShareShell(r ShellOutput) error { return a.saveContext(r.text(), &r) }

func (a *Agent) saveContext(text string, shell *ShellOutput) error {
	return a.withWriter(func() error {
		a.reload("between turns")
		a.appendContext(text, shell)
		return a.save("idle")
	})
}
