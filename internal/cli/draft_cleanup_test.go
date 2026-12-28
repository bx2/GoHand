package cli

import (
	"strings"
	"testing"
)

func TestDiscardBindings(t *testing.T) {
	u := screenApp(t)
	u.pastes = map[string]string{}
	u.thumbnails = map[string]*previewImage{}
	u.addImage(shotA)
	u.thumbnails["[Image #1]"] = &previewImage{}
	u.paste(strings.Repeat("a", 2000))
	u.key("\x7f")
	u.key("\x7f")
	u.key("\x1f")
	if len(u.pastes) != 1 {
		t.Fatal("paste lost on undo")
	}
	u.key("\x03")
	if len(u.images)+len(u.pastes)+len(u.thumbnails) != 0 {
		t.Fatal("retained discarded bindings")
	}
	u.addImage(shotB)
	if u.editor.Text != "[Image #2] " {
		t.Fatal(u.editor.Text)
	}
}

func TestDraftRestoredAndThenDiscarded(t *testing.T) {
	u := screenApp(t)
	u.history = []string{"old"}
	u.historyAt = 1
	u.addImage(shotA)
	u.key("\x1b[A")
	if u.editor.Text != "old" || len(u.images) != 1 {
		t.Fatal("draft lost during recall")
	}
	u.key("\x1b[B")
	if u.editor.Text != "[Image #1] " {
		t.Fatal(u.editor.Text)
	}
	u.key("\x03")
	if len(u.images) != 0 {
		t.Fatal("draft copy retained")
	}
}

func TestDraftBudgetPrunesBindings(t *testing.T) {
	u := screenApp(t)
	const image, paste = "[Image #1]", "[Pasted text #1 +8 lines]"
	u.images = map[string]string{image: "image"}
	u.thumbnails = map[string]*previewImage{image: {}}
	u.pastes = map[string]string{paste: "paste"}
	u.editor.Set(strings.Repeat("x", 1<<20) + image + paste)
	u.pruneDrafts()
	u.editor.Replace(len(image+paste), "")
	u.pruneDrafts()
	if len(u.images) != 1 || len(u.pastes) != 1 {
		t.Fatal("lost bindings while undo was available")
	}
	for range 10 {
		u.editor.Insert("x")
	}
	u.pruneDrafts()
	if len(u.images)+len(u.pastes)+len(u.thumbnails) != 0 {
		t.Fatal("retained bindings after byte-budget eviction")
	}
}

func TestDraftBudgetKeepsImmediateRedo(t *testing.T) {
	u := screenApp(t)
	const image, paste = "[Image #1]", "[Pasted text #1 +8 lines]"
	u.images = map[string]string{image: "image"}
	u.pastes = map[string]string{paste: "paste"}
	u.editor.Set(strings.Repeat("x", (4<<20)-len(image)) + image)
	u.editor.Key("\x7f")
	u.editor.Insert(paste)
	u.pruneDrafts()

	// The larger paste pushes history over budget when moved to redo.
	// Discard the older image, not the paste we just undid.
	u.editor.Key("\x1f")
	u.pruneDrafts()
	if len(u.images) != 0 || u.pastes[paste] != "paste" {
		t.Fatal("discarded the wrong binding at the history limit")
	}
	u.editor.Key("\x1b_")
	if !strings.HasSuffix(u.editor.Text, paste) {
		t.Fatal("lost immediate redo")
	}
}

func TestPruneReplacedCut(t *testing.T) {
	u := screenApp(t)
	const image = "[Image #1]"
	u.images = map[string]string{image: "image"}
	u.editor.Set(strings.Repeat("x", 4<<20) + "\n" + image)
	u.editor.Key("\x17")
	u.pruneDrafts()
	u.editor.Insert("y") // Evict the image snapshot; the cut can still be yanked.
	u.pruneDrafts()
	if len(u.images) != 1 {
		t.Fatal("lost the cut binding")
	}
	u.editor.Key("\x17")
	u.pruneDrafts()
	if len(u.images) != 0 {
		t.Fatal("retained the replaced cut binding")
	}
}
