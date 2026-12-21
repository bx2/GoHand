package session

import (
	"errors"
	"os"
	"slices"
	"strings"

	"gohand/internal/files"
)

// Topic metadata stays outside both the model transcript and the copied
// event log. Ordinary forks never inherit pending decisions or parent links.
type Topic struct {
	Root, Branch     string
	Reply, Paragraph int
	Focus, Decision  string
	Reconciled       bool
}

const topicFile = "topic.json"
const topicsFile = "topics.json"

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
	branch, err := s.Fork()
	if err != nil {
		return Session{}, err
	}
	t.Root, t.Branch = s.ID, branch.ID
	if err = files.WriteJSON(branch.File(topicFile), t); err != nil {
		_ = branch.Remove(false)
		return Session{}, err
	}
	err = s.updateTopics(func(list []Topic) ([]Topic, error) {
		for _, old := range list {
			if old.Reply == t.Reply && old.Paragraph == t.Paragraph && old.Focus == t.Focus {
				return nil, errors.New("topic already exists; reload the conversation")
			}
		}
		return append(list, t), nil
	})
	if err != nil {
		_ = branch.Remove(false)
		return Session{}, err
	}
	return branch, nil
}

func (t Topic) OpenBranch(root Session) (Session, error) {
	if t.Root != root.ID || t.Branch == root.ID {
		return Session{}, errors.New("wrong topic parent")
	}
	b, err := Find(t.Branch)
	if err != nil {
		return Session{}, err
	}
	link, err := b.Topic()
	if err != nil {
		return Session{}, err
	}
	if link.Root != root.ID || b.ID != t.Branch || link.Focus != t.Focus {
		return Session{}, errors.New("topic link changed")
	}
	return b, nil
}

func (s Session) updateTopics(change func([]Topic) ([]Topic, error)) error {
	return s.WithWriter(func(root Session) error {
		list, err := root.Topics()
		if err != nil {
			return err
		}
		next, err := change(list)
		if err != nil {
			return err
		}
		return files.WriteJSON(root.File(topicsFile), next)
	})
}

func (s Session) ResolveTopic(t Topic, decision string) error {
	if strings.TrimSpace(decision) == "" {
		return errors.New("empty decision")
	}
	return s.updateTopics(func(list []Topic) ([]Topic, error) {
		if _, err := t.OpenBranch(s); err != nil {
			return nil, err
		}
		t.Decision, t.Reconciled = decision, false
		for i, old := range list {
			if old.Branch == t.Branch {
				list[i] = t
				return list, nil
			}
		}
		return nil, errors.New("topic not found")
	})
}

// Apply only the versions the user reviewed. Another terminal may have
// resolved a topic while this terminal was showing the review panel.
func (s Session) ReconcileTopics(reviewed []Topic) error {
	return s.updateTopics(func(list []Topic) ([]Topic, error) {
		for i, t := range list {
			if slices.Contains(reviewed, t) {
				list[i].Reconciled = true
			}
		}
		return list, nil
	})
}

func (s Session) DropTopic(t Topic) error {
	return s.updateTopics(func(list []Topic) ([]Topic, error) {
		i := slices.Index(list, t)
		if i < 0 || t.Decision == "" || t.Reconciled {
			return nil, errors.New("decision changed; review again")
		}
		branch, err := t.OpenBranch(s)
		if err != nil {
			return nil, err
		}
		if err = branch.Remove(false); err != nil {
			return nil, err
		}
		return slices.Delete(list, i, i+1), nil
	})
}

func (s Session) EditDecision(t Topic, value string) error {
	if value == "" {
		return errors.New("empty decision")
	}
	return s.updateTopics(func(list []Topic) ([]Topic, error) {
		i := slices.Index(list, t)
		if i < 0 || t.Reconciled || t.Decision == "" {
			return nil, errors.New("decision changed; review again")
		}
		list[i].Decision = value
		return list, nil
	})
}

// Keep navigation separate from decisions: moving between conversations
// must not invalidate another terminal's pending decision review.
const activeTopicFile = "active-topic.json"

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

// InteractiveResume follows only a registered child with a matching backlink.
// A deleted or stale target must never prevent access to the root.
func (s Session) InteractiveResume() Session {
	var id string
	if files.ReadJSON(s.File(activeTopicFile), &id) != nil || id == "" {
		return s
	}
	list, err := s.Topics()
	if err != nil {
		return s
	}
	for _, t := range list {
		if t.Branch == id {
			if b, err := t.OpenBranch(s); err == nil {
				return b
			}
			break
		}
	}
	return s
}
