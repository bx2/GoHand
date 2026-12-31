package agent

import (
	"context"
	"strings"
	"time"

	"gohand/internal/model"
	"gohand/internal/session"
)

type responseTimer struct {
	start   time.Time
	current session.ResponseStats
	earlier []session.ResponseStats
}

func (t *responseTimer) elapsed() int64 {
	return max(1, time.Since(t.start).Milliseconds())
}

func (t *responseTimer) observe(kind string, d Item) {
	if t.start.IsZero() {
		return
	}
	switch kind {
	case "attempt":
		// The socket can close after completion but before response.created
		// starts the successor's timer.
		if d.Int("completed") > len(t.earlier) {
			t.advance()
		}
		t.current = session.ResponseStats{Attempts: t.current.Attempts + 1}
	case "response.created":
		if t.current.DurationMS > 0 {
			t.advance()
			t.current.Attempts = 1
		}
	case "response.output_text.delta":
		if t.current.FirstTextMS == 0 && strings.TrimSpace(d.String("delta")) != "" {
			t.current.FirstTextMS = t.elapsed()
		}
	case "tool_preview":
		if t.current.FirstPreviewMS == 0 {
			t.current.FirstPreviewMS = t.elapsed()
		}
	case "response.completed", "response.incomplete":
		t.current.DurationMS = t.elapsed()
		if t.current.FirstTextMS == 0 {
			for _, item := range d.Get("response").Objects("output") {
				if item.String("type") == "message" && strings.TrimSpace(model.Text(item["content"])) != "" {
					t.current.FirstTextMS = t.current.DurationMS
					break
				}
			}
		}
	}
}

func (t *responseTimer) advance() {
	t.earlier = append(t.earlier, t.current)
	t.current = session.ResponseStats{}
	t.start = time.Now()
}

func (a *Agent) generate(ctx context.Context, r model.Request) (model.Result, error) {
	a.timer = responseTimer{start: time.Now()}
	result, err := a.Client.Do(ctx, r)
	t := &a.timer
	if err != nil {
		if len(result.Earlier) > len(t.earlier) {
			t.advance()
		}
		*t = responseTimer{earlier: t.earlier}
		return result, err
	}
	if t.current.DurationMS == 0 {
		t.current.DurationMS = t.elapsed()
	}
	if len(result.Steered) == 0 && t.current.FirstTextMS == 0 && strings.TrimSpace(result.Text) != "" {
		t.current.FirstTextMS = t.current.DurationMS
	}
	t.start = time.Time{}
	return result, nil
}

func (t *responseTimer) next() session.ResponseStats {
	if !t.start.IsZero() {
		return session.ResponseStats{}
	}
	if len(t.earlier) != 0 {
		first := t.earlier[0]
		t.earlier = t.earlier[1:]
		return first
	}
	last := t.current
	*t = responseTimer{}
	return last
}
