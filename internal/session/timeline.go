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
	Turns   []Turn
	prompts []string
	visible []Event
	keys    []eventKey
	jobs    jobPairs[Event]
}

// A fast worker may finish before its owner appends the receipt. Timeline
// keeps the result event; search only needs its position in the log.
type jobKey struct{ job, call string }
type jobPairs[T any] map[jobKey]pendingJob[T]
type pendingJob[T any] struct {
	pos    int // receipt position, or -1 for a result awaiting its receipt
	result T
}

func (jobs *jobPairs[T]) pair(event Event, pos int, result T) (pendingJob[T], bool) {
	key := jobKey{event.String("job_id"), event.String("id")}
	if *jobs == nil {
		*jobs = make(jobPairs[T])
	}
	if event["type"] == "job_result" {
		pos = -1
	}
	j, found := (*jobs)[key]
	if !found || (j.pos < 0) == (pos < 0) {
		(*jobs)[key] = pendingJob[T]{pos, result}
		return j, false
	}
	delete(*jobs, key)
	if pos < 0 {
		j.result = result
	} else {
		j.pos = pos
	}
	return j, true
}

func (jobs jobPairs[T]) rewind(pos int) {
	for key, j := range jobs {
		if j.pos < 0 || j.pos >= pos {
			delete(jobs, key)
		}
	}
}

func (t *Timeline) jobEvent(event Event, kept *int) {
	if event.String("job_id") == "" || event["type"] == "job_result" && event.String("result") == "" {
		return
	}
	j, paired := t.jobs.pair(event, len(t.visible), event)
	if !paired {
		return
	}
	if j.pos < len(t.visible) {
		if kept != nil {
			*kept = min(*kept, j.pos)
		}
		event = t.visible[j.pos]
	}
	event["completed_job_id"] = event["job_id"]
	delete(event, "job_id")
	event["result"] = j.result["result"]
	if parts := j.result["results"]; parts != nil {
		event["results"] = parts
	}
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

// Prompts includes queued messages but not shell output shared with the model.
func (s Session) Prompts() []string {
	t, _ := s.Timeline()
	return t.prompts
}

// Only rendering needs the full visible payload. Rewind needs attachment
// references for marker-bearing prompts, not the contents of image blobs.
func (s Session) readTimeline(render bool) (Timeline, error) {
	var t Timeline
	err := s.conversation(t.replay(render, nil))
	return t, err
}

func (t *Timeline) replay(render bool, kept *int) func([]byte) {
	return func(line []byte) {
		var e timelineRecord
		if json.Unmarshal(line, &e) != nil {
			return // tolerate torn log entries as in visit
		}
		switch e.Type {
		case "rewind":
			if e.Users >= 0 && e.Users < len(t.Turns) {
				at := t.Turns[e.Users]
				t.Turns = slices.Delete(t.Turns, e.Users, len(t.Turns))
				t.prompts = slices.Delete(t.prompts, at.prompt, len(t.prompts))
				t.keys = slices.Delete(t.keys, at.event, len(t.keys))
				if render {
					t.visible = slices.Delete(t.visible, at.event, len(t.visible))
					t.jobs.rewind(at.event)
				}
			}
			return
		case "job_result":
			if render {
				var result Event
				if json.Unmarshal(line, &result) == nil {
					t.jobEvent(result, kept)
				}
			}
			return
		case "job_handoff":
			e.Type = "tool_result"
		case "finish":
			if e.Outcome == "interrupted" {
				return
			}
		case "reminder_start", "user", "assistant", "reasoning", "tool_call", "tool_result", "context_edit", "interrupt", "compaction", "shell":
		default:
			return
		}
		if render {
			var event Event
			if json.Unmarshal(line, &event) != nil {
				return
			}
			if e.Type == "tool_result" && event.String("job_id") != "" {
				event["type"] = "tool_result"
				t.jobEvent(event, kept)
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
	}
}
