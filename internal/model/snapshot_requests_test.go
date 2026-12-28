package model

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"

	"gohand/internal/config"
)

func TestHTTPSResolvesSavedSnapshots(t *testing.T) {
	home := t.TempDir()
	png := []byte("\x89PNG\r\n\x1a\nimage")
	ref, err := storeSnapshot(home, png)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{config.Chat, config.Responses} {
		r := Request{Config: config.Config{Provider: provider}, Home: home, Items: []Item{User(provider, []Item{{"type": "input_image", "image_url": ref}})}}
		body := r.Body(false, false)
		items := body.Objects("input")
		if provider == config.Chat {
			items = body.Objects("messages")
		}
		part := items[len(items)-1].Objects("content")[0]
		if imageURL(part) != DataURL(png) {
			t.Fatal(provider, part)
		}
	}
}

func TestResizedSnapshotReplay(t *testing.T) {
	home := t.TempDir()
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 3200, 48))); err != nil {
		t.Fatal(err)
	}
	ref, err := storeSnapshot(home, src.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(src.Bytes(), 0)
	if err != nil {
		t.Fatal(err)
	}
	check := func(provider, detail string, limit int, want string) {
		t.Helper()
		part := Item{"type": "input_image", "image_url": ref, "detail": detail}
		items := []Item{{"role": "user", "content": []Item{part}}}
		c := config.Config{Provider: provider, ImageLimit: limit}
		got := outgoing(c, home, items, nil)[0].Objects("content")[0]
		if want == "" {
			if !strings.Contains(got.String("text"), "image not sent") {
				t.Fatal("expected image rejection", got)
			}
		} else if imageURL(got) != want || imageDetail(got) != detail || imageURL(part) != ref {
			t.Fatal("changed image, detail or transcript", got)
		}
	}
	url := DataURL(prepared)
	check(config.Chat, "auto", 0, url)
	if wireImages.get(wireImageKey{hash: imageHash(src.Bytes())}) != url {
		t.Fatal("resized image was not cached")
	}
	check(config.Chat, "high", 0, url)
	check(config.Chat, "high", 1, "")
	check(config.Responses, "original", 0, DataURL(src.Bytes()))
	check(config.Responses, "high", 0, url)

	_, path, err := Attachment(home, ref)
	if err != nil {
		t.Fatal(err)
	}
	wrong := strings.TrimSuffix(path, ".png") + ".jpeg"
	if err := os.Rename(path, wrong); err != nil {
		t.Fatal(err)
	}
	check(config.Chat, "auto", 0, "")
	if err := os.Remove(wrong); err != nil {
		t.Fatal(err)
	}
	check(config.Chat, "auto", 0, "")
	changed := bytes.Clone(src.Bytes())
	changed[len(changed)-1] ^= 1
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	check(config.Chat, "auto", 0, "")
}

func TestWireImageCacheBounds(t *testing.T) {
	for _, n := range []int{1, 2 * maxWireBytes / maxWireImages} {
		cache := wireImageCache{urls: make(map[wireImageKey]string)}
		url := strings.Repeat("x", n)
		var wg sync.WaitGroup
		for i := range maxWireImages + 1 {
			wg.Go(func() {
				key := wireImageKey{limit: i}
				cache.put(key, url)
				cache.put(key, url)
				cache.get(key)
			})
		}
		wg.Wait()
		want := min(maxWireImages, maxWireBytes/n)
		if len(cache.urls) != want || cache.size != want*n {
			t.Fatalf("cached %d URLs, %d bytes; want %d URLs of %d bytes", len(cache.urls), cache.size, want, n)
		}
	}
}
