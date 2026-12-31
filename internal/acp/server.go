// Package acp provides the editor-facing ACP v1 stdio command. The reader
// owns the session table. Each session can run one independently cancellable
// prompt; its agent is owned by that worker until the response is sent.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/mcp"
	"gohand/internal/obj"
	"gohand/internal/session"
)

type item = obj.Object

const maxFrame = 16 << 20

var badContent = errors.New("Invalid prompt content.")

type server struct {
	ctx      context.Context
	send     func(item)
	flags    item
	ready    bool
	sessions map[string]*conversation
	mu       sync.Mutex
	pending  map[any]bool
}

func (s *server) reply(id any, result item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, id)
	s.send(result.With(item{"id": id}))
}

func problem(code int, message string) item {
	return item{"error": item{"code": code, "message": message}}
}

func invalid() item       { return problem(-32602, "Invalid session or MCP configuration.") }
func internalError() item { return problem(-32603, "GoHand could not complete the request.") }
func success(v item) item { return item{"result": v} }
func validID(v any) bool {
	switch x := v.(type) {
	case string, nil:
		return true
	case float64:
		return math.Trunc(x) == x
	}
	return false
}

func (s *server) receive(raw []byte) {
	var input any
	if !utf8.Valid(raw) || json.Unmarshal(raw, &input) != nil {
		s.send(problem(-32700, "Parse error").With(item{"id": nil}))
		return
	}
	m := obj.As(input)
	id, request := m["id"]
	method, validMethod := m["method"].(string)
	if m["jsonrpc"] != "2.0" || !validMethod || !validID(id) {
		s.send(problem(-32600, "Invalid request").With(item{"id": nil}))
		return
	}
	if !request && method != "session/cancel" {
		return
	}
	if request {
		s.mu.Lock()
		duplicate := s.pending[id]
		s.pending[id] = true
		s.mu.Unlock()
		if duplicate {
			s.send(problem(-32600, "Duplicate outstanding request id").With(item{"id": nil}))
			return
		}
	}
	params := m.Get("params")
	var response item
	if _, has := m["params"]; has && params == nil {
		response = problem(-32602, "params must be an object.")
	} else {
		response = s.dispatch(method, id, params)
	}
	if request && response != nil {
		s.reply(id, response)
	}
}

func (s *server) dispatch(method string, id any, p item) item {
	if method == "initialize" {
		if s.ready {
			return problem(-32600, "Already initialized.")
		}
		if p.Int("protocolVersion") < 1 || !validID(p["protocolVersion"]) {
			return problem(-32602, "protocolVersion must be a positive integer.")
		}
		if _, ok := p["clientCapabilities"]; ok && p.Get("clientCapabilities") == nil {
			return problem(-32602, "clientCapabilities must be an object.")
		}
		s.ready = true
		return success(item{"protocolVersion": 1, "agentInfo": item{"name": "gohand", "version": config.Version}, "agentCapabilities": item{"loadSession": true, "promptCapabilities": item{"image": true, "embeddedContext": true}, "mcpCapabilities": item{"http": true, "sse": false}}, "authMethods": []any{}})
	}
	if !s.ready {
		return problem(-32600, "Initialize the connection first.")
	}
	switch method {
	case "session/new", "session/load":
		return s.open(p, method == "session/load")
	case "session/cancel", "session/prompt":
		c := s.sessions[p.String("sessionId")]
		if c == nil {
			return problem(-32602, "Unknown sessionId; create or load the session first.")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if method == "session/cancel" {
			if c.cancel != nil {
				c.cancel()
			}
			c.agent.InterruptWorkers()
			return success(item{})
		}
		msg, err := content(p["prompt"])
		if err != nil {
			return problem(-32602, err.Error())
		}
		if c.cancel != nil {
			return problem(-32000, "A prompt is already running in this session.")
		}
		if auth.Problem(c.agent.Config) != nil {
			return problem(-32000, "Authentication required. Run `gohand auth chatgpt` or add an API key in a terminal first.")
		}
		ctx, cancel := context.WithCancel(s.ctx)
		c.cancel = cancel
		c.worker.Go(func() { c.turn(ctx, id, msg) })
		return nil
	default:
		return problem(-32601, "Method not found")
	}
}

func sessionServers(value any, dir string, project bool) (provided, global mcp.Servers, err error) {
	global, err = mcp.Load(dir, project)
	if err == nil {
		provided, err = mcp.EditorServers(value, dir, global)
	}
	return
}

func (s *server) open(p item, load bool) item {
	dir := p.String("cwd")
	sid := p.String("sessionId")
	if len(s.sessions) >= 64 && (!load || s.sessions[sid] == nil) {
		return problem(-32001, "Too many open sessions; start another ACP connection.")
	}
	if stat, err := os.Stat(dir); err != nil || !stat.IsDir() || !filepath.IsAbs(dir) {
		return problem(-32602, "cwd must be an existing absolute directory.")
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return invalid()
	}
	settings, err := config.Load()
	if err != nil {
		return invalid()
	}
	trusted, _ := config.Trust(settings, dir)
	var provided, global mcp.Servers
	var sess session.Session
	if load {
		if !mcp.ValidName.MatchString(sid) {
			return invalid()
		}
		sess.Path = config.Path("sessions", sid)
		if info, err := os.Lstat(sess.Path); err != nil || !info.IsDir() {
			return invalid()
		}
	} else {
		// Reject invalid editor servers before creating a session on disk.
		provided, global, err = sessionServers(p["mcpServers"], dir, trusted)
		if err != nil {
			return invalid()
		}
		cfg, err := config.New(dir, true, settings, s.flags)
		if err != nil {
			return invalid()
		}
		cfg.Project = trusted
		for _, warning := range cfg.UseInstructionDefaults() {
			fmt.Fprintln(os.Stderr, warning)
		}
		sess, err = agent.CreateSession(cfg, true)
		if err != nil {
			return internalError()
		}
	}
	var result item
	err = sess.WithWriter(func(fresh session.Session) error {
		cfg, err := fresh.Config()
		if err != nil || fresh.Dir != dir || cfg.Dir != dir {
			result = invalid()
			return nil
		}
		cfg.Project = cfg.Project && trusted
		if load {
			provided, global, err = sessionServers(p["mcpServers"], dir, cfg.Project)
			if err != nil {
				return err
			}
		}
		result = s.attach(fresh, cfg, load, settings, provided, global)
		return nil
	})
	if errors.Is(err, files.ErrBusy) {
		return problem(-32000, "Session is running in another GoHand process.")
	}
	if err != nil {
		return invalid()
	}
	return result
}

// The reader owns the table and the writer lock protects the session on disk.
// Keep the old conversation usable through every fallible step of a reload.
func (s *server) attach(sess session.Session, cfg config.Config, load bool, settings item, provided, global mcp.Servers) item {
	old := s.sessions[sess.ID]
	var previous *mcp.Broker
	if old != nil {
		old.mu.Lock()
		busy := old.cancel != nil
		old.mu.Unlock()
		if busy {
			return problem(-32000, "Cannot load a session while a prompt is running.")
		}
		previous = old.broker
	}
	// Session snapshots omit the temporary startup speed.
	if speed := s.flags.String("speed"); speed != "" {
		if err := cfg.OverrideSpeed(speed); err != nil {
			return invalid()
		}
	}
	a, err := agent.New(sess, cfg)
	if err != nil {
		return internalError()
	}
	if settings.Bool("trace_requests") {
		a.EnableTracing()
	}
	a.Terminal = true
	broker, err := mcp.BindEditor(sess.Path, provided, global, previous)
	if err != nil {
		return invalid()
	}
	if old != nil {
		old.close()
	}
	names := global.Names()
	c := &conversation{agent: a, s: s, id: sess.ID, broker: broker, note: mcp.NamesNote(names), refresh: load && !a.First()}
	a.Notify = c.event
	s.sessions[c.id] = c
	if load {
		a.RefreshModels(s.ctx)
		c.replay()
		return success(item{})
	}
	a.Start(s.ctx)
	return success(item{"sessionId": c.id})
}

// Serve writes at most one frame at a time. If the editor stops draining
// its pipe, cancel all turns rather than wait indefinitely in a write.
func Serve(parent context.Context, flags item, in io.Reader, out io.Writer) {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	frames := make(chan []byte)
	go func() {
		defer close(frames)
		scan := bufio.NewScanner(in)
		scan.Buffer(make([]byte, 65536), maxFrame+1)
		for scan.Scan() {
			select {
			case frames <- []byte(scan.Text()):
			case <-ctx.Done():
				return
			}
		}
		if scan.Err() != nil {
			select {
			case frames <- nil:
			case <-ctx.Done():
			}
		}
	}()
	var write sync.Mutex
	send := func(m item) {
		write.Lock()
		defer write.Unlock()
		if ctx.Err() != nil {
			return
		}
		raw, err := obj.JSON(m.With(item{"jsonrpc": "2.0"}), "")
		if err != nil {
			stop()
			return
		}
		done := make(chan error, 1)
		go func() { _, err := out.Write(raw); done <- err }()
		select {
		case err = <-done:
			if err != nil {
				stop()
			}
		case <-time.After(5 * time.Second):
			stop()
		case <-ctx.Done():
		}
	}
	s := &server{ctx: ctx, send: send, flags: flags, sessions: map[string]*conversation{}, pending: map[any]bool{}}
	defer func() {
		stop()
		for _, c := range s.sessions {
			c.close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-frames:
			if !ok {
				return
			}
			if raw == nil {
				send(problem(-32600, "ACP message exceeds 16 MiB.").With(item{"id": nil}))
				return
			}
			s.receive(raw)
		}
	}
}
