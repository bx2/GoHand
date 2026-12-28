package cli

import (
	"context"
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
}

type pendingImage string // paste marker, or empty for a file path

func imagePart(url any) Item {
	return Item{"type": "input_image", "detail": "auto", "image_url": url}
}

func preparingImages(parts []Item) bool {
	return slices.ContainsFunc(parts, func(p Item) bool {
		_, pending := p["image_url"].(pendingImage)
		return pending
	})
}

func (u *app) pathImage(path, raw string) (Item, error) {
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
	return u.scheduleImage(resize, "", raw), nil
}

func (u *app) scheduleImage(resize func() ([]byte, error), marker, path string) Item {
	job := &imageUpload{resize: resize, marker: marker, path: path, part: imagePart(pendingImage(marker))}
	u.uploads = append(u.uploads, job)
	if len(u.uploads) == 1 {
		u.resizeNext()
	}
	return job.part
}

// Keep at most one decoded original and its resize buffers in memory.
func (u *app) resizeNext() {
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
	if job.path != "" && err != nil {
		u.say(job.path + " was not attached (" + err.Error() + ")")
	} else if _, live := u.images[job.marker]; live {
		u.images[job.marker] = url
		if err != nil {
			u.show(err.Error())
		}
	}
	u.dispatchReady()
	if len(u.uploads) > 0 {
		u.resizeNext()
	}
}

// A rejected paste used to insert nothing. Don't start a turn just for
// its marker, whether Enter arrived before or after decoding failed.
func (u *app) failedPasteOnly(m agent.Message) bool {
	if len(m.Images) > 0 || !strings.Contains(m.Text, "[Image #") {
		return false
	}
	body := replaceUnquoted(m.Text, imageMarker, func(key string) string {
		if url, known := u.images[key]; known && url == "" {
			return ""
		}
		return key
	})
	return strings.TrimSpace(body) == ""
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
		// A decoder can still reject pixels after reading a valid header.
		// Don't reorder the original slots shared with prompt history.
		failed := func(part Item) bool { return part.String("image_url") == "" }
		if slices.ContainsFunc(q.Images, failed) {
			q.Images = slices.DeleteFunc(slices.Clone(q.Images), failed)
		}
		if !u.failedPasteOnly(q.Message) {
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
