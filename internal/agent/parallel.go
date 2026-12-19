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

func (a *Agent) parallel(ctx context.Context, jobs []bashJob, info Item) string {
	// Share a single tool's output allowance. Each full log remains available.
	c, s := a.Config, a.Session
	if c.OutputLimit == 0 {
		c.OutputLimit = shell.DefaultOutputLimit
	}
	if c.OutputLimit > 0 {
		c.OutputLimit = max(1, c.OutputLimit/len(jobs))
	}
	type completion struct {
		index int
		out   Item
	}
	done := make(chan completion, len(jobs))
	for i, job := range jobs {
		go func() { done <- completion{i, job.run(ctx, c, s)} }()
	}
	// Drain even on cancellation: no child may still be writing when Submit
	// releases the session lock or the terminal takes its next snapshot.
	results := make([]Item, len(jobs))
	for n := range jobs {
		r := <-done
		results[r.index] = r.out
		if r.out["exit_code"] != nil {
			a.Session.State.Bash++
		}
		if n+1 < len(jobs) && ctx.Err() == nil {
			a.notify("parallel_progress", Item{"id": info["id"], "done": n + 1, "results": slices.Clone(results)})
		}
	}
	info["results"] = results
	var b strings.Builder
	for i, out := range results {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "[%d]\n%s", i+1, out.String("result"))
	}
	return b.String()
}
