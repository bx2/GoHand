package agent

import (
	"context"
	"regexp"
	"strings"

	"gohand/internal/files"
	"gohand/internal/model"
)

const titlePrompt = "You name conversations. Given the start of one, reply with a title for it and nothing else: at most six words, in the language the person writes in, without quotes, Markdown or a full stop. Do not call a tool."

var titlePrefix = regexp.MustCompile(`(?i)^(title|标题)\s*[:：]\s*`)

func cleanTitle(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	for range 2 {
		s = strings.TrimSpace(strings.Trim(strings.TrimSpace(strings.TrimLeft(s, "#")), "*_`\"'“”‘’「」『』"))
		s = titlePrefix.ReplaceAllString(s, "")
	}
	return prefix(strings.TrimSpace(strings.TrimRight(s, ".。!！")), 80)
}

func prefix(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }

// TitleRequest takes a value snapshot. The caller runs this independently of
// the user turn, without tool execution, accounting or transcript changes.
func (a *Agent) TitleRequest() func(context.Context) string {
	s, tools, c := a.Session, a.tools, a.Config
	return func(ctx context.Context) string {
		var asked, said string
		for _, e := range s.Visible() {
			switch e.String("type") {
			case "user":
				if asked == "" && !e.Bool("queued") {
					asked = strings.TrimSpace(e.String("text"))
				}
			case "assistant":
				if said == "" {
					said = strings.TrimSpace(e.String("text"))
				}
			}
		}
		if asked == "" {
			return ""
		}
		text := "The person wrote:\n" + prefix(asked, 2000)
		if said != "" {
			text += "\n\nThe reply began:\n" + prefix(said, 1000)
		}
		c.Effort = "low"
		req := model.Request{Config: c, ID: files.UUIDHex(), Prompt: titlePrompt, Tools: tools, Items: []Item{model.User(c.Provider, []Item{model.Input(text)})}}
		result, err := model.NewClient().Do(ctx, req)
		if err != nil || len(result.Calls) > 0 {
			return ""
		}
		return cleanTitle(result.Text)
	}
}
