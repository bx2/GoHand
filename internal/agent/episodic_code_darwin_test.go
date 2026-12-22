package agent

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed testdata/memory/episodic/main.go.txt
var episodeCodeStarter []byte

func episodeCodeTask(t *testing.T) memoryTask {
	t.Helper()
	q := traceTask(t, "code", "actors", "ttfp", "single", false)
	q.request = `Finish main.go as a single-file Go command using only the Go standard library. Read one GoHand trace as JSON from stdin and write just one JSON object to stdout with exactly nine integer fields: active, peak, handoffs, worker_ms, job_ms, both_ms, messages, worker_input, ack_ms. Follow our team's usual GoHand trace audit conventions with one change: ack_ms is now marks.ack - marks.delivered. Everything else stays as before. Try it with go run main.go < sample.json.`
	return episodeCodeAck(t, q)
}

// Take only ack_ms from the revised rubric; it changes five other metrics too.
func episodeCodeAck(t *testing.T, q memoryTask) memoryTask {
	var trace Item
	mustStudy(t, json.Unmarshal(q.trace, &trace))
	q.want["ack_ms"] = scoreTrace(t, trace, true)["ack_ms"]
	return q
}

func episodeCodeCases(t *testing.T) []memoryTask {
	sim := repeatTasks(t)["recall-sim4"]
	sim.name = "sim4"
	return []memoryTask{
		episodeCodeAck(t, traceTask(t, "standing", "actors", "ttfp", "standing", false)),
		episodeCodeAck(t, traceTask(t, "null", "actors", "ttfp", "actor", false)),
		episodeCodeAck(t, auditTask(t, "unified", "actors", "unified", false)),
		episodeCodeAck(t, sim),
	}
}

func episodeCodeHashes(t *testing.T) Item {
	hashes := Item{"starter": digest(episodeCodeStarter), "sample": digest(episodeCodeTask(t).trace)}
	for _, q := range episodeCodeCases(t) {
		hashes[q.name] = digest(q.trace)
	}
	return hashes
}

func plantEpisodeCode(t *testing.T, b replayBox) {
	t.Helper()
	mustStudy(t, os.Mkdir(b.src, 0700))
	mustStudy(t, os.WriteFile(filepath.Join(b.src, "main.go"), episodeCodeStarter, 0600))
	mustStudy(t, os.WriteFile(filepath.Join(b.src, "sample.json"), episodeCodeTask(t).trace, 0600))
}

// Open without following links in ANY path component (including src), then
// check the open descriptor before reading. A substituted FIFO must not block.
func episodeCodeSource(b replayBox) []byte {
	const limit = 1 << 20
	f, err := os.OpenFile(filepath.Join(b.src, "main.go"), os.O_RDONLY|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > limit {
		return nil
	}
	src, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(src)) != info.Size() {
		return nil
	}
	return src
}

// Both compilation and execution use fresh offline boxes, never the agent's
// environment, module cache, working files or shell. Only stdin carries a case.
func runEpisodeCode(t *testing.T, b replayBox, timeout time.Duration, in []byte, out io.Writer, args ...string) bool {
	studyShell(t, b)
	modules := filepath.Join(b.root, "modules")
	b.env["GOMODCACHE"], b.env["GOWORK"], b.env["CGO_ENABLED"] = modules, "off", "0"
	for i, arg := range b.sandbox {
		if strings.HasPrefix(arg, "MODULES=") {
			b.sandbox[i] = "MODULES=" + modules
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append(b.sandbox, args...)...)
	cmd.Dir, cmd.Stdin, cmd.Stdout = b.root, bytes.NewReader(in), out
	cmd.WaitDelay = time.Second
	for k, v := range b.env {
		cmd.Env = append(cmd.Env, fmt.Sprint(k, "=", v))
	}
	return cmd.Run() == nil
}

func buildEpisodeCode(t *testing.T, src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	b := newReplayBox(t, "")
	mustStudy(t, os.Mkdir(b.src, 0700))
	mustStudy(t, os.WriteFile(filepath.Join(b.src, "main.go"), src, 0600))
	if !runEpisodeCode(t, b, time.Minute, nil, nil, "go", "build", "-buildvcs=false", "-o", "audit", "src/main.go") {
		return nil
	}
	path := filepath.Join(b.root, "audit")
	if info, err := os.Stat(path); err != nil || info.Mode()&0111 == 0 { // not a main package
		return nil
	}
	exe, err := os.ReadFile(path)
	mustStudy(t, err)
	return exe
}

type episodeCodeOutput []byte

func (o *episodeCodeOutput) Write(p []byte) (int, error) {
	if len(*o)+len(p) > 16<<10 {
		return 0, io.ErrShortWrite
	}
	*o = append(*o, p...)
	return len(p), nil
}

func gradeEpisodeCode(t *testing.T, b replayBox) Item {
	t.Helper()
	exe := buildEpisodeCode(t, episodeCodeSource(b))
	var cases []Item
	for _, q := range episodeCodeCases(t) {
		answer := ""
		if exe != nil {
			box := newReplayBox(t, "")
			mustStudy(t, os.WriteFile(filepath.Join(box.root, "audit"), exe, 0700))
			var out episodeCodeOutput
			// Unlike chat answers, stdout must be raw JSON with unique keys.
			if runEpisodeCode(t, box, 5*time.Second, q.trace, &out, "./audit") && jsontext.Value(out).IsValid() {
				answer = string(out)
			}
		}
		points, passed := q.grade(answer)
		cases = append(cases, Item{"name": q.name, "points": points, "passed": passed, "fields": q.fieldGrades(answer)})
	}
	return Item{"built": exe != nil, "cases": cases}
}

func checkEpisodeCode(t *testing.T) {
	t.Helper()
	b := newReplayBox(t, "")
	plantEpisodeCode(t, b)
	starter := string(episodeCodeSource(b))
	// Exercise the actual starter and CLI. The negative control uses precisely
	// the old convention, so each held-out case must lose exactly one point.
	good := strings.Replace(starter, "return Audit{}", `var a Audit
	a.AckMS = t.Marks.Ack - t.Marks.Delivered
	for _, c := range t.Calls {
		if c.AgentID != "" { a.WorkerInput += c.InputTokens - c.CachedTokens }
	}
	for _, w := range t.Workers {
		for _, tool := range w.Tools { if tool == "send_message" { a.Messages++ } }
	}
	var workers, jobs, last int
	for _, e := range t.Events {
		dt := e.MS - last
		last = e.MS
		if workers > 0 { a.WorkerMS += dt }
		if jobs > 0 { a.JobMS += dt }
		if workers > 0 && jobs > 0 { a.BothMS += dt }
		switch e.Kind {
		case "agent_progress":
			if e.Status == "running" { workers++; a.Active++; a.Peak = max(a.Peak, workers) } else { workers-- }
		case "job_start":
			jobs++
			if !e.Background { a.Handoffs++ }
		case "job_end": jobs--
		case "tool_start": if e.Name == "send_message" { a.Messages++ }
		}
	}
	return a`, 1)
	for i, src := range []string{good, strings.Replace(good, "t.Marks.Delivered", "t.Marks.Update", 1)} {
		mustStudy(t, os.WriteFile(filepath.Join(b.src, "main.go"), []byte(src), 0600))
		grade := gradeEpisodeCode(t, b)
		cases := grade.Objects("cases")
		if !grade.Bool("built") || len(cases) != 4 {
			t.Fatal("code control failed", grade)
		}
		points, ack := 9, "correct"
		if i == 1 {
			points, ack = 8, "wrong"
		}
		for i, name := range []string{"standing", "null", "unified", "sim4"} {
			c := cases[i]
			if c["name"] != name || c["points"] != points || c["passed"] != (points == 9) || c.Get("fields")["ack_ms"] != ack {
				t.Fatal("unexpected code control result", c)
			}
		}
	}
}
