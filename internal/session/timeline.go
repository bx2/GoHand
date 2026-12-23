package session

import (
	"encoding/json"
	"slices"
	"strings"
)

// Turn is a primary user prompt, not a model call. Queued prompts and shared
// context are part of the current turn, not new rewind targets.
type Turn struct {
	Text, Checkpoint string
	Attachments      []Event
	prompt, event    int // offsets before the turn, for truncating both views
}

// Timeline projects the append-only log onto the current conversation.
type Timeline struct {
	Turns                 []Turn
	prompts               []string
	visible               []Event
	keys                  []eventKey
	forkEvent, forkPrompt int
	ForkTurn              int // first local turn after the most recent fork
}

type eventKey struct{ Type, Timestamp, Checkpoint string }

type timelineRecord struct {
	eventKey
	Text, Outcome string
	Queued        bool
	ContextOnly   bool `json:"context_only"`
	Users         int
}

func (s Session) Timeline() (Timeline, error) { return s.readTimeline(false) }

// SameConversation ignores metadata changes such as automatic titles.
func (t Timeline) SameConversation(other Timeline) bool {
	return slices.Equal(t.keys, other.keys)
}

func (s Session) Visible() []Event {
	events, _ := s.VisibleWithPrompts()
	return events
}

// VisibleWithPrompts returns the conversation and its input history from
// the same log scan, with the same rewind boundaries.
func (s Session) VisibleWithPrompts() ([]Event, []string) {
	t, _ := s.readTimeline(true)
	return t.visible, t.prompts
}

// TopicHistory shows only this branch's own events and prompts. Saved
// paragraph links number replies in the full conversation, so keep the
// inherited reply count even though the UI doesn't render that prefix.
func (s Session) TopicHistory() (events []Event, prompts []string, inheritedReplies int) {
	t, _ := s.readTimeline(true)
	for _, key := range t.keys[:t.forkEvent] {
		if key.Type == "assistant" {
			inheritedReplies++
		}
	}
	return slices.Clone(t.visible[t.forkEvent:]), slices.Clone(t.prompts[t.forkPrompt:]), inheritedReplies
}

// Prompts includes queued messages but not shell output shared with the model.
func (s Session) Prompts() []string {
	t, _ := s.Timeline()
	return t.prompts
}

// Only rendering needs the full visible payload. Rewind needs attachment
// references for marker-bearing prompts, not the contents of image blobs.
func (s Session) readTimeline(render bool) (Timeline, error) {
	var t Timeline
	err := s.conversation(func(line []byte) {
		var e timelineRecord
		if json.Unmarshal(line, &e) != nil {
			return // tolerate torn log entries as in visit
		}
		switch e.Type {
		case "fork":
			// Nested branches also contain their ancestors' fork records.
			t.forkEvent, t.forkPrompt, t.ForkTurn = len(t.keys), len(t.prompts), len(t.Turns)
			return
		case "rewind":
			if e.Users >= 0 && e.Users < len(t.Turns) {
				at := t.Turns[e.Users]
				t.Turns = t.Turns[:e.Users]
				t.prompts = t.prompts[:at.prompt]
				t.keys = t.keys[:at.event]
				t.forkEvent = min(t.forkEvent, at.event)
				t.forkPrompt = min(t.forkPrompt, at.prompt)
				t.ForkTurn = min(t.ForkTurn, e.Users)
				if render {
					t.visible = t.visible[:at.event]
				}
			}
			return
		case "finish":
			if e.Outcome == "interrupted" {
				return
			}
		case "user", "assistant", "reasoning", "tool_call", "tool_result", "context_edit", "interrupt", "compaction", "shell":
		default:
			return
		}
		if render {
			var event Event
			if json.Unmarshal(line, &event) != nil {
				return
			}
			if e.Type == "finish" {
				event = event.Pick("type", "outcome", "timestamp", "summary")
			}
			t.visible = append(t.visible, event)
		}
		if e.Type == "user" && !e.ContextOnly {
			if !e.Queued {
				turn := Turn{Text: e.Text, Checkpoint: e.Checkpoint, prompt: len(t.prompts), event: len(t.keys)}
				if !render && strings.Contains(e.Text, "[Image #") {
					// Rewind restores this draft after truncating its history.
					var saved struct{ Attachments []Event }
					if json.Unmarshal(line, &saved) == nil {
						turn.Attachments = saved.Attachments
					}
				}
				t.Turns = append(t.Turns, turn)
			}
			t.prompts = append(t.prompts, e.Text)
		}
		t.keys = append(t.keys, e.eventKey)
	})
	return t, err
}
