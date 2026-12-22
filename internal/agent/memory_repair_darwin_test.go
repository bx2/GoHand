package agent

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repairPlan() []memoryTrial {
	rng := rand.New(rand.NewPCG(46, 1))
	var plan []memoryTrial
	for _, task := range []string{"practice1", "practice2", "dream", "recall-nulljob", "recall-nullidle"} {
		var block []memoryTrial
		for _, seed := range []string{"solo", "auto"} {
			initial := "dream-" + seed + "-dream"
			source := func(stage string) string { return stage + "-solo-" + seed + "-learn" }
			switch task {
			case "practice1", "practice2", "dream":
				prior := map[string]string{"practice1": initial, "practice2": source("practice1"), "dream": source("practice2")}
				block = append(block, memoryTrial{task, "solo", seed + "-learn", prior[task]})
			default:
				for _, v := range []struct{ name, from string }{{"original", initial}, {"working", source("practice2")}, {"reflected", source("dream")}} {
					block = append(block, memoryTrial{task, "solo", seed + "-" + v.name, v.from})
				}
			}
		}
		rng.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		plan = append(plan, block...)
	}
	return plan
}

func repairTasks(t *testing.T) map[string]memoryTask {
	t.Helper()
	tasks := map[string]memoryTask{}
	for _, spec := range []struct {
		stage, task, mode string
		null              bool
	}{
		{"practice1", "settings", "single", true}, {"practice2", "settings", "unified", false},
		{"recall-nulljob", "ttfp", "actor", true}, {"recall-nullidle", "ttfp", "unified", true},
	} {
		q := traceTask(t, spec.stage, "actors", spec.task, spec.mode, false)
		q.request = recallRequest
		if bytes.Contains(q.trace, []byte(`"workers":null`)) != spec.null {
			t.Fatal("wrong roster", spec.stage)
		}
		tasks[q.name] = q
	}
	return tasks
}

func TestMemoryRepair(t *testing.T) {
	mode := os.Getenv("GOHAND_MEMORY_REPAIR")
	if mode != "check" && mode != "chatgpt" {
		t.Skip("opt-in repeated reflection on saved procedures")
	}
	if !t.Run("isolation", studyCheck) {
		t.FailNow()
	}
	tasks := repairTasks(t)
	history := map[string]experience{}
	saved := savedMemoryRows(t, "study")
	for _, id := range []string{"dream-solo-dream", "dream-auto-dream"} {
		notes := savedDream(t, id)
		if digest(notes) != saved[id].Get("snapshot")["after"] {
			t.Fatal("different starting memory", id)
		}
		history[id] = experience{Notes: notes}
	}
	if mode == "check" {
		return
	}
	dest := os.Getenv("GOHAND_MEMORY_OUT")
	if !filepath.IsAbs(dest) {
		t.Fatal("choose a new absolute directory")
	}
	mustStudy(t, os.Mkdir(dest, 0700))
	out, err := os.OpenFile(filepath.Join(dest, "repair.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	mustStudy(t, err)
	defer out.Close()
	for i, r := range repairPlan() {
		t.Logf("%02d: %s", i+1, r.id())
		if !t.Run(fmt.Sprintf("run%02d", i+1), func(t *testing.T) {
			prev, ok := history[r.source]
			if !ok {
				t.Fatal("missing prior experience", r.source)
			}
			row, next := runMemoryTrial(t, r, tasks[r.task], replayTask{}, "", replayToken(t), prev)
			row["helper_changed"] = !bytes.Equal(prev.Notes["audit.py"], next.Notes["audit.py"])
			if r.practice() || r.task == "dream" {
				history[r.id()] = next
				saveStudy(t, filepath.Join(dest, r.id()+".json"), next)
			}
			writeMemoryResult(t, out, r, row)
		}) {
			return
		}
	}
}

func TestSavedMemoryRepairPlan(t *testing.T) {
	tasks := repairTasks(t)
	traces := map[string]bool{}
	for name, q := range tasks {
		if traces[string(q.trace)] || q.request != recallRequest || len(q.want) != 9 {
			t.Fatal(name)
		}
		traces[string(q.trace)] = true
	}
	if tasks["recall-nulljob"].want["handoffs"] != 1 || tasks["recall-nullidle"].want["job_ms"] != 0 {
		t.Fatal("lost job contrast")
	}
	seen := map[string]bool{"dream-solo-dream": true, "dream-auto-dream": true}
	for _, r := range repairPlan() {
		if !seen[r.source] || seen[r.id()] || strings.HasPrefix(r.source, "recall-") || !r.folder() || r.runner() != "solo" {
			t.Fatal(r)
		}
		seen[r.id()] = true
	}
	if len(seen) != 20 {
		t.Fatal(len(seen))
	}
}

func TestSavedMemoryRepairSnapshots(t *testing.T) {
	records := savedMemoryRows(t, "repair")
	for _, seed := range []string{"solo", "auto"} {
		original := savedDream(t, "dream-"+seed+"-dream")
		first := "practice1-solo-" + seed + "-learn"
		second := "practice2-solo-" + seed + "-learn"
		reflection := "dream-solo-" + seed + "-learn"
		working := savedDream(t, second)
		reflected := savedDream(t, reflection)
		repaired := bytes.Replace(original["audit.py"], []byte("for w in d['workers']"), []byte("for w in (d['workers'] or [])"), 1)
		if bytes.Equal(repaired, original["audit.py"]) || !bytes.Equal(working["audit.py"], repaired) {
			t.Fatal("unexpected repair", seed)
		}
		reflected["audit.py"] = repaired
		firstNotes := working
		if seed == "solo" {
			firstNotes = memoryNotes{"MEMORY.md": original["MEMORY.md"], "audit.py": repaired}
		}
		for id, notes := range map[string]memoryNotes{first: firstNotes, second: working, reflection: reflected} {
			if records[id].Get("snapshot")["after"] != digest(notes) || records[id].Bool("helper_changed") != (id == first) {
				t.Fatal("unmatched repair", id)
			}
		}
	}
}
