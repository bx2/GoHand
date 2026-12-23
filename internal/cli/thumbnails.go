package cli

import (
	"strings"

	"gohand/internal/model"
	"gohand/internal/termui"
)

// A preview belongs to one attachment, not to the marker text or the
// image bytes. Two copies of the same screenshot need distinct placements.
type previewImage struct {
	url    string
	thumb  *termui.Thumbnail
	failed bool
}

type timelineStrip struct {
	row, height int
	images      []*previewImage
}

// Size strips inside the conversation. The frame translates their placements
// to screen coordinates together with the text cursor.
func (u *app) imageScreen() *termui.Terminal {
	s := u.screen
	s.Width = u.pane().width
	return &s
}

func (u *app) previewsEnabled() bool {
	return u.screen.Graphics && u.opts.settings["image_previews"] != false
}

// Only consider explicit attachment markers in the current draft. Never read
// a path from half-typed text, the conversation, or a model response.
func (u *app) draftImages(bottom, maxRows int) ([]termui.Placement, int) {
	if !u.previewsEnabled() || len(u.images) == 0 || maxRows < 2 || u.searching || u.shortcuts || len(u.menu) > 0 || strings.HasPrefix(u.editor.Text, "!") {
		return nil, 0
	}
	var images []*previewImage
	seen := map[string]bool{}
	for _, key := range imageMarker.FindAllString(unquoted(u.editor.Text), -1) {
		if len(images) == maxAttachments {
			break
		}
		url := u.images[key]
		if url == "" || seen[key] {
			continue
		}
		seen[key] = true
		if u.thumbnails[key] == nil {
			u.thumbnails[key] = &previewImage{url: url}
		}
		images = append(images, u.thumbnails[key])
	}
	return u.imageScreen().ImageStrip(u.readyImages(images), bottom, maxRows)
}

// When a draft is sent, move its previews into that message. Recalling the
// same marker later creates a fresh placement instead of moving the old one.
func (u *app) addUser(e Item) {
	pos := len(u.log)
	e["type"] = "user"
	u.log = append(u.log, e)
	if !u.previewsEnabled() || len(u.thumbnails) == 0 {
		return
	}
	images := u.messageImages(pos, e)
	if len(images) == 0 {
		return
	}
	// Use markers only to transfer already prepared pixels. Never infer
	// attachments from the caption, including after a session is reopened.
	for _, key := range imageMarker.FindAllString(unquoted(e.String("text")), -1) {
		draft := u.thumbnails[key]
		if draft != nil && draft.url == images[0].url {
			images[0] = draft
			delete(u.thumbnails, key)
			images = images[1:]
			if len(images) == 0 {
				break
			}
		}
	}
}

// Positions are stable until reloadHistory. On resume the attachment itself
// is authoritative: a marker can be reused or have no backing image at all.
func (u *app) messageImages(pos int, e Item) []*previewImage {
	if images, ok := u.sentImages[pos]; ok {
		return images
	}
	attachments := e.Objects("attachments")
	if len(attachments) == 0 {
		return nil
	}
	var images []*previewImage
	for _, att := range attachments[:min(len(attachments), maxAttachments)] {
		url := att.String("image_url")
		if model.IsAttachment(url) {
			images = append(images, &previewImage{url: url})
		}
	}
	if u.sentImages == nil {
		u.sentImages = make(map[int][]*previewImage)
	}
	u.sentImages[pos] = images
	return images
}

// Reserve the same rows before and after decoding so search, selection and
// scrolling use one coordinate system, including for offscreen messages.
func (u *app) reserveImages(t *timeline, pos int, e Item) {
	height := min(5, u.pane().height/6)
	if !u.previewsEnabled() || height < 2 || e["attachments"] == nil {
		return
	}
	images := u.messageImages(pos, e)
	if u.imageScreen().ImageColumns(len(images)) == 0 {
		return
	}
	for _, image := range images {
		if image.failed {
			continue
		}
		t.strips = append(t.strips, timelineStrip{len(t.rows), height, images})
		line := band + strings.Repeat(" ", t.width) + reset
		for range height {
			t.rows = append(t.rows, line)
		}
		return
	}
}

func (u *app) placeImages(strips []timelineStrip, top, end int) {
	for _, strip := range strips {
		if strip.row >= end || strip.row+strip.height <= top {
			continue
		}
		ps, height := u.imageScreen().ImageStrip(u.readyImages(strip.images), strip.row+strip.height, strip.height)
		for _, p := range ps {
			p.X++ // align with the message text
			p.Y -= (strip.height - height) / 2
			if clipped, ok := p.InViewport(top, end); ok {
				u.placements = append(u.placements, clipped)
			}
		}
	}
}

func (u *app) readyImages(images []*previewImage) []*termui.Thumbnail {
	var ready []*termui.Thumbnail
	for _, image := range images {
		if image.thumb != nil {
			ready = append(ready, image.thumb)
		} else if !image.failed && !u.loadingThumbnail {
			u.loadThumbnail(image)
		}
	}
	return ready
}

// Decode at most one visible attachment at a time, away from the editor and
// the network worker. Only the UI goroutine updates the cache. A result from
// a previous session belongs to its old attachment, even if markers repeat.
func (u *app) loadThumbnail(image *previewImage) {
	u.loadingThumbnail = true
	home, url, events, ctx := u.s.Path, image.url, u.events, u.ctx
	go func() {
		var thumb *termui.Thumbnail
		if data, _, err := model.Attachment(home, url); err == nil {
			thumb = termui.NewThumbnail(data)
		}
		select {
		case events <- event{done: func() {
			image.thumb = thumb
			image.failed = thumb == nil
			if image.failed {
				u.layoutCache = layoutCache{}
			}
			u.loadingThumbnail = false
		}}:
		case <-ctx.Done():
		}
	}()
}
