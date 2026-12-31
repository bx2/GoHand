package model

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

type Listener func(kind string, data Item)

func (l Listener) emit(kind string, d Item) {
	if l != nil {
		l(kind, d)
	}
}

// ReadSSE decodes event-stream framing, including comments, split data lines
// and the last event without a blank line. The callback may end the stream.
func ReadSSE(r io.Reader, next func(string, string) bool) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64*1024), 128<<20)
	event := ""
	var data []string
	flush := func() bool {
		more := len(data) == 0 || next(event, strings.Join(data, "\n"))
		event = ""
		data = nil
		return more
	}
	for s.Scan() {
		line := s.Text()
		if line == "" {
			if !flush() {
				return nil
			}
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			data = append(data, value)
		}
	}
	if s.Err() != nil {
		return s.Err()
	}
	flush()
	return nil
}

func ordered(m map[int]Item) []Item {
	a := make([]Item, 0, len(m))
	for _, i := range slices.Sorted(maps.Keys(m)) {
		a = append(a, m[i])
	}
	return a
}

func index(d Item, key string, fallback int) int {
	if d[key] != nil {
		return d.Int(key)
	}
	return fallback
}

type responseStream struct {
	previews  map[int]*toolPreview
	items     map[int]Item
	listener  Listener
	websocket bool
}

func (s *responseStream) feed(kind string, d Item) (Item, error) {
	s.listener.emit(kind, d)
	if s.listener != nil {
		s.preview(kind, d)
	}
	switch kind {
	case "response.output_item.done":
		if item := d.Get("item"); item != nil {
			if s.items == nil {
				s.items = map[int]Item{}
			}
			s.items[index(d, "output_index", len(s.items))] = item
		}
	case "response.completed", "response.incomplete":
		result := d.Get("response")
		if result == nil {
			return nil, io.ErrUnexpectedEOF
		}
		// The final response can correct a call or mark it incomplete.
		// Only reconstruct output for services that omit it entirely.
		if _, present := result["output"]; !present && len(s.items) > 0 {
			result = result.With(Item{"output": ordered(s.items)})
		}
		s.items = nil
		return result, nil
	case "response.failed":
		return nil, failure(200, obj.Compact(Item{"error": d.Get("response")["error"]}))
	case "error":
		status := 200
		if code := d.Number("status"); s.websocket && code >= 400 && code <= 599 && code == float64(int(code)) {
			status = int(code)
		}
		return nil, failure(status, obj.Compact(d))
	}
	return nil, nil
}

type chatStream struct {
	calls           map[int]Item
	details         []Item
	text, reasoning strings.Builder
	finish, model   string
	usage           Item
	refused, done   bool
	listener        Listener
}

// Keep one-piece fields as strings. Repeated deltas would otherwise copy
// the entire command or reasoning block on every token. Builders are private
// to the stream; restore plain strings before handing the result to callers.
func appendFragment(dst Item, key, piece string) {
	if dst[key] == nil {
		dst[key] = piece
		return
	}
	if piece == "" {
		return
	}
	b, _ := dst[key].(*strings.Builder)
	if b == nil {
		b = new(strings.Builder)
		b.WriteString(dst.String(key))
		dst[key] = b
	}
	b.WriteString(piece)
}

func finishFragments(dst Item) {
	for k, v := range dst {
		if b, ok := v.(*strings.Builder); ok {
			dst[k] = b.String()
		}
	}
}

func (s *chatStream) mergeDetails(details []Item) {
	for _, d := range details {
		i := index(d, "index", -1)
		if i < 0 || i >= len(s.details) || s.details[i]["type"] != d["type"] {
			s.details = append(s.details, maps.Clone(d))
			continue
		}
		dst := s.details[i]
		for k, v := range d {
			switch k {
			case "text", "summary", "data", "signature":
				appendFragment(dst, k, d.String(k))
			default:
				if v != nil {
					dst[k] = v
				}
			}
		}
	}
}

func (s *chatStream) mergeCalls(calls []Item) {
	if len(calls) > 0 && s.calls == nil {
		s.calls = map[int]Item{}
	}
	for _, tc := range calls {
		n := index(tc, "index", len(s.calls))
		slot := s.calls[n]
		if slot == nil {
			slot = Item{"type": "function", "function": Item{}}
			s.calls[n] = slot
		}
		if tc.String("id") != "" {
			slot["id"] = tc["id"]
		}
		fn := slot.Get("function")
		for _, k := range []string{"name", "arguments"} {
			appendFragment(fn, k, tc.Get("function").String(k))
		}
		for k, v := range tc.Without("index", "id", "type", "function") {
			if v != nil {
				if obj.As(v) != nil && slot.Get(k) != nil {
					v = slot.Get(k).With(obj.As(v))
				}
				slot[k] = v
			}
		}
	}
}

func (s *chatStream) feed(chunk Item, streamed bool) error {
	if chunk.String("model") != "" {
		s.model = chunk.String("model")
	}
	if len(chunk.Get("usage")) > 0 {
		s.usage = chunk.Get("usage")
	}
	// request_extra.n can yield interleaved alternatives. Only the first
	// answer supplies text, finish status and executable calls, as for JSON.
	for i, choice := range chunk.Objects("choices") {
		if streamed && index(choice, "index", i) != 0 {
			continue
		}
		// A provider can fail only the selected choice after streaming text.
		// Never treat that prefix (or a pending call) as a completed reply.
		if problem := choice["error"]; problem != nil {
			return failure(200, obj.Compact(Item{"error": problem}))
		}
		if choice.String("finish_reason") == "error" {
			return failure(200, "the provider ended the selected choice with an error")
		}
		d := choice.Get("delta")
		if !streamed {
			d = choice.Get("message")
			if d == nil || choice["finish_reason"] == nil {
				return io.ErrUnexpectedEOF
			}
		}
		s.refused = s.refused || d.String("refusal") != ""
		s.mergeDetails(d.Objects("reasoning_details"))
		piece := d.String("reasoning_content")
		if piece == "" {
			piece = d.String("reasoning")
		}
		if piece != "" {
			if s.reasoning.Len() == 0 {
				s.listener.emit("response.reasoning_summary_part.added", nil)
			}
			s.reasoning.WriteString(piece)
			s.listener.emit("response.reasoning_summary_text.delta", Item{"delta": piece})
		}
		if t := Text(d["content"]); t != "" {
			s.text.WriteString(t)
			s.listener.emit("response.output_text.delta", Item{"delta": t})
		}
		s.mergeCalls(d.Objects("tool_calls"))
		if f := choice.String("finish_reason"); f != "" {
			s.finish = f
		}
		if !streamed {
			break
		}
	}
	return nil
}

func (s *chatStream) result() (Item, error) {
	if !s.done && s.finish == "" {
		return nil, io.ErrUnexpectedEOF
	}
	msg := Item{"role": "assistant", "content": s.text.String()}
	if len(s.calls) > 0 {
		calls := ordered(s.calls)
		for _, c := range calls {
			finishFragments(c.Get("function"))
			if c.String("id") == "" {
				c["id"] = "call_" + files.ID(12)
			}
		}
		msg["tool_calls"] = calls
	} else if s.done && s.text.Len() == 0 {
		msg["content"] = nil
	}
	if s.reasoning.Len() > 0 {
		s.listener.emit("response.reasoning_summary_part.done", nil)
		msg["reasoning_content"] = s.reasoning.String()
	}
	if len(s.details) > 0 {
		for _, d := range s.details {
			finishFragments(d)
		}
		msg["reasoning_details"] = s.details
	}
	s.listener.emit("response.output_item.done", nil)
	s.listener.emit("response.completed", nil)
	u := s.usage
	d := u.Get("prompt_tokens_details")
	cached := d["cached_tokens"]
	if cached == nil || d.Int("cached_tokens") == 0 && u["prompt_cache_hit_tokens"] != nil {
		cached = u["prompt_cache_hit_tokens"]
	}
	usage := Item{"input_tokens": u["prompt_tokens"], "input_tokens_details": Item{"cached_tokens": cached, "cache_write_tokens": d.Int("cache_write_tokens")}, "output_tokens": u["completion_tokens"], "output_tokens_details": Item{"reasoning_tokens": u.Get("completion_tokens_details").Int("reasoning_tokens")}}
	if cost, ok := u["cost"].(float64); ok {
		usage["cost_usd"] = cost
	} else if cost, ok := u["cost_usd"].(float64); ok {
		usage["cost_usd"] = cost
	}
	out := Item{"output": msg, "usage": usage, "status": "completed", "model": s.model}
	// [DONE] ends the transport, not necessarily the selected choice.
	finished := s.finish == "tool_calls" || s.finish == "function_call" || s.finish == "stop"
	if s.finish == "length" || len(s.calls) != 0 && !finished {
		reason := s.finish
		if reason == "" {
			reason = "missing_finish_reason"
		}
		out["status"] = "incomplete"
		out["incomplete_details"] = Item{"reason": reason}
	}
	if s.refused || s.finish == "content_filter" {
		out["refusal"] = Item{"type": "refusal"}
	}
	return out, nil
}

var errMalformed = errors.New("the API returned a response that could not be parsed")

func decode(r io.Reader, provider string, sse bool, l Listener) (Item, error) {
	var data Item
	var streamErr error
	if sse {
		responses := responseStream{listener: l}
		chat := chatStream{listener: l}
		err := ReadSSE(r, func(event, text string) bool {
			if strings.TrimSpace(text) == "[DONE]" {
				chat.done = true
				return false
			}
			var chunk Item
			// Skipping a corrupt delta can silently change tool arguments.
			if !utf8.ValidString(text) || json.Unmarshal([]byte(text), &chunk) != nil || chunk == nil {
				streamErr = errMalformed
				return false
			}
			if provider == config.Chat {
				if chunk["error"] != nil {
					streamErr = failure(200, text)
					return false
				}
				streamErr = chat.feed(chunk, true)
				return streamErr == nil
			}
			if t := chunk.String("type"); t != "" {
				event = t
			}
			data, streamErr = responses.feed(event, chunk)
			return data == nil && streamErr == nil
		})
		if err != nil {
			return nil, err
		}
		if streamErr != nil {
			return nil, streamErr
		}
		if provider == config.Chat {
			return chat.result()
		}
	} else if err := json.NewDecoder(r).Decode(&data); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, errMalformed
	}
	if data["error"] != nil {
		return nil, failure(200, obj.Compact(data))
	}
	if provider == config.Chat {
		var chat chatStream
		if err := chat.feed(data, false); err != nil {
			return nil, err
		}
		return chat.result()
	}
	if data.String("status") != "completed" && data.String("status") != "incomplete" {
		return nil, io.ErrUnexpectedEOF
	}
	if output, ok := data["output"]; ok {
		switch output.(type) {
		case []Item, []any:
		default:
			return nil, io.ErrUnexpectedEOF
		}
	}
	return data, nil
}
