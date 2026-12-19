package agent

import (
	"testing"

	"gohand/internal/files"
)

func TestRewindRequiresCompleteFileHistory(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "headless gap", false: "already undone"}[missing], func(t *testing.T) {
			a, _ := conversation(t, nil, []Item{call("one", "echo first > first")}, []Item{say("one")}, []Item{call("two", "echo middle > middle")}, []Item{say("two")}, []Item{call("three", "echo last > last")}, []Item{say("three")})
			for _, name := range []string{"first", "middle", "last"} {
				a.Terminal = name != "middle" || !missing
				if r := a.RunTurn(t.Context(), Turn{Message: Message{Text: name}, CaptureFiles: a.Terminal}); !r.OK() {
					t.Fatal(r)
				}
				if name == "middle" && !missing {
					preview, err := a.PreviewUndo()
					if err != nil || preview == nil {
						t.Fatal(err)
					}
					if err = a.Undo(*preview); err != nil {
						t.Fatal(err)
					}
				}
			}
			p, err := a.PreviewRewind()
			if err != nil {
				t.Fatal(err)
			}
			if !p.HasFiles(2) {
				t.Fatal("last turn should be independently restorable")
			}
			if p.HasFiles(0) == missing {
				t.Errorf("full code rewind offered=%v, gap=%v", p.HasFiles(0), missing)
			}
			paths, err := a.RewindChecked(p, 0, FilesAndConversation)
			if missing {
				if err == nil || len(a.Session.Prompts()) != 3 || !files.Exists(a.Config.Dir+"/first") || !files.Exists(a.Config.Dir+"/last") {
					t.Fatalf("partial rewind: paths=%v err=%v prompts=%v middle=%q", paths, err, a.Session.Prompts(), files.Text(a.Config.Dir+"/middle"))
				}
			} else if err != nil || len(paths) != 2 || len(a.Session.Prompts()) != 0 {
				t.Fatal(paths, err)
			}
		})
	}
}
