package model

import (
	"context"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"gohand/internal/config"
)

type resetTransport struct{ sendDelta bool }

func (tr resetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Body.Close()
	if !tr.sendDelta {
		return nil, syscall.ECONNRESET
	}
	delta := `data: {"type":"response.output_text.delta","delta":"partial"}` + "\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(io.MultiReader(strings.NewReader(delta), iotest.ErrReader(syscall.ECONNRESET))),
	}, nil
}

func TestConnectionResetRetryLayer(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		sendDelta                     bool
		requestRetries, streamRetries int
		wantLayer                     string
	}{
		{"before response", false, 0, 0, "connection"},
		{"after delta", true, 1, 1, "stream"},
		{"stream retries disabled", true, 0, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(t, config.Responses, "https://example.test")
			r.Config.RequestRetries, r.Config.StreamRetries, r.Config.Unbounded = tc.requestRetries, tc.streamRetries, true
			cl := NewClient()
			cl.HTTP.Transport = resetTransport{sendDelta: tc.sendDelta}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var delta bool
			var layer string
			cl.Listen = func(kind string, data Item) {
				switch kind {
				case "response.output_text.delta":
					delta = true
				case "retry":
					layer = data.String("layer")
					cancel()
				}
			}
			if _, err := cl.Do(ctx, r); err == nil || delta != tc.sendDelta || layer != tc.wantLayer {
				t.Fatalf("delta=%t, retry layer=%q, want %q; error: %v", delta, layer, tc.wantLayer, err)
			}
		})
	}
}
