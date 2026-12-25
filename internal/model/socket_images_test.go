package model

import (
	"gohand/internal/config"
	"os"
	"strings"
	"testing"
)

func TestSocketSnapshotRevalidation(t *testing.T) {
	calls := make(chan Item, 6)
	srv := socketServer(t, func(_ int, req Item) Item { calls <- req; return completed("r1", Assistant(config.Responses, "ok")) })
	cl, r := socketRequest(t, srv.URL)
	r.Home = t.TempDir()
	png := []byte("\x89PNG\r\n\x1a\nimage")
	ref, err := storeSnapshot(r.Home, png)
	if err != nil {
		t.Fatal(err)
	}
	_, path, err := Attachment(r.Home, ref)
	if err != nil {
		t.Fatal(err)
	}
	r.Items = []Item{User(config.Responses, []Item{{"type": "input_image", "image_url": ref}})}
	check := func(delta, valid bool) {
		t.Helper()
		advance(t, cl, &r)
		got := <-calls
		input := got.Objects("input")
		if delta != (got["previous_response_id"] != nil) {
			t.Fatal(got)
		}
		if delta {
			if len(input) != 1 {
				t.Fatal(got)
			}
			return
		}
		part := input[0].Objects("content")[0]
		if valid {
			if part.String("image_url") != DataURL(png) {
				t.Fatal(part)
			}
		} else if !strings.Contains(part.String("text"), "image not sent") {
			t.Fatal(part)
		}
	}
	check(false, true)
	check(true, true)
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nother"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false, false)
	if err := os.WriteFile(path, png, 0600); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	check(true, true)
	// The same snapshot has different wire content at a lower limit.
	r.Config.ImageLimit = len(png) - 1
	check(false, false)
	r.Config.ImageLimit = len(png)
	check(false, true)
}

func TestSocketLargeFollowup(t *testing.T) {
	calls := make(chan Item, 3)
	srv := socketServer(t, func(n int, req Item) Item {
		if n != 1 {
			t.Errorf("reconnected on call %d", n)
		}
		calls <- req
		return completed("r", Assistant(config.Responses, "ok"))
	})
	cl, r := socketRequest(t, srv.URL)
	r.Items = []Item{User(config.Responses, []Item{Input(strings.Repeat("a", 384<<10))})}
	advance(t, cl, &r)
	<-calls
	payload := strings.Repeat("b", 560<<10)
	r.Items[len(r.Items)-1] = User(config.Responses, []Item{Input(payload)})
	advance(t, cl, &r)
	got := <-calls
	input := got.Objects("input")
	if got["previous_response_id"] != "r" || len(input) != 1 || Text(input[0]["content"]) != payload {
		t.Fatal("expected a single continuation item")
	}
}
