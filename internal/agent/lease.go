package agent

import (
	"gohand/internal/config"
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
	g.owner.Config.MaxCost, g.owner.Config.Shell = g.maxCost, g.shell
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

// Refresh the session policy and charges before admitting any work, even
// when a terminal wakes a standby without starting a root turn. Caller holds mu.
func (g *agentTeam) acquireWriter() (session.Session, error) {
	if g.lease == nil {
		lock, err := g.root.Lock()
		if err != nil {
			return session.Session{}, err
		}
		g.lease = lock
	}
	var saved config.Config
	fresh, err := session.Open(g.root.Path)
	if err == nil {
		saved, err = g.owner.boundConfig(fresh)
	}
	if err != nil {
		g.releaseIdle()
		return session.Session{}, err
	}
	g.maxCost, g.shell = saved.MaxCost, saved.Shell
	m := fresh.State
	// A new session may have in-memory charges before its first checkpoint.
	if fresh.Empty() && fresh.State.Hash == "" {
		m = g.owner.Session.State
	}
	m.IncludeWorkers(g.workers)
	g.workers, g.cost, g.known = m.Workers, m.Cost, m.Known
	return fresh, nil
}

// Called under the team lock after publishing a completion.
func (g *agentTeam) releaseIdle() {
	if g.lease == nil || g.writing || len(g.jobs) != 0 {
		return
	}
	for _, j := range g.children {
		if j.running() {
			return
		}
	}
	g.lease.Close()
	g.lease = nil
}
