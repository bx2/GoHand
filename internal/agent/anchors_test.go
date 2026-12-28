package agent

import (
	"os"
	"strings"
	"testing"

	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestAnchorHistory(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("[#] first\n\n[#] second")}, []Item{say("[#1] revised")}, []Item{say("[#1] alternate\n\n[#] third")})
	a.Anchors = true
	submit(t, a, "ideas?")
	submit(t, a, "#1v1 change that")
	if !strings.Contains((*req)[0].String("instructions"), "Conversation anchors") || !strings.Contains(obj.Compact((*req)[1]), "anchors in order: #1v1=A00/v1 #2v1=A01/v1") {
		t.Fatal(*req)
	}
	if err := a.Rewind(1); err != nil {
		t.Fatal(err)
	}
	// Rebuild the index from the log. Neither the restored transcript nor
	// visible conversation contains the discarded revision.
	if err := os.Remove(a.Session.File("metadata.json")); err != nil {
		t.Fatal(err)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	resumed.Anchors = true
	submit(t, resumed, "alternative?")
	for _, want := range []string{"[#1v1] first", "[#2v1] second", "[#1v3] alternate", "[#3v1] third"} {
		page, err := resumed.Session.Search(want, 0)
		if err != nil || len(page.Matches) != 1 {
			t.Fatalf("%s: %v %v", want, page, err)
		}
	}
}

func TestAnchorsDisabled(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("[#] literal")})
	submit(t, a, "raw")
	if strings.Contains((*req)[0].String("instructions"), "Conversation anchors") {
		t.Fatal(*req)
	}
	for _, e := range a.Session.Visible() {
		if e.String("type") == "assistant" && (e.Bool("anchored") || e.String("text") != "[#] literal") {
			t.Fatal(e)
		}
	}
}

func TestToolProgressDoesNotAllocateAnchors(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("[#] checking"), agentCall("session_search", "find", Item{"query": "words"})}, []Item{say("[#] final")})
	a.Anchors = true
	submit(t, a, "check")
	page, err := a.Session.Search("[#1v1] final", 0)
	if err != nil || len(page.Matches) != 1 {
		t.Fatal(page, err)
	}
}
