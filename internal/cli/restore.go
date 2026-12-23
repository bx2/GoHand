package cli

import (
	"strings"

	"gohand/internal/obj"
)

func (u *app) rewind() {
	preview, err := u.a.PreviewRewind()
	if err != nil {
		u.error(err)
		return
	}
	turns := preview.Turns()
	if len(turns) == 0 {
		u.show("Nothing to rewind yet.")
		return
	}
	var rows []choice
	for _, turn := range turns {
		rows = append(rows, choice{Label: obj.Clip(strings.Join(strings.Fields(turn.Text), " "), 80)})
	}
	u.choose("Rewind to before…", "", rows, len(rows)-1, func(index int, _ string) {
		if index < 0 {
			return
		}
		label := rows[index].Label
		u.choose("Rewind to before “"+label+"”?", "Files won't change.", choices([]string{"Rewind conversation", "Cancel"}), 0, func(i int, _ string) {
			if i != 0 {
				return
			}
			if err := u.a.RewindChecked(preview, index); err != nil {
				u.error(err)
				return
			}
			u.s = u.a.Session
			u.resetWorkers()
			u.estimate = 0
			u.reloadHistory()
			u.setDraft(editorDraft{})
			turn := turns[index]
			u.editor.Set(u.restorePrompt(turn.Text, turn.Attachments, turn.ImageMarkers))
			u.say("Rewound to before “" + label + "”.")
		})
	})
}
