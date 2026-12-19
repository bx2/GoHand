package cli

import (
	"fmt"
	"os/exec"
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
	preview, err := u.a.PreviewUndo()
	if err != nil {
		u.error(err)
		return
	}
	if preview == nil {
		u.say("Nothing to undo yet. A checkpoint is saved before each message.")
		return
	}
	paths, label := preview.Paths(), preview.Label()
	if len(paths) == 0 {
		if err := u.a.Undo(*preview); err != nil {
			u.error(err)
			return
		}
		u.say("No changes to undo from “" + label + "”. /undo again to go further back.")
		return
	}
	u.say("Restore the files to how they were before “" + label + "”:\n" + strings.Join(paths, "\n"))
	u.choose("Undo these changes?", "", choices([]string{"No, keep them", "Yes, restore these files"}), 0, func(i int, _ string) {
		if i != 1 {
			u.say("Kept.")
			return
		}
		if err := u.a.Undo(*preview); err != nil {
			u.error(err)
			return
		}
		u.a.Inform(fmt.Sprintf("the user undid the file changes made since their message “%s”; these files are back to their earlier state: %s.", label, strings.Join(paths, ", ")))
		u.say(fmt.Sprintf("Undone: %d %s restored. The model will be told with your next message.", len(paths), pluralFiles(len(paths))))
	})
}

func pluralFiles(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}

func (u *app) rewind() {
	var rows []choice
	preview, err := u.a.PreviewRewind()
	if err != nil {
		u.error(err)
		return
	}
	turns := preview.Turns()
	for _, turn := range turns {
		rows = append(rows, choice{Label: obj.Clip(strings.Join(strings.Fields(turn.Text), " "), 80)})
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
		choices := []choice{{Label: "Restore conversation only", Hint: "keep the files as they are"}}
		if preview.HasFiles(index) {
			choices = []choice{{Label: "Restore code and conversation", Hint: "files and messages back to this point"}, {Label: "Restore conversation only", Hint: "keep the files as they are"}, {Label: "Restore code only", Hint: "keep the conversation"}}
		}
		u.choose("Rewind to before “"+label+"”", "", choices, 0, func(i int, _ string) {
			if i < 0 {
				return
			}
			mode := agent.ConversationOnly
			if len(choices) > 1 {
				mode = []agent.RewindMode{agent.FilesAndConversation, agent.ConversationOnly, agent.FilesOnly}[i]
			}
			names, err := u.a.RewindChecked(preview, index, mode)
			if err != nil {
				u.error(err)
				return
			}
			u.s = u.a.Session
			if mode == agent.FilesOnly {
				u.a.Inform("the user restored the files to how they were before “" + label + "”.")
				u.say(fmt.Sprintf("Restored %d %s. The model will be told with your next message.", len(names), pluralFiles(len(names))))
				return
			}
			u.estimate = u.a.Estimate
			u.reloadHistory()
			u.editor.Set(u.restorePrompt(turns[index].Text, turns[index].Attachments))
			u.say("Rewound to before “" + label + "”.")
		})
	})
}
