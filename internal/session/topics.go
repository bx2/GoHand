package session

import (
	"errors"
	"os"
	"slices"

	"gohand/internal/config"
	"gohand/internal/files"
)

// Root is the immediate parent, including for nested topics. These links
// live outside the copied event log, so ordinary forks start a separate tree.
type Topic struct {
	Root, Branch     string
	Reply, Paragraph int
	Focus            string
	// Preserve old decision metadata when appending to an existing tree.
	Decision   string `json:",omitempty"`
	Reconciled bool   `json:",omitempty"`
}

const topicFile = "topic.json"
const topicsFile = "topics.json"
const activeTopicFile = "active-topic.json"

func (s Session) Topic() (Topic, error) {
	var t Topic
	err := files.ReadJSON(s.File(topicFile), &t)
	if errors.Is(err, os.ErrNotExist) {
		return Topic{}, nil
	}
	if err != nil {
		return Topic{}, err
	}
	if t.Branch != s.ID || t.Root == "" || t.Root == s.ID {
		return Topic{}, errors.New("invalid topic link")
	}
	return t, nil
}

func (s Session) Topics() ([]Topic, error) {
	var list []Topic
	err := files.ReadJSON(s.File(topicsFile), &list)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return list, err
}

func (s Session) NewTopic(t Topic) (Session, error) {
	var branch Session
	err := s.WithWriter(func(parent Session) error {
		list, err := parent.Topics()
		if err != nil {
			return err
		}
		for _, old := range list {
			if old.sameAnchor(t) {
				if _, err := old.OpenBranch(parent); err == nil {
					return errors.New("topic already exists; reload the conversation")
				}
			}
		}
		branch, err = parent.fork()
		if err != nil {
			return err
		}
		t.Root, t.Branch = parent.ID, branch.ID
		if err = files.WriteJSON(branch.File(topicFile), t); err == nil {
			err = files.WriteJSON(parent.File(topicsFile), append(list, t))
		}
		if err != nil {
			_ = branch.Remove(false)
		}
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return branch, nil
}

func (t Topic) sameAnchor(other Topic) bool {
	return t.Reply == other.Reply && t.Paragraph == other.Paragraph && t.Focus == other.Focus
}

// Topic links contain exact IDs, not user-supplied session prefixes.
func openTopic(id string) (Session, error) {
	s := Session{ID: id, Path: config.Path("sessions", id)}
	if err := s.checkLocation(); err != nil {
		return Session{}, err
	}
	return Open(s.Path)
}

func (t Topic) OpenBranch(parent Session) (Session, error) {
	if t.Root != parent.ID || t.Branch == parent.ID {
		return Session{}, errors.New("wrong topic parent")
	}
	b, err := openTopic(t.Branch)
	if err != nil {
		return Session{}, err
	}
	link, err := b.Topic()
	if err != nil {
		return Session{}, err
	}
	if link.Root != parent.ID || !link.sameAnchor(t) {
		return Session{}, errors.New("topic link changed")
	}
	return b, nil
}

type TopicNode struct {
	Session Session
	Link    Topic
	Parent  int // index in the tree, -1 for the root
}

// TopicTree orders whole subtrees newest first, directly after their parent.
// Only follow reciprocal links. A missing ancestor, stale child or cycle must
// never make the session we actually opened inaccessible.
func (s Session) TopicTree() []TopicNode {
	root := s
	seen := map[string]bool{s.ID: true}
	for {
		link, err := root.Topic()
		if err != nil || link.Root == "" || seen[link.Root] {
			break
		}
		parent, err := openTopic(link.Root)
		if err != nil {
			break
		}
		children, err := parent.Topics()
		if err != nil || !slices.ContainsFunc(children, func(t Topic) bool {
			return t.Root == parent.ID && t.Branch == root.ID && t.sameAnchor(link)
		}) {
			break
		}
		root = parent
		seen[root.ID] = true
	}
	clear(seen)
	var tree []TopicNode
	var visit func(Session, Topic, int)
	visit = func(node Session, link Topic, parent int) {
		seen[node.ID] = true
		i := len(tree)
		tree = append(tree, TopicNode{node, link, parent})
		children, _ := node.Topics()
		for _, t := range slices.Backward(children) {
			if !seen[t.Branch] {
				if child, err := t.OpenBranch(node); err == nil {
					visit(child, t, i)
				}
			}
		}
	}
	visit(root, Topic{}, -1)
	if !seen[s.ID] {
		return []TopicNode{{Session: s, Parent: -1}}
	}
	return tree
}

func (s Session) SetActiveTopic(branch string) error {
	return s.WithWriter(func(root Session) error {
		if branch == "" {
			err := os.Remove(root.File(activeTopicFile))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return files.WriteJSON(root.File(activeTopicFile), branch)
	})
}

// Only a root resume follows the saved focus. An explicit branch ID always
// opens that conversation, even if it has children of its own.
func (s Session) InteractiveResume(tree []TopicNode) Session {
	var id string
	if len(tree) > 1 && tree[0].Session.ID == s.ID && files.ReadJSON(s.File(activeTopicFile), &id) == nil {
		for _, node := range tree {
			if node.Session.ID == id {
				return node.Session
			}
		}
	}
	return s
}
