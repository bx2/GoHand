package cli

import (
	"slices"
	"strings"
	"unsafe"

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
	return u.screen.ImageStrip(u.readyImages(images), bottom, maxRows)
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
		if draft != nil && sameImageRef(draft.url, images[0].url) {
			images[0] = draft
			delete(u.thumbnails, key)
			images = images[1:]
			if len(images) == 0 {
				break
			}
		}
	}
}

// Two pastes of identical pixels are independent drafts. Match inline URLs
// only when they share the allocation we want to release. Compare addresses
// directly without retaining or dereferencing them. Snapshots are named by hash.
func sameImageRef(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	if strings.HasPrefix(a, "data:image/") {
		return unsafe.StringData(a) == unsafe.StringData(b)
	}
	return a == b
}

// A submission keeps its own slice through queueing and requeueing. Captions
// and marker numbers alone do not identify a prompt.
func sameImages(a, b []Item) bool {
	return len(a) > 0 && len(b) > 0 && &a[0] == &b[0]
}

// SnapshotParts preserves slot order and leaves data URLs intact on failure.
// Replace only UI references, never the parts still in use by the worker.
func (u *app) savedImages(pos int, saved []Item) {
	if len(saved) == 0 || pos < 0 || pos >= len(u.log) {
		return
	}
	e := u.log[pos]
	parts := e.Objects("attachments")
	if len(parts) != len(saved) || sameImages(parts, saved) {
		return
	}
	e["attachments"] = saved
	for i, image := range u.sentImages[pos] {
		image.url = saved[i].String("image_url")
	}

	// Recall, withdrawal and resubmission can all create aliases of the
	// same paste with different captions, markers or attachment slices.
	snapshot := func(url string) Item {
		if strings.HasPrefix(url, "data:image/") {
			for i, part := range parts {
				if sameImageRef(url, part.String("image_url")) && saved[i].String("image_url") != url {
					return saved[i]
				}
			}
		}
		return nil
	}
	for key, url := range u.images {
		if part := snapshot(url); part != nil {
			u.images[key] = part.String("image_url")
			if preview := u.thumbnails[key]; preview != nil {
				preview.url = u.images[key]
			}
		}
	}
	for i, old := range u.historyImages {
		if sameImages(old, parts) {
			u.historyImages[i] = saved
			continue
		}
		for j, part := range old {
			if replacement := snapshot(part.String("image_url")); replacement != nil {
				if sameImages(old, u.historyImages[i]) {
					// Pending rows must keep their identity until delivery.
					if u.pendingImages(old) {
						break
					}
					u.historyImages[i] = slices.Clone(old)
				}
				u.historyImages[i][j] = replacement
			}
		}
	}
}

func (u *app) pendingImages(parts []Item) bool {
	if u.imagePrompt != 0 && sameImages(parts, u.log[u.imagePrompt-1].Objects("attachments")) {
		return true
	}
	return slices.ContainsFunc(u.queued, func(q queuedMessage) bool { return sameImages(parts, q.Images) })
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
	height := min(5, u.screen.Height/6)
	if !u.previewsEnabled() || height < 2 || e["attachments"] == nil {
		return
	}
	images := u.messageImages(pos, e)
	if u.screen.ImageColumns(len(images)) == 0 {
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
		ps, height := u.screen.ImageStrip(u.readyImages(strip.images), strip.row+strip.height, strip.height)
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
