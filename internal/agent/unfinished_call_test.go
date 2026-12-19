package agent

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
)

func TestDispatchOnlyFinishedCalls(t *testing.T) {
	a, _ := conversation(t, nil)
	n := 0
	a.Client.HTTP.Transport = transport(func(req *http.Request) (*http.Response, error) {
		n++
		reply := Item{"status": "completed", "output": []Item{say("done")}}
		if n == 1 {
			reply = Item{"status": "incomplete", "incomplete_details": Item{"reason": "max_output_tokens"}, "output": []Item{
				call("finished", "echo yes >> count").With(Item{"status": "completed"}),
				call("cut", "echo no >> count").With(Item{"status": "incomplete"}),
				call("unconfirmed", "echo more >> count"),
			}}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(obj.Compact(reply)))}, nil
	})
	submit(t, a, "try")
	if got := files.Text(a.Config.Dir + "/count"); got != "yes\n" {
		t.Fatalf("commands executed: %q", got)
	}
	if n != 2 || len(model.Open(a.items)) != 0 || strings.Contains(obj.Compact(a.items), "echo no") || a.Session.State.Tools != 1 {
		t.Fatalf("unexpected transcript: %v", a.items)
	}
}
