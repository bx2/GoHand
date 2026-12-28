package model

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gohand/internal/config"
)

func TestPromptSize(t *testing.T) {
	for _, tc := range []struct {
		w, h         int
		original     bool
		wantW, wantH int
	}{
		{1600, 1600, false, 1600, 1600},
		{1601, 1601, false, 1600, 1600},
		{3840, 2160, false, 2048, 1152},
		{1, 40000, false, 1, 2048},
		{4000, 4000, true, 3200, 3200},
		{8000, 2000, true, 6000, 1500},
	} {
		if w, h := promptSize(tc.w, tc.h, tc.original); w != tc.wantW || h != tc.wantH {
			t.Errorf("%+v: got %dx%d", tc, w, h)
		}
	}
}

func TestImageBudget(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 3200, 320))); err != nil {
		t.Fatal(err)
	}
	source := buf.Bytes()
	check := func(data []byte, w, h int) {
		t.Helper()
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != w || cfg.Height != h {
			t.Fatalf("want %dx%d, got %+v: %v", w, h, cfg, err)
		}
	}
	b, err := Prepare(source, 0)
	if err != nil {
		t.Fatal(err)
	}
	check(b, 2048, 205)
	home := t.TempDir()
	path := filepath.Join(home, "screen.png")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{config.Responses, config.Chat} {
		c := config.Config{Provider: provider, Dir: home}
		parts := []Item{{"type": "input_image", "image_url": path}, {"type": "input_image", "image_url": DataURL(source)}}
		if provider == config.Responses {
			parts = append(parts, Item{"type": "input_image", "image_url": path, "detail": "original"})
		}
		input := []Item{User(provider, parts)}
		saved := Capture(c, home, input)
		for _, items := range [][]Item{saved, {User(provider, parts[1:2])}} {
			result := outgoing(c, home, items, nil)[0].Objects("content")
			for i, p := range result {
				data, err := inlineImage(imageURL(p))
				if err != nil {
					t.Fatal(err)
				}
				if i == 2 {
					check(data, 3200, 320)
				} else {
					check(data, 2048, 205)
				}
			}
		}
		data, _, err := Attachment(home, imageURL(saved[0].Objects("content")[0]))
		if err != nil || !bytes.Equal(data, source) {
			t.Fatal("snapshot changed", err)
		}
		c.ImageLimit = 1024
		limited := outgoing(c, home, saved, nil)[0].Objects("content")[0]
		data, err = inlineImage(imageURL(limited))
		if err != nil || len(data) > 1024 {
			t.Fatalf("byte limit: %d %v", len(data), err)
		}
	}
}
