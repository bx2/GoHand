package agent

import (
	"sync"
	"time"

	"gohand/internal/files"
)

// Metadata only, never prompts, arguments, message bodies, or tool output.
// This stream is not model input, a billing row, or a request trace. Writers
// may hold the directory or inbox lock: never call a listener from here.
type teamActivity struct {
	mu  sync.Mutex
	err error
}

func (g *agentTeam) activity(kind string, data Item) {
	g.events.mu.Lock()
	defer g.events.mu.Unlock()
	if g.events.err == nil {
		g.events.err = g.root.AppendActivity(data.With(Item{"event": kind}))
	}
}

// ActivityError reports an incomplete diagnostic log without changing execution.
func (a *Agent) ActivityError() error {
	g := a.team
	g.events.mu.Lock()
	defer g.events.mu.Unlock()
	return g.events.err
}

type transfer struct {
	id     string
	queued time.Time
}

func (a *Agent) route(from, kind string, extra Item) *transfer {
	m := &transfer{files.ID(8), time.Now()}
	a.team.activity("queued", extra.With(Item{"message_id": m.id, "from": from, "to": a.agentID(), "kind": kind}))
	return m
}

func (a *Agent) received(m *transfer, via string) {
	if m != nil {
		a.team.activity("received", Item{"message_id": m.id, "via": via, "delay_us": time.Since(m.queued).Microseconds()})
	}
}
