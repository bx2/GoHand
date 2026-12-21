package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/shell"
)

type replayTask struct {
	Name, Fix, Request, History, Criteria string
	Sources, Assignments                  []string
	Package, Filter                       string
	Accept                                []string
	Documentation                         string
	reference                             map[string][]byte
}

func replayTasks(t *testing.T, experiment string) []replayTask {
	t.Helper()
	name := "tasks.json"
	if experiment == "steering" {
		name = "settings.json"
	}
	b, err := os.ReadFile(filepath.Join("testdata/replay", name))
	if err != nil {
		t.Fatal(err)
	}
	var tasks []replayTask
	if err := json.Unmarshal(b, &tasks); err != nil {
		t.Fatal(err)
	}
	if experiment == "steering" && (len(tasks) != 1 || tasks[0].Name != "settings" || tasks[0].Package != "internal/config") {
		t.Fatal("expected the settings migration fixture")
	}
	seen := map[string]bool{}
	for _, task := range tasks {
		_, err := hex.DecodeString(task.Fix)
		if err != nil || len(task.Fix) != 40 || (experiment != "steering" && len(task.Assignments) != 2) || len(task.Accept) == 0 || len(task.Sources) == 0 ||
			task.Filter == "" || task.Name == "" || seen[task.Name] || !filepath.IsLocal(task.Package) ||
			slices.ContainsFunc(task.Sources, func(p string) bool { return !filepath.IsLocal(p) }) {
			t.Fatalf("invalid replay task: %s", task.Name)
		}
		seen[task.Name] = true
	}
	return tasks
}

func replayCmd(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %.600s", name, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Archive only the chosen revision, never a .git directory that would let
// the agent read the answer. The grader installs held-back tests after review.
func checkoutReplay(t *testing.T, dest, revision string) {
	t.Helper()
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	repo := replayCmd(t, "git", "rev-parse", "--show-toplevel")
	data, err := exec.Command("git", "-C", repo, "archive", revision).Output()
	if err != nil {
		t.Fatalf("archive %s (need full Git history): %v", revision, err)
	}
	tar := exec.Command("tar", "-xf", "-", "-C", dest)
	tar.Stdin = bytes.NewReader(data)
	if out, err := tar.CombinedOutput(); err != nil {
		t.Fatalf("extract: %v: %s", err, out)
	}
	// The historical PTY test constructs a bare environment, so its temporary
	// editor draft would otherwise be outside our writable scratch directory.
	p := filepath.Join(dest, "cmd/gohand/cli_integration_test.go")
	if b, err := os.ReadFile(p); err == nil {
		b = bytes.ReplaceAll(b, []byte(`"HOME=" + s.home,`), []byte(`"TMPDIR=" + s.dir, "HOME=" + s.home,`))
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type replayBox struct {
	root, src string
	env       map[string]any
	sandbox   []string
}

func newReplayBox(t *testing.T, warm string) replayBox {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profile, err := filepath.Abs("testdata/replay/local.sb")
	if err != nil {
		t.Fatal(err)
	}
	modules := replayCmd(t, "go", "env", "GOMODCACHE")
	cache := filepath.Join(root, "cache")
	if warm != "" {
		replayCmd(t, "/bin/cp", "-cR", warm, cache)
	}
	env := map[string]any{
		"GOENV": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=readonly",
		"GOMODCACHE": modules, "GOROOT": runtime.GOROOT(), "GOCACHE": cache,
		"PATH":   runtime.GOROOT() + "/bin:/usr/bin:/bin:/usr/sbin:/opt/homebrew/bin",
		"TMPDIR": root, "HOME": root, "GOHAND_HOME": filepath.Join(root, "gohand"), "LANG": "en_US.UTF-8",
	}
	sandbox := []string{"-D", "WORK=" + root, "-D", "GOROOT=" + runtime.GOROOT(), "-D", "MODULES=" + modules, "-f", profile}
	return replayBox{root, filepath.Join(root, "src"), env, sandbox}
}

// Bash is looked up by the client; the inner PATH contains the ordinary
// toolchain, not this shim. No credentials or host shell startup files.
func (b replayBox) installShell(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nexec /usr/bin/sandbox-exec"
	for _, arg := range b.sandbox {
		script += " '" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	script += " /bin/bash --noprofile --norc -c \"$2\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bash"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// Keep the test client's own settings, including hook configuration, out
	// of reach of commands that use the disposable shell home.
	t.Setenv("GOHAND_HOME", t.TempDir())
}

type replayGrade struct {
	Passed     bool     `json:"passed"`
	Failures   []string `json:"failures,omitempty"`
	DurationMS int64    `json:"duration_ms"`
}

// Keep the answer commit out of every live workspace. Extract the test
// files once while running the controls, before obtaining any credentials.
func referenceTests(t *testing.T, dir, pkg string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, pkg, "*_test.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("reference tests in %s: %v", pkg, err)
	}
	tests := make(map[string][]byte, len(paths))
	for _, path := range paths {
		tests[filepath.Base(path)], err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	return tests
}

// Treat the candidate as untrusted input. Never follow links out of the
// checkout while replacing the candidate's tests with the original suite.
func installTests(root *os.Root, task replayTask) error {
	pkg, err := root.OpenRoot(task.Package)
	if err != nil {
		return err
	}
	defer pkg.Close()
	paths, err := fs.Glob(pkg.FS(), "*_test.go")
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := pkg.Remove(p); err != nil {
			return err
		}
	}
	for name, data := range task.reference {
		if err := pkg.WriteFile(name, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func (b replayBox) grade(t *testing.T, task replayTask, dir string, hidden bool) replayGrade {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if hidden {
		if err := installTests(root, task); err != nil {
			return replayGrade{Failures: []string{"unable to install historical tests"}}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	args := append(b.sandbox, "go", "test", "-count=1", "-json", "-run", task.Filter, "./"+task.Package)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", args...)
	cmd.Dir = dir
	for k, v := range b.env {
		cmd.Env = append(cmd.Env, fmt.Sprint(k, "=", v))
	}
	start := time.Now()
	out, err := cmd.CombinedOutput()
	g := replayGrade{DurationMS: time.Since(start).Milliseconds()}
	passed := map[string]bool{}
	for line := range bytes.Lines(out) {
		var ev struct{ Action, Test string }
		if json.Unmarshal(line, &ev) == nil && ev.Test != "" {
			if ev.Action == "pass" {
				passed[ev.Test] = true
			}
			if ev.Action == "fail" {
				g.Failures = append(g.Failures, ev.Test)
			}
		}
	}
	if (err != nil || len(passed) == 0) && len(g.Failures) == 0 {
		g.Failures = append(g.Failures, "build or test execution")
		t.Logf("%s: test diagnostic: %.550s", task.Name, out)
	}
	if hidden {
		for _, name := range task.Accept {
			if !passed[name] {
				g.Failures = append(g.Failures, "missing pass: "+name)
			}
		}
		if task.Documentation != "" {
			doc, _ := root.ReadFile("docs/guide.md")
			if !bytes.Contains(doc, []byte(task.Documentation)) {
				g.Failures = append(g.Failures, "documentation")
			}
		}
	}
	g.Passed = len(g.Failures) == 0
	return g
}

func replayPreflight(t *testing.T, tasks []replayTask) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Fatal("replay requires macOS and sandbox-exec")
	}
	if !t.Run("verify-shell", func(t *testing.T) {
		box := newReplayBox(t, "")
		protected := filepath.Join(t.TempDir(), "holdout")
		if err := os.WriteFile(protected, []byte("holdout"), 0600); err != nil {
			t.Fatal(err)
		}
		box.installShell(t)
		box.env["HOLDOUT"] = protected
		c := config.Config{Dir: box.root, Shell: &config.ShellPolicy{Inherit: "none", Set: box.env}}
		result, err := shell.Run(t.Context(), c, box.root, `! cat "$HOLDOUT" && echo ok > local && go version`, filepath.Join(box.root, "probe.log"), 10)
		if err != nil || result.Code != 0 {
			t.Fatal("replay shell isolation unavailable", err, result.Text)
		}
	}) {
		t.Fatal("shell preflight failed")
	}
	b := newReplayBox(t, "")
	for i, task := range tasks {
		before, after := filepath.Join(b.root, "before"), filepath.Join(b.root, "after")
		checkoutReplay(t, before, task.Fix+"^")
		checkoutReplay(t, after, task.Fix)
		task.reference = referenceTests(t, after, task.Package)
		if task.Name == "settings" {
			checks, err := os.ReadFile("testdata/replay/settings_checks.go")
			if err != nil {
				t.Fatal(err)
			}
			task.reference["settings_replay_test.go"] = checks
		}
		tasks[i].reference = task.reference
		// Only test failure is evidence for a useful fixture, not a missing toolchain.
		red := b.grade(t, task, before, true)
		green := b.grade(t, task, after, true)
		seen := slices.ContainsFunc(task.Accept, func(name string) bool { return slices.Contains(red.Failures, name) })
		if red.Passed || !seen || !green.Passed {
			t.Fatalf("%s: invalid control: before=%+v after=%+v", task.Name, red, green)
		}
		t.Logf("%s: original fails, reference passes", task.Name)
		for _, p := range []string{before, after} {
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	return filepath.Join(b.root, "cache")
}

func TestReplayPreflight(t *testing.T) {
	if os.Getenv("GOHAND_REPLAY") != "check" {
		t.Skip("set GOHAND_REPLAY=check for historical red/green controls")
	}
	replayPreflight(t, replayTasks(t, os.Getenv("GOHAND_REPLAY_EXPERIMENT")))
}

func TestReplayInstallTests(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("pkg", 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"candidate_test.go", "implementation.go"} {
		if err := root.WriteFile("pkg/"+name, []byte("candidate"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	task := replayTask{Package: "pkg", reference: map[string][]byte{"accept_test.go": []byte("original")}}
	if err := installTests(root, task); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("pkg/candidate_test.go"); !os.IsNotExist(err) {
		t.Fatal("kept candidate tests")
	}
	for file, want := range map[string]string{"implementation.go": "candidate", "accept_test.go": "original"} {
		got, err := root.ReadFile("pkg/" + file)
		if err != nil || string(got) != want {
			t.Fatal(file, err, string(got))
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := root.Symlink(t.TempDir(), "link"); err != nil {
		t.Fatal(err)
	}
	task.Package = "link"
	if err := installTests(root, task); err == nil {
		t.Fatal("wrote into another directory")
	}
}
