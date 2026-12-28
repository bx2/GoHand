package model

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestViewImageSnapshot(t *testing.T) {
	home := t.TempDir()
	c := config.Config{Provider: config.Responses, Dir: t.TempDir()}
	path := filepath.Join(c.Dir, "shot.png")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nbroken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ViewImage(c, home, path, ""); err == nil {
		t.Fatal("accepted broken PNG")
	}
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 3200, 32))); err != nil {
		t.Fatal(err)
	}
	// Keep the full IHDR but no pixels. Original detail fits without resizing.
	if err := os.WriteFile(path, src.Bytes()[:33], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ViewImage(c, home, path, "original"); err == nil {
		t.Fatal("accepted truncated PNG with valid dimensions")
	}
	if err := os.WriteFile(path, src.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		detail, want string
		width        int
	}{{"", "high", 2048}, {"original", "original", 3200}} {
		p, err := ViewImage(c, home, "shot.png", tc.detail)
		if err != nil || p["type"] != "input_image" || imageDetail(p) != tc.want || !strings.HasPrefix(imageURL(p), "gohand-image:") {
			t.Fatal(p, err)
		}
		b, _, err := Attachment(home, imageURL(p))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width != tc.width {
			t.Fatal(cfg, err)
		}
	}
	c.Provider = config.Chat
	for _, detail := range []string{"original", "invalid"} {
		if _, err := ViewImage(c, home, path, detail); err == nil {
			t.Fatal("accepted", detail)
		}
	}
}

func TestToolImageReplay(t *testing.T) {
	home := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	url := DataURL(buf.Bytes())
	p := Item{"type": "input_image", "image_url": url, "detail": "high"}
	for _, provider := range []string{config.Chat, config.Responses} {
		if obj.Compact(ImageToolResult(provider, "id", "failed", nil)) != obj.Compact(ToolResult(provider, "id", "failed")) {
			t.Fatal("changed text result")
		}
		inline := []Item{ImageToolResult(provider, "id", "shot", p)}
		saved := SnapshotImages(home, inline)
		if strings.Contains(obj.Compact(saved), url) || obj.Compact(RestoreTraceImages(home, saved)) != obj.Compact(inline) {
			t.Fatal("trace round trip", provider)
		}
		fork := t.TempDir()
		if err := CopySnapshots(home, fork, saved); err != nil {
			t.Fatal(err)
		}
		key := ImagePartsKey(saved[0])
		parts := Outgoing(provider, fork, saved)[0].Objects(key)
		if len(parts) != 2 || imageURL(parts[1]) != url || imageDetail(parts[1]) != "high" {
			t.Fatal(parts)
		}
		if got := Convert(Convert(saved, config.Chat), config.Responses); obj.Compact(got) != obj.Compact(Convert(saved, config.Responses)) || len(got[0].Objects("output")) != 2 {
			t.Fatal(got)
		}
		stripped, n := StripImages(provider, saved)
		if n != 1 || !strings.Contains(Text(stripped[0][key]), "removed") || strings.Contains(obj.Compact(stripped), "gohand-image:") {
			t.Fatal(stripped)
		}
	}
}

func TestChatToolImageOrdering(t *testing.T) {
	p := Item{"type": "input_image", "image_url": "https://example.org/a.png", "detail": "high"}
	items := []Item{
		ImageToolResult(config.Chat, "one", "first", p),
		ToolResult(config.Chat, "two", "plain"),
		ImageToolResult(config.Chat, "three", "third", p),
		Assistant(config.Chat, "next"),
		ImageToolResult(config.Chat, "four", "last", p),
	}
	before := obj.Compact(items)
	req := Request{Config: config.Config{Provider: config.Chat}, Items: items}
	msgs := req.Body(false, false).Objects("messages")
	if len(msgs) != 8 || msgs[1]["content"] != "first" || msgs[2]["content"] != "plain" || msgs[3]["content"] != "third" ||
		msgs[4]["role"] != "user" || msgs[5]["role"] != "assistant" || msgs[7]["role"] != "user" || obj.Compact(items) != before {
		t.Fatal(msgs)
	}
	blocks := msgs[4].Objects("content")
	if len(blocks) != 4 || !strings.Contains(blocks[0].String("text"), "first") || !strings.Contains(blocks[2].String("text"), "third") ||
		imageURL(blocks[1]) != imageURL(p) || imageDetail(blocks[3]) != "high" {
		t.Fatal(blocks)
	}
}
