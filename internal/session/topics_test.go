package session

import "testing"

func TestTopicVersionAndForkIsolation(t *testing.T) {
	root := newSession(t)
	branch, err := root.NewTopic(Topic{Focus: "first"})
	if err != nil {
		t.Fatal(err)
	}
	link, err := branch.Topic()
	if err != nil {
		t.Fatal(err)
	}
	if err = root.ResolveTopic(link, "old"); err != nil {
		t.Fatal(err)
	}
	reviewed, err := root.Topics()
	if err != nil || len(reviewed) != 1 {
		t.Fatal(reviewed, err)
	}
	if err = root.ResolveTopic(link, "updated"); err != nil {
		t.Fatal(err)
	}
	if err = root.DropTopic(reviewed[0]); err == nil {
		t.Fatal("stale drop")
	}
	if err = root.ReconcileTopics(reviewed); err != nil {
		t.Fatal(err)
	}
	list, err := root.Topics()
	if err != nil || len(list) != 1 || list[0].Reconciled || list[0].Decision != "updated" {
		t.Fatal(list, err)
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
