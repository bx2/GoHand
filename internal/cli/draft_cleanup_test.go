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
