package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/obj"
)

const protocol = "2025-06-18"
const stateless = "2026-07-28"

type transport interface {
	exchange(context.Context, Item, func(Item) bool) error
	close()
}
type Client struct {
	server  Server
	visible func(string) bool
	wire    transport
	timeout time.Duration
	next    int
	version string
}

func Open(ctx context.Context, s Server, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = s.Timeout()
	}
	setup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := &Client{server: s, timeout: timeout}
	var err error
	if s.String("url") != "" {
		c.wire, err = newHTTP(setup, s)
	} else {
		c.wire, err = newProcess(setup, s)
	}
	if err != nil {
		return nil, err
	}
	if s.String("protocol") != stateless {
		hello, e := c.request(ctx, "initialize", Item{"protocolVersion": protocol, "capabilities": Item{}, "clientInfo": Item{"name": "gohand", "version": config.Version}})
		if e == nil {
			c.version = hello.String("protocolVersion")
			if c.version == "" {
				c.version = protocol
			}
			if h, ok := c.wire.(*httpTransport); ok {
				h.version = c.version
			}
			send, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			err = c.wire.exchange(send, Item{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil)
			if err != nil {
				c.Close()
				return nil, err
			}
			return c, nil
		}
		if !s.Pi || ctx.Err() != nil || !strings.Contains(strings.ToLower(e.Error()), "method") && !strings.Contains(strings.ToLower(e.Error()), "initialize") {
			c.Close()
			return nil, e
		}
	}
	c.version = stateless
	if h, ok := c.wire.(*httpTransport); ok {
		h.version = c.version
	}
	if _, err = c.request(ctx, "server/discover", Item{}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) Close() { c.wire.close() }
func (c *Client) request(ctx context.Context, method string, params Item) (Item, error) {
	c.next++
	id := c.next
	m := Item{"jsonrpc": "2.0", "method": method, "id": id}
	if c.version == stateless {
		if params == nil {
			params = Item{}
		}
		params["_meta"] = Item{"io.modelcontextprotocol/protocolVersion": stateless}
	}
	if len(params) > 0 {
		m["params"] = params
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(c.timeout, cancel)
	defer timer.Stop()
	var reply Item
	var sendErr error
	err := c.wire.exchange(run, m, func(in Item) bool {
		if name := in.String("method"); name != "" {
			if name == "notifications/progress" {
				timer.Reset(c.timeout)
			}
			if in["id"] != nil {
				out := Item{"jsonrpc": "2.0", "id": in["id"]}
				if name == "ping" {
					out["result"] = Item{}
				} else {
					out["error"] = Item{"code": -32601, "message": "not supported by this client"}
				}
				sendErr = c.wire.exchange(run, out, nil)
			}
			return sendErr == nil
		}
		if in.Int("id") == id && (in["result"] != nil || in["error"] != nil) {
			reply = in
			return false
		}
		return true
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if run.Err() != nil {
		return nil, fmt.Errorf("no answer from the server within %gs", c.timeout.Seconds())
	}
	if err != nil {
		return nil, err
	}
	if sendErr != nil {
		return nil, sendErr
	}
	if reply == nil {
		return nil, errors.New("the server's answer did not hold the reply that was asked for")
	}
	if e := reply["error"]; e != nil {
		if msg := reply.Get("error").String("message"); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, fmt.Errorf("%v", e)
	}
	return reply.Get("result"), nil
}

func (c *Client) allows(name string) bool {
	if c.visible == nil {
		c.visible = c.server.visibility()
	}
	return c.visible(name)
}

func (c *Client) Tools(ctx context.Context) ([]Item, error) {
	tools := []Item{}
	params := Item{}
	seen := map[string]bool{}
	for range 50 {
		page, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Objects("tools") {
			if c.allows(t.String("name")) {
				tools = append(tools, t)
			}
		}
		cursor := page.String("nextCursor")
		if cursor == "" {
			return tools, nil
		}
		if seen[cursor] {
			return nil, errors.New("the server repeated a tools/list cursor")
		}
		seen[cursor] = true
		params = Item{"cursor": cursor}
	}
	return nil, errors.New("too many pages in tools/list (limit 50)")
}

func (c *Client) Call(ctx context.Context, tool string, args Item) (Item, error) {
	if !c.allows(tool) {
		return nil, fmt.Errorf("tool %s is hidden", tool)
	}
	if args == nil {
		args = Item{}
	}
	return c.request(ctx, "tools/call", Item{"name": tool, "arguments": args})
}

var safeExt = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

func Pretty(v any) string { b, _ := obj.JSON(v, " "); return strings.TrimSpace(string(b)) }
func Result(result Item) string {
	var out []string
	for _, p := range result.Objects("content") {
		kind := p.String("type")
		var text string
		switch kind {
		case "text":
			text = p.String("text")
		case "image", "audio":
			mime := p.String("mimeType")
			if mime == "" {
				mime = "application/octet-stream"
			}
			_, ext, _ := strings.Cut(mime, "/")
			ext, _, _ = strings.Cut(strings.ToLower(ext), "+")
			ext, _, _ = strings.Cut(ext, ";")
			if !safeExt.MatchString(ext) {
				ext = "bin"
			}
			data, err := base64.StdEncoding.DecodeString(p.String("data"))
			var folder, path string
			if err == nil {
				folder, err = os.MkdirTemp("", "gohand-mcp-")
			}
			if err == nil {
				path = filepath.Join(folder, fmt.Sprintf("%s-%d.%s", kind, len(out)+1, ext))
				err = os.WriteFile(path, data, 0600)
			}
			if err != nil {
				text = fmt.Sprintf("[%s (%s) could not be saved: %s]", kind, mime, err)
			} else {
				text = fmt.Sprintf("[%s (%s) saved to %s]", kind, mime, path)
			}
		case "resource":
			r := p.Get("resource")
			text = r.String("text")
			if r["text"] == nil {
				text = "[resource " + r.String("uri") + "]"
			}
		case "resource_link":
			text = "[resource " + p.String("uri") + "]"
		default:
			text = obj.Spaced(p)
		}
		out = append(out, text)
	}
	if len(out) == 0 && result["structuredContent"] != nil {
		return Pretty(result["structuredContent"])
	}
	return strings.Join(out, "\n")
}
