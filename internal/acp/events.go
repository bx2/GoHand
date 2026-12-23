package acp

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/mcp"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/shell"
)

type conversation struct {
	s        *server
	id       string
	agent    *agent.Agent
	broker   *mcp.Broker
	brokerMu sync.Mutex
	active   map[string]bool
	note     string
	refresh  bool
	mu       sync.Mutex
	worker   sync.WaitGroup
	cancel   context.CancelFunc
	tool     string
	stopTail func()
	streamed strings.Builder
}

func (c *conversation) close() {
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.worker.Wait()
	c.agent.Close()
	c.broker.Close()
}

func (c *conversation) update(kind string, fields item) {
	c.s.send(item{"method": "session/update", "params": item{"sessionId": c.id, "update": fields.With(item{"sessionUpdate": kind})}})
}

func (c *conversation) text(kind, value string) {
	if value != "" {
		c.update(kind, item{"content": item{"type": "text", "text": value}})
	}
}

func (c *conversation) toolOutput(status, text string) {
	c.update("tool_call_update", item{"toolCallId": c.tool, "status": status, "content": []item{{"type": "content", "content": item{"type": "text", "text": obj.Clip(text, 40000)}}}})
}

func (c *conversation) finishTool(status, text string) {
	if c.stopTail != nil {
		c.stopTail()
		c.stopTail = nil
	}
	if c.tool != "" {
		c.toolOutput(status, text)
		c.tool = ""
	}
}

func (c *conversation) follow(path, cmd string) {
	stop, done := make(chan struct{}), make(chan struct{})
	c.stopTail = func() { close(stop); <-done }
	go func() {
		defer close(done)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		prefix := int64(len("$ " + cmd + "\n"))
		var prev string
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			f, err := os.Open(path)
			if err != nil {
				continue
			}
			data, _ := io.ReadAll(io.NewSectionReader(f, prefix, 40000))
			f.Close()
			if text := string(data); text != prev {
				c.toolOutput("in_progress", text)
				prev = text
			}
		}
	}()
}

// The editor connection is available while any conversation is working,
// including between foreground prompts. Idle sessions do not expose it.
func (c *conversation) brokerActivity(id string, running bool) {
	c.brokerMu.Lock()
	defer c.brokerMu.Unlock()
	if c.active[id] == running {
		return
	}
	if running {
		if len(c.active) == 0 {
			c.active = map[string]bool{}
			c.broker.Start(c.s.ctx)
		}
		c.active[id] = true
	} else {
		delete(c.active, id)
		if len(c.active) == 0 {
			c.broker.Stop()
		}
	}
}

func (c *conversation) event(kind string, d item) {
	switch kind {
	case "agent_progress":
		c.brokerActivity(d.String("id"), d["status"] == "running")
	case "model_call":
		c.streamed.Reset()
	case "text":
		delta := d.String("delta")
		c.streamed.WriteString(delta)
		c.text("agent_message_chunk", delta)
	case "assistant":
		// Some providers send one JSON reply or finish a partial stream
		// with the complete message. Only forward the missing text.
		// A saved interruption is just a trimmed copy of deltas already sent.
		if !d.Bool("partial") {
			c.text("agent_message_chunk", strings.TrimPrefix(d.String("text"), c.streamed.String()))
		}
		c.streamed.Reset()
	case "reasoning":
		c.text("agent_thought_chunk", d.String("delta"))
	case "retry", "transport_fallback":
		c.streamed.Reset()
		c.text("agent_message_chunk", "\n\n[Retrying the model request; partial output may repeat.]\n\n")
	case "tool_start", "tool_call":
		c.finishTool("failed", "")
		c.tool = files.UUIDHex()
		args := d.Get("args")
		name := d.String("name")
		t := "other"
		if name == "bash" || name == "parallel" {
			t = "execute"
		}
		label := args.String("description")
		if name == "parallel" {
			label = fmt.Sprintf("Run %d commands in parallel", len(args.Objects("commands")))
		} else if label == "" {
			label = name
		}
		c.update("tool_call", item{"toolCallId": c.tool, "title": label, "kind": t, "status": "in_progress", "rawInput": args})
		if kind == "tool_start" && d.String("output") != "" {
			c.follow(d.String("output"), args.String("command"))
		}
	case "tool_end", "tool_result":
		text := d.String("result")
		status := "completed"
		if d["name"] == "bash" {
			var ok bool
			text, _, ok = shell.Parts(text)
			if !ok {
				status = "failed"
			}
		} else if d["name"] == "parallel" {
			results := d.Objects("results")
			if len(results) == 0 {
				status = "failed"
			}
			for _, out := range results {
				if _, _, ok := shell.Parts(out.String("result")); !ok {
					status = "failed"
				}
			}
		}
		c.finishTool(status, text)
	}
}

func (c *conversation) replay() {
	for _, e := range c.agent.Session.Visible() {
		switch kind := e.String("type"); kind {
		case "user":
			if e.Bool("context_only") {
				continue
			}
			c.text("user_message_chunk", e.String("text"))
			for _, image := range e.Objects("attachments") {
				data, _, err := model.Attachment(c.agent.Session.Path, image.String("image_url"))
				if err != nil {
					continue
				}
				c.update("user_message_chunk", item{"content": item{
					"type": "image", "data": base64.StdEncoding.EncodeToString(data), "mimeType": model.MIME(data),
				}})
			}
		case "assistant":
			c.text("agent_message_chunk", e.String("text"))
		case "reasoning":
			c.text("agent_thought_chunk", e.String("text"))
		case "tool_call", "tool_result":
			c.event(kind, e)
		}
	}
	c.finishTool("failed", "")
}

func (c *conversation) turn(ctx context.Context, id any, msg agent.Message) {
	c.brokerActivity("root", true)
	cfg := c.agent.Config
	turn := agent.Turn{Message: msg, InitialContext: func() (string, error) { return config.ContextBlock(cfg, c.note) }}
	if c.refresh {
		note := c.note
		if note == "" {
			note = "No MCP servers."
		}
		turn.ResumeContext = "<context>\nMCP connections have been refreshed for this session. The current server list replaces the earlier list.\n" + note + "\n</context>\n\n"
	}
	outcome := c.agent.RunTurn(ctx, turn)
	if !outcome.OK() {
		c.agent.InterruptWorkers()
	}
	c.agent.Drain(ctx)
	c.brokerActivity("root", false)
	c.finishTool("failed", "")
	reason := map[string]string{"replied": "end_turn", "done": "end_turn", "stopped_refusal": "refusal", "stopped_max_turns": "max_turn_requests", "context_full": "max_tokens"}[outcome.Status]
	c.mu.Lock()
	defer c.mu.Unlock()
	busy := outcome.Status == "error" && outcome.Summary == files.ErrBusy.Error()
	if !busy {
		c.refresh = false
	}
	if ctx.Err() != nil || outcome.Status == "interrupted" {
		reason = "cancelled"
	}
	c.cancel()
	c.cancel = nil
	var reply item
	switch {
	case busy:
		reply = problem(-32000, "Session is running in another GoHand process; the prompt was not sent.")
	case reason == "":
		reply = problem(-32603, "The GoHand turn failed or reached a usage limit.")
	default:
		reply = success(item{"stopReason": reason})
	}
	c.s.reply(id, reply)
}
