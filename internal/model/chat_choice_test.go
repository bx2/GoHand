package model

import (
	"strings"
	"testing"

	"gohand/internal/config"
)

func TestChatStreamKeepsOnlyFirstChoice(t *testing.T) {
	// request_extra.n can request alternatives. They can arrive out of order,
	// including a call that must never appear in the executable result.
	const events = `data: {"choices":[{"index":1,"delta":{"content":"alternative"}}]}

data: {"choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"},{"index":1,"delta":{"tool_calls":[{"index":0,"id":"other","type":"function","function":{"name":"bash","arguments":"{\"command\":\"pwd\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"completion_tokens":12}}

data: [DONE]
`
	var visible strings.Builder
	data, err := decode(strings.NewReader(events), config.Chat, true, func(kind string, d Item) {
		if kind == "response.output_text.delta" {
			visible.WriteString(d.String("delta"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	r := digest(config.Config{Provider: config.Chat}, data)
	if visible.String() != "answer" || r.Text != "answer" || len(r.Calls) != 0 || r.Usage.Int("output_tokens") != 12 {
		t.Fatalf("display %q, result %+v", visible.String(), r)
	}
}

func TestChatLengthCutoffDropsCalls(t *testing.T) {
	const source = `{"choices":[{"message":{"content":"partial","tool_calls":[{"id":"cut","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"length"}]}`
	data, err := decode(strings.NewReader(source), config.Chat, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := digest(config.Config{Provider: config.Chat}, data)
	if len(r.Calls) != 0 || len(Open(r.Items)) != 0 || r.Text != "partial" || r.Status != "incomplete" {
		t.Fatalf("cut off call retained: %+v", r)
	}
}
