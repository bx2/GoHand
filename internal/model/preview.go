package model

import (
	"encoding/json"
	"slices"
	"strings"
)

// A preview never feeds responseStream.items. Only completed output items
// supply the model's actual calls. Drop all preview state between responses,
// including automatic continuations on the same socket.
func (s *responseStream) preview(kind string, d Item) {
	n := d.Int("output_index")
	p := s.previews[n]
	switch kind {
	case "response.output_item.added":
		it := d.Get("item")
		name := it.String("name")
		if it["type"] != "function_call" || it.String("namespace") != "" || (name != "bash" && name != "parallel") {
			return
		}
		if s.previews == nil {
			s.previews = make(map[int]*toolPreview)
		}
		p = &toolPreview{name: name, id: it.String("id")}
		s.previews[n] = p
		p.append(it.String("arguments"))
	case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.done":
		if p == nil {
			return
		}
		id := d.String("item_id")
		args := d.String("arguments")
		if kind == "response.output_item.done" {
			it := d.Get("item")
			id, args = it.String("id"), it.String("arguments")
		}
		if id != "" && p.id != "" && id != p.id {
			return
		}
		before := p.shown
		if kind == "response.function_call_arguments.delta" {
			p.append(d.String("delta"))
		} else {
			delete(s.previews, n)
			if args == "" {
				return
			}
			// The final arguments can correct the streamed draft.
			p = &toolPreview{name: p.name}
			p.append(args)
		}
		if slices.Equal(before, p.labels) {
			return
		}
	case "response.completed", "response.incomplete", "response.failed", "error":
		s.previews = nil
		return
	default:
		return
	}
	// The event can still be queued on the UI goroutine as more deltas
	// arrive. Copy only on a visible change, not for each command fragment.
	p.shown = slices.Clone(p.labels)
	s.listener.emit("tool_preview", Item{"name": p.name, "descriptions": p.shown})
}

// Scan only the two tool shapes: description and commands[].description.
// Command strings may be huge and contain escaped JSON. Skip their bytes
// rather than buffering or repeatedly decoding the whole argument stream.
type toolPreview struct {
	name, id                        string
	labels, shown                   []string
	depth, command                  int
	key                             string
	field, quoted, escaped, stopped bool
	token                           []byte // a quoted field name or description, never a command
}

// The only nested container we preview is the parallel tool's commands
// array. Count the objects, not the descriptions, to retain command numbers.
func (p *toolPreview) open(b byte) bool {
	switch p.depth {
	case 0:
		if b != '{' {
			return false
		}
	case 1:
		if b != '[' || p.name != "parallel" || p.key != "commands" {
			return false
		}
	case 2:
		if b != '{' || p.command == MaxParallelCommands {
			return false
		}
		p.command++
	default:
		return false
	}
	p.depth++
	p.field = b == '{'
	return true
}

func (p *toolPreview) append(delta string) {
	if p.stopped {
		return
	}
	for i := 0; i < len(delta); i++ {
		b := delta[i]
		if p.quoted {
			if !p.escaped && b == '"' {
				p.quoted = false
				p.decodeString()
				p.token = nil
				continue
			}
			p.escaped = !p.escaped && b == '\\'
			if p.token != nil && len(p.token) < 1024 {
				p.token = append(p.token, b)
			}
			continue
		}
		switch b {
		case '{', '[':
			if !p.open(b) {
				p.stopped = true
				return
			}
		case '}', ']':
			if p.depth <= 1 || (b == ']') != (p.depth == 2) {
				p.stopped = true
				return
			}
			p.depth--
		case ',':
			p.field = p.depth == 1 || p.depth == 3
		case ':':
			p.field = false
		case '"':
			p.quoted = true
			if p.field {
				p.key = ""
				p.token = []byte{'"'}
			} else if p.key == "description" && (p.name == "bash" && p.depth == 1 || p.depth == 3) {
				for len(p.labels) < max(1, p.command) {
					p.labels = append(p.labels, "")
				}
				p.token = []byte{'"'}
			}
		}
	}
	if !p.field {
		p.decodeString()
	}
}

// A delta can split an escape, including a UTF-16 surrogate pair. Keep the
// last readable prefix until the next part arrives.
func (p *toolPreview) decodeString() {
	if p.token == nil {
		return
	}
	var value string
	if json.Unmarshal(append(p.token, '"'), &value) != nil || strings.HasSuffix(value, "\ufffd") {
		return
	}
	if p.field {
		p.key = value
	} else {
		p.labels[len(p.labels)-1] = value
	}
}
