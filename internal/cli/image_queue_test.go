package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

var shotA = []byte("\x89PNG\r\n\x1a\nfirst")
var shotB = []byte("\x89PNG\r\n\x1a\nsecond")

func finishImageTurn(t *testing.T, u *app) {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for u.busy() {
		select {
		case ev := <-u.events:
			if ev.done != nil {
				ev.done()
			} else {
				u.observe(ev.kind, ev.data)
			}
		case <-deadline:
			t.Fatal("follow-up stalled")
		}
	}
	if len(u.queued) != 0 || len(u.a.TakePending()) != 0 {
		t.Fatal("undelivered queue entries")
	}
}

func checkImages(t *testing.T, msg Item, caption string, images ...[]byte) {
	t.Helper()
	parts := msg.Objects("content")
	if msg["role"] != "user" || msg["type"] != "message" || len(parts) != 1+len(images) || parts[0]["type"] != "input_text" || parts[0]["text"] != caption && sentBody(t, parts[0].String("text")) != caption {
		t.Errorf("wrong message for %q: role=%v parts=%d text=%q", caption, msg["role"], len(parts), model.Text(msg["content"]))
		return
	}
	for i, data := range images {
		part := parts[i+1]
		if part["type"] != "input_image" || part["image_url"] != model.DataURL(data) || part["detail"] != "auto" {
			t.Errorf("wrong image %d for %q", i+1, caption)
		}
	}
}

func TestImageSteer(t *testing.T) {
	wide, tall := previewPNG(t, 180, 90), previewPNG(t, 80, 160)
	for _, outcome := range []string{"commit", "resize", "reject", "withdraw rejected", "late failure", "interrupt", "interrupt after commit", "drop after commit"} {
		t.Run(outcome, func(t *testing.T) {
			input, wide := wide, wide
			if outcome == "resize" {
				input = previewPNG(t, 2304, 120)
				wide = resized(t, input)
				outcome = "commit"
			}
			var dials atomic.Int32
			ready, received := make(chan struct{}), make(chan Item, 1)
			proceed := make(chan struct{})
			follow := make(chan Item, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				ws.SetReadDeadline(time.Now().Add(6 * time.Second))
				var create Item
				if err := ws.ReadJSON(&create); err != nil || create["type"] != "response.create" {
					t.Error("missing create", err)
					return
				}
				if dials.Add(1) > 1 {
					follow <- create
					ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "fresh", "status": "completed", "output": []Item{model.Assistant(config.Responses, "queued reply")}}})
					return
				}
				ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "first"}})
				close(ready)
				var steer Item
				if err := ws.ReadJSON(&steer); err != nil {
					t.Error("missing steer", err)
					return
				}
				received <- steer
				select {
				case <-proceed:
				case <-time.After(5 * time.Second):
					return
				}
				if outcome == "interrupt" {
					ws.ReadMessage()
					return
				}
				ack := Item{"previous_response_id": "first"}
				if outcome != "reject" && outcome != "withdraw rejected" {
					ack["id"] = "steer-a"
					ws.WriteJSON(Item{"type": "response.steer.accepted", "steer": ack})
				}
				if outcome == "reject" || outcome == "withdraw rejected" || outcome == "late failure" {
					ws.WriteJSON(Item{"type": "response.steer.failed", "steer": ack.With(Item{"input": steer["input"]}), "error": Item{"code": "steering_not_supported"}})
					if outcome == "withdraw rejected" {
						ws.ReadMessage()
						return
					}
					ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "first", "status": "completed", "output": []Item{model.Assistant(config.Responses, "initial reply")}}})
					return
				}
				ws.WriteJSON(Item{"type": "response.incomplete", "response": Item{"status": "incomplete", "incomplete_details": Item{"reason": "steered"}}})
				ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "second"}})
				if outcome == "interrupt after commit" {
					ws.ReadMessage()
					return
				}
				if outcome == "drop after commit" {
					return
				}
				ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "second", "status": "completed", "output": []Item{model.Assistant(config.Responses, "steered reply")}}})
			}))
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			u.c.Steering = true
			if err := u.a.Update(u.c); err != nil {
				t.Fatal(err)
			}
			defer u.a.Client.Close()
			defer u.interrupt()
			u.screen.Width, u.screen.Height = 110, 30
			u.submit("start")
			select {
			case <-ready:
			case <-time.After(4 * time.Second):
				t.Fatal("no original response")
			}
			u.editor.Set("here is a reference: ")
			u.addImage(input)
			u.addImage(tall)
			draft := u.editor.Text
			u.key(termui.Enter)
			for u.staged() {
				ev := nextUploadEvent(t, u)
				if ev.done != nil {
					ev.done()
				} else {
					u.observe(ev.kind, ev.data)
				}
			}
			if len(u.queued) != 1 || u.editor.Text != "" || u.flash != "" || !u.queued[0].Forwarded {
				t.Fatal("image not forwarded", u.flash)
			}
			var msg Item
			select {
			case msg = <-received:
			case <-time.After(3 * time.Second):
				t.Fatal("no live steer")
			}
			if msg["type"] != "response.steer" || len(msg) != 3 || msg["previous_response_id"] != "first" || len(msg.Objects("input")) != 1 {
				t.Fatal("invalid steer envelope")
			}
			checkImages(t, msg.Objects("input")[0], draft, wide, tall)
			if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "[Image #1] [Image #2]") || strings.Contains(got, "base64") || strings.Contains(got, "takes it back") {
				t.Fatal(got)
			}
			u.key(termui.Up)
			if u.editor.Text != "" || len(u.queued) != 1 {
				t.Fatal("retracted a steer already on the wire")
			}
			if outcome == "interrupt" {
				u.key(termui.Esc)
			}
			close(proceed)
			if outcome == "interrupt after commit" || outcome == "withdraw rejected" {
				deadline := time.After(4 * time.Second)
				for len(u.queued) != 0 && u.queued[0].Forwarded {
					select {
					case ev := <-u.events:
						if ev.done != nil {
							t.Fatal("reply ended before interrupt")
						}
						u.observe(ev.kind, ev.data)
					case <-deadline:
						t.Fatal("steering state never changed")
					}
				}
				if outcome == "withdraw rejected" {
					u.key(termui.Up)
					if u.editor.Text != draft || len(u.queued) != 0 {
						t.Fatal("rejected steer was not retractable")
					}
				}
				u.key(termui.Esc)
			}
			finishImageTurn(t, u)
			u.screen.Graphics = true
			waitThumbnails(t, u)
			if len(u.placements) != 2 || u.placements[0].Columns <= u.placements[1].Columns {
				t.Fatal("missing or reordered previews", u.placements)
			}
			if outcome == "interrupt" || outcome == "withdraw rejected" {
				if u.placements[0].Y < u.viewport || u.editor.Text != draft || len(u.compose(u.editor.Text).Images) != 2 || dials.Load() != 1 {
					t.Fatal("lost interrupted images or started a new turn")
				}
				return
			}
			for i, key := range []string{"[Image #1]", "[Image #2]"} {
				ref := u.historyImages[1][i].String("image_url")
				if !strings.HasPrefix(ref, "gohand-image:") || u.images[key] != ref {
					t.Fatal("delivered attachment still held inline", key)
				}
			}
			committed := outcome == "commit" || strings.HasSuffix(outcome, "after commit")
			if u.placements[0].Y >= u.viewport || u.editor.Text != "" {
				t.Fatal("already delivered image restored")
			}
			if outcome == "commit" || outcome == "interrupt after commit" {
				if dials.Load() != 1 || len(follow) != 0 {
					t.Fatal("replayed the committed steer")
				}
			} else {
				if dials.Load() != 2 || len(follow) != 1 {
					t.Fatal("failed steer did not become one follow-up")
				}
				items := (<-follow).Objects("input")
				checkImages(t, items[len(items)-1], draft, wide, tall)
			}
			if !slices.Equal(u.s.Prompts(), []string{"start", draft}) {
				t.Fatal("wrong prompt history", u.s.Prompts())
			}
			found := 0
			for _, e := range u.s.Visible() {
				if e["type"] == "user" && e["text"] == draft {
					found++
					if e.Int("images") != 2 || len(e.Objects("attachments")) != 2 || e.Bool("steered") != committed || e["queue_id"] != nil {
						t.Fatal("bad image history")
					}
				}
			}
			if found != 1 {
				t.Fatal("duplicate or missing image history")
			}
			for _, name := range []string{session.HistoryFile, session.TranscriptFile, session.RecoveryFile} {
				raw := files.Text(u.s.File(name))
				if strings.Contains(raw, "data:image/") || strings.Count(raw, "gohand-image:") < 2 {
					t.Fatal("expected stored image references after delivery", name)
				}
			}
			var transcript Item
			if err := files.ReadJSON(u.s.File(session.TranscriptFile), &transcript); err != nil {
				t.Fatal(err)
			}
			found = 0
			for _, m := range model.Outgoing(u.c.Provider, u.s.Path, transcript.Objects("items")) {
				if strings.HasSuffix(model.Text(m["content"]), "]\n"+draft) {
					found++
					checkImages(t, m, draft, wide, tall)
				}
			}
			if found != 1 {
				t.Fatal("lost or duplicated transcript images")
			}
		})
	}
}

func TestImageQueueRecall(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
	defer u.interrupt()
	u.addImage(shotA)
	draft := u.editor.Text
	u.key(termui.Enter)
	u.key(termui.Up)
	if u.editor.Text != draft || len(u.queued) != 0 || len(u.a.TakePending()) != 0 {
		t.Fatal("could not retract queued image")
	}
	u.editor.Insert("caption")
	u.key(termui.Enter)
	u.addImage(shotB)
	u.key(termui.Esc)
	finishImageTurn(t, u)
	if u.editor.Text != draft+"caption\n\n[Image #2] " {
		t.Fatal(u.editor.Text)
	}
	m := u.compose(u.editor.Text)
	if len(m.Images) != 2 || m.Images[0]["image_url"] != model.DataURL(shotA) || m.Images[1]["image_url"] != model.DataURL(shotB) {
		t.Fatal("lost attachments after recall or interrupt")
	}
}

func TestImageQueueAfterFinalAnswer(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	requests := make(chan Item, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad request")
			return
		}
		requests <- req
		if calls.Add(1) == 1 {
			close(ready)
			select {
			case <-release:
			case <-time.After(4 * time.Second):
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{model.Assistant(config.Responses, "answer")}})
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	defer u.interrupt()
	u.submit("question")
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("missing first request")
	}
	<-requests
	wide, tall := previewPNG(t, 180, 90), previewPNG(t, 80, 160)
	const caption = "check shot.png"
	path := u.c.Dir + "/shot.png"
	for _, data := range [][]byte{wide, tall} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		u.submit(caption)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	u.submit("compare them")
	u.editor.Set("unsent draft")
	close(release)
	finishImageTurn(t, u)
	if calls.Load() != 2 || len(requests) != 1 || u.editor.Text != "unsent draft" {
		t.Fatal("unexpected requests or changed draft", calls.Load(), u.editor.Text)
	}
	items := (<-requests).Objects("input")
	if len(items) < 3 {
		t.Fatal("lost messages")
	}
	checkImages(t, items[len(items)-3], caption, wide)
	checkImages(t, items[len(items)-2], caption, tall)
	checkImages(t, items[len(items)-1], "compare them")
	u.screen.Width, u.screen.Height, u.screen.Graphics = 92, 40, true
	waitThumbnails(t, u)
	if len(u.placements) != 2 || u.placements[0].Y >= u.placements[1].Y || u.placements[0].Columns <= u.placements[1].Columns {
		t.Fatal("separate messages with identical captions lost their thumbnails", u.placements)
	}
	if !slices.Equal(u.s.Prompts(), []string{"question", caption, caption, "compare them"}) {
		t.Fatal(u.s.Prompts())
	}
}

func TestSavedPromptImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{model.Assistant(config.Responses, "answer")}})
	}))
	defer srv.Close()
	for _, how := range []string{"direct", "early recall", "storage failure"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, srv.URL)
			defer u.interrupt()
			if how == "storage failure" {
				if err := os.WriteFile(u.s.File("image-blobs"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			u.screen.Graphics = true
			u.addImage(shotB)
			u.editor.Set("> [Image #1]\n")
			u.addImage(shotA)
			const key = "[Image #2]"
			preview := &previewImage{url: u.images[key]}
			u.thumbnails[key] = preview
			pos := len(u.log)
			u.key(termui.Enter)
			original := u.historyImages[0]
			if len(u.images) != 0 {
				t.Fatal("Enter retained a sent or quoted marker")
			}
			if how == "early recall" {
				u.key(termui.Up) // before processing the save notification
			}
			independent := u.bindImage(model.DataURL(shotA)) // identical bytes, separate draft
			finishImageTurn(t, u)
			ref := u.log[pos].Objects("attachments")[0].String("image_url")
			if how == "storage failure" {
				if ref != model.DataURL(shotA) {
					t.Fatal("lost inline fallback")
				}
			} else if !strings.HasPrefix(ref, "gohand-image:") {
				t.Fatal("displayed message retained inline bytes")
			}
			if how != "early recall" && u.historyImages[0][0].String("image_url") != ref {
				t.Fatal("prompt history did not follow the saved attachment")
			}
			if u.sentImages[pos][0] != preview || preview.url != ref {
				t.Fatal("lost preview or retained a stale binding")
			}
			if len(u.compose("[Image #1] [Image #2]").Images) != 0 {
				t.Fatal("a literal marker reattached a prior screenshot")
			}
			if u.images[independent] != model.DataURL(shotA) || original[0].String("image_url") != model.DataURL(shotA) {
				t.Fatal("changed another draft or the worker's message")
			}
			u.recall(0)
			if got := u.compose(u.editor.Text).Images; len(got) != 1 || got[0].String("image_url") != ref {
				t.Fatal("lost image on recall")
			}
		})
	}
}

func TestRequeuedImageHistory(t *testing.T) {
	for _, how := range []string{"deliver", "withdraw", "interrupt"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
			defer u.interrupt()
			u.addImage(shotA)
			u.key(termui.Enter)
			u.key(termui.Up)
			u.editor.Insert("revised")
			u.key(termui.Enter)
			u.editor.Set("[Image #1] also pending ")
			u.addImage(shotB)
			u.key(termui.Enter)
			first, pending := u.queued[0], u.queued[1]
			deliver := func(q queuedMessage) []Item {
				if !u.a.Unqueue(q.ID) {
					t.Fatal("missing message")
				}
				saved := model.SnapshotParts(u.s.Path, q.Images)
				u.observe("delivered", Item{"queue_id": q.ID, "text": q.Text, "attachments": saved})
				return saved
			}
			ref := deliver(first)[0].String("image_url")
			if pending.Images[0].String("image_url") != model.DataURL(shotA) || pending.Images[1].String("image_url") != model.DataURL(shotB) {
				t.Fatal("modified a different pending submission")
			}
			second := model.DataURL(shotB)
			switch how {
			case "deliver":
				second = deliver(pending)[1].String("image_url")
			case "withdraw":
				u.key(termui.Up)
			case "interrupt":
				u.interrupt()
				finishImageTurn(t, u)
			}
			for i := range 3 {
				if u.historyImages[i][0].String("image_url") != ref {
					t.Fatal("history retained a saved paste", i)
				}
			}
			if u.historyImages[2][1].String("image_url") != second {
				t.Fatal("lost the other attachment")
			}
		})
	}
}

func TestWithdrawnImageWithFilename(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
	defer u.interrupt()
	u.addImage(shotA)
	u.editor.Insert("save as example.png")
	u.key(termui.Enter)
	u.key(termui.Up)
	u.editor.Set("[Image #1] revised")
	u.key(termui.Enter)
	q := u.queued[0]
	saved := model.SnapshotParts(u.s.Path, q.Images)
	u.observe("delivered", Item{"queue_id": q.ID, "text": q.Text, "attachments": saved})
	if parts := u.historyImages[0]; len(parts) != 1 || parts[0].String("image_url") != saved[0].String("image_url") {
		t.Fatal("ambiguous old prompt retained bytes or can reuse live markers")
	}
	u.recall(0)
	if u.editor.Text != "[reattach image] save as example.png" {
		t.Fatal(u.editor.Text)
	}
}

func TestRecalledPasteAliases(t *testing.T) {
	for _, how := range []string{"withdrawn", "queued"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
			defer func() {
				u.interrupt()
				finishImageTurn(t, u)
			}()
			u.addImage(shotA)
			u.key(termui.Enter)
			saved := model.SnapshotParts(u.s.Path, u.queued[0].Images)
			deliver := func() {
				q := u.queued[0]
				u.observe("delivered", Item{"queue_id": q.ID, "text": q.Text, "attachments": saved})
			}
			if how == "withdrawn" {
				u.key(termui.Up)
				u.interrupt()
				finishImageTurn(t, u)
				u.editor.Insert("revised")
				u.key(termui.Enter)
				u.key(termui.Up)
				u.key(termui.Up)
				u.observe("prompt_attachments", Item{"attachments": saved})
			} else {
				u.submit("[Image #1] again")
				deliver()
				u.key("\x12") // recall the second input before its own delivery
				u.key(termui.Enter)
				deliver()
			}
			for i := range u.history {
				u.recall(i)
				if got := u.compose(u.editor.Text).Images; len(got) != 1 || got[0].String("image_url") != saved[0].String("image_url") {
					t.Fatalf("recall %d did not use the saved image", i)
				}
			}
		})
	}
}

func TestSavedPasteDoesNotReplaceReopenedFallback(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	inline := model.DataURL(shotA)
	prior := []Item{{"type": "input_image", "image_url": inline}}
	if err := u.s.Append("user", Item{"text": "old [Image #1]", "attachments": prior}); err != nil {
		t.Fatal(err)
	}
	u.open(u.s, false, false)
	u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
	defer u.interrupt()
	u.addImage(shotA)
	u.key(termui.Enter)
	q := u.queued[0]
	u.observe("delivered", Item{"queue_id": q.ID, "text": q.Text, "attachments": model.SnapshotParts(u.s.Path, q.Images)})
	if err := os.RemoveAll(u.s.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	u.recall(0)
	if got := u.compose(u.editor.Text).Images; len(got) != 1 || got[0].String("image_url") != inline {
		t.Fatal("an unrelated snapshot replaced the older inline fallback")
	}
}

func TestIdenticalPasteIsIndependent(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Graphics = true
	inline := model.DataURL(shotA)
	prior := []Item{{"type": "input_image", "image_url": inline}}
	key := u.bindImage(strings.Clone(inline))
	preview := &previewImage{url: u.images[key]}
	u.thumbnails[key] = preview
	old := u.restorePrompt(key, prior)
	if old == key || u.images[old] != inline {
		t.Fatal("an unrelated draft took ownership of a recalled paste")
	}
	u.addUser(Item{"text": key, "attachments": prior})
	u.savedImages(len(u.log)-1, model.SnapshotParts(u.s.Path, prior))
	if u.thumbnails[key] != preview || preview.url != inline || u.images[key] != inline || !strings.HasPrefix(u.images[old], "gohand-image:") {
		t.Fatal("delivery changed an unrelated draft or missed a recalled paste")
	}
}

func TestUnsubmittedImageSlots(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.addImage(shotA)
	first := u.compose(u.editor.Text).Images
	u.addImage(shotB)
	var waiting queuedMessage // no inbox ID: the editor still owns its slots
	waiting.Message = u.compose(u.editor.Text)
	u.queued = append(u.queued, waiting)
	u.historyImages[0] = waiting.Images
	pos := len(u.log)
	u.addUser(Item{"attachments": first})
	saved := model.SnapshotParts(u.s.Path, first)
	u.savedImages(pos, saved)
	if !sameImages(u.historyImages[0], waiting.Images) || waiting.Images[0]["image_url"] != saved[0]["image_url"] || waiting.Images[1]["image_url"] != model.DataURL(shotB) {
		t.Fatal("detached the unpublished slots or lost an attachment")
	}
}
