package agent

import (
	"gohand/internal/files"
	"gohand/internal/session"
)

// A team has one root writer lock. Foreground operations still exclude one
// another, but a worker or detached command can keep the lock between turns.
func (g *agentTeam) withWriter(write func(session.Session) error) error {
	g.mu.Lock()
	if g.writing {
		g.mu.Unlock()
		return files.ErrBusy
	}
	fresh, err := g.acquireWriter()
	if err != nil {
		g.mu.Unlock()
		return err
	}
	g.writing = true
	// Rewinding can restore the same transcript hash. Close admission before
	// dropping the lock so no terminal message can wake a discarded worker.
	rewound := fresh.State.RewindID != g.owner.Session.State.RewindID
	if rewound {
		g.stopping = true
	}
	g.mu.Unlock()
	if rewound {
		g.owner.retireWorkers()
	}
	defer func() {
		g.mu.Lock()
		g.writing = false
		g.releaseIdle()
		g.mu.Unlock()
	}()
	return write(fresh)
}

// Validate the binding and refresh charges before admitting any work, even
// when a terminal wakes a standby without starting a root turn. Caller holds mu.
func (g *agentTeam) acquireWriter() (session.Session, error) {
	if g.lease == nil {
		lock, err := g.root.Lock()
		if err != nil {
			return session.Session{}, err
		}
		g.lease = lock
	}
	fresh, err := session.Open(g.root.Path)
	if err == nil {
		err = g.owner.checkBinding(fresh)
	}
	if err != nil {
		g.releaseIdle()
		return session.Session{}, err
	}
	m := fresh.State
	// A new session may have in-memory charges before its first checkpoint.
	if fresh.Empty() && fresh.State.Hash == "" {
		m = g.owner.Session.State
	}
	m.IncludeWorkers(g.workers)
	g.workers, g.cost, g.known = m.Workers, m.Cost, m.Known
	return fresh, nil
}

// HasBackgroundWork lets the terminal avoid closing a session while its
// workers still own the writer, even before a progress update is painted.
func (a *Agent) HasBackgroundWork() bool {
	g := a.team
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.backgroundWork()
}

func (g *agentTeam) backgroundWork() bool {
	if len(g.jobs) != 0 {
		return true
	}
	for _, j := range g.children {
		if j.running() {
			return true
		}
	}
	return false
}

// Called under the team lock after publishing a completion.
func (g *agentTeam) releaseIdle() {
	if g.lease == nil || g.writing || g.backgroundWork() {
		return
	}
	g.lease.Close()
	g.lease = nil
}
