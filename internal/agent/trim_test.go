package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func trimEvents(t *testing.T, a *Agent, kind string) []Item {
	t.Helper()
	events, err := a.Session.Events()
	if err != nil {
		t.Fatal(err)
	}
	var got []Item
	for _, ev := range events {
		if ev.String("type") == kind {
			got = append(got, ev)
		}
	}
	return got
}

func TestShortenOutput(t *testing.T) {
	if short, changed := shortenOutput(strings.Repeat("x", 2100)); changed || len(short) != 2100 {
		t.Fatal("small results must stay verbatim")
	}
	text := "HEAD" + strings.Repeat("m", 30000) + "TAIL"
	short, changed := shortenOutput(text)
	if !changed || !strings.HasPrefix(short, "HEAD") || !strings.HasSuffix(short, "TAIL") || strings.Contains(short, strings.Repeat("m", 2000)) {
		t.Fatalf("expected head and tail to survive: %d runes", len(short))
	}
	if _, again := shortenOutput(short); again {
		t.Fatal("trimming must not shave already-trimmed output")
	}
}

func TestTrimKeepsRecentAndArchivesOriginal(t *testing.T) {
	a, reqs := conversation(t, Item{"compaction": Item{"keep_recent_tokens": 2000}}, []Item{say("unused")})
	m := migrations[0]
	items, p := m.history(t, 2000, false)
	a.items = slices.Clone(items)
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	suffix := fingerprint(p.kept)
	if err := a.Trim(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 0 {
		t.Fatal("trim spent model tokens")
	}
	if len(a.items) != len(items) || fingerprint(a.items[len(a.items)-len(p.kept):]) != suffix {
		t.Fatal("trim changed the item count or the recent suffix")
	}
	old := model.Text(a.items[2]["output"])
	if !strings.Contains(old, m.legacy) || !strings.Contains(old, "more characters trimmed") || strings.Count(old, "schema validation") > 30 {
		t.Fatal("old result lost its edges or kept the bulk")
	}
	compactions := trimEvents(t, a, "compaction")
	if len(compactions) != 1 || compactions[0].String("method") != "trim" || compactions[0].Int("trimmed_results") != 1 {
		t.Fatalf("unexpected trim record: %s", obj.Compact(compactions))
	}
	var archived struct{ Items []Item }
	if err := files.ReadJSON(compactions[0].String("archive"), &archived); err != nil {
		t.Fatal(err)
	}
	if fingerprint(archived.Items) != fingerprint(items) {
		t.Fatal("archive does not hold the pre-trim transcript")
	}
	onDisk, err := parse([]byte(files.Text(a.Session.File(session.TranscriptFile))))
	if err != nil || fingerprint(onDisk) != fingerprint(a.items) {
		t.Fatal("saved transcript differs from the trimmed context")
	}
	if !a.Session.State.Pending || a.Session.State.Prefix != "" {
		t.Fatal("trim did not stage the edited context")
	}
	if err := a.Trim(t.Context()); err != nil {
		t.Fatal(err)
	}
	failures := trimEvents(t, a, "compaction_failed")
	if len(failures) != 1 || failures[0].String("method") != "trim" || !strings.Contains(failures[0].String("error"), "no long tool results") {
		t.Fatalf("second trim should explain itself: %s", obj.Compact(failures))
	}
}

func TestAutomaticCompactionTrimsFirst(t *testing.T) {
	a, reqs := conversation(t, Item{"compaction": Item{"keep_recent_tokens": 2000}}, []Item{say("done")})
	items, _ := migrations[0].history(t, 2000, false)
	a.items = slices.Clone(items)
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	a.Config.Compaction = a.Config.Compaction.With(Item{"enabled": true, "threshold_tokens": a.tokens() - 10})
	submit(t, a, "continue")
	if len(*reqs) != 1 || len((*reqs)[0].Objects("tools")) == 0 {
		t.Fatalf("expected one ordinary request without a summary, got %d", len(*reqs))
	}
	input := obj.Compact((*reqs)[0]["input"])
	if !strings.Contains(input, "outbound-h7") || !strings.Contains(input, "more characters trimmed") || !strings.Contains(input, "Use only two retries.") {
		t.Fatal("the request lost required evidence")
	}
	if strings.Contains(input, items[2].String("output")[16000:16060]) {
		t.Fatal("the request still carries the bulk of the old logs")
	}
	for _, ev := range trimEvents(t, a, "compaction") {
		if ev.String("method") != "trim" {
			t.Fatal("automatic path summarized although trimming was enough")
		}
	}
}

func TestOverflowTrimsThenSummarizes(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	var mu sync.Mutex
	var bodies []Item
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body Item
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		calls++
		n := calls
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"context length exceeded"}}`)
			return
		}
		out := say("done")
		if len(body.Objects("tools")) == 0 {
			out = say("short summary")
		}
		json.NewEncoder(w).Encode(Item{"status": "completed", "id": fmt.Sprintf("r%d", n), "output": []Item{out}, "usage": Item{"input_tokens": 10, "output_tokens": 2}})
	}))
	defer srv.Close()
	c, err := config.New(t.TempDir(), true, Item{"compaction": Item{"keep_recent_tokens": 2000}}, Item{"api_base": srv.URL, "auth": "none"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := CreateSession(c, true)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(s, c)
	if err != nil {
		t.Fatal(err)
	}
	a.Terminal = true
	items, _ := migrations[0].history(t, 2000, false)
	a.items = slices.Clone(items)
	submit(t, a, "continue")
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("expected overflow, summary and retry requests, got %d", len(bodies))
	}
	first, summary, retry := obj.Compact(bodies[0]), obj.Compact(bodies[1]), obj.Compact(bodies[2])
	if strings.Count(first, "schema validation") < 100 {
		t.Fatal("the overflowing request was already trimmed")
	}
	if strings.Count(summary, "schema validation") > 40 || !strings.Contains(summary, "more characters trimmed") {
		t.Fatal("the summary should see trimmed results, not the bulk")
	}
	t.Logf("retry markers: prefix=%v short=%v correction=%v head=%q", strings.Contains(retry, summaryPrefix), strings.Contains(retry, "short summary"), strings.Contains(retry, "Use only two retries."), obj.Clip(obj.Compact(bodies[2].Objects("input")[0]), 200))
	var methods []string
	for _, ev := range trimEvents(t, a, "compaction") {
		methods = append(methods, ev.String("method"))
	}
	if !slices.Equal(methods, []string{"trim", "summary"}) {
		t.Fatalf("expected trim then summary records, got %v", methods)
	}
}

func TestOverflowRetriesTrimmedInputOnceWhenSummaryFails(t *testing.T) {
	for _, tc := range []struct {
		name               string
		outputBytes, limit int
		wantStatus         string
		wantAttempts       int
	}{
		{"fits after trim", 8000, 4000, "replied", 2},
		{"still too large", 8000, 1000, "context_full", 2},
		{"nothing to trim", 1500, 1000, "context_full", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := conversation(t, Item{"max_turns": 3, "compaction": Item{"keep_recent_tokens": 1}})
			defer a.Close()
			a.items = []Item{
				studyUser("check logs"), call("c", "cat logs"),
				model.ToolResult(config.Responses, "c", strings.Repeat("x", tc.outputBytes)), say("checked"),
			}
			var inputs []string
			summaries := 0
			a.Client.HTTP.Transport = transport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				var body Item
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					return nil, err
				}
				code, reply := 400, `{"error":{"message":"summary unavailable"}}`
				if len(body.Objects("tools")) == 0 {
					summaries++
				} else {
					input := obj.Compact(body["input"])
					inputs = append(inputs, input)
					if len(input) > tc.limit {
						reply = `{"error":{"code":"context_length_exceeded","message":"context length exceeded"}}`
					} else {
						code, reply = 200, obj.Compact(Item{"status": "completed", "output": []Item{say("done")}})
					}
				}
				return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			out := a.Submit(t.Context(), Message{Text: "continue"}, false)
			if out.Status != tc.wantStatus || len(inputs) != tc.wantAttempts || summaries != 1 {
				t.Fatalf("got %s, attempts=%d, summaries=%d; want %s, attempts=%d, summaries=1", out.Status, len(inputs), summaries, tc.wantStatus, tc.wantAttempts)
			}
			if len(inputs) == 2 && (!strings.Contains(inputs[1], "more characters trimmed") || !strings.Contains(inputs[1], "continue")) {
				t.Fatal("retry did not preserve the trimmed result and latest prompt")
			}
		})
	}
}

func TestManualCompactStillSummarizes(t *testing.T) {
	a, reqs := conversation(t, Item{"compaction": Item{"keep_recent_tokens": 2000}}, []Item{say("short summary")})
	items, _ := migrations[0].history(t, 2000, false)
	a.items = slices.Clone(items)
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	if err := a.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 1 || len((*reqs)[0].Objects("tools")) != 0 {
		t.Fatalf("/compact must summarize even when trimming is possible: %d requests", len(*reqs))
	}
	events := trimEvents(t, a, "compaction")
	if len(events) != 1 || events[0].String("method") != "summary" {
		t.Fatalf("unexpected record: %s", obj.Compact(events))
	}
	if !strings.HasPrefix(model.Text(a.items[0]["content"]), summaryPrefix) {
		t.Fatal("manual compaction no longer replaces history with one summary")
	}
}

// ---- Drop-semantics experiment ----

const droppedNote = "[tool output removed]"
const imageNote = "[image removed]"

var imagePartTypes = map[string]bool{"image": true, "input_image": true, "image_url": true}

// dropOlder replaces tool results strictly before keepStart with a fixed
// marker and swaps every image part for a textual marker anywhere. Calls
// keep their arguments so results stay paired; non-strings are untouched.
func dropOlder(items []Item, keepStart int) []Item {
	out := slices.Clone(items)
	for i := range out {
		if i < keepStart && out[i].String("type") == "function_call_output" {
			if _, ok := out[i]["output"].(string); ok {
				out[i] = out[i].With(Item{"output": droppedNote})
			}
		}
		parts := out[i].Objects("content")
		if parts == nil {
			continue
		}
		changed := false
		next := make([]Item, 0, len(parts))
		for _, p := range parts {
			if imagePartTypes[p.String("type")] {
				next = append(next, model.Input(imageNote))
				changed = true
				continue
			}
			next = append(next, p)
		}
		if changed {
			out[i] = out[i].With(Item{"content": next})
		}
	}
	return out
}

func TestDropSemantics(t *testing.T) {
	image := Item{"role": "user", "content": []Item{model.Input("look"), Item{"type": "input_image", "image_url": Item{"url": "data:image/png;base64,AAAA"}}}}
	items := []Item{
		studyUser("first request"),
		Item{"type": "function_call", "name": "read_file", "call_id": "c1", "arguments": `{"path":"a.txt"}`},
		model.ToolResult(config.Responses, "c1", strings.Repeat("legacy ", 300)),
		image,
		say("interim"),
		studyUser("approved"),
		Item{"type": "function_call", "name": "read_file", "call_id": "c2", "arguments": `{"path":"b.txt"}`},
		model.ToolResult(config.Responses, "c2", "build marker"),
	}
	suffix := fingerprint(items[6:])
	old := dropOlder(items, 6)
	if fingerprint(old[6:]) != suffix || len(model.Open(old)) != 0 || model.Text(old[2]["output"]) != droppedNote {
		t.Fatal("age drop touched the recent suffix or broke pairing")
	}
	total := dropOlder(items, len(items))
	body := obj.Compact(total)
	if strings.Contains(body, "legacy ") || strings.Contains(body, "build marker") || strings.Contains(body, "data:image") || len(model.Open(total)) != 0 {
		t.Fatal("total drop kept droppable content")
	}
	if !strings.Contains(body, imageNote) || strings.Count(body, droppedNote) != 2 || !strings.Contains(obj.Compact(total[1]), "a.txt") {
		t.Fatalf("markers or call arguments missing: %s", body[:200])
	}
	if fingerprint(old[6:]) != suffix {
		t.Fatal("age drop touched the recent suffix")
	}
	if fingerprint(dropOlder(total, len(total))) != fingerprint(total) {
		t.Fatal("second drop pass changed anything")
	}
	kept := dropOlder(items[:1], 1)
	if fingerprint(kept) != fingerprint(items[:1]) {
		t.Fatal("empty range mutated items")
	}
}
