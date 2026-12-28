// Package model translates native model items at the wire boundary. Nothing
// in this package rewrites the on-disk conversation as a side effect of sending it.
package model

import (
	"encoding/json"
	"slices"
	"strings"

	"gohand/internal/config"
	"gohand/internal/obj"
)

type Item = obj.Object

type Call struct {
	ID, Name string
	Args     any
}
type Result struct {
	Items                 []Item
	Calls                 []Call
	Text                  string
	Usage                 Item
	Status, Reason, Model string
	Refused               bool
	Category              string
	Steered               []int
	Earlier               []Item
}

func Text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var b strings.Builder
	for _, p := range (Item{"v": v}).Objects("v") {
		switch p.String("type") {
		case "text", "input_text", "output_text":
			b.WriteString(p.String("text"))
		}
	}
	return b.String()
}

func Input(text string) Item { return Item{"type": "input_text", "text": text} }
func Note(provider, text string) Item {
	if provider == config.Chat {
		return Item{"role": "user", "content": text}
	}
	return Item{"type": "message", "role": "developer", "content": []Item{Input(text)}}
}

func User(provider string, parts []Item) Item {
	if provider == config.Responses {
		return Item{"type": "message", "role": "user", "content": parts}
	}
	blocks := []Item{}
	media := false
	for _, p := range parts {
		if p.String("type") == "input_image" {
			media = true
			blocks = append(blocks, Item{"type": "image_url", "image_url": Item{"url": p["image_url"]}})
		} else {
			blocks = append(blocks, Item{"type": "text", "text": p.String("text")})
		}
	}
	if !media {
		return Note(provider, Text(parts))
	}
	return Item{"role": "user", "content": blocks}
}

func Assistant(provider, text string) Item {
	if provider == config.Chat {
		return Item{"role": "assistant", "content": text}
	}
	return Item{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": text}}}
}

func ToolResult(provider, id, text string) Item {
	if provider == config.Chat {
		return Item{"role": "tool", "tool_call_id": id, "content": text}
	}
	return Item{"type": "function_call_output", "call_id": id, "output": text}
}

// ImagePartsKey locates the part array in messages and tool results.
func ImagePartsKey(it Item) string {
	if it.String("type") == "function_call_output" {
		return "output"
	}
	return "content"
}

func isToolResult(it Item) bool {
	return it.String("type") == "function_call_output" || it.String("role") == "tool"
}

func ImageToolResult(provider, id, text string, image Item) Item {
	it := ToolResult(provider, id, text)
	if image != nil {
		it[ImagePartsKey(it)] = []Item{Input(text), image}
	}
	return it
}

func Calls(i Item) []Call {
	var calls []Call
	add := func(id string, fn Item) {
		name := fn.String("name")
		if ns := fn.String("namespace"); ns != "" {
			name = ns + "." + name
		}
		args := fn["arguments"]
		if args == nil || args == "" {
			args = "{}"
		}
		calls = append(calls, Call{id, name, args})
	}
	if i.String("type") == "function_call" {
		add(i.String("call_id"), i)
	}
	for _, c := range i.Objects("tool_calls") {
		add(c.String("id"), c.Get("function"))
	}
	return calls
}

func AnswerID(i Item) string {
	if i.String("role") == "tool" {
		return i.String("tool_call_id")
	}
	if i.String("type") == "function_call_output" {
		return i.String("call_id")
	}
	return ""
}

// A provider (or an older generated ID) can reuse an ID on later turns.
// Each result belongs to one preceding call, never to a future occurrence.
type unanswered struct {
	index int
	id    string
}

func missingCalls(items []Item) []unanswered {
	answers := make(map[string]int)
	var missing []unanswered
	for index, item := range slices.Backward(items) {
		if isToolResult(item) {
			answers[AnswerID(item)]++
		}
		for _, call := range slices.Backward(Calls(item)) {
			if answers[call.ID] > 0 {
				answers[call.ID]--
			} else {
				missing = append(missing, unanswered{index, call.ID})
			}
		}
	}
	slices.Reverse(missing)
	return missing
}

func Open(items []Item) []string {
	var ids []string
	for _, call := range missingCalls(items) {
		ids = append(ids, call.id)
	}
	return ids
}

func Pair(provider string, items []Item, text string) ([]Item, int) {
	missing := missingCalls(items)
	if len(missing) == 0 {
		return items, 0
	}
	out := make([]Item, 0, len(items)+len(missing))
	var pending []Item
	n := 0
	for index, item := range items {
		if item.String("type") != "function_call" && item.String("type") != "function_call_output" {
			out = append(out, pending...)
			pending = nil
		}
		out = append(out, item)
		for n < len(missing) && missing[n].index == index {
			pending = append(pending, ToolResult(provider, missing[n].id, text))
			n++
		}
		if provider == config.Chat {
			out = append(out, pending...)
			pending = nil
		}
	}
	return append(out, pending...), n
}

func StripReasoning(items []Item) ([]Item, int) {
	out := make([]Item, 0, len(items))
	n := 0
	for _, i := range items {
		if i.String("type") == "reasoning" {
			n++
			continue
		}
		for _, k := range []string{"reasoning_content", "reasoning_details", "reasoning"} {
			if _, ok := i[k]; ok {
				i = i.Without(k)
				n++
			}
		}
		out = append(out, i)
	}
	return out, n
}

// Both transcripts store tool images as Responses input parts. Chat moves
// them to a user message only when building the request.
func convertToolResult(item Item, dst string) Item {
	key := ImagePartsKey(item)
	result := ToolResult(dst, AnswerID(item), Text(item[key]))
	var parts []Item
	hasImage := false
	for _, p := range item.Objects(key) {
		if link := imageURL(p); link != "" {
			hasImage = true
			part := imagePart(config.Responses, p, link)
			if dst == config.Chat && part.String("detail") == "original" {
				part["detail"] = "high"
			}
			parts = append(parts, part)
		} else if t, ok := p["text"].(string); ok {
			parts = append(parts, Input(t))
		}
	}
	if hasImage {
		result[ImagePartsKey(result)] = parts
	}
	return result
}

func Convert(items []Item, dst string) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		var last Item
		if len(out) > 0 {
			last = out[len(out)-1]
		}
		text := Text(item["content"])
		switch {
		case item.String("type") == "reasoning":
			continue
		case isToolResult(item):
			out = append(out, convertToolResult(item, dst))
		case item.String("role") == "developer" || item.String("role") == "system":
			out = append(out, Note(dst, text))
		case item.String("role") == "user":
			parts := []Item{}
			if _, ok := item["content"].(string); ok {
				parts = append(parts, Input(text))
			}
			for _, p := range item.Objects("content") {
				if link := imageURL(p); link != "" {
					parts = append(parts, Item{"type": "input_image", "image_url": link})
				} else if p.String("text") != "" {
					parts = append(parts, Input(p.String("text")))
				}
			}
			if len(parts) > 0 {
				out = append(out, User(dst, parts))
			}
		case item.String("role") == "assistant" && text != "":
			if dst == config.Chat && last.String("role") == "assistant" && len(last.Objects("tool_calls")) == 0 {
				last["content"] = last.String("content") + text
			} else {
				out = append(out, Assistant(dst, text))
			}
		}
		for _, c := range Calls(item) {
			if dst == config.Chat {
				if last.String("role") != "assistant" {
					last = Assistant(dst, "")
					out = append(out, last)
				}
				last["tool_calls"] = append(last.Objects("tool_calls"), Item{"id": c.ID, "type": "function", "function": Item{"name": c.Name, "arguments": c.Args}})
			} else {
				out = append(out, Item{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": c.Args})
			}
		}
	}
	return out
}

// Keep the served tier with its usage, including each response in a
// steered turn. OpenAI can downgrade a Fast request to Standard.
func responseUsage(data Item) Item {
	usage := data.Get("usage")
	if tier := data.String("service_tier"); tier != "" {
		return usage.With(Item{"service_tier": tier})
	}
	return usage
}

func (req Request) digest(plan bool, data Item) Result {
	c := req.Config
	r := Result{Usage: responseUsage(data), Status: data.String("status"), Model: data.String("model"), Refused: data["refusal"] != nil, Reason: data.Get("incomplete_details").String("reason")}
	r.Category = data.Get("refusal").String("category")
	if c.Provider == config.Chat {
		msg := data.Get("output")
		// Chat has no per-call completion signal in a truncated choice.
		if r.Status == "incomplete" {
			msg = msg.Without("tool_calls")
		}
		if !c.KeepReasoning {
			msg = msg.Without("reasoning_content", "reasoning", "reasoning_details")
		}
		r.Items = []Item{msg}
		r.Calls = Calls(msg)
		r.Text = Text(msg["content"])
		return r
	}
	keepPrefix := req.keepPersistentPrefix(plan)
	for _, it := range data.Objects("output") {
		switch it.String("type") {
		case "reasoning":
			if !c.KeepReasoning || it.String("encrypted_content") == "" {
				continue
			}
			it = it.Pick("type", "id", "summary", "encrypted_content", "content")
		case "message":
			for _, part := range it.Objects("content") {
				if part.String("type") == "refusal" {
					r.Refused = true
				}
			}
			if it.String("role") != "user" {
				role := it.String("role")
				if role == "" {
					role = "assistant"
				}
				m := Item{"type": "message", "role": role, "id": it["id"], "content": it["content"]}
				if m["content"] == nil {
					m["content"] = []Item{}
				}
				if keepPrefix && it.String("phase") != "" {
					m["phase"] = it["phase"]
				}
				r.Text += Text(m["content"])
				it = m
			}
		case "function_call":
			// Omitted item status is common on compatible services. Only
			// infer completion from a completed response, never a cutoff.
			status := it.String("status")
			if status != "completed" && (status != "" || r.Status != "completed") {
				continue
			}
			call := it.Pick("type", "id", "call_id", "name", "arguments")
			if keepPrefix && it.String("namespace") != "" {
				call["namespace"] = it["namespace"]
			}
			r.Calls = append(r.Calls, Calls(call)...)
			it = call
		}
		r.Items = append(r.Items, it)
	}
	return r
}

func (c Call) Arguments() (Item, error) {
	if s, ok := c.Args.(string); ok {
		var args Item
		err := json.Unmarshal([]byte(s), &args)
		return args, err
	}
	return obj.As(c.Args), nil
}
