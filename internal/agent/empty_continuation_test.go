package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestEmptyOutputLimitRetries(t *testing.T) {
	for _, tc := range []struct {
		name, provider, response string
		continues                bool
	}{
		{"chat", config.Chat, `{"choices":[{"message":{"content":null},"finish_reason":"length"}],"usage":{"completion_tokens":16}}`, false},
		{"unsent chat reasoning", config.Chat, `{"choices":[{"message":{"reasoning_content":"thought"},"finish_reason":"length"}],"usage":{"completion_tokens":16}}`, false},
		{"resumable chat reasoning", config.Chat, `{"choices":[{"message":{"reasoning_details":[{"type":"reasoning.text","text":"thought"}]},"finish_reason":"length"}]}`, true},
		{"responses", config.Responses, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"output_tokens":16}}`, false},
		{"partial text", config.Responses, `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}`, true},
		{"reasoning", config.Responses, `{"status":"incomplete","output":[{"type":"reasoning","encrypted_content":"more"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 4 && tc.continues {
					if tc.provider == config.Chat {
						fmt.Fprint(w, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`)
						return
					}
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"answer"}]}]}`)
					return
				}
				fmt.Fprint(w, tc.response)
			}))
			defer srv.Close()
			c := config.Config{Base: srv.URL, Provider: tc.provider, Model: "local-test", Auth: "none", Dir: t.TempDir(), MaxOutput: 16, MaxTurns: 5, KeepReasoning: true}
			s, err := session.Create(c, false, Prompt(false))
			if err != nil {
				t.Fatal(err)
			}
			a, err := New(s, c)
			if err != nil {
				t.Fatal(err)
			}
			out := a.Submit(t.Context(), Message{Text: "test"}, true)
			if tc.continues {
				if !out.OK() || out.Summary != "answer" || calls.Load() != 4 {
					t.Fatalf("stopped a valid continuation: %+v, calls %d", out, calls.Load())
				}
			} else if out.Status != "error" || calls.Load() != 3 || a.Session.State.Output != 48 {
				t.Fatalf("outcome %+v, calls %d, tokens %d", out, calls.Load(), a.Session.State.Output)
			}
		})
	}
}
