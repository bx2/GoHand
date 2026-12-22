package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gohand/internal/model"
	"gohand/internal/shell"
)

// Validate the whole group before starting any command. Objects skips
// non-objects, so reject mixed arrays rather than silently dropping entries.
func (a *Agent) prepareParallel(args Item, k int) ([]bashJob, string) {
	commands := args.Objects("commands")
	if len(args) != 1 || len(commands) < 2 || len(commands) > model.MaxParallelCommands {
		return nil, fmt.Sprintf("parallel: expected commands, an array of 2 to %d bash calls; nothing was run", model.MaxParallelCommands)
	}
	if raw, ok := args["commands"].([]any); ok && len(raw) != len(commands) {
		return nil, "parallel: each command must be a bash argument object; nothing was run"
	}
	jobs := make([]bashJob, len(commands))
	for i, command := range commands {
		if strings.TrimSpace(command.String("command")) == "" || len(command.Without("command", "description", "timeout_s")) != 0 {
			return nil, fmt.Sprintf("parallel: invalid bash arguments at position %d; nothing was run", i+1)
		}
		if desc, present := command["description"]; present {
			if _, ok := desc.(string); !ok {
				return nil, fmt.Sprintf("parallel: command %d: description must be a string; nothing was run", i+1)
			}
		}
		if _, present := command["timeout_s"]; present {
			n := command.Number("timeout_s")
			if n < 1 || n > maxBashSeconds || float64(int(n)) != n {
				return nil, fmt.Sprintf("parallel: command %d: timeout_s must be an integer from 1 to %d; nothing was run", i+1, maxBashSeconds)
			}
		}
		job, problem := a.prepareBash(command, k, fmt.Sprintf("_p%d", i+1))
		if problem != "" {
			return nil, fmt.Sprintf("parallel: command %d: %s; nothing was run", i+1, problem)
		}
		jobs[i] = job
	}
	return jobs, ""
}

type commandResult struct {
	index int
	out   Item
}
type commandBatch struct {
	ready   chan commandResult
	results []Item
	left    int
}

func (b *commandBatch) accept(r commandResult) {
	b.results[r.index] = r.out
	b.left--
}

func (b *commandBatch) output(info Item) string {
	if len(b.results) == 1 {
		if info != nil {
			for k, v := range b.results[0] {
				info[k] = v
			}
		}
		return b.results[0].String("result")
	}
	if info != nil {
		info["results"] = b.results
	}
	var text strings.Builder
	for i, out := range b.results {
		if i > 0 {
			text.WriteString("\n\n")
		}
		fmt.Fprintf(&text, "[%d]\n%s", i+1, out.String("result"))
	}
	return text.String()
}

func (a *Agent) commands(ctx context.Context, jobs []bashJob, info Item, background, last bool) string {
	c, s := a.Config, a.Session
	if len(jobs) > 1 {
		if c.OutputLimit == 0 {
			c.OutputLimit = shell.DefaultOutputLimit
		}
		if c.OutputLimit > 0 {
			c.OutputLimit = max(1, c.OutputLimit/len(jobs))
		}
	}
	batch := &commandBatch{make(chan commandResult, len(jobs)), make([]Item, len(jobs)), len(jobs)}
	run := ctx
	var cancel context.CancelFunc
	var wake <-chan struct{}
	// Auto-yield only at a model boundary. Earlier synchronous calls in
	// this batch may produce files needed by the next one.
	if a.team.jobs != nil && (last || background) {
		run, cancel = context.WithCancel(context.WithoutCancel(ctx))
		wake = a.wake
	}
	for i, job := range jobs {
		go func() { batch.ready <- commandResult{i, job.run(run, c, s)} }()
	}
	for batch.left > 0 {
		if wake != nil && (background || a.interruptCommand()) {
			pending := batch.left
			if a.handoff(ctx, cancel, batch, info, background) {
				// Count a handed-off dispatch now; its collector cannot write session state.
				a.Session.State.Bash += pending
				return jobReceipt(info.String("job_id"))
			}
			wake = nil
		}
		var r commandResult
		select {
		case r = <-batch.ready:
		case <-wake:
			continue
		case <-ctx.Done():
			if cancel != nil {
				cancel()
			}
			r = <-batch.ready
		}
		batch.accept(r)
		if r.out["exit_code"] != nil {
			a.Session.State.Bash++
		}
		if batch.left > 0 && ctx.Err() == nil {
			a.notify("parallel_progress", Item{"id": info["id"], "done": len(jobs) - batch.left, "results": slices.Clone(batch.results)})
		}
	}
	if cancel != nil {
		cancel()
	}
	return batch.output(info)
}
