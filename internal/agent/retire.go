package agent

// Only retire after the new conversation has committed. Keep the team's
// writer lease and cumulative charges, but no routes into the old context.
func (a *Agent) retireWorkers() {
	g := a.team
	if g == nil || a.self != nil {
		return
	}
	// Keep admission closed until the directory is empty. Joining first
	// catches mail posted by canceled runs and background job collectors.
	g.stopAll(true)
	a.syncWorkers()
	a.takeInputs(func(q QueuedInput) bool { return q.mail != nil })
	if a.standbyTools != nil {
		a.tools, a.standbyTools = a.standbyTools, nil
		a.standbys, a.standingIDs = len(a.standingIDs), nil
	}
	g.mu.Lock()
	g.children = nil
	a.view = nil
	g.stopping = false
	g.mu.Unlock()
}
