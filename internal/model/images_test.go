package model

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestSessionImageLinks(t *testing.T) {
	for _, provider := range []string{config.Responses, config.Chat} {
		t.Run(provider, func(t *testing.T) {
			c := config.Config{Dir: t.TempDir(), Provider: provider}
			home := t.TempDir()
			image := []byte("\x89PNG\r\n\x1a\nexample")
			hash := fmt.Sprintf("%x", sha256.Sum256(image))
			path := filepath.Join(c.Dir, "shot.png")
			if err := os.WriteFile(path, image, 0600); err != nil {
				t.Fatal(err)
			}
			items := func(link string) []Item {
				return []Item{User(provider, []Item{{"type": "input_image", "image_url": link}})}
			}
			link := func(input []Item) string { return imageURL(input[0].Objects("content")[0]) }
			saved := Capture(c, home, items(path))
			if got := link(saved); got != "gohand-image:"+hash {
				t.Errorf("unexpected snapshot URL: %q", got)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			before := link(saved)
			if got := link(Outgoing(provider, home, saved)); got != DataURL(image) || link(saved) != before {
				t.Errorf("could not resolve %q without changing the saved link: %q", before, got)
			}
			for _, external := range []string{"https://host/example-image:" + hash, DataURL(image), "custom-image:" + hash} {
				if got := link(Outgoing(provider, home, items(external))); got != external {
					t.Errorf("unexpected rewrite of %q to %q", external, got)
				}
			}
		})
	}
}

func TestAttachmentReferences(t *testing.T) {
	home := t.TempDir()
	data := []byte("\x89PNG\r\n\x1a\nexample")
	url := DataURL(data)
	for _, provider := range []string{config.Chat, config.Responses} {
		msg := User(provider, []Item{Input("hello"), {"type": "input_image", "image_url": url, "detail": "high"}})
		items := []Item{msg}
		before := obj.Compact(items)
		saved := SnapshotImages(home, items)
		if obj.Compact(items) != before || strings.Contains(obj.Compact(saved), url) || obj.Compact(RestoreTraceImages(home, saved)) != before {
			t.Fatal("bad round trip", provider)
		}
		if obj.Compact(Outgoing(provider, home, saved)) != before {
			t.Fatal("wire data changed", provider)
		}
	}
	hash := imageHash(data)
	dir := filepath.Join(home, "image-blobs")
	file := filepath.Join(dir, hash)
	if err := os.Rename(file+".png", file); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"freehand-image:", "gohand-image:"} {
		if b, _, err := Attachment(home, prefix+hash); err != nil || string(b) != string(data) {
			t.Fatal("missing legacy blob", err)
		}
	}
	if err := os.Rename(file, filepath.Join(home, "outside.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "outside.png"), file+".png"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"gohand-image:" + hash, "gohand-image:../outside.png", file, "file://" + file, "https://example.com/image.png", "data:image/jpeg;base64,iVBORw0KGgo="} {
		if _, _, err := Attachment(home, ref); err == nil {
			t.Fatal("accepted unsafe attachment", ref)
		}
	}
	if got := storeInline(home, url); got != url {
		t.Fatal("failed storage should preserve the image inline")
	}
}

func TestCaptureOnlyRoundtrippableInlineImages(t *testing.T) {
	home := t.TempDir()
	url := DataURL([]byte("\x89PNG\r\n\x1a\ninline"))
	for _, tc := range []struct {
		provider string
		part     Item
	}{
		{config.Responses, Item{"type": "input_image", "image_url": url, "detail": "auto"}},
		{config.Chat, Item{"type": "image_url", "image_url": map[string]any{"url": url, "detail": "low"}, "cache_control": Item{"type": "ephemeral"}}},
	} {
		c := config.Config{Provider: tc.provider}
		unknown := tc.part.With(Item{"provider-option": "keep"})
		invalid := Item{"type": "input_image", "image_url": "data:image/png;base64,invalid"}
		parts := []Item{tc.part, unknown, invalid}
		input := []Item{{"role": "user", "content": parts}}
		before := obj.Compact(input)
		got := Capture(c, home, input)
		blocks := got[0].Objects("content")
		if !strings.HasPrefix(imageURL(blocks[0]), "gohand-image:") || imageURL(blocks[1]) != url || imageURL(blocks[2]) != imageURL(invalid) {
			t.Fatal("wrong image eligibility")
		}
		if obj.Compact(Outgoing(c.Provider, home, got)) != before || obj.Compact(input) != before {
			t.Fatal("changed native input or modified caller")
		}
		if obj.Compact(Capture(c, "", input)) != before {
			t.Fatal("storage failure changed the image")
		}
	}
}

func TestReplayImageLimit(t *testing.T) {
	// The padding survives a verbatim replay, not a resize.
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	original := append(pngData.Bytes(), make([]byte, 1024)...)
	resized, err := Prepare(original, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{config.Responses, config.Chat} {
		t.Run(provider, func(t *testing.T) {
			r := Request{Home: t.TempDir(), Config: config.Config{Provider: provider, Model: "example", ImageLimit: 1024}}
			image := Item{"type": "input_image", "image_url": DataURL(original), "detail": "auto"}
			prompt := User(provider, []Item{Input("look"), image})
			r.Items = append(SnapshotImages(r.Home, []Item{prompt}), prompt)
			before := obj.Compact(r.Items)
			for _, limit := range []int{1024, 512, 2048} {
				r.Config.ImageLimit = limit
				body := obj.Compact(r.Body(false, false))
				switch limit {
				case 1024:
					if strings.Count(body, DataURL(resized)) != 2 {
						t.Fatal("oversized history was not resized")
					}
				case 512:
					if strings.Contains(body, "data:image/") || strings.Count(body, "image not sent") != 2 {
						t.Fatal("unresizable history was not explained")
					}
				case 2048:
					if strings.Count(body, DataURL(original)) != 2 {
						t.Fatal("switching back did not restore the original images")
					}
				}
				if obj.Compact(r.Items) != before {
					t.Fatal("modified the transcript on replay")
				}
			}
		})
	}
}
