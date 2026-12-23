package agent

import (
	"math"

	"gohand/internal/session"
)

// Only the owner writes the root Agent. Child model calls are appended once
// to the root log for usage --days. Include their delta on the same row so
// the session totals also survive a restart while the parent is idle.
func (a *Agent) publishUsage(call Item) {
	j, g := a.self, a.team
	total := a.Session.State.Charges()
	delta := total.Since(j.charged)
	if delta == (session.WorkerUsage{}) && call == nil {
		return
	}
	kind := "model_call"
	if call == nil {
		kind = "worker_usage"
	}
	err := g.appendUsage(a.Session.State.Turn, kind, call.With(Item{"agent_id": j.id}), delta)
	if err != nil && a.issue == nil {
		a.issue = err
	}
	j.charged = total
}

// Collectors can finish after their owner stops. Publish to the team without
// touching the owner's mutable session or its next usage delta.
func (g *agentTeam) appendUsage(turn int, kind string, fields Item, delta session.WorkerUsage) error {
	root := g.root
	root.State.Turn = turn
	g.mu.Lock()
	defer g.mu.Unlock()
	fields["worker_delta"] = delta
	err := root.Append(kind, fields)
	g.workers.Add(delta)
	g.cost = math.RoundToEven((g.cost+delta.Cost)*1e6) / 1e6
	g.known = g.known && !delta.Unknown
	return err
}

func (g *agentTeam) chargeRoot(cost float64, known bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cost = math.RoundToEven((g.cost+cost)*1e6) / 1e6
	g.known = g.known && known
}

func (g *agentTeam) spent() (float64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cost, g.known
}

func (g *agentTeam) refresh(m session.State) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Another writer may have contributed charges between turns.
	m.IncludeWorkers(g.workers)
	g.workers, g.cost, g.known = m.Workers, m.Cost, m.Known
}

func (a *Agent) syncWorkers() {
	if g := a.team; g != nil && a.self == nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		a.Session.State.IncludeWorkers(g.workers)
	}
}

// WorkerUsage lets a terminal update its snapshot even when no root turn runs.
func (a *Agent) WorkerUsage() session.WorkerUsage {
	if a.team == nil {
		return session.WorkerUsage{}
	}
	a.team.mu.Lock()
	defer a.team.mu.Unlock()
	return a.team.workers
}
