package cli

import (
	"sort"

	"gohand/internal/agent"
	"gohand/internal/session"
	"gohand/internal/termui"
)

type topicUI struct {
	tree             []session.TopicNode
	inheritedReplies int
	children         [][]int
	offsets          map[int]int
	active           int
	hover            *paragraph
	views            map[string]*topicView
	jumpTo           *topicPosition
	folds            foldFrame
	peek             string
}

// Ordinary folds only need the editor and position. A session with a
// worker directory or unread reports also keeps its idle agent.
type topicView struct {
	workers              *agent.Agent
	editor               *termui.Editor
	pastes, images       map[string]string
	nextPaste, nextImage int
	savedDraft           string
	historyAt            int
	position             *topicPosition
}

type topicPosition struct {
	message, offset int
	link            session.Topic
}

func (u *app) inTopic() bool {
	return len(u.tree) != 0 && u.tree[u.active].Link.Branch != ""
}

func (p paragraph) source() session.Topic {
	return session.Topic{Reply: p.reply, Paragraph: p.index, Focus: p.focus, ReplyTime: p.replyTime}
}

func (p paragraph) matches(t session.Topic) bool { return t.SameSource(p.source()) }

func (u *app) canSwitchTopic() bool {
	if u.busy() {
		u.show("Switch topics when the model finishes · esc to stop")
		return false
	}
	if u.a.HasBackgroundWork() {
		u.show("Wait for background agents and jobs to finish before switching topics")
		return false
	}
	return true
}

func (u *app) startTopic(p paragraph) {
	for i, node := range u.tree {
		if node.Parent == u.active && p.matches(node.Link) {
			u.focusTopic(i, nil)
			return
		}
	}
	if !u.canSwitchTopic() {
		return
	}
	b, err := u.s.NewTopic(p.source())
	if err != nil {
		u.error(err)
		return
	}
	u.open(b, false, false)
}

func (u *app) focusTopic(i int, jump *topicPosition) {
	if i < 0 || i >= len(u.tree) || i == u.active {
		return
	}
	if !u.canSwitchTopic() {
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
func (u *app) saveView() *topicView {
	editor := u.editor
	v := &topicView{editor: &editor, pastes: u.pastes, images: u.images,
		nextPaste: u.nextPaste, nextImage: u.nextImage, savedDraft: u.savedDraft,
		historyAt: u.historyAt, position: u.jumpTo}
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
	var views map[string]*topicView
	if len(tree) > 0 && tree[0].Session.ID == u.resumeID() && u.a != nil {
		views = u.views
		if views == nil {
			views = make(map[string]*topicView)
		}
		v := u.saveView()
		if u.a.FoldWorkers() {
			u.retire()
			v.workers = u.a
		} else {
			u.closeActiveAgent()
		}
		views[u.s.ID] = v
	} else if u.a != nil {
		u.closeAgent()
	}
	if len(tree) == 0 || len(tree) == 1 && tree[0].Link.Branch == "" {
		u.topicUI = topicUI{}
		return
	}
	u.topicUI = topicUI{tree: tree, views: views, children: topicChildren(tree), offsets: make(map[int]int)}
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
	if len(u.tree) == 1 {
		return
	}
	id := u.s.ID
	if u.active == 0 {
		id = ""
	}
	u.error(u.tree[0].Session.SetActiveTopic(id))
}
