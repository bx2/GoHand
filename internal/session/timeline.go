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
	FileCheckpoint   bool // remains true after /undo consumes the snapshot
	prompt, event    int  // offsets before the turn, for truncating both views
}

type Snapshot struct {
	Before, After, Label string
	User                 int // zero-based index into Timeline.Turns
}

// Timeline projects the append-only log onto the current conversation. Undo
// removes file snapshots only; rewind cuts all views at the same turn boundary.
type Timeline struct {
	Turns     []Turn
	Snapshots []Snapshot
	prompts   []string
	visible   []Event
	keys      []eventKey
}

type eventKey struct{ Type, Timestamp, Checkpoint string }

type timelineRecord struct {
	eventKey
	Text, Outcome string
	Queued        bool
	ContextOnly   bool `json:"context_only"`
	Users, Index  int
}

func (s Session) Timeline() (Timeline, error) { return s.readTimeline(false) }

// SameConversation ignores metadata changes such as automatic titles. File
// selections are validated separately as an undo does not remove messages.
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
		case "rewind":
			if e.Users >= 0 && e.Users < len(t.Turns) {
				at := t.Turns[e.Users]
				t.Turns = t.Turns[:e.Users]
				t.prompts = t.prompts[:at.prompt]
				t.keys = t.keys[:at.event]
				if render {
					t.visible = t.visible[:at.event]
				}
			}
			fallthrough
		case "undo":
			t.Snapshots = slices.DeleteFunc(t.Snapshots, func(p Snapshot) bool { return p.User >= e.Index })
			return
		case "snapshot":
			var pair Snapshot
			if json.Unmarshal(line, &pair) == nil {
				pair.User = len(t.Turns) - 1
				if pair.User >= 0 && pair.Before != "" && pair.After != "" {
					t.Turns[pair.User].FileCheckpoint = true
				}
				t.Snapshots = append(t.Snapshots, pair)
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
