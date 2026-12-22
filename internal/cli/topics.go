package cli

import (
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
	"gohand/internal/termui"
)

type paragraph struct {
	first, end   int
	reply, index int
	focus        string
}

type topicUI struct {
	tree   []session.TopicNode
	active int
	hover  *paragraph
	views  map[string]*topicView
	jumpTo *topicPosition
	folds  foldFrame
	peek   string
}

// A folded conversation keeps its editor (including undo history and marker
// bindings), not a second live agent or a second rendered transcript.
type topicView struct {
	editor               *termui.Editor
	pastes, images       map[string]string
	nextPaste, nextImage int
	savedDraft           string
	historyAt            int
	position             *topicPosition
	dots                 []topicDot
	offset               int
}

type topicPosition struct {
	message, offset int
	link            session.Topic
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
	if u.s.ID == "" || u.busy() || u.searching || y < 0 || row >= s.end {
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
	p := u.hover
	if p == nil || u.panel != nil || u.searching || u.busy() || u.selection.dragging {
		return
	}
	// Markdown and the timeline use different spellings of SGR reset.
	restore := strings.NewReplacer(reset, reset+band, ansi.ResetStyle, ansi.ResetStyle+band)
	for j := max(p.first, top); j < min(p.end, top+len(rows)); j++ {
		line := rows[j-top]
		padding := strings.Repeat(" ", max(0, t.width-ansi.StringWidth(line)))
		rows[j-top] = band + restore.Replace(line) + padding + reset
	}
}

func (u *app) startTopic(p paragraph) {
	for i, node := range u.tree {
		if node.Parent == u.active && p.matches(node.Link) {
			u.focusTopic(i, nil)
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

func (u *app) focusTopic(i int, jump *topicPosition) {
	if i < 0 || i >= len(u.tree) || i == u.active {
		return
	}
	if u.busy() {
		u.show("Switch topics when the model finishes · esc to stop")
		return
	}
	node := u.tree[i]
	s, err := session.Open(node.Session.Path)
	if err != nil {
		u.error(err)
		return
	}
	u.open(s, false, false)
	if u.s.ID == s.ID && jump != nil {
		u.jumpTo = jump
	}
}

// Record the top relative to a message, so adding a column and rewrapping
// earlier messages won't move a reader to a different part of the chat.
func (u *app) saveView(tree []session.TopicNode) *topicView {
	editor := u.editor
	v := &topicView{editor: &editor, pastes: u.pastes, images: u.images,
		nextPaste: u.nextPaste, nextImage: u.nextImage, savedDraft: u.savedDraft,
		historyAt: u.historyAt, offset: -1, dots: topicDots(u.log, tree, u.s.ID)}
	if u.scroll > 0 {
		rows := u.layoutCache.frame.messages
		top := u.selection.top
		i := sort.SearchInts(rows, top+1)
		if i > 0 {
			top -= rows[i-1]
		}
		v.position = &topicPosition{message: i, offset: top}
	}
	return v
}

func (p topicPosition) row(t timeline) int {
	if p.link.Branch != "" {
		for _, para := range t.paragraphs {
			if para.matches(p.link) {
				return para.first
			}
		}
	}
	if p.message > 0 && p.message <= len(t.messages) {
		return t.messages[p.message-1] + p.offset
	}
	return p.offset
}

// Called only after the new agent opened successfully, before resetting the
// old editor. /new and /fork leave this tree and its drafts behind.
func (u *app) switchTree(tree []session.TopicNode, next session.Session) {
	if len(tree) < 2 {
		u.topicUI = topicUI{}
		return
	}
	views := u.views
	if tree[0].Session.ID != u.resumeID() || views == nil {
		views = make(map[string]*topicView)
	}
	if tree[0].Session.ID == u.resumeID() {
		views[u.s.ID] = u.saveView(tree)
	}
	u.topicUI = topicUI{tree: tree, views: views}
	for i, node := range tree {
		if node.Session.ID == next.ID {
			u.active = i
		}
	}
}

func (u *app) restoreTopic() {
	if len(u.tree) == 0 {
		return
	}
	if v := u.views[u.s.ID]; v != nil && v.editor != nil {
		vim := u.editor.Vim
		u.editor, u.pastes, u.images = *v.editor, v.pastes, v.images
		u.nextPaste, u.nextImage = v.nextPaste, v.nextImage
		u.editor.Vim = vim
		u.editor.Normal = vim && u.editor.Normal
		u.savedDraft, u.historyAt = v.savedDraft, min(v.historyAt, len(u.history))
		u.jumpTo = v.position
		u.refreshMenu()
	}
	delete(u.views, u.s.ID)
	id := u.s.ID
	if u.active == 0 {
		id = ""
	}
	u.error(u.tree[0].Session.SetActiveTopic(id))
}
