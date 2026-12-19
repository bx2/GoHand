package cli

import (
	"os"
	"path/filepath"
	"testing"

	"gohand/internal/files"
)

func TestContextEditorPreservesActiveAndMissingTranscripts(t *testing.T) {
	for _, kind := range []string{"busy", "missing"} {
		t.Run(kind, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			defer u.screen.Close()
			if err := u.a.AddContext("saved by the owner"); err != nil {
				t.Fatal(err)
			}
			path := u.s.File("transcript.json")
			if kind == "busy" {
				lock, err := u.s.Lock()
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			} else if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			before := files.Text(path)
			editor := filepath.Join(t.TempDir(), "editor")
			if err := os.WriteFile(editor, []byte(`#!/bin/sh
printf '{"items":[]}' > "$1"
`), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TEST_EDITOR", editor)
			t.Setenv("VISUAL", `"$TEST_EDITOR"`)
			u.slash("/context", "")
			if after := files.Text(path); after != before {
				t.Fatalf("/context overwrote %s transcript with %q", kind, after)
			}
			if len(u.log) == 0 || u.log[len(u.log)-1].String("type") != "error" {
				t.Fatal("expected an explanation instead of starting the editor")
			}
		})
	}
}
