package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gohand/internal/agent"
	"gohand/internal/model"
)

// A draft, its queued submission and its recall entry can all refer to the
// same paste. Only the UI updates this part, before handing it to the agent.
type imageUpload struct {
	resize       func() ([]byte, error)
	marker, path string
	part         Item
	before       []Item // earlier candidates for a spare path
}

// Retain the submitted marker (empty for paths), not a later draft's bindings.
type pendingImage string
type failedImage string

func imagePart(url any) Item {
	return Item{"type": "input_image", "detail": "auto", "image_url": url}
}

func preparingImages(parts []Item) bool {
	return slices.ContainsFunc(parts, func(p Item) bool {
		_, pending := p["image_url"].(pendingImage)
		return pending
	})
}

func readyCount(parts []Item) int {
	var n int
	for _, part := range parts {
		if part.String("image_url") != "" {
			n++
		}
	}
	return n
}

func (u *app) pastePart(marker, url string) Item {
	if url != "" {
		return imagePart(url)
	}
	for _, job := range u.uploads {
		if job.marker == marker {
			return job.part
		}
	}
	return imagePart(failedImage(marker))
}

func (u *app) pathImage(path, raw string, before []Item) (Item, error) {
	// Freeze the file at Enter, not when this job reaches the front.
	b, err := model.ReadImage(path, model.ImageMax)
	if err != nil {
		return nil, err
	}
	resize, err := model.PlanResize(b, u.c.ImageLimit)
	if err != nil {
		return nil, err
	}
	if resize == nil {
		return imagePart(model.DataURL(b)), nil
	}
	return u.scheduleImage(resize, "", raw, before), nil
}

func (u *app) scheduleImage(resize func() ([]byte, error), marker, path string, before []Item) Item {
	job := &imageUpload{resize: resize, marker: marker, path: path, part: imagePart(pendingImage(marker))}
	if len(before) >= maxAttachments {
		job.before = before
	}
	u.uploads = append(u.uploads, job)
	if len(u.uploads) == 1 {
		u.resizeNext()
	}
	return job.part
}

// Keep at most one decoded original and its resize buffers in memory.
func (u *app) resizeNext() {
	for len(u.uploads) != 0 && readyCount(u.uploads[0].before) >= maxAttachments {
		u.uploads[0].part["image_url"] = failedImage("") // no spare needed
		u.uploads = slices.Delete(u.uploads, 0, 1)
	}
	if len(u.uploads) == 0 {
		return
	}
	job, origin, ctx, events := u.uploads[0], u.a, u.ctx, u.events
	go func() {
		data, err := job.resize()
		var url string
		if err == nil {
			url = model.DataURL(data)
		}
		select {
		case events <- event{origin: origin, done: func() { u.finishImage(job, url, err) }}:
		case <-ctx.Done():
		}
	}()
}

func (u *app) finishImage(job *imageUpload, url string, err error) {
	u.uploads = slices.Delete(u.uploads, 0, 1)
	job.part["image_url"] = url
	if err != nil {
		job.part["image_url"] = failedImage(job.marker)
	}
	if job.path != "" && err != nil {
		u.say(job.path + " was not attached (" + err.Error() + ")")
	} else if _, live := u.images[job.marker]; live {
		u.images[job.marker] = url
		if err != nil {
			u.show(err.Error())
		}
	}
	u.resizeNext()
	u.dispatchReady()
}

// A rejected paste used to insert nothing. Remove its marker along with
// the slot, so a good paste beside it can still be recalled after resume.
// Never compact the slice shared with history or earlier candidate checks.
func finalizeImages(m *agent.Message, draft *string) bool {
	failed := func(part Item) bool { _, bad := part["image_url"].(failedImage); return bad }
	if len(m.Images) <= maxAttachments && !slices.ContainsFunc(m.Images, failed) {
		return true
	}
	var images []Item
	var rejected []string
	for _, part := range m.Images {
		if marker, bad := part["image_url"].(failedImage); bad {
			if marker != "" {
				rejected = append(rejected, string(marker))
			}
		} else if len(images) < maxAttachments {
			images = append(images, part)
		}
	}
	m.Images = images
	if len(rejected) != 0 {
		strip := func(marker string) string {
			if slices.Contains(rejected, marker) {
				return ""
			}
			return marker
		}
		m.Text = replaceUnquoted(m.Text, imageMarker, strip)
		*draft = replaceUnquoted(*draft, imageMarker, strip)
	}
	return len(images) > 0 || strings.TrimSpace(m.Text) != ""
}

// Entries without an inbox ID form a suffix: no later prompt or shared
// shell result may steer ahead of an image that's still being resized.
func (u *app) staged() bool {
	return len(u.queued) > 0 && u.queued[len(u.queued)-1].ID == 0
}

func (u *app) queueShell(result agent.ShellOutput) {
	if u.staged() {
		last := &u.queued[len(u.queued)-1]
		last.following = append(last.following, result)
		return
	}
	u.a.QueueShell(result)
}

func (u *app) dispatchReady() {
	if u.closing || u.quitting {
		return
	}
	for i := 0; i < len(u.queued); i++ {
		q := &u.queued[i]
		if q.ID != 0 {
			continue
		}
		if preparingImages(q.Images) {
			return
		}
		before := q.Images
		if readyCount(before) > maxAttachments {
			u.show(fmt.Sprintf("Only %d images can be attached per message.", maxAttachments))
		}
		if finalizeImages(&q.Message, &q.Draft) {
			if len(before) > len(q.Images) {
				// Update only the unresolved history entry sharing these slots.
				for index, parts := range u.historyImages {
					if len(parts) == len(before) && &parts[0] == &before[0] {
						u.history[index], u.historyImages[index] = q.Draft, q.Images
						break
					}
				}
			}
			q.QueuedInput = u.a.Queue(q.Message)
		}
		for _, result := range q.following {
			u.a.QueueShell(result)
		}
		q.following = nil
		if q.ID == 0 {
			u.queued = slices.Delete(u.queued, i, i+1)
			i--
		}
	}
	if u.imagesReady != nil {
		close(u.imagesReady)
		u.imagesReady = nil
	}
}

// Reuse normal foreground cancellation and queue settlement when there is
// no running turn left to steer. Escape restores even a just-finished job.
func (u *app) waitForImages() {
	ready := make(chan struct{})
	u.imagesReady = ready
	u.work("Preparing images", func(ctx context.Context) completion {
		select {
		case <-ready:
		case <-ctx.Done():
		}
		return func() queueAction {
			u.imagesReady = nil
			return sendQueued
		}
	})
}
