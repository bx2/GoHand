package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/session"
)

type paragraph struct {
	first, end   int
	reply, index int
	focus        string
}

type topicUI struct {
	topic        session.Topic
	topics       []session.Topic
	hover        *paragraph
	counterWidth int
}

// Use the same rendered text as drag-copy, including spaces lost to soft
// wrapping. Keep coordinates in the cached timeline, not screen space.
func (t *timeline) indexParagraphs(reply renderedReply, number int) {
	offset := len(t.rows) - len(reply.rows)
	n := 0
	for row := 0; row < len(reply.rows); {
		if reply.rows[row] == "" {
			row++
			continue
		}
		first := row
		for row < len(reply.rows) && reply.rows[row] != "" {
			row++
		}
		runs := reply.runs.between(first, row)
		if len(runs) == 0 || runs[0].field != 0 {
			continue
		}
		var b strings.Builder
		for i, r := range runs {
			if i > 0 {
				b.WriteString(r.before)
			}
			b.WriteString(r.text)
		}
		focus := strings.TrimSpace(b.String())
		if focus == "" {
			continue
		}
		n++
		t.paragraphs = append(t.paragraphs, paragraph{offset + first, offset + row, number, n, focus})
	}
}

func (u *app) paragraphAt(x, y int) *paragraph {
	s := &u.selection
	row := s.top + y
	if u.s.ID == "" || u.busy() || u.searching || u.topic.Root != "" || row >= s.end {
		return nil
	}
	paragraphs := u.layoutCache.frame.paragraphs
	i := sort.Search(len(paragraphs), func(i int) bool { return paragraphs[i].end > row })
	if i == len(paragraphs) || paragraphs[i].first > row {
		return nil
	}
	if x < 0 || x >= s.width {
		return nil
	}
	return &paragraphs[i]
}

func (p paragraph) matches(t session.Topic) bool {
	return t.Reply == p.reply && t.Paragraph == p.index && t.Focus == p.focus
}

func (u *app) paintTopics(rows []string, t timeline, top int) {
	if u.panel != nil || u.searching || (u.hover == nil && len(u.topics) == 0) {
		return
	}
	first := sort.Search(len(t.paragraphs), func(i int) bool { return t.paragraphs[i].end > top })
	for i := first; i < len(t.paragraphs); i++ {
		p := t.paragraphs[i]
		if p.first >= top+len(rows) {
			break
		}
		if p.first >= top && slices.ContainsFunc(u.topics, func(t session.Topic) bool { return t.Decision != "" && p.matches(t) }) {
			j := p.first - top
			rows[j] = good + " ✓  " + reset + ansi.Cut(rows[j], 4, t.width)
		}
		if u.hover == &t.paragraphs[i] && !u.selection.dragging && !u.busy() {
			// Markdown and the timeline use different spellings of SGR reset.
			restore := strings.NewReplacer(reset, reset+band, ansi.ResetStyle, ansi.ResetStyle+band)
			for j := max(p.first, top); j < min(p.end, top+len(rows)); j++ {
				line := rows[j-top]
				padding := strings.Repeat(" ", max(0, t.width-ansi.StringWidth(line)))
				rows[j-top] = band + restore.Replace(line) + padding + reset
			}
		}
	}
}

func (u *app) loadTopics() {
	u.topicUI = topicUI{}
	var err error
	u.topic, err = u.s.Topic()
	if err != nil {
		u.error(err)
		return
	}
	u.topics, err = u.s.Topics()
	u.error(err)
}

func (u *app) startTopic(p paragraph) {
	if u.editor.Text != "" {
		u.show("Clear the draft before branching")
		return
	}
	for _, t := range u.topics {
		if p.matches(t) {
			b, err := t.OpenBranch(u.s)
			if err != nil {
				u.error(err)
				return
			}
			u.open(b, false, false)
			return
		}
	}
	b, err := u.s.NewTopic(session.Topic{Reply: p.reply, Paragraph: p.index, Focus: p.focus})
	if err != nil {
		u.error(err)
		return
	}
	u.open(b, false, false)
	if u.s.ID == b.ID {
		u.editor.Set("> " + strings.ReplaceAll(p.focus, "\n", "\n> ") + "\n\n")
	}
}

func (u *app) returnToRoot() {
	if u.topic.Root == "" {
		u.show("Already in the root conversation")
		return
	}
	root, err := session.Find(u.topic.Root)
	if err != nil {
		u.error(err)
		return
	}
	u.open(root, false, false)
}

// Send generated text literally: it is not a slash command, paste marker,
// shell command or attachment path.
func (u *app) topicTurn(prompt string, after func(string)) {
	u.history = append(u.history, prompt)
	u.historyAt = len(u.history)
	u.addUser(Item{"text": prompt})
	u.startTurnWithResult(agent.Message{Text: prompt}, after)
}

func (u *app) resolveTopic() {
	if u.topic.Root == "" {
		u.show("Double-click a reply paragraph to start a topic first")
		return
	}
	u.topicTurn("Summarize our decision about the following topic in one short, self-contained sentence. Return only the proposed decision. Do not use tools.\n\n"+u.topic.Focus, func(reply string) {
		// Never replace the picker under the user's next Enter. Confirmation
		// is a separate action and may switch the terminal to another session.
		if len(u.queued) != 0 || u.editor.Text != "" || len(u.recovered) != 0 {
			u.say("Finish your follow-ups, then use /resolve again to confirm a decision.")
			return
		}
		if picker := u.panel; picker != nil {
			complete := picker.Complete
			picker.Complete = func(i int, value string) {
				complete(i, value)
				u.confirmDecision(reply)
			}
			return
		}
		u.confirmDecision(reply)
	})
}

func (u *app) confirmDecision(reply string) {
	u.editDecision(reply, func(decision string) {
		root, err := session.Find(u.topic.Root)
		if err == nil {
			err = root.ResolveTopic(u.topic, strings.TrimSpace(decision))
		}
		if err != nil {
			u.error(err)
			return
		}
		u.open(root, false, false)
	})
}

func (u *app) editDecision(value string, save func(string)) {
	u.ask("Edit decision", "", text(value), false, save)
	u.panel.WrapInput = true
}

func (u *app) pendingTopics() []session.Topic {
	var pending []session.Topic
	for _, t := range u.topics {
		if t.Decision != "" && !t.Reconciled {
			pending = append(pending, t)
		}
	}
	return pending
}

func (u *app) reviewTopics() {
	u.loadTopics()
	pending := u.pendingTopics()
	if len(pending) == 0 {
		u.show("No pending decisions")
		return
	}
	u.reviewSelection(pending, make([]bool, len(pending)), 0)
}

func (u *app) reviewSelection(pending []session.Topic, checked []bool, index int) {
	var rows []choice
	for _, t := range pending {
		rows = append(rows, choice{Label: text(t.Focus), Hint: text(t.Decision)})
	}
	u.choose(fmt.Sprintf("Pending decisions [%d]", len(pending)), "Reconcile checked decisions. Permanently drop unchecked branches.", rows, index, func(i int, _ string) {
		if i < 0 {
			return
		}
		var keep, drop []session.Topic
		for j, t := range pending {
			if checked[j] {
				keep = append(keep, t)
			} else {
				drop = append(drop, t)
			}
		}
		if len(drop) == 0 {
			u.reconcile(keep)
			return
		}
		u.choose(fmt.Sprintf("Reconcile %d · Drop %d", len(keep), len(drop)), "Unchecked decisions and their branches will be permanently deleted. Project files won't change.", choices([]string{"Cancel", "Confirm"}), 0, func(j int, _ string) {
			if j != 1 {
				u.reviewSelection(pending, checked, i)
				return
			}
			for _, t := range drop {
				if err := u.s.DropTopic(t); err != nil {
					u.loadTopics()
					u.error(err)
					return
				}
			}
			u.loadTopics()
			if len(keep) > 0 {
				u.reconcile(keep)
			}
		})
	})
	panel := u.panel
	panel.Checked = checked
	panel.EditChoice = func(i int) {
		t := pending[i]
		u.editDecision(t.Decision, func(value string) {
			value = strings.TrimSpace(value)
			if err := u.s.EditDecision(t, value); err != nil {
				u.loadTopics()
				u.error(err)
				return
			}
			pending[i].Decision = value
			u.loadTopics()
			panel.Choices[i].Hint = text(value)
			u.panel = panel
		})
	}
}

func (u *app) reconcile(list []session.Topic) {
	var prompt strings.Builder
	prompt.WriteString("Incorporate these approved decisions into the root conversation. Identify conflicts and update your recommendations.")
	for i, t := range list {
		fmt.Fprintf(&prompt, "\n\n%d. %s", i+1, t.Decision)
	}
	u.topicTurn(prompt.String(), func(string) { u.error(u.s.ReconcileTopics(list)); u.loadTopics() })
}
