package cli

import (
	"strings"
	"testing"

	"gohand/internal/termui"
)

func TestPasteKeepsRestorableMarkersLiteral(t *testing.T) {
	const marker = "[Pasted text #1 +21 lines]"
	body := strings.Repeat("line\n", 20)
	for _, how := range []string{"history", "saved draft", "undo", "cut"} {
		t.Run(how, func(t *testing.T) {
			u := screenApp(t)
			u.pastes = map[string]string{}
			var restore []string
			switch how {
			case "history":
				u.rememberInput(marker)
				restore = []string{termui.Up}
			case "saved draft":
				u.rememberInput("older")
				u.editor.Set(marker)
				u.key(termui.Up)
				restore = []string{termui.Down}
			case "undo":
				u.editor.Set(marker)
				u.key("\x7f")
				restore = []string{"\x1f", "\x1f"} // undo paste and deletion
			case "cut":
				u.editor.Set(marker)
				u.key("\x15")
				u.editor.Set("")                   // keep the cut without its undo snapshot
				restore = []string{"\x03", "\x19"} // clear and yank
			}
			u.key(termui.Paste + body)
			if !strings.HasSuffix(u.expandPastes(u.editor.Text), body+" ") {
				t.Fatal("paste lost its expansion")
			}
			for _, key := range restore {
				u.key(key)
			}
			if got := u.expandPastes(u.editor.Text); got != marker {
				t.Fatalf("restored literal expanded to %q", got)
			}
		})
	}
}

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
