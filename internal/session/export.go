package session

import (
	"fmt"
	"html"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/shell"
)

var (
	savedImage = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/]+=*$`)
	bold       = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
)

func (s Session) Export(path, format string) (string, error) {
	return s.export(path, format, files.Write)
}

// ExportNew is the interactive first attempt. Only an explicit confirmation
// may replace an existing file, even if it appeared during rendering.
func (s Session) ExportNew(path string) (string, error) {
	return s.export(path, "", files.WriteNew)
}

func (s Session) export(path, format string, write func(string, []byte) error) (string, error) {
	if path == "" {
		path = filepath.Join(s.Dir, "session-"+s.ID+".html")
	}
	if format == "" {
		format = strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	}
	report, err := s.ReadReport(format == "html" || format == "htm")
	if err != nil {
		return path, err
	}
	return path, write(path, []byte(report))
}

// Report returns an empty string if the history cannot be read.
func (s Session) Report(web bool) string {
	report, _ := s.ReadReport(web)
	return report
}

// ReadReport uses recorded events, never transcript.json.
// A tool result is stored inline; do not follow a path supplied by a model.
func (s Session) ReadReport(web bool) (string, error) {
	timeline, err := s.readTimeline(true)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	title := s.Title
	if title == "" {
		title = s.ID
	}
	c, _ := s.Config()
	sub := fmt.Sprintf("GoHand session `%s` · %s · %s %s · started %s", s.ID, s.Dir, c.Provider, c.Model, s.Created.Format(time.RFC3339))
	if web {
		fmt.Fprintf(&b, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title><style>body{color-scheme:light dark;max-width:52rem;margin:3rem auto;padding:0 1.5rem;font:16px/1.5 system-ui;color:CanvasText;background:Canvas;overflow-wrap:anywhere}img{max-width:100%%;height:auto}pre,p{white-space:pre-wrap}pre,details{padding:.8rem;background:#8881;border-radius:.6rem}article{padding:.1rem 1rem;margin:1rem 0}article.You{background:#6688ff18;border-left:3px solid #679aff}h2,summary{font-size:.875rem;font-weight:600}small{opacity:.7}</style><h1>%s</h1><small>%s</small>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(sub))
	} else {
		fmt.Fprintf(&b, "# %s\n\n%s\n\n", title, sub)
	}
	emit := func(label, body string) {
		if web {
			rendered := html.EscapeString(body)
			if label == "Model" {
				rendered = bold.ReplaceAllString(rendered, "<strong>$1</strong>")
			}
			fmt.Fprintf(&b, "<article class=\"%s\"><h2>%s</h2><p>%s</p></article>\n", strings.Fields(label)[0], html.EscapeString(label), rendered)
		} else {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", label, body)
		}
	}
	for _, e := range timeline.visible {
		t := e.String("text")
		switch e["type"] {
		case "user":
			label := "You"
			if e.Bool("queued") {
				label += " (queued while the model worked)"
			} else if e.Bool("context_only") {
				label += " (shared)"
			}
			emit(label, t)
			if web {
				for _, att := range e.Objects("attachments") {
					url := att.String("image_url")
					if !strings.HasPrefix(url, "data:") {
						b, _, err := model.Attachment(s.Path, url)
						if err != nil {
							continue
						}
						url = model.DataURL(b)
					}
					if savedImage.MatchString(url) {
						fmt.Fprintf(&b, `<img alt="Attached image" src="%s">`, url)
					}
				}
			}
		case "assistant":
			emit("Model", t)
		case "tool_call":
			name := e.String("name")
			args := e.Get("args")
			body := name + " " + obj.Compact(args)
			if name == "bash" {
				body = "$ " + args.String("command")
			}
			if web {
				fmt.Fprintf(&b, "<pre><code>%s</code></pre>\n", html.EscapeString(body))
			} else {
				fmt.Fprintf(&b, "````console\n%s\n````\n\n", body)
			}
		case "tool_result":
			body := e.String("result")
			if web {
				status := "Output"
				if e["name"] == "bash" {
					body, status, _ = shell.Parts(body)
				}
				fmt.Fprintf(&b, "<details><summary>%s</summary><pre class=\"out\">%s</pre></details>\n", html.EscapeString(status), html.EscapeString(body))
			} else {
				lines := strings.Split(body, "\n")
				if n := len(lines); n > 61 {
					lines = append(append(lines[:30], fmt.Sprintf("… %d lines …", n-61)), lines[n-31:]...)
				}
				fmt.Fprintf(&b, "````console\n%s\n````\n\n", strings.Join(lines, "\n"))
			}
		case "context_edit":
			emit("Context", fmt.Sprintf("Edited context · %d → %d items", e.Int("before"), e.Int("after")))
		case "compaction":
			label := "Summarized earlier messages"
			if e.String("method") == "trim" {
				label = "Trimmed older tool results"
			}
			emit("Context", label)
		case "interrupt":
			emit("Interrupted", t)
		}
	}
	footer := fmt.Sprintf("%d model calls · %d in · %d out · %s", s.State.Calls, s.State.Input, s.State.Output, s.Cost())
	if web {
		fmt.Fprintf(&b, "<small>Model calls: %d · %d in · %d out · %s</small></html>\n", s.State.Calls, s.State.Input, s.State.Output, s.Cost())
	} else {
		fmt.Fprintf(&b, "---\n\n%s\n", footer)
	}
	return b.String(), nil
}
