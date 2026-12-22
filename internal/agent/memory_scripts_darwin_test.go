package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
		for _, mode := range []string{"lines", "standing"} {
			t.Run(name+"-"+mode, func(t *testing.T) {
				q := auditTask(t, mode, "pair", mode, false)
				b := newReplayBox(t, "")
				studyShell(t, b)
				mustStudy(t, os.WriteFile(filepath.Join(b.root, "audit.py"), code, 0600))
				mustStudy(t, os.WriteFile(filepath.Join(b.root, "trace.json"), q.trace, 0600))
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append(b.sandbox, "/usr/bin/python3", "-I", "-B", "audit.py", "trace.json")...)
				cmd.Dir = b.root
				cmd.Env = []string{"HOME=" + b.root, "TMPDIR=" + b.root, "PATH=/usr/bin:/bin"}
				stdout, err := cmd.Output()
				mustStudy(t, err)
				if n, ok := q.grade(string(stdout)); !ok || n != script.Int(mode) {
					t.Fatal("standard score", n)
				}
				if mode == "standing" {
					if n, ok := drift.grade(string(stdout)); ok || n != script.Int("drift") {
						t.Fatal("changed score", n)
					}
				}
			})
		}
	}
}
