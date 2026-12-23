package agent

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestWaitAgentCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &agentTeam{}
		worker := func(parent *Agent, id string) *Agent {
			a := &Agent{team: g}
			a.self = &subagent{id: id, task: id, parent: parent, worker: a, run: &agentRun{done: make(chan struct{})}}
			g.children = append(g.children, a.self)
			return a
		}
		root := &Agent{team: g}
		a := worker(root, "a")
		b := worker(a, "b")
		c := worker(root, "c")
		worker(root, "d")

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		wait := func(a *Agent, ids ...any) {
			go func() {
				if _, err := a.waitAgents(ctx, ids); err != nil {
					t.Errorf("%s: %v", a.agentID(), err)
				}
			}()
			synctest.Wait()
		}
		wait(a)           // implicit child wait
		wait(b, "d", "c") // include peers beyond the first blocked run
		for _, id := range []string{"b", "a"} {
			got := c.agentTool(ctx, "wait_agent", Item{"ids": []any{id}})
			if !strings.Contains(got, "cycle") || ctx.Err() != nil {
				t.Fatalf("expected immediate cycle error waiting on %s, got %s", id, got)
			}
		}

		// B still waits on D and the old C. The resumed C can wait on A.
		g.mu.Lock()
		close(c.self.run.done)
		c.self.run = &agentRun{done: make(chan struct{})}
		g.mu.Unlock()
		wait(c, "a")
		cancel()
		synctest.Wait()
		for _, j := range g.children {
			if len(j.run.waiting) != 0 {
				t.Errorf("%s retained waits after cancellation", j.id)
			}
		}
	})
}
