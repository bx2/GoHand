package agent

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestFinalCheckpointAllowsSlowCapture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id, err := captureAfterTurn(t.Context(), func(ctx context.Context) (string, error) {
			time.Sleep(6 * time.Second)
			return "after", ctx.Err()
		})
		if err != nil || id != "after" {
			t.Fatalf("slow capture: %q, %v", id, err)
		}
	})
}

func TestFinalCheckpointAfterInterruption(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(map[bool]string{false: "before", true: "during"}[during], func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if !during {
				cancel()
			}
			cleanups := 0
			id, err := captureAfterTurn(ctx, func(c context.Context) (string, error) {
				if ctx.Err() == nil {
					cancel() // Escape during the final capture.
					return "", c.Err()
				}
				cleanups++
				deadline, ok := c.Deadline()
				if !ok || c.Err() != nil || time.Until(deadline) > 5*time.Second {
					t.Fatal("interrupted capture needs a separate bounded cleanup context")
				}
				return "after", nil
			})
			if err != nil || id != "after" || cleanups != 1 {
				t.Fatalf("id=%q err=%v cleanup attempts=%d", id, err, cleanups)
			}
		})
	}
}

func TestFinalCheckpointDoesNotRetryGitErrors(t *testing.T) {
	failure := errors.New("capture failed")
	calls := 0
	_, err := captureAfterTurn(t.Context(), func(ctx context.Context) (string, error) {
		calls++
		return "", failure
	})
	if !errors.Is(err, failure) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestCheckpointFailureNotifiesWithoutFailingTurn(t *testing.T) {
	for _, stage := range []string{"before", "after"} {
		t.Run(stage, func(t *testing.T) {
			a, _ := conversation(t, nil, []Item{say("done")})
			if stage == "before" {
				t.Setenv("PATH", t.TempDir())
			}
			warnings := 0
			a.Notify = func(kind string, data Item) {
				if kind == "assistant" && stage == "after" {
					t.Setenv("PATH", t.TempDir())
				}
				if kind == "snapshot_failed" && data.String("error") != "" {
					warnings++
				}
			}
			result := a.RunTurn(t.Context(), Turn{Message: Message{Text: "hello"}, CaptureFiles: true})
			if !result.OK() || warnings != 1 {
				t.Fatalf("turn: %+v, warnings: %d", result, warnings)
			}
			if preview, err := a.PreviewRewind(); err != nil || preview.HasFiles(0) {
				t.Fatalf("unexpected file rewind after failed capture: %v", err)
			}
		})
	}
}
