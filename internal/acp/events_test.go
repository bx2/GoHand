package acp

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/session"
)

func TestAssistantDelivery(t *testing.T) {
	var delivered strings.Builder
	c := conversation{s: &server{send: func(msg item) {
		update := msg.Get("params").Get("update")
		if update["sessionUpdate"] == "agent_message_chunk" {
			delivered.WriteString(update.Get("content").String("text"))
		}
	}}}
	for _, tc := range []struct {
		name   string
		chunks []string
		final  string
	}{
		{"streamed", []string{"The ", "answer."}, "The answer."},
		{"json", nil, "A complete answer."},
		{"partial", []string{"First part"}, "First part and second part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delivered.Reset()
			c.event("model_call", nil)
			for _, chunk := range tc.chunks {
				c.event("text", item{"delta": chunk})
			}
			c.event("assistant", item{"text": tc.final})
			if got := delivered.String(); got != tc.final {
				t.Fatalf("delivered %q, want %q", got, tc.final)
			}
		})
	}
	delivered.Reset()
	c.event("model_call", nil)
	c.event("text", item{"delta": "Half of a reply \n"})
	c.event("assistant", item{"text": "Half of a reply", "partial": true})
	if got := delivered.String(); got != "Half of a reply \n" {
		t.Fatalf("duplicated interrupted stream: %q", got)
	}
	c.event("model_call", nil)
	c.event("text", item{"delta": "partial"})
	c.event("retry", nil)
	delivered.Reset()
	c.event("assistant", item{"text": "partial answer on retry"})
	if delivered.String() != "partial answer on retry" {
		t.Fatal(delivered.String())
	}
}

func TestReplayImageAttachments(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	s, err := session.Create(config.Config{Dir: t.TempDir()}, true, "instructions")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("\x89PNG\r\n\x1a\nexample")
	legacy := item{"type": "input_image", "image_url": model.DataURL(data)}
	saved := model.SnapshotParts(s.Path, []item{legacy})[0]
	if !strings.HasPrefix(saved.String("image_url"), "gohand-image:") {
		t.Fatal("missing snapshot")
	}
	missing := item{"image_url": "gohand-image:" + strings.Repeat("0", 64)}
	if err := s.Append("user", item{"text": "images", "attachments": []item{saved, missing, legacy}}); err != nil {
		t.Fatal(err)
	}
	var got []string
	c := conversation{agent: &agent.Agent{Session: s}, s: &server{send: func(msg item) {
		u := msg.Get("params").Get("update")
		block := u.Get("content")
		if u["sessionUpdate"] == "user_message_chunk" && block["type"] == "image" {
			if block["mimeType"] != "image/png" {
				t.Error("wrong image type")
			}
			got = append(got, block.String("data"))
		}
	}}}
	c.replay()
	want := base64.StdEncoding.EncodeToString(data)
	if !slices.Equal(got, []string{want, want}) {
		t.Fatalf("expected both saved and inline images; got %d", len(got))
	}
}
