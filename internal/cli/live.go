package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/shell"
)

func (u *app) currentTool() Item {
	if u.toolPos <= 0 || u.toolPos > len(u.log) {
		return nil
	}
	return u.log[u.toolPos-1]
}

// A root job reserves a UI-only result slot at handoff. Its worker may
// finish before the foreground queue drains, or after the turn ends.
type liveJob struct {
	pos                     int
	call, receipt, finished Item
	owner, tail             string
}

func (u *app) job(id string) *liveJob {
	if u.jobData == nil {
		u.jobData = make(map[string]*liveJob)
	}
	if u.jobData[id] == nil {
		u.jobData[id] = &liveJob{}
	}
	return u.jobData[id]
}

func (u *app) jobEvent(kind string, d Item) {
	id := d.String("job_id")
	j := u.job(id)
	if kind == "job_start" {
		j.owner = d.String("agent_id")
		u.jobs = append(u.jobs, id)
		if j.owner == "root" && u.currentTool() != nil {
			j.pos, j.call = u.toolPos-1, u.currentTool()
			j.receipt = Item{"type": "tool_result", "id": j.call.String("id"), "name": j.call.String("name"), "job_id": id}
			u.log = append(u.log, j.receipt)
			u.toolPos = 0
			u.running, u.output, u.tail = "", "", ""
			u.activity = "Thinking"
		}
		if j.finished == nil {
			return
		}
	} else {
		j.finished = d
		// Only root starts travel separately from completions.
		if d["agent_id"] == "root" && j.owner == "" {
			return
		}
	}
	if i := slices.Index(u.jobs, id); i >= 0 {
		u.jobs = slices.Delete(u.jobs, i, i+1)
	}
	if len(u.jobs) == 0 {
		u.jobView = disclosure{row: -1}
	}
	if j.receipt != nil {
		delete(j.receipt, "job_id")
		j.receipt["result"] = j.finished["result"]
		j.receipt["results"] = j.finished["results"]
		u.layoutCache = layoutCache{}
	}
	delete(u.jobData, id)
}

const jobRows = 5

func (u *app) refreshJobs() bool {
	if u.expanded == u.jobView.toggled {
		return false
	}
	changed := false
	for _, id := range u.jobs[:min(jobRows, len(u.jobs))] {
		j := u.jobData[id]
		if j == nil || j.call.String("output") == "" {
			continue
		}
		tail := strings.TrimPrefix(readTail(j.call.String("output")), "$ "+j.call.Get("args").String("command")+"\n")
		if j.tail != tail {
			j.tail = tail
			changed = true
		}
	}
	return changed
}

func (u *app) detailLine(line string) string {
	return ansi.Truncate(rule+" │  "+dim+strings.Join(strings.Fields(text(line)), " "), u.screen.Width, "…")
}

func (u *app) jobDetails() []string {
	var rows []string
	for i, id := range u.jobs {
		if i == jobRows-1 && len(u.jobs) > jobRows {
			rows = append(rows, u.detailLine(fmt.Sprintf("+%d more running", len(u.jobs)-i)))
			break
		}
		line := "job " + id
		if j := u.jobData[id]; j != nil {
			if j.owner != "" && j.owner != "root" {
				line += " · Agent " + j.owner
			}
			args := j.call.Get("args")
			if cmd := args.String("command"); cmd != "" {
				line += " · $ " + cmd
			}
			for _, c := range args.Objects("commands") {
				line += " · $ " + c.String("command")
			}
		}
		if j := u.jobData[id]; len(u.jobs) > 1 && j != nil && j.tail != "" {
			lines := strings.Split(strings.TrimSpace(j.tail), "\n")
			line += " · " + lines[len(lines)-1]
		}
		rows = append(rows, u.detailLine(line))
	}
	if len(u.jobs) == 1 {
		if j := u.jobData[u.jobs[0]]; j != nil && strings.TrimSpace(j.tail) != "" {
			lines := strings.Split(strings.TrimSpace(j.tail), "\n")
			for _, line := range lines[max(0, len(lines)-jobRows+1):] {
				rows = append(rows, u.detailLine(line))
			}
		}
	}
	return rows
}

func (u *app) parallelDetails(call Item) []string {
	var rows []string
	results := call.Objects("progress")
	for i, c := range call.Get("args").Objects("commands") {
		state, body := "running", ""
		if i < len(results) && results[i] != nil {
			var ok bool
			body, state, ok = shell.Parts(results[i].String("result"))
			if ok {
				state = "exit 0 · " + state
			}
		}
		line := "$ " + c.String("command") + " · " + state
		if body != "" {
			line += " · " + body
		}
		rows = append(rows, u.detailLine(line))
	}
	return rows
}
