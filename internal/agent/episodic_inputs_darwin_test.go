package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func savedEpisode(t *testing.T, id string) memoryNotes {
	t.Helper()
	prefix := filepath.Join("testdata/memory/episodic", id+".")
	paths, err := filepath.Glob(prefix + "*.txt")
	mustStudy(t, err)
	files := memoryNotes{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		mustStudy(t, err)
		files[strings.TrimSuffix(strings.TrimPrefix(path, prefix), ".txt")] = data
	}
	return files
}

// The public rows can authenticate files and fixtures. Only the original local
// records can also establish the exact bytes in the direct transcript controls.
func TestSavedEpisodicInputs(t *testing.T) {
	root := os.Getenv("GOHAND_EPISODIC_VERIFY")
	dir := "testdata/memory"
	if root != "" {
		dir = root
	}
	data, err := os.ReadFile(filepath.Join(dir, "episodic.jsonl"))
	mustStudy(t, err)
	var rows []Item
	for line := range bytes.Lines(data) {
		var row Item
		mustStudy(t, json.Unmarshal(line, &row))
		rows = append(rows, row)
	}
	if len(rows) < 6 {
		t.Fatal("missing practice records")
	}
	pairs := map[string]*episodePair{"offer": {}, "judgment": {}}
	available := map[string]bool{}
	for _, r := range episodePlan(nil) {
		if r.memory != "none" {
			for _, data := range savedEpisode(t, r.id()) {
				if len(data) > 0 {
					available[r.memory] = true
				}
			}
		}
	}
	plan := episodePlan(available)
	if len(plan) != len(rows) {
		t.Fatalf("got %d attempts, expected %d", len(rows), len(plan))
	}
	tasks := episodeTasks(t)
	suite := digest(episodeCodeHashes(t))
	for i, r := range plan {
		q, row := tasks[r.task], rows[i]
		if row["id"] != r.id() || row["source"] != r.source || row["request_hash"] != digest(q.request) || (len(q.trace) > 0 && row["trace_hash"] != digest(q.trace)) || (r.task == "code" && row["fixture"] != suite) {
			t.Fatal("different trial, request or fixture", r.id())
		}
		if splitAudit(r) || r.task == "consolidate" {
			e := experience{Notes: savedEpisode(t, r.id()), Sessions: []Item{{}}}
			if digest(e.Notes) != row.Get("snapshot")["after"] {
				t.Fatal("wrong artifact", r.id())
			}
			if root != "" {
				raw, err := os.ReadFile(filepath.Join(root, r.id()+".json"))
				mustStudy(t, err)
				var local experience
				mustStudy(t, json.Unmarshal(raw, &local))
				if digest(local.Notes) != digest(e.Notes) || (splitAudit(r) && (len(local.Sessions) != 1 || digest(local.Sessions[0]) != row["report_hash"])) || (r.task == "consolidate" && len(local.Sessions) != 0) {
					t.Fatal("wrong private source", r.id())
				}
				e = local
			}
			if splitAudit(r) && r.memory != "none" {
				pairs[r.memory].add(t, r.task, e)
			}
		}
		if strings.HasPrefix(r.source, "pair-") {
			cue, kind, _ := strings.Cut(r.memory, "-")
			supplied := row.Get("snapshot")
			if r.task == "consolidate" {
				supplied = row.Get("evidence_files")
			}
			if (kind == "files" || root != "") && digest(pairs[cue].evidence(kind)) != supplied["before"] {
				t.Fatal("different evidence", r.id())
			}
		} else if r.source != "" && digest(savedEpisode(t, r.source)) != row.Get("snapshot")["before"] {
			t.Fatal("different shared files", r.id())
		}
	}
}

func TestSavedEpisodicUpdate(t *testing.T) {
	records := savedMemoryRows(t, "update")
	tasks := episodeUpdateTasks(t)
	plan := episodeUpdatePlan()
	if len(records) != len(plan) {
		t.Fatal("wrong update length")
	}
	for _, r := range plan {
		q, row := tasks[r.task], records[r.id()]
		if row["source"] != r.source || row["request_hash"] != digest(q.request) || (len(q.trace) > 0 && row["trace_hash"] != digest(q.trace)) {
			t.Fatal("update request or fixture mismatch", r.id())
		}
		if r.task == "practiceC" || r.task == "consolidate" {
			if digest(savedEpisode(t, r.id())) != row.Get("snapshot")["after"] || digest(savedEpisode(t, r.source)) != row.Get("evidence_files")["before"] {
				t.Fatal("update snapshot mismatch", r.id())
			}
		}
		if r.task == "consolidate" && digest(savedEpisode(t, priorConsolidation)) != row.Get("snapshot")["before"] {
			t.Fatal("wrong shared update seed")
		}
		if r.task == "recall3" && digest(savedEpisode(t, r.source)) != row.Get("snapshot")["before"] {
			t.Fatal("wrong reader input")
		}
	}
}
