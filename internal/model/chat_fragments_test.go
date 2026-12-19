package model

import (
	"strings"
	"testing"
)

func TestChatFragmentsPreserveInterleavedFields(t *testing.T) {
	var s chatStream
	s.mergeCalls([]Item{
		{"index": 1, "id": "second", "function": Item{"name": "ba", "arguments": `{"command":"`}},
		{"index": 0, "id": "first", "function": Item{"name": "bash", "arguments": `{"command":"pwd"}`}},
	})
	s.mergeDetails([]Item{{"index": 0, "type": "reasoning.text", "id": "info", "text": "start"}})
	for range 2048 {
		s.mergeCalls([]Item{{"index": 1, "function": Item{"arguments": "echo"}}})
		s.mergeDetails([]Item{{"index": 0, "type": "reasoning.text", "text": "a", "signature": "b"}})
	}
	s.mergeCalls([]Item{{"index": 1, "function": Item{"name": "sh", "arguments": `"}`}}})
	s.done = true
	r, err := s.result()
	if err != nil {
		t.Fatal(err)
	}
	out := r.Get("output")
	calls := Calls(out)
	if len(calls) != 2 || calls[0].ID != "first" || calls[0].Args != `{"command":"pwd"}` || calls[1].Name != "bash" || calls[1].Args != `{"command":"`+strings.Repeat("echo", 2048)+`"}` {
		t.Fatal("lost or mixed up interleaved calls")
	}
	d := out.Objects("reasoning_details")[0]
	if d["id"] != "info" || d["text"] != "start"+strings.Repeat("a", 2048) || d["signature"] != strings.Repeat("b", 2048) {
		t.Fatal("lost reasoning detail fields")
	}
}
