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

// Paths will be captured again if resubmitted. Keep paste jobs, which can
// still supply the restored draft, but release unstarted file captures.
func (u *app) discardPaths(messages []queuedMessage) {
	if len(u.uploads) == 0 {
		return
	}
	for _, q := range messages {
		if q.ID == 0 {
			for _, part := range q.Images {
				if part["image_url"] == pendingImage("") {
					part["image_url"] = failedImage("")
				}
			}
		}
	}
	running := u.uploads[0]
	u.uploads = slices.DeleteFunc(u.uploads, func(job *imageUpload) bool {
		return job != running && job.part["image_url"] == failedImage("")
	})
}

func (u *app) finishImage(job *imageUpload, url string, err error) {
	u.uploads = slices.Delete(u.uploads, 0, 1)
	if job.part["image_url"] != failedImage("") { // not retracted mid-resize
		job.part["image_url"] = url
		if err != nil {
			job.part["image_url"] = failedImage(job.marker)
		}
		if job.path != "" && err != nil {
			u.say(job.path + " was not attached (" + err.Error() + ")")
		} else if _, live := u.images[job.marker]; live {
			if err == nil {
				u.images[job.marker] = url
			} else {
				delete(u.images, job.marker)
				u.rejectPaste(job.marker)
				u.show(err.Error())
			}
		}
	}
	u.resizeNext()
	// Future turns may stay paused indefinitely. Resolve failed pastes and
	// report excess attachments here, without forwarding to the agent.
	for i := len(u.turns) - 1; i >= 0; i-- {
		q := &u.turns[i]
		if !preparingImages(q.Images) && !u.finalizeQueuedImages(q) {
			u.turns = slices.Delete(u.turns, i, i+1)
		}
	}
	if len(u.turns) == 0 {
		u.turnsPaused = false
	}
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
	pending := preparingImages(m.Images)
	for _, part := range m.Images {
		if marker, bad := part["image_url"].(failedImage); bad {
			if marker != "" {
				rejected = append(rejected, string(marker))
			}
		} else if pending || len(images) < maxAttachments {
			images = append(images, part)
		}
	}
	m.Images = images
	if len(rejected) != 0 {
		m.Text = stripRejected(m.Text, rejected...)
		*draft = cleanRejectedDraft(*draft, rejected...)
	}
	return len(images) > 0 || strings.TrimSpace(m.Text) != ""
}

// Don't leave the paste's automatic space in an otherwise empty editor:
// leading whitespace makes a subsequent shell command literal model input.
func cleanRejectedDraft(text string, rejected ...string) string {
	body := stripRejected(text, rejected...)
	if body != text && strings.TrimSpace(body) == "" {
		return ""
	}
	return body
}

func stripRejected(text string, rejected ...string) string {
	body := replaceUnquoted(text, imageMarker, func(key string) string {
		if slices.Contains(rejected, key) {
			return ""
		}
		return key
	})
	// Never turn newly exposed prompt text into a shell or slash command.
	if strings.HasPrefix(text, "[Image #") {
		return literalDraft(body)
	}
	return body
}

func sameImageSlots(a, b []Item) bool {
	return len(a) != 0 && len(a) == len(b) && &a[0] == &b[0]
}

func (u *app) stagedSlots(parts []Item) bool {
	for q := range u.pendingMessages {
		if q.ID == 0 && sameImageSlots(q.Images, parts) {
			return true
		}
	}
	return false
}

// An interrupted prompt can share the draft's live paste bindings even
// when its caption also names files. Never infer them from saved history.
func (u *app) keepLiveDraft(images []Item) {
	if len(images) == 0 {
		return
	}
	for i, parts := range u.historyImages {
		if !sameImageSlots(parts, images) {
			continue
		}
		// compose captures unique paste markers first, then file paths.
		seen := map[string]bool{}
		for _, key := range imageMarker.FindAllString(unquoted(u.history[i]), -1) {
			if seen[key] {
				continue
			}
			url, live := u.images[key]
			if !live || len(seen) == len(parts) {
				return
			}
			part := parts[len(seen)]
			if part["image_url"] != pendingImage(key) && (url == "" || url != part.String("image_url")) {
				return
			}
			seen[key] = true
		}
		delete(u.historyImages, i) // resolved; pruneDrafts keeps these bindings
		return
	}
}

// A paste may fail after Up or Escape has returned it to the editor. Only
// clean up history that captured that exact attachment, not literal markers.
func (u *app) rejectPaste(marker string) {
	for i := len(u.history) - 1; i >= 0; i-- {
		parts, unresolved := u.historyImages[i]
		if !unresolved && strings.Contains(u.history[i], marker) {
			u.history[i] = cleanRejectedDraft(u.history[i], marker)
			if u.history[i] == "" {
				u.removeHistory(i)
			}
			continue
		}
		if !slices.ContainsFunc(parts, func(p Item) bool { return p["image_url"] == failedImage(marker) }) || u.stagedSlots(parts) {
			continue
		}
		msg := agent.Message{Text: u.history[i], Images: parts}
		draft := u.history[i]
		if finalizeImages(&msg, &draft) {
			u.history[i], u.historyImages[i] = draft, msg.Images
		} else {
			u.removeHistory(i)
		}
	}
	// Marker text in commands is literal, never an attachment reference.
	if !commandDraft(u.savedDraft) {
		u.savedDraft = cleanRejectedDraft(u.savedDraft, marker)
	}
	if commandDraft(u.editor.Text) {
		return
	}
	// Keep the cursor and undo stack intact if the user continued editing.
	if text := cleanRejectedDraft(u.editor.Text, marker); text != u.editor.Text {
		u.editor.At = min(len(stripRejected(u.editor.Before(), marker)), len(text))
		u.editor.Text = text
		u.menu = nil
	}
}

func (u *app) removeHistory(i int) {
	// If the selected row disappears, Down must still reach savedDraft.
	if u.historyAt > i {
		u.historyAt--
	} else if u.historyAt == i {
		u.historyGap = true
	}
	u.history = slices.Delete(u.history, i, i+1)
	delete(u.historyImages, i)
	for j := i + 1; j <= len(u.history); j++ {
		if images, ok := u.historyImages[j]; ok {
			u.historyImages[j-1] = images
			delete(u.historyImages, j)
		}
	}
}

// A submitted paste can fail while blocked behind a different prompt.
func (u *app) finalizeQueuedImages(q *queuedMessage) bool {
	if readyCount(q.Images) > maxAttachments {
		u.show(fmt.Sprintf("Only %d images can be attached per message.", maxAttachments))
	}
	before := q.Images
	send := finalizeImages(&q.Message, &q.Draft)
	if len(before) != len(q.Images) {
		// Captions and marker text can repeat, so match the exact slots.
		for i, parts := range u.historyImages {
			if sameImageSlots(parts, before) {
				if send {
					u.history[i], u.historyImages[i] = q.Draft, q.Images
				} else {
					u.removeHistory(i)
				}
				break
			}
		}
	}
	return send
}

// Entries without an inbox ID form a suffix: no later prompt or shared
// shell result may steer ahead of an image that's still being resized.
func (u *app) staged() bool {
	return len(u.queued) > 0 && u.queued[len(u.queued)-1].ID == 0
}

func (u *app) initialReady() bool {
	return u.starting && len(u.queued) != 0 && u.queued[0].ID != 0
}

func (u *app) queueShell(result agent.ShellOutput) {
	if u.staged() {
		last := &u.queued[len(u.queued)-1]
		last.following = append(last.following, result)
		return
	}
	if u.starting && len(u.queued) == 0 {
		u.leadingShell = append(u.leadingShell, result)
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
			break
		}
		if u.finalizeQueuedImages(q) {
			q.QueuedInput = u.a.Queue(q.Message)
		}
		if u.starting && i == 0 && q.ID == 0 {
			// A rejected paste is not a turn. These results belong before
			// the first surviving prompt, not after it in the inbox.
			u.leadingShell = append(u.leadingShell, q.following...)
		} else {
			for _, result := range q.following {
				u.a.QueueShell(result)
			}
		}
		q.following = nil
		if q.ID == 0 {
			u.queued = slices.Delete(u.queued, i, i+1)
			i--
		}
	}
	if u.imagesReady != nil && (!u.staged() || u.initialReady()) {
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
