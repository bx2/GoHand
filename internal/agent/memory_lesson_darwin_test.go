package agent

import (
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

func lessonPlan() []memoryTrial {
	rng := rand.New(rand.NewPCG(45, 1))
	var plan []memoryTrial
	for _, task := range []string{"recall1", "recall2"} {
		var block []memoryTrial
		for topic, source := range []string{"dream", "both"} {
			for _, version := range []string{"definitions", "incident", "full"} {
				name := []string{"timing", "input"}[topic] + "-" + version
				block = append(block, memoryTrial{task, "requested", name, "dream-requested-" + source})
			}
		}
		rng.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		plan = append(plan, block...)
	}
	return plan
}

func lessonNotes(t *testing.T, r memoryTrial, notes memoryNotes) memoryNotes {
	t.Helper()
	name := "MEMORY.md"
	parts := strings.SplitN(string(notes[name]), "\n\n", 3)
	if len(notes) != 1 || len(parts) != 3 || !strings.HasPrefix(parts[1], "Both practice audits scored 9/9,") {
		t.Fatal("unexpected coordination note")
	}
	topic, version, _ := strings.Cut(r.memory, "-")
	split, definition := " When delegating,", ""
	if topic == "timing" {
		split = " If a subagent is requested,"
		definition = "For update-to-ack latency compute `marks['ack'] - marks['update']` directly."
	}
	incident, _, ok := strings.Cut(parts[1], split)
	if !ok || !strings.Contains(incident, definition) {
		t.Fatal("missing boundary in coordination note")
	}
	switch version {
	case "full":
		return notes
	case "incident":
		parts[1] = incident
	case "definitions":
		if definition == "" {
			parts = []string{parts[0], parts[2]}
		} else {
			parts[1] = definition
		}
	default:
		t.Fatal("unknown lesson version")
	}
	return memoryNotes{name: []byte(strings.Join(parts, "\n\n"))}
}

func TestMemoryLesson(t *testing.T) {
	mode := os.Getenv("GOHAND_MEMORY_LESSON")
	if mode != "check" && mode != "chatgpt" {
		t.Skip("opt-in comparison of two saved coordination lessons")
	}
	if !t.Run("isolation", studyCheck) {
		t.FailNow()
	}
	plan := lessonPlan()
	src := map[string]experience{}
	for _, r := range plan {
		src[r.source] = experience{Notes: savedDream(t, r.source)}
	}
	tasks := map[string]memoryTask{"recall1": auditTask(t, "recall1", "pair", "lines", false), "recall2": auditTask(t, "recall2", "pair", "standing", false)}
	runFollowup(t, mode, "lesson.jsonl", plan, src, tasks)
}

func TestSavedMemoryLesson(t *testing.T) {
	seen := map[string]bool{}
	rows := savedMemoryRows(t, "study")
	for _, r := range lessonPlan() {
		parent := savedDream(t, r.source)
		changed := lessonNotes(t, r, parent)
		body := string(changed["MEMORY.md"])
		_, version, _ := strings.Cut(r.memory, "-")
		full := version == "full"
		if seen[r.id()] || (digest(changed) == rows[r.source].Get("snapshot")["after"]) != full || strings.Contains(body, "Both practice audits") != (version != "definitions") || strings.Contains(body, "ask for") != full || !strings.Contains(body, "['ack'] - ") || !strings.Contains(body, "['cached_tokens']") {
			t.Fatal("wrong contrast", r.id())
		}
		seen[r.id()] = true
	}
	if len(seen) != 12 {
		t.Fatal(len(seen))
	}
}
