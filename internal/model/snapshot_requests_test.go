package model

import (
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
