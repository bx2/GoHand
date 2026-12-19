package cli

import (
	"testing"

	"gohand/internal/config"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestInitialPickerAfterRename(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, "instructions")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append("user", Item{"text": "original"}); err != nil {
		t.Fatal(err)
	}
	u := &app{opts: options{dir: c.Dir}}
	u.pickSession(true)
	for _, key := range []string{termui.Esc, "\x03", "\x04", termui.Enter} {
		u.key("\x12")
		if u.panel == nil || !u.panel.Prompt {
			t.Fatal("missing rename prompt")
		}
		u.panel.Input.Set("renamed")
		u.key(key)
		if u.panel == nil || !u.panel.Filter || u.quitting {
			t.Fatalf("key %q did not return to picker", key)
		}
		want := "original"
		if key == termui.Enter {
			want = "renamed"
		}
		if u.panel.Choices[0].Label != want {
			t.Fatalf("key %q: title %q", key, u.panel.Choices[0].Label)
		}
	}
	u.key(termui.Esc)
	if !u.quitting {
		t.Fatal("unable to exit picker")
	}
}
