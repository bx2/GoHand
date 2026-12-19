package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
)

type httpTransport struct {
	url, version, session string
	headers               http.Header
}

func newHTTP(ctx context.Context, s Server) (*httpTransport, error) {
	hs, err := s.expand(ctx, "headers")
	if err != nil {
		return nil, err
	}
	h := &httpTransport{url: s.String("url"), headers: http.Header{"User-Agent": {"gohand/" + config.Version}, "Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}}}
	for k, v := range hs {
		h.headers.Set(k, v)
	}
	if provider := s.Get("auth").String("provider"); provider != "" {
		req, err := http.NewRequest("POST", h.url, nil)
		if err != nil {
			return nil, err
		}
		host := req.URL.Hostname()
		if req.URL.Scheme != "https" && !(req.URL.Scheme == "http" && (net.ParseIP(host).IsLoopback() || host == "localhost")) {
			return nil, errors.New("provider credentials require https outside localhost")
		}
		var key string
		switch provider {
		case "openai":
			key = "OPENAI_API_KEY"
		case "openrouter":
			key = "OPENROUTER_API_KEY"
		default:
			return nil, fmt.Errorf("unknown MCP credential provider %q", provider)
		}
		store, err := auth.Read()
		if err != nil {
			return nil, err
		}
		token := store.Key(key)
		if token == "" {
			return nil, fmt.Errorf("no credential for %s", provider)
		}
		h.headers.Set("Authorization", "Bearer "+token)
	}
	return h, nil
}

func (h *httpTransport) close() {}
func (h *httpTransport) exchange(ctx context.Context, m Item, receive func(Item) bool) error {
	data, err := obj.JSON(m, "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", h.url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header = h.headers.Clone()
	if h.session != "" {
		req.Header.Set("Mcp-Session-Id", h.session)
	}
	if h.version != "" {
		req.Header.Set("MCP-Protocol-Version", h.version)
	}
	if h.version == stateless {
		req.Header.Set("Mcp-Method", m.String("method"))
		if name := m.Get("params").String("name"); name != "" {
			req.Header.Set("Mcp-Name", name)
		}
	}
	cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach %s (%w)", h.url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 3 {
		return fmt.Errorf("the server redirected (HTTP %d) to %s; redirects are not followed, because the configured headers are for this address only. Check the complete endpoint with the service provider before changing the server's url", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("the server answered HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if h.session == "" {
		h.session = resp.Header.Get("Mcp-Session-Id")
	}
	if receive == nil {
		return nil
	}
	feed := func(data []byte) bool {
		var v any
		if json.Unmarshal(data, &v) != nil {
			return true
		}
		if list, ok := v.([]any); ok {
			for _, msg := range list {
				if !receive(obj.As(msg)) {
					return false
				}
			}
			return true
		}
		return receive(obj.As(v))
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return model.ReadSSE(resp.Body, func(_, d string) bool { return feed([]byte(d)) })
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err == nil {
		feed(b)
	}
	return err
}

type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, b...)
	if len(t.b) > 3000 {
		t.b = t.b[len(t.b)-3000:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

type process struct {
	cmd        *exec.Cmd
	in         io.WriteCloser
	out        io.ReadCloser
	messages   chan Item
	stop, done chan struct{}
	log        tail
	err        error
}

func newProcess(ctx context.Context, s Server) (*process, error) {
	env, err := s.expand(ctx, "env")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(tilde(s.String("command")), s.Args()...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = tilde(s.String("cwd"))
	if !filepath.IsAbs(cmd.Dir) {
		cmd.Dir = filepath.Join(s.Dir, cmd.Dir)
	}
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	p := &process{cmd: cmd, stop: make(chan struct{}), done: make(chan struct{}), messages: make(chan Item, 32)}
	cmd.Stderr = &p.log
	// A detached helper can keep the stderr copy goroutine alive after
	// the server exits. WaitDelay bounds that drain once Wait starts.
	cmd.WaitDelay = 300 * time.Millisecond
	p.in, err = cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	p.out, err = cmd.StdoutPipe()
	if err != nil {
		p.in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not start `%s` (%w)", s.Describe(), err)
	}
	go func() {
		scanner := bufio.NewScanner(p.out)
		scanner.Buffer(make([]byte, 64<<10), 128<<20)
		for scanner.Scan() {
			var v Item
			if err := json.Unmarshal(scanner.Bytes(), &v); err != nil || v == nil {
				fmt.Fprintln(&p.log, scanner.Text())
				continue
			}
			select {
			case p.messages <- v:
			case <-p.stop:
			}
		}
		close(p.messages)
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *process) close() {
	close(p.stop)
	p.in.Close()
	select {
	case <-p.done:
	case <-time.After(300 * time.Millisecond):
		syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		// The scanner must finish before calling Wait. A child in another
		// process group may still hold stdout, so don't depend on EOF.
		p.out.Close()
		select {
		case <-p.done:
		case <-time.After(time.Second): // The reader still owns reaping the server.
		}
	}
}

func (p *process) exchange(ctx context.Context, m Item, receive func(Item) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL) })
	defer stop()
	if err := json.NewEncoder(p.in).Encode(m); err != nil {
		return fmt.Errorf("the server stopped (%w) %s", err, p.log.String())
	}
	if receive == nil {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case in, ok := <-p.messages:
			if !ok {
				select {
				case <-p.done:
					return fmt.Errorf("the server stopped (%v) %s", p.err, p.log.String())
				case <-time.After(100 * time.Millisecond):
					return fmt.Errorf("the server closed its output before replying %s", p.log.String())
				}
			}
			if !receive(in) {
				return nil
			}
		}
	}
}
