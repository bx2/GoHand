package cli

import (
	"encoding/base64"
	"strings"

	"gohand/internal/termui"
)

// Only consider explicit attachment markers in the current draft. Never read
// a path from half-typed text, the conversation, or a model response.
func (u *app) draftImages(bottom, maxRows int) ([]termui.Placement, int) {
	if !u.screen.Graphics || u.opts.settings["image_previews"] == false || len(u.images) == 0 || maxRows < 2 || u.searching || u.shortcuts || len(u.menu) > 0 || strings.HasPrefix(u.editor.Text, "!") {
		return nil, 0
	}
	var images []*termui.Thumbnail
	seen := map[string]bool{}
	for _, key := range imageMarker.FindAllString(u.editor.Text, -1) {
		if len(seen) == maxAttachments {
			break
		}
		url := u.images[key]
		if url == "" || seen[key] {
			continue
		}
		seen[key] = true
		if thumb, ready := u.thumbnails[key]; ready {
			if thumb != nil {
				images = append(images, thumb)
			}
		} else if !u.loadingThumbnail {
			u.loadThumbnail(key, url)
		}
	}
	return u.screen.ImageStrip(images, bottom, maxRows)
}

// Decode at most one visible attachment at a time, away from the editor and
// the network worker. Only the UI goroutine updates the cache. A result from
// a previous session belongs to its old map, even if marker names repeat.
func (u *app) loadThumbnail(key, url string) {
	u.loadingThumbnail = true
	cache, events, ctx := u.thumbnails, u.events, u.ctx
	go func() {
		_, payload, _ := strings.Cut(url, ",")
		data, _ := base64.StdEncoding.DecodeString(payload)
		thumb := termui.NewThumbnail(data)
		select {
		case events <- event{done: func() {
			cache[key] = thumb
			u.loadingThumbnail = false
		}}:
		case <-ctx.Done():
		}
	}()
}
