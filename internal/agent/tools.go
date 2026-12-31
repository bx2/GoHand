package agent

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
)

const maxBashSeconds = 86400

func timeout(args Item, fallback int) (int, string) {
	n := fallback
	if n == 0 {
		n = 120
	}
	if v := args["timeout_s"]; v != nil {
		switch x := v.(type) {
		case int:
			n = x
		case float64:
			n = int(x)
		case string:
			var err error
			n, err = strconv.Atoi(strings.TrimSpace(x))
			if err != nil || n < 0 {
				return 0, "bash: timeout_s must be a number of seconds; nothing was run"
			}
		default:
			return 0, "bash: timeout_s must be a number of seconds; nothing was run"
		}
	}
	if n < 1 || n > maxBashSeconds {
		return 0, fmt.Sprintf("bash: timeout_s must be between 1 and %d seconds, got %d; the command was not run", maxBashSeconds, n)
	}
	return n, ""
}

// Journal the accepted output and the charged turn before the first side
// effect. Each tool_result extends this tail until the next checkpoint. Do
// not rewrite the editable input underneath a command that edits its context.
func (a *Agent) beginTools(acceptedEdit bool) error {
	if a.issue != nil {
		return a.issue
	}
	if acceptedEdit {
		// An edit accepted on this request now replaces the previous fallback.
		if err := files.WriteJSON(a.Session.File(session.RecoveryFile), Item{"items": a.items[:a.saved]}); err != nil {
			return err
		}
	}
	return a.Session.Append("tool_batch", Item{"status": "running", "state": a.Session.State, "items": a.items[a.saved:]})
}

func (a *Agent) tool(ctx context.Context, call model.Call, k int, last bool) error {
	args, err := call.Arguments()
	result := ""
	name := call.Name
	if err != nil {
		args = Item{}
		result = fmt.Sprintf("%s: arguments are not valid JSON (%s)", name, err)
	} else if args == nil {
		result = name + ": arguments must be a JSON object; nothing was run"
	}
	m := &a.Session.State
	m.Tools++
	data := Item{"name": name, "args": args, "id": call.ID}
	var jobs []bashJob
	background := false
	if result == "" && (name == "bash" || name == "parallel") {
		params := args
		if raw, ok := args["background"]; ok {
			if background, ok = raw.(bool); a.team.jobs == nil || !ok {
				result = name + ": invalid background option; nothing was run"
			}
			params = args.Without("background")
		}
		if result == "" {
			if name == "bash" {
				var job bashJob
				job, result = a.prepareBash(params, k, "")
				if result == "" {
					data["output"] = job.path
					jobs = []bashJob{job}
				}
			} else {
				jobs, result = a.prepareParallel(params, k)
			}
		}
	}
	a.record("tool_call", data)
	if a.issue != nil {
		return a.issue
	}
	a.notify("tool_start", data)
	info := Item{"name": name, "id": call.ID}
	var image Item
	var acknowledge func()
	if result == "" {
		switch {
		case name == "remind_self" && a.Terminal && a.self == nil:
			result = a.schedule(args)
		case name == "end_turn_silently" && a.Terminal && a.self == nil:
			result = "end_turn_silently: only valid as the last call with no arguments during an automatic check without a new user prompt."
			if a.checking && last && len(args) == 0 {
				a.silentEnd = true
				result = "Ended check."
			}
		case name == "wait_agent":
			result, acknowledge = a.waitTool(ctx, args)
		case name == "stop_agent":
			result, acknowledge = a.stopTool(ctx, args)
		case name == "view_image":
			image, result = a.viewImage(args)
			if image != nil {
				info["image"] = image
			}
		case len(jobs) > 0:
			result = a.commands(ctx, jobs, info, background, last)
		case a.Config.Persistent() && m.Auth == "chatgpt" && name == "clock.curr_time":
			result = "It is " + model.UTC(time.Now()) + "."
		case a.Config.Persistent() && m.Auth == "chatgpt" && name == "clock.sleep":
			result = a.Wait(ctx, args["duration_ms"])
		default:
			result = a.agentTool(ctx, name, args)
		}
	}
	if ctx.Err() != nil {
		// A handed-off command outlives the interrupted turn. Preserve its
		// history slot without claiming the model received a tool result.
		if info.String("job_id") != "" {
			a.record("job_handoff", info)
		}
		return ctx.Err()
	}
	a.items = append(a.items, model.ImageToolResult(a.Config.Provider, call.ID, result, image))
	info["result"] = result
	journal := info.With(Item{"bash_calls": m.Bash})
	// The result and the new schedule must survive a crash together.
	if name == "remind_self" {
		journal["state"] = session.State{Reminders: m.Reminders}
	}
	a.record("tool_result", journal)
	// Keep reports in the inbox until their tool result is recoverable.
	if acknowledge != nil && a.issue == nil {
		acknowledge()
	}
	if name == "remind_self" && a.issue == nil {
		a.notify("reminders", Item{"pending": m.Reminders})
	}
	a.notify("tool_end", data.With(info))
	return a.issue
}

func (a *Agent) viewImage(args Item) (Item, string) {
	path := args.String("path")
	if strings.TrimSpace(path) == "" || len(args.Without("path", "detail")) != 0 {
		return nil, "view_image: expected a local image path and optional detail"
	}
	detail := args.String("detail")
	if _, ok := args["detail"]; ok && detail != "high" && detail != "original" {
		return nil, "view_image: detail must be high or original"
	}
	image, err := model.ViewImage(a.Config, a.Session.Path, path, detail)
	if err != nil {
		return nil, "view_image: " + err.Error()
	}
	return image, "Viewed image: " + path
}

type bashJob struct {
	command, path string
	seconds       int
}

func (a *Agent) prepareBash(args Item, k int, suffix string) (bashJob, string) {
	command, ok := args["command"].(string)
	if !ok {
		return bashJob{}, "bash: missing or invalid argument(s) command; nothing was run. Received: " + obj.Clip(obj.Spaced(args), 500)
	}
	seconds, problem := timeout(args, a.Config.BashTimeout)
	if problem != "" {
		return bashJob{}, problem
	}
	file := fmt.Sprintf("t%03d_c%d%s.txt", a.Session.State.Turn, k, suffix)
	path := a.Session.File(filepath.Join("log", "outputs", file))
	// Older sessions can have logs ahead of their last saved turn number.
	if files.Exists(path) {
		path = strings.TrimSuffix(path, ".txt") + "-" + files.ID(4) + ".txt"
	}
	return bashJob{command, path, seconds}, ""
}

// A job never writes to the agent, session history or listener. Only the
// Submit goroutine accounts for commands and publishes their results.
func (j bashJob) run(ctx context.Context, c config.Config, s session.Session) Item {
	if why := shell.Hook(ctx, "pre_bash", c.Dir, s.ID, Item{"command": j.command}); why != "" {
		return Item{"result": "bash: blocked by hook: " + why}
	}
	r, err := shell.Run(ctx, c, s.Path, j.command, j.path, j.seconds)
	if err != nil {
		return Item{"result": fmt.Sprintf("bash: the tool call failed (%s)", err)}
	}
	shell.Hook(ctx, "post_bash", c.Dir, s.ID, Item{"command": j.command, "exit_code": r.Code, "duration_s": math.Round(r.Duration.Seconds()*1000) / 1000})
	return Item{
		"result": r.Text, "exit_code": r.Code, "killed": r.Killed,
		"duration_s": math.Round(r.Duration.Seconds()*10) / 10, "chars": r.Chars, "output": j.path,
	}
}
