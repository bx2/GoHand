package session

import (
	"testing"

	"gohand/internal/files"
)

func TestTopicTreeOrderAndForkIsolation(t *testing.T) {
	root := newSession(t)
	branch, err := root.NewTopic(Topic{Focus: "first"})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := branch.NewTopic(Topic{Focus: "nested"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := root.NewTopic(Topic{Focus: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.NewTopic(Topic{Focus: "first"}); err == nil {
		t.Fatal("accepted duplicate")
	}
	if err := root.SetActiveTopic(leaf.ID); err != nil {
		t.Fatal(err)
	}
	for _, from := range []Session{root, branch, leaf, second} {
		tree := from.TopicTree()
		if len(tree) != 4 || tree[0].Session.ID != root.ID || tree[1].Session.ID != second.ID || tree[2].Session.ID != branch.ID || tree[3].Session.ID != leaf.ID || tree[3].Parent != 2 {
			t.Fatal(tree)
		}
		want := from.ID
		if want == root.ID {
			want = leaf.ID
		}
		if got := from.InteractiveResume(tree).ID; got != want {
			t.Fatalf("resume %s: got %s want %s", from.ID, got, want)
		}
	}
	for _, s := range []Session{root, branch} {
		fork, err := s.Fork()
		if err != nil {
			t.Fatal(err)
		}
		if topic, err := fork.Topic(); err != nil || topic.Root != "" {
			t.Fatal(topic, err)
		}
		if topics, err := fork.Topics(); err != nil || len(topics) != 0 {
			t.Fatal(topics, err)
		}
	}
}

func TestTopicTreeBrokenLink(t *testing.T) {
	root := newSession(t)
	branch, err := root.NewTopic(Topic{Focus: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if err = root.SetActiveTopic(branch.ID); err != nil {
		t.Fatal(err)
	}
	link, err := branch.Topic()
	if err != nil {
		t.Fatal(err)
	}
	link.Paragraph++
	if err = files.WriteJSON(branch.File(topicFile), link); err != nil {
		t.Fatal(err)
	}
	for _, from := range []Session{root, branch} {
		tree := from.TopicTree()
		if len(tree) != 1 || tree[0].Session.ID != from.ID || from.InteractiveResume(tree).ID != from.ID {
			t.Fatal(tree)
		}
	}
}
