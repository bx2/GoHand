package acp

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"gohand/internal/agent"
	"gohand/internal/model"
	"gohand/internal/obj"
)

func valid(s string) bool { return s != "" && !strings.ContainsRune(s, 0) }
func content(value any) (agent.Message, error) {
	var msg agent.Message
	blocks, ok := value.([]any)
	if !ok || len(blocks) == 0 {
		return msg, badContent
	}
	var texts []string
	for _, v := range blocks {
		b := obj.As(v)
		kind := b.String("type")
		switch kind {
		case "text":
			t, ok := b["text"].(string)
			if !ok {
				return msg, badContent
			}
			texts = append(texts, t)
		case "resource_link":
			if !valid(b.String("name")) || !valid(b.String("uri")) {
				return msg, badContent
			}
			texts = append(texts, b.String("name")+": "+b.String("uri"))
		case "resource", "image":
			key := "data"
			label := ""
			if kind == "resource" {
				key = "blob"
				b = b.Get("resource")
				if !valid(b.String("uri")) {
					return msg, badContent
				}
				label = b.String("uri") + ":\n"
				if text, ok := b["text"].(string); ok {
					texts = append(texts, label+text)
					continue
				}
			}
			encoded := b.String(key)
			raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil || len(raw) == 0 || strings.ContainsAny(encoded, "\r\n") {
				return msg, badContent
			}
			mime := b.String("mimeType")
			if strings.HasPrefix(mime, "image/") {
				if model.MIME(raw) != mime || len(msg.Images) >= 8 {
					return msg, badContent
				}
				msg.Images = append(msg.Images, item{"type": "input_image", "detail": "auto", "image_url": model.DataURL(raw)})
			} else if kind == "resource" && utf8.Valid(raw) {
				texts = append(texts, label+string(raw))
			} else {
				return msg, badContent
			}
		default:
			return msg, badContent
		}
	}
	msg.Text = strings.TrimSpace(strings.Join(texts, "\n\n"))
	if msg.Text == "" {
		if len(msg.Images) == 0 {
			return msg, badContent
		}
		msg.Text = "(see the image)"
	}
	return msg, nil
}
