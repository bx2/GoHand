package model

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gohand/internal/config"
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
