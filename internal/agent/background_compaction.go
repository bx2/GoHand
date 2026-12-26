package agent

import (
	"context"
	"time"

	"gohand/internal/model"
	"gohand/internal/session"
)

// A speculative summary belongs to one submission. Only the loop goroutine
// can publish its usage or change the conversation, always between requests.
type compactionLoop struct {
	job       *summaryJob
	attempted bool
}

type summaryJob struct {
	cut     int
	prefix  string
	cancel  context.CancelFunc
	done    chan struct{}
	charges chan modelCharge
	// Written by the worker, read only after done closes.
	summary string
	err     error
}

func (b *compactionLoop) beforeCall(ctx context.Context, a *Agent) {
	// A budget must be checked before every paid call. Tracing also needs
	// a single, ordered stream of requests and responses.
	if !a.Config.Compaction.Bool("background") || a.Config.MaxCost != nil || a.Client.Trace != nil {
		a.compact(ctx, "")
		return
	}
	limit := a.compactionLimit()
	if b.job != nil {
		b.finish(ctx, a, limit > 0 && a.tokens() > limit)
	}
	if limit == 0 || ctx.Err() != nil || a.issue != nil {
		return
	}
	before := a.tokens()
	if before > limit {
		a.compact(ctx, "")
		return
	}
	if before < limit-limit/20 || b.attempted || a.Session.State.Pending {
		return
	}
	// Preserve the free first step. Don't speculate on an unaccepted edit.
	if a.trimOlder(ctx, "background") || a.Session.State.Pending || a.issue != nil {
		return
	}
	_, _, _, keep := a.Config.Budgets()
	p := prepare(a.items, keep)
	if p == nil {
		return
	}
	parts := p.inputs(a.Config.Provider)
	cut := len(a.items) - len(p.kept)
	run, cancel := context.WithCancel(ctx)
	turn := a.Session.State.Turn
	job := &summaryJob{cut: cut, prefix: fingerprint(a.items[:cut]), cancel: cancel,
		done: make(chan struct{}), charges: make(chan modelCharge, len(parts))}
	b.job, b.attempted = job, true
	// A separate client owns its socket, retries, timer and listener. Do
	// not forward summary deltas, steering or retries into the main reply.
	client := model.NewClient()
	client.HTTP, client.Credentials = a.Client.HTTP, a.Client.Credentials
	worker := &Agent{Client: client, Config: a.Config, Session: session.Session{Path: a.Session.Path, CacheID: a.Session.CacheID}}
	// Do not wait out a rate limit on speculation. If needed the normal
	// blocking path will retry with the user's own connection policy.
	worker.Config.Unbounded = false
	worker.Config.RequestRetries, worker.Config.StreamRetries = 0, 0
	client.Listen = worker.timer.observe
	a.notify("compaction_start", Item{"tokens_before": before, "reason": "background", "method": "summary"})
	go func() {
		defer close(job.done)
		defer client.Close()
		job.summary, job.err = worker.runSummary(run, parts, func(u Item) {
			job.charges <- modelCharge{usage: u, stats: worker.timer.next(), auth: client.Kind, turn: turn, completed: time.Now()}
		})
	}()
}

func (b *compactionLoop) stop(a *Agent) {
	j := b.job
	if j == nil {
		return
	}
	j.cancel()
	<-j.done
	b.collect(a)
	b.job = nil
}

// Drain completed parts before journaling a tool batch or checkpoint. Never
// wait for the rest of a split summary while the foreground can still work.
func (b *compactionLoop) collect(a *Agent) {
	for b.job != nil {
		select {
		case c := <-b.job.charges:
			a.accountResponse(c, "compaction")
		default:
			return
		}
	}
}

func (b *compactionLoop) finish(ctx context.Context, a *Agent, wait bool) bool {
	j := b.job
	if j == nil {
		return false
	}
	if a.Session.State.Pending || ctx.Err() != nil {
		b.stop(a)
		return false
	}
	if !wait {
		select {
		case <-j.done:
		default:
			return false
		}
	} else {
		<-j.done
	}
	b.stop(a)
	if ctx.Err() != nil || a.issue != nil {
		return false
	}
	if j.err != nil {
		a.event("compaction_failed", Item{"reason": "background", "method": "summary", "error": j.err.Error()})
		return false
	}
	// Never restore a stale suffix. Include edits to the retained region,
	// new inputs, and tool calls/results that arrived after the snapshot.
	if len(a.items) < j.cut || fingerprint(a.items[:j.cut]) != j.prefix {
		return false
	}
	return a.applySummary(ctx, a.hash, "background", j.summary, j.cut)
}
