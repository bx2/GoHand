package model

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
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

func TestImageBudgetInline(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4096, 16))); err != nil {
		t.Fatal(err)
	}
	part := Item{"type": "image_url", "image_url": Item{"url": DataURL(buf.Bytes()), "detail": "high", "option": true}, "extra": "keep"}
	oversized := "data:image/png;base64," + strings.Repeat("A", base64.StdEncoding.EncodedLen(ImageMax)+4)
	items := []Item{{"role": "user", "content": []Item{part, {"type": "image_url", "image_url": Item{"url": oversized}}}}}
	out := Outgoing(config.Chat, "", items)[0].Objects("content")
	if imageURL(out[0]) == imageURL(part) || out[0]["extra"] != "keep" || out[0].Get("image_url")["option"] != true {
		t.Fatal("resized image lost provider options")
	}
	if out[1].String("type") != "text" || !strings.Contains(out[1].String("text"), "image not sent") {
		t.Fatal("oversized inline payload was not omitted")
	}
}

func TestImageBudgetJPEGOrientation(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 4096, 256)), nil); err != nil {
		t.Fatal(err)
	}
	// EXIF IFD0 Orientation = 6 (rotate 90 degrees clockwise).
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	src := append([]byte{0xff, 0xd8}, exif...)
	data, err := Prepare(append(src, buf.Bytes()[2:]...), 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 128 || cfg.Height != 2048 {
		t.Fatalf("rotated dimensions: %+v %v", cfg, err)
	}
}
