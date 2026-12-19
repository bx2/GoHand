package cli

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"gohand/internal/agent"
	"gohand/internal/obj"
	"gohand/internal/snapshot"
)

func (u *app) diff(arg string) {
	entries := snapshot.Entries(u.s)
	all := arg == "all"
	if all {
		arg = ""
	}
	var patch string
	var err error
	if len(entries) > 0 {
		i := len(entries) - 1
		if all {
			i = 0
		}
		patch, err = snapshot.New(u.c.Dir).Diff(entries[i].Before, "", arg)
	} else {
		cmd := exec.Command("git", "-c", "core.fsmonitor=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD", "--")
		if arg != "" {
			cmd.Args = append(cmd.Args, ":(literal)"+arg)
		}
		cmd.Dir = u.c.Dir
		b, e := cmd.Output()
		patch, err = string(b), e
	}
	if err != nil {
		u.error(err)
		return
	}
	if patch == "" {
		u.show("No changes.")
		return
	}
	lines := strings.Split(patch, "\n")
	if len(lines) > 400 {
		patch = strings.Join(lines[:400], "\n") + "\n… /diff PATH to see one file"
	}
	u.push("diff", patch)
}

func (u *app) undo() {
	entries := snapshot.Entries(u.s)
	if len(entries) == 0 {
		u.say("Nothing to undo yet. A checkpoint is saved before each message.")
		return
	}
	pairs := entries[len(entries)-1:]
	last := pairs[0]
	paths, err := snapshot.New(u.c.Dir).Restore(pairs, true)
	if err != nil {
		u.error(err)
		return
	}
	if len(paths) == 0 {
		if _, err := u.restoreFiles(pairs, paths); err != nil {
			u.error(err)
			return
		}
		u.say("No changes to undo from “" + last.Label + "”. /undo again to go further back.")
		return
	}
	u.say("Restore the files to how they were before “" + last.Label + "”:\n" + strings.Join(paths, "\n"))
	u.choose("Undo these changes?", "", choices([]string{"No, keep them", "Yes, restore these files"}), 0, func(i int, _ string) {
		if i != 1 {
			u.say("Kept.")
			return
		}
		names, err := u.restoreFiles(pairs, paths)
		if err != nil {
			u.error(err)
			return
		}
		u.a.Inform(fmt.Sprintf("the user undid the file changes made since their message “%s”; these files are back to their earlier state: %s.", last.Label, strings.Join(names, ", ")))
		u.say(fmt.Sprintf("Undone: %d %s restored. The model will be told with your next message.", len(names), pluralFiles(len(names))))
	})
}

func pluralFiles(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}

func (u *app) restoreFiles(pairs []snapshot.Pair, paths []string) ([]string, error) {
	lock, err := u.s.Lock()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return u.restoreFilesLocked(pairs, &paths)
}

func (u *app) restoreFilesLocked(pairs []snapshot.Pair, confirmed *[]string) ([]string, error) {
	entries := snapshot.Entries(u.s)
	if !slices.Equal(entries[max(0, len(entries)-len(pairs)):], pairs) {
		return nil, fmt.Errorf("checkpoints changed since the preview; try again")
	}
	store := snapshot.New(u.c.Dir)
	var names []string
	var err error
	if confirmed == nil {
		names, err = store.Restore(pairs, false)
	} else {
		names, err = store.RestoreConfirmed(pairs, *confirmed)
	}
	if err == nil {
		err = u.s.Append("undo", Item{"index": pairs[0].User})
	}
	return names, err
}

func (u *app) rewind() {
	var rows []choice
	var drafts []string
	preview, err := u.a.PreviewRewind()
	if err != nil {
		u.error(err)
		return
	}
	for _, e := range preview.History {
		if e["type"] == "user" && !e.Bool("queued") && !e.Bool("context_only") {
			drafts = append(drafts, e.String("text"))
			rows = append(rows, choice{Label: obj.Clip(strings.Join(strings.Fields(e.String("text")), " "), 80)})
		}
	}
	if len(rows) == 0 {
		u.show("Nothing to rewind yet. A checkpoint is saved before each message.")
		return
	}
	u.choose("Rewind to before…", "", rows, len(rows)-1, func(index int, _ string) {
		if index < 0 {
			return
		}
		label := rows[index].Label
		var pairs []snapshot.Pair
		for _, p := range snapshot.Entries(u.s) {
			if p.User >= index {
				pairs = append(pairs, p)
			}
		}
		choices := []choice{{Label: "Restore conversation only", Hint: "keep the files as they are"}}
		if len(pairs) > 0 && pairs[0].User == index {
			choices = []choice{{Label: "Restore code and conversation", Hint: "files and messages back to this point"}, {Label: "Restore conversation only", Hint: "keep the files as they are"}, {Label: "Restore code only", Hint: "keep the conversation"}}
		}
		u.choose("Rewind to before “"+label+"”", "", choices, 0, func(i int, _ string) {
			if i < 0 {
				return
			}
			if len(choices) == 1 {
				i = 1
			}
			opts := agent.RewindOptions{Preview: &preview, FilesOnly: i == 2}
			var names []string
			if i != 1 {
				opts.RestoreFiles = func() error {
					var err error
					names, err = u.restoreFilesLocked(pairs, nil)
					return err
				}
			}
			if err := u.a.RewindChecked(index, opts); err != nil {
				u.error(err)
				return
			}
			u.s = u.a.Session
			if opts.FilesOnly {
				u.a.Inform("the user restored the files to how they were before “" + label + "”.")
				u.say(fmt.Sprintf("Restored %d %s. The model will be told with your next message.", len(names), pluralFiles(len(names))))
				return
			}
			u.estimate = u.a.Estimate
			u.reloadHistory()
			u.editor.Set(drafts[index])
			u.say("Rewound to before “" + label + "”.")
		})
	})
}
