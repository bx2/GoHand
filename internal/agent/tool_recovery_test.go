package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// Stop at the same event boundary as a process exit, without running the
// cancellation or final save paths. The next agent has only the disk state.
func stopAtSecondCall(t *testing.T, a *Agent) {
	t.Helper()
	stop := new(int)
	defer func() {
		if v := recover(); v != stop {
			if v != nil {
				panic(v)
			}
			t.Fatal("second tool never started")
		}
	}()
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" && d.String("id") == "second" {
			panic(stop)
		}
	}
	a.Submit(t.Context(), Message{Text: "start"}, false)
}

func TestResumeAfterToolExit(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(map[bool]string{true: "edited", false: "unchanged"}[edit], func(t *testing.T) {
			a, req := conversation(t, nil, []Item{call("first", "echo once >> count; echo completed"), call("second", "touch unexpected")}, []Item{call("next", "echo next")}, []Item{say("done")})
			stopAtSecondCall(t, a)
			dir := a.Session.Path
			if edit {
				if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{say("replacement")}}); err != nil {
					t.Fatal(err)
				}
				// The metadata index is disposable, not the recovery source.
				_ = os.Remove(a.Session.File("metadata.json"))
			}
			saved, err := session.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !saved.HasToolProgress() || saved.State.Turn != 1 || saved.State.Calls != 1 || saved.State.Tools != 2 || saved.State.Bash != 1 || saved.State.Input != 120 {
				t.Fatalf("lost progress: %+v", saved.State)
			}
			resumed, err := New(saved, a.Config)
			if err != nil {
				t.Fatal(err)
			}
			submit(t, resumed, "continue")
			items := (*req)[1].Objects("input")
			if len(model.Open(items)) != 0 || strings.Contains(obj.Compact(items), "replacement") != edit {
				t.Fatal(items)
			}
			answers := map[string]string{}
			for _, it := range items {
				if id := model.AnswerID(it); id != "" {
					if _, ok := answers[id]; ok {
						t.Fatalf("duplicate answer %s", id)
					}
					answers[id] = it.String("output")
				}
			}
			if !strings.Contains(answers["first"], "completed") || !strings.Contains(answers["second"], "stopped") {
				t.Fatal(answers)
			}
			if files.Text(filepath.Join(a.Config.Dir, "count")) != "once\n" || files.Exists(filepath.Join(a.Config.Dir, "unexpected")) {
				t.Fatal("replayed commands")
			}
			for path, word := range map[string]string{"t001_c1.txt": "completed", "t002_c1.txt": "next"} {
				if !strings.HasSuffix(files.Text(filepath.Join(dir, "log", "outputs", path)), "\n"+word+"\n") {
					t.Fatal("lost output", path)
				}
			}
			finished, err := session.Open(dir)
			if err != nil || finished.HasToolProgress() || finished.State.Calls != 3 || finished.State.Tools != 3 || finished.State.Bash != 2 {
				t.Fatal(finished.State, err)
			}
		})
	}
}

func TestResumeAfterPartialToolSave(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(map[bool]string{true: "edited", false: "unchanged"}[edit], func(t *testing.T) {
			list := agentCall("list_agents", "list", Item{})
			a, requests := conversation(t, nil, []Item{list}, []Item{say("done")}, nil, []Item{say("recovered")})
			var restore func()
			var output Item
			a.Notify = func(kind string, data Item) {
				if kind != "tool_end" {
					return
				}
				output = model.ToolResult(a.Config.Provider, "list", data.String("result"))
				if edit {
					// An older pair can reuse the current call ID.
					prefix := []Item{list, model.ToolResult(a.Config.Provider, "list", "earlier result")}
					if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": prefix}); err != nil {
						t.Fatal(err)
					}
				}
				restore = blockRecoveryWrite(t, a.Session)
			}
			result := a.Submit(t.Context(), Message{Text: "start"}, false)
			if restore == nil || result.Status != "error" || !strings.Contains(result.Summary, session.RecoveryFile) {
				t.Fatalf("expected a failed recovery write: %+v", result)
			}
			restore()
			saved, err := session.Open(a.Session.Path)
			if err != nil {
				t.Fatal(err)
			}
			resumed, err := New(saved, a.Config)
			if err != nil {
				t.Fatal(err)
			}
			resumed.Terminal = true
			submit(t, resumed, "continue")
			input := obj.Compact((*requests)[1]["input"])
			want := 1
			if edit {
				want++
			}
			if strings.Count(input, obj.Compact(list)) != want || strings.Count(input, obj.Compact(output)) != 1 || strings.Contains(input, "earlier result") != edit {
				t.Errorf("expected the published tool batch once: %s", input)
			}
			if !edit {
				return
			}
			if err := resumed.Rewind(1); err != nil {
				t.Fatal(err)
			}
			submit(t, resumed, "replacement")
			if len(*requests) != 4 {
				t.Fatalf("expected rejection and retry after rewind, got %d total requests", len(*requests))
			}
			got := obj.Compact((*requests)[3]["input"])
			if !strings.Contains(got, "start") || strings.Contains(got, "earlier result") || strings.Count(got, obj.Compact(output)) != 1 {
				t.Fatalf("lost original tool pair after rewind and rejection: %s", got)
			}
		})
	}
}

func TestExistingToolLogSurvivesLegacyRestart(t *testing.T) {
	a, _ := conversation(t, nil, []Item{call("first", "echo new > ran")}, []Item{say("done")})
	path := a.Session.File("log/outputs/t001_c1.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := files.Write(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "run")
	if files.Text(path) != "old" || files.Text(filepath.Join(a.Config.Dir, "ran")) != "new\n" {
		t.Fatal("overwrote a log or failed to run")
	}
}
