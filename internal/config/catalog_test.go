package config

import (
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestSessionWindowFromCatalog(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const id = "test-future-model"
	cache := func(window int) {
		t.Helper()
		if err := files.WriteJSON(Path("models.json"), obj.Object{"models": obj.Object{id: obj.Object{"context_window": window}}}); err != nil {
			t.Fatal(err)
		}
	}
	settings := obj.Object{"model": id}
	c, err := New(t.TempDir(), true, settings, nil)
	if err != nil || c.Window != 0 {
		t.Fatal(c.Window, err)
	}
	resume := func(c Config, want int) {
		t.Helper()
		if err := files.WriteJSON(Path("session-config.json"), c); err != nil {
			t.Fatal(err)
		}
		got, err := Read(Path("session-config.json"))
		if err != nil || got.Window != want {
			t.Fatalf("resumed window=%d want %d, err=%v", got.Window, want, err)
		}
	}
	cache(345678)
	resume(c, 345678)
	for _, tc := range []struct {
		options            obj.Object
		initial, refreshed int
	}{
		{nil, 345678, 456789},
		{obj.Object{"context_window": 123456}, 123456, 123456},
		{obj.Object{"model_options": obj.Object{id: obj.Object{"context_window": 111111}}}, 111111, 111111},
	} {
		cache(345678)
		c, err := New(t.TempDir(), true, settings.With(tc.options), nil)
		if err != nil || c.Window != tc.initial {
			t.Fatalf("new window=%d want %d, err=%v", c.Window, tc.initial, err)
		}
		cache(456789)
		resume(c, tc.refreshed)
	}
	// Older sessions may have no model_defaults to distinguish a user setting.
	c.Defaults, c.Window = nil, 90000
	resume(c, 90000)
}
