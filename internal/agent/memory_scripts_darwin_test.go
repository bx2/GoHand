package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run only these reviewed artifacts, never arbitrary scripts from a live memory store.
func TestMemoryScripts(t *testing.T) {
	if os.Getenv("GOHAND_MEMORY_STUDY") != "check" {
		t.Skip("opt-in offline macOS sandbox")
	}
	base := "testdata/memory/artifacts"
	raw, err := os.ReadFile(filepath.Join(base, "scores.json"))
	mustStudy(t, err)
	var scripts []Item
	mustStudy(t, json.Unmarshal(raw, &scripts))
	if len(scripts) != 6 {
		t.Fatal("wrong artifact count")
	}
	pair, err := os.ReadFile("testdata/replay/pair.jsonl")
	mustStudy(t, err)
	if fmt.Sprintf("%x", sha256.Sum256(pair)) != "f03e6f49ffe030411216f3c22e7393a91e2a5b6750856a4da058e6ad8c587ebc" {
		t.Fatal("different evaluation traces")
	}
	actors, err := os.ReadFile("testdata/replay/actors.jsonl")
	mustStudy(t, err)
	if fmt.Sprintf("%x", sha256.Sum256(actors)) != "024a0b4bad1b0a4f07ea7ed7cf6febc3d3093a872200b8def3a52c65269dfca9" {
		t.Fatal("different robustness traces")
	}
	drift := auditTask(t, "drift", "pair", "standing", true)
	seen := map[string]bool{}
	for _, script := range scripts {
		name := script.String("source")
		if !filepath.IsLocal(name) || seen[name] {
			t.Fatal("invalid or duplicate artifact")
		}
		seen[name] = true
		code, err := os.ReadFile(filepath.Join(base, name+".py.txt"))
		mustStudy(t, err)
		if fmt.Sprintf("%x", sha256.Sum256(code)) != script["sha256"] {
			t.Fatal("unrecognized artifact", name)
		}
		for _, q := range []memoryTask{auditTask(t, "lines", "pair", "lines", false), auditTask(t, "standing", "pair", "standing", false)} {
			t.Run(name+"-"+q.name, func(t *testing.T) {
				stdout, err := runSavedScript(t, code, q.trace)
				mustStudy(t, err)
				if n, ok := q.grade(string(stdout)); !ok || n != script.Int(q.name) {
					t.Fatal("standard score", n)
				}
				if q.name == "standing" {
					if n, ok := drift.grade(string(stdout)); ok || n != script.Int("drift") {
						t.Fatal("changed score", n)
					}
				}
			})
		}
		for _, q := range robustnessTasks(t) {
			t.Run(name+"-"+q.name, func(t *testing.T) {
				stdout, err := runSavedScript(t, code, q.trace)
				if bytes.Contains(q.trace, []byte(`"workers":null`)) {
					exit, ok := err.(*exec.ExitError)
					if !ok || !bytes.Contains(exit.Stderr, []byte("TypeError: 'NoneType' object is not iterable")) {
						t.Fatal("expected null-roster error", err)
					}
					return
				}
				mustStudy(t, err)
				if n, ok := q.grade(string(stdout)); !ok {
					t.Fatal("wrong roster score", n)
				}
			})
		}
	}
}

func runSavedScript(t *testing.T, code, trace []byte) ([]byte, error) {
	t.Helper()
	b := newReplayBox(t, "")
	studyShell(t, b)
	mustStudy(t, os.WriteFile(filepath.Join(b.root, "audit.py"), code, 0600))
	mustStudy(t, os.WriteFile(filepath.Join(b.root, "trace.json"), trace, 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append(b.sandbox, "/usr/bin/python3", "-I", "-B", "audit.py", "trace.json")...)
	cmd.Dir = b.root
	cmd.Env = []string{"HOME=" + b.root, "TMPDIR=" + b.root, "PATH=/usr/bin:/bin"}
	return cmd.Output()
}

func robustnessTasks(t *testing.T) []memoryTask {
	t.Helper()
	var tasks []memoryTask
	for _, mode := range []string{"single", "actor", "unified", "standing"} {
		tasks = append(tasks, traceTask(t, "ttfp-"+mode, "actors", "ttfp", mode, false))
	}
	for _, mode := range []string{"single", "unified"} {
		tasks = append(tasks, traceTask(t, "settings-"+mode, "actors", "settings", mode, false))
	}
	return tasks
}

func savedMemoryRows(t *testing.T, name string) map[string]Item {
	t.Helper()
	return memoryRows(t, filepath.Join("testdata/memory", name+".jsonl"))
}

func memoryRows(t *testing.T, path string) map[string]Item {
	t.Helper()
	data, err := os.ReadFile(path)
	mustStudy(t, err)
	rows := map[string]Item{}
	for line := range bytes.Lines(data) {
		var row Item
		mustStudy(t, json.Unmarshal(line, &row))
		id := row.String("id")
		if rows[id] != nil {
			t.Fatal("duplicate record", id)
		}
		rows[id] = row
	}
	return rows
}

func savedDream(t *testing.T, id string) memoryNotes {
	t.Helper()
	paths, err := filepath.Glob("testdata/memory/artifacts/" + id + ".*.txt")
	mustStudy(t, err)
	notes := memoryNotes{}
	for _, path := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), id+"."), ".txt")
		if name == "py" {
			name = "audit.py"
		}
		data, err := os.ReadFile(path)
		mustStudy(t, err)
		notes[name] = data
	}
	return notes
}

func TestSavedMemorySnapshots(t *testing.T) {
	records := savedMemoryRows(t, "study")
	for _, r := range memoryPlan() {
		if r.task != "dream" {
			continue
		}
		notes := savedDream(t, r.id())
		record := records[r.id()].Get("snapshot")
		if len(notes) == 0 || len(notes) != record.Int("files_out") || digest(notes) != record["after"] {
			t.Fatal("different memory snapshot", r.id())
		}
	}
}

func TestMemoryRepairedScripts(t *testing.T) {
	if os.Getenv("GOHAND_MEMORY_STUDY") != "check" {
		t.Skip("opt-in offline macOS sandbox")
	}
	tasks := append(robustnessTasks(t), memoryAudits(t)...)
	for _, script := range []struct{ seed, sha256 string }{
		{"solo", "d0de38a928b0a9b2ccd82eb33109e67c6c1c7095b45e6382764e8e859399bc80"},
		{"auto", "3f08ff19952df44fb7bfe8d67d211f5534b035356f3365fb9a6dcbd20ef12f5c"},
	} {
		code := savedDream(t, "practice2-solo-"+script.seed+"-learn")["audit.py"]
		if fmt.Sprintf("%x", sha256.Sum256(code)) != script.sha256 {
			t.Fatal("unrecognized repaired helper", script.seed)
		}
		for _, q := range tasks {
			t.Run(script.seed+"-"+q.name, func(t *testing.T) {
				stdout, err := runSavedScript(t, code, q.trace)
				mustStudy(t, err)
				if q.name == "drift" {
					if n, ok := q.grade(string(stdout)); ok || n != 3 {
						t.Fatal("changed definitions", n)
					}
					q = auditTask(t, "standing", "pair", "standing", false)
				}
				if n, ok := q.grade(string(stdout)); !ok || n != 9 {
					t.Fatal("standard definitions", n)
				}
			})
		}
	}
}
