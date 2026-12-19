package acp

import (
	"strings"
	"testing"
)

func TestAssistantDelivery(t *testing.T) {
	var delivered strings.Builder
	c := conversation{s: &server{send: func(msg item) {
		update := msg.Get("params").Get("update")
		if update["sessionUpdate"] == "agent_message_chunk" {
			delivered.WriteString(update.Get("content").String("text"))
		}
	}}}
	for _, tc := range []struct {
		name   string
		chunks []string
		final  string
	}{
		{"streamed", []string{"The ", "answer."}, "The answer."},
		{"json", nil, "A complete answer."},
		{"partial", []string{"First part"}, "First part and second part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delivered.Reset()
			c.event("model_call", nil)
			for _, chunk := range tc.chunks {
				c.event("text", item{"delta": chunk})
			}
			c.event("assistant", item{"text": tc.final})
			if got := delivered.String(); got != tc.final {
				t.Fatalf("delivered %q, want %q", got, tc.final)
			}
		})
	}
	c.event("model_call", nil)
	c.event("text", item{"delta": "partial"})
	c.event("retry", nil)
	delivered.Reset()
	c.event("assistant", item{"text": "partial answer on retry"})
	if delivered.String() != "partial answer on retry" {
		t.Fatal(delivered.String())
	}
}
