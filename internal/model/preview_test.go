package model

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestStreamingBashPreview(t *testing.T) {
	var previews []Item
	s := responseStream{listener: func(kind string, d Item) {
		if kind == "tool_preview" {
			previews = append(previews, d)
		}
	}}
	call := Item{"id": "fc1", "call_id": "c1", "type": "function_call", "name": "bash", "arguments": ""}
	s.feed("response.output_item.added", Item{"output_index": 2, "item": call})
	if len(previews) != 1 || previews[0]["name"] != "bash" {
		t.Fatal("missing immediate preparing state", previews)
	}
	feed := func(delta string) {
		s.feed("response.function_call_arguments.delta", Item{"output_index": 2, "item_id": "fc1", "delta": delta})
	}
	feed(`{"command":"echo \"description\": \"not the label\"`)
	for range 256 {
		feed(strings.Repeat("q", 1024))
	}
	if len(previews) != 1 {
		t.Fatal("command text triggered a preview")
	}
	feed(`","description":"Check `)
	if len(previews) != 2 || !slices.Equal(previews[1]["descriptions"].([]string), []string{"Check "}) {
		t.Fatal(previews)
	}
	for _, part := range []string{`\"`, `tests`, `\" in `, `\uD83`, `D\u`, `DE80`, ` 東京","timeout_s":8}`} {
		feed(part)
	}
	last := previews[len(previews)-1]["descriptions"].([]string)
	if !slices.Equal(last, []string{`Check "tests" in 🚀 東京`}) || previews[1]["descriptions"].([]string)[0] != "Check " {
		t.Fatal(previews)
	}
	if strings.Contains(obj.Compact(previews), "not the label") {
		t.Fatal("leaked command into preview")
	}
	// Only the authoritative completed item, not the preview, can yield a call.
	const args = `{"command":"first","description":"Authoritative description"}`
	s.feed("response.function_call_arguments.done", Item{"output_index": 2, "item_id": "fc1", "arguments": args})
	if len(s.items) != 0 {
		t.Fatal("arguments alone created an executable item")
	}
	s.feed("response.output_item.done", Item{"output_index": 2, "item": call.With(Item{"arguments": args})})
	final, err := s.feed("response.completed", Item{"response": Item{"status": "completed"}})
	if err != nil || len(final.Objects("output")) != 1 || final.Objects("output")[0]["arguments"] != args {
		t.Fatal(err, final)
	}
	if got := previews[len(previews)-1]["descriptions"].([]string); !slices.Equal(got, []string{"Authoritative description"}) {
		t.Fatal(got)
	}
}

func TestParallelAndInterleavedPreviews(t *testing.T) {
	var previews []Item
	s := responseStream{listener: func(kind string, d Item) {
		if kind == "tool_preview" {
			previews = append(previews, d)
		}
	}}
	start := func(i int, id, name string) {
		s.feed("response.output_item.added", Item{"output_index": i, "item": Item{"type": "function_call", "name": name, "id": id}})
	}
	feed := func(i int, id, delta string) {
		s.feed("response.function_call_arguments.delta", Item{"output_index": i, "item_id": id, "delta": delta})
	}
	start(0, "x", "curr_time")
	feed(0, "x", `{"description":"not a command"}`)
	if len(previews) != 0 {
		t.Fatal(previews)
	}
	start(1, "p", "parallel")
	feed(1, "p", `{"commands":[{"description":"Inspect","command":"pwd"},{"command":"no description"},{"command":"ls","desc`)
	start(2, "b", "bash")
	feed(2, "b", `{"description":"Check`)
	feed(1, "other", `ription":"wrong call`)
	feed(1, "p", `ription":"List files"}]}`)
	if len(previews) == 0 {
		t.Fatal("no previews")
	}
	got := previews[len(previews)-1]
	if got["name"] != "parallel" || !slices.Equal(got["descriptions"].([]string), []string{"Inspect", "", "List files"}) {
		t.Fatal(previews)
	}
	feed(2, "b", ` work"}`)
	if got := previews[len(previews)-1]; got["name"] != "bash" || !slices.Equal(got["descriptions"].([]string), []string{"Check work"}) {
		t.Fatal(previews)
	}
	s.feed("response.completed", Item{"response": Item{"status": "completed"}})
	n := len(previews)
	feed(2, "b", `{"description":"old call"}`)
	if len(previews) != n {
		t.Fatal("preview leaked to a new response")
	}
}

func TestToolPreviewOnSSE(t *testing.T) {
	const args = `{"description":"Inspect changes","command":"git diff"}`
	call := Item{"type": "function_call", "id": "fc", "call_id": "cmd", "name": "bash", "arguments": ""}
	var data strings.Builder
	for _, event := range []Item{
		{"type": "response.output_item.added", "item": call, "output_index": 0},
		{"type": "response.function_call_arguments.delta", "delta": args, "item_id": "fc", "output_index": 0},
		{"type": "response.output_item.done", "item": call.With(Item{"arguments": args}), "output_index": 0},
		{"type": "response.completed", "response": Item{"status": "completed"}},
	} {
		data.WriteString("data: " + obj.Compact(event) + "\n\n")
	}
	var events []string
	result, err := decode(strings.NewReader(data.String()), config.Responses, true, func(k string, d Item) {
		if k == "tool_preview" && strings.Contains(obj.Compact(d), "Inspect changes") {
			events = append(events, "preview")
		} else if k == "response.completed" {
			events = append(events, "completed")
		}
	})
	if err != nil || !slices.Equal(events, []string{"preview", "completed"}) {
		t.Fatal(err, events)
	}
	var got Item
	if err := json.Unmarshal([]byte(result.Objects("output")[0].String("arguments")), &got); err != nil || got["command"] != "git diff" {
		t.Fatal(err, got)
	}
}
