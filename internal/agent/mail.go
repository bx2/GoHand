package agent

import (
	"slices"

	"gohand/internal/obj"
)

// Mail shares the ordered inbox and wake channel with terminal input, but
// never becomes a draft, a user prompt or a reason to run the idle root.
// A direct message may steer a live call. Completion notices are consumed
// at model boundaries, or by an explicit wait for that exact run.
type agentMail struct {
	completion *agentRun
	job        bool
}

func (a *Agent) post(from string, body Item, completion *agentRun) {
	text := "[agent] " + obj.Compact(body.With(Item{"from": from}))
	kind := "send_message"
	var extra Item
	if completion != nil {
		kind = "report"
		extra = Item{"run_id": completion.id}
	}
	a.enqueue(QueuedInput{Message: Message{Text: text}, mail: &agentMail{completion: completion}, incoming: a.route(from, kind, extra)})
}

func allInputs(QueuedInput) bool { return true }
func isMail(q QueuedInput) bool  { return q.mail != nil }

func (a *Agent) hasPending() bool { return a.hasInput(allInputs) }

func (a *Agent) hasInput(match func(QueuedInput) bool) bool {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	eligible := a.eligibleInputs()
	return slices.ContainsFunc(a.inbox, func(q QueuedInput) bool { return eligible(q) && match(q) })
}

func (a *Agent) takeInputs(match func(QueuedInput) bool) []QueuedInput {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	return a.takeInputsLocked(match)
}

func (a *Agent) takeInputsLocked(match func(QueuedInput) bool) []QueuedInput {
	var taken []QueuedInput
	a.inbox = slices.DeleteFunc(a.inbox, func(q QueuedInput) bool {
		if !match(q) {
			return false
		}
		taken = append(taken, q)
		return true
	})
	return taken
}

func (a *Agent) deliverMail() {
	for _, q := range a.takeInputs(isMail) {
		a.appendContext(q.Text, nil)
		a.received(q.incoming, "context")
	}
}

func (a *Agent) hasDirectMessage() bool {
	return a.hasInput(func(q QueuedInput) bool { return q.mail != nil && !q.mail.job && q.mail.completion == nil })
}

// A command finishing during a model call must not put every subsequent
// command into the background. Results still wake wait_event immediately.
func (a *Agent) interruptCommand() bool {
	return a.hasInput(func(q QueuedInput) bool { return q.mail == nil || !q.mail.job })
}

func (a *Agent) interruptWait(want []*agentRun) bool {
	return a.hasInput(func(q QueuedInput) bool {
		return q.mail == nil || q.mail.completion == nil || !slices.Contains(want, q.mail.completion)
	})
}
