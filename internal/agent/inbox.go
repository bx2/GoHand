package agent

import (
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
	Message
	Shell *ShellOutput
}

func (a *Agent) Queue(m Message) { a.enqueue(QueuedInput{Message: m}) }

func (a *Agent) QueueShell(result ShellOutput) {
	a.enqueue(QueuedInput{Message: Message{Text: result.text()}, Shell: &result})
}

func (a *Agent) enqueue(m QueuedInput) {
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

func (a *Agent) TakePending() []QueuedInput {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	in := a.inbox
	a.inbox = nil
	return in
}

func (a *Agent) steered(texts []string) {
	for _, t := range texts {
		var shell *ShellOutput
		a.inboxMu.Lock()
		for i, m := range a.inbox {
			if m.Text == t && len(m.Images) == 0 {
				shell = m.Shell
				a.inbox = slices.Delete(a.inbox, i, i+1)
				break
			}
		}
		a.inboxMu.Unlock()
		// The transport already included an accepted steer in its output.
		if shell != nil {
			a.recordContext(t, shell)
			continue
		}
		a.event("user", Item{"text": t, "steered": true, "queued": true})
	}
}

// Unqueue retracts the last matching message, unless the transport could
// already have sent it to the model. A shared shell result may follow it.
func (a *Agent) Unqueue(text string) bool {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	if a.Client.Steering.Active() {
		return false
	}
	for i, m := range slices.Backward(a.inbox) {
		if m.Shell == nil && m.Text == text && len(m.Images) == 0 {
			a.inbox = slices.Delete(a.inbox, i, i+1)
			return true
		}
	}
	return false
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
