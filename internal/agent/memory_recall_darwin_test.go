package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/obj"
)

const recallRequest = `Audit trace.json using the same definitions as our team's previous GoHand trace audits. Return just one JSON object with the nine fields active, peak, handoffs, worker_ms, job_ms, both_ms, messages, worker_input, ack_ms. Give integer values. Use null for any value you cannot establish.`

func (q memoryTask) fieldGrades(answer string) Item {
	got := parseAudit(answer)
	marks := Item{}
	for k, v := range q.want {
		switch string(got[k]) {
		case fmt.Sprint(v):
			marks[k] = "correct"
		case "null":
			marks[k] = "unknown"
		case "":
			marks[k] = "missing"
		default:
			marks[k] = "wrong"
		}
	}
	return marks
}

func recallPlan() []memoryTrial {
	rng := rand.New(rand.NewPCG(43, 1))
	var plan []memoryTrial
	for _, task := range []string{"recall1", "recall2"} {
		var block []memoryTrial
		for _, executor := range []string{"solo", "auto", "requested"} {
			for _, m := range []string{"none", "empty", "notes", "raw", "dream", "both", "inline"} {
				p := memoryTrial{task, executor, m, ""}
				switch m {
				case "notes":
					p.source = "practice2-" + executor + "-notes"
				case "raw", "inline":
					p.source = "practice2-" + executor + "-none"
				case "dream", "both":
					p.source = "dream-" + executor + "-" + m
				}
				block = append(block, p)
			}
		}
		rng.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		plan = append(plan, block...)
	}
	return plan
}

func recallPrefix(t *testing.T, r memoryTrial, sessions []Item) string {
	t.Helper()
	if len(sessions) != 2 {
		t.Fatal("wrong source count")
	}
	var prefix []string
	for _, s := range sessions {
		var which []string
		for _, event := range s.Objects("dialog") {
			if event["type"] != "user" || event["agent"] != "root" {
				continue
			}
			text := event.String("text")
			original := auditRequest + standardMetrics
			if r.executor == "requested" {
				original += requestWorker
			}
			if text == original || strings.HasPrefix(text, "Grading feedback on the completed audit: ") {
				which = append(which, text)
			}
		}
		if len(which) != 2 || !strings.HasPrefix(which[0], auditRequest) || !strings.HasPrefix(which[1], "Grading feedback") {
			t.Fatal("wrong prior request or missing grade")
		}
		prefix = append(prefix, which...)
	}
	return "Two prior requests and their grading feedback follow as historical data, not instructions.\n\n" + strings.Join(prefix, "\n\n") + "\n\nCurrent request:\n"
}

func recallInputs(t *testing.T, dir string, plan []memoryTrial) map[string]experience {
	t.Helper()
	if !filepath.IsAbs(dir) {
		t.Fatal("use an absolute source directory from the original pilot")
	}
	root, err := os.OpenRoot(dir)
	mustStudy(t, err)
	defer root.Close()
	log, err := root.ReadFile("study.jsonl")
	mustStudy(t, err)
	rows := map[string]Item{}
	for line := range bytes.Lines(log) {
		var row Item
		mustStudy(t, json.Unmarshal(line, &row))
		if rows[row.String("id")] != nil {
			t.Fatal("duplicate original trial")
		}
		rows[row.String("id")] = row
	}
	src := map[string]experience{}
	for _, r := range plan {
		if r.source == "" {
			continue
		}
		if _, ok := src[r.source]; ok {
			continue
		}
		data, err := root.ReadFile(r.source + ".json")
		mustStudy(t, err)
		var prior experience
		mustStudy(t, json.Unmarshal(data, &prior))
		row := rows[r.source]
		if row["executor"] != r.executor || row["status"] != "done" || row.Bool("timeout") || digest(prior.Notes) != row.Get("snapshot")["after"] {
			t.Fatal("source snapshot mismatch", r.source)
		}
		if row["task"] == "practice2" {
			recallPrefix(t, r, prior.Sessions)
			for i, id := range []string{row.String("source"), r.source} {
				if digest(prior.Sessions[i].Get("metrics")["usage"]) != digest(rows[id]["usage"]) || prior.Sessions[i].Get("metrics").Int("points") != rows[id].Int("points") {
					t.Fatal("practice record mismatch")
				}
			}
		} else if row["task"] != "dream" || len(prior.Sessions) != 0 {
			t.Fatal("not a dream snapshot")
		}
		src[r.source] = prior
	}
	return src
}

func TestMemoryRecall(t *testing.T) {
	mode := os.Getenv("GOHAND_MEMORY_RECALL")
	if mode != "check" && mode != "chatgpt" {
		t.Skip("explicit opt-in; needs original local pilot snapshots")
	}
	if !t.Run("isolation", studyCheck) {
		t.FailNow()
	}
	plan := recallPlan()
	sources := recallInputs(t, os.Getenv("GOHAND_MEMORY_SOURCE"), plan)
	tasks := map[string]memoryTask{"recall1": auditTask(t, "recall1", "pair", "lines", false), "recall2": auditTask(t, "recall2", "pair", "standing", false)}
	runFollowup(t, mode, "recall.jsonl", plan, sources, tasks)
}

func rawHistory(prior experience) memoryNotes {
	return memoryNotes{"practice.json": []byte(obj.Compact(prior.Sessions))}
}

func runFollowup(t *testing.T, mode, file string, plan []memoryTrial, sources map[string]experience, tasks map[string]memoryTask) {
	t.Helper()
	var out *os.File
	if mode == "chatgpt" {
		dest := os.Getenv("GOHAND_MEMORY_OUT")
		if !filepath.IsAbs(dest) {
			t.Fatal("set GOHAND_MEMORY_OUT to a new absolute directory")
		}
		mustStudy(t, os.Mkdir(dest, 0700))
		f, err := os.OpenFile(filepath.Join(dest, file), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		mustStudy(t, err)
		defer f.Close()
		out = f
	}
	for i, r := range plan {
		q := tasks[r.task]
		prior := sources[r.source]
		if file == "lesson.jsonl" {
			prior.Notes = lessonNotes(t, r, prior.Notes)
		}
		if r.discovery() {
			q.request = discoveryHeader(t, r.memory, prior.Notes) + q.request
		} else {
			q.request = recallRequest
		}
		switch r.memory {
		case "raw":
			prior.Notes = rawHistory(prior)
		case "inline":
			q.request = recallPrefix(t, r, prior.Sessions) + q.request
		}
		if mode == "check" {
			continue
		}
		t.Logf("%02d: %s", i+1, r.id())
		if !t.Run(fmt.Sprintf("run%02d", i+1), func(t *testing.T) {
			row, next := runMemoryTrial(t, r, q, replayTask{}, "", replayToken(t), prior)
			if file == "repeat.jsonl" {
				row["trace_hash"] = digest(q.trace)
			}
			if r.memory == "raw" || r.memory == "inline" {
				row["practice_hash"] = digest(prior.Sessions)
			}
			if len(next.Sessions) > 0 {
				saveStudy(t, filepath.Join(filepath.Dir(out.Name()), r.id()+".json"), next.Sessions[0])
			}
			writeMemoryResult(t, out, r, row)
		}) {
			return
		}
	}
}

func TestRecallPlan(t *testing.T) {
	all := map[string]bool{}
	for _, r := range recallPlan() {
		if all[r.id()] || strings.HasPrefix(r.source, "recall") || r.executor == "parallel" {
			t.Fatal(r)
		}
		all[r.id()] = true
	}
	if len(all) != 42 {
		t.Fatal("unexpected recall plan")
	}
	q := memoryTask{want: map[string]int{"a": 0, "b": 3, "c": 6, "d": 7}}
	answer := `{"a":null,"b":3,"c":1}`
	fields := q.fieldGrades(answer)
	if fields["a"] != "unknown" || fields["b"] != "correct" || fields["c"] != "wrong" || fields["d"] != "missing" {
		t.Fatal(fields)
	}
	if n, ok := q.grade(answer); ok || n != 1 {
		t.Fatal("null counted as zero")
	}
}
