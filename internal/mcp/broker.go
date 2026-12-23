package mcp

// An editor can lend a session MCP servers. The CLI invoked by bash only
// sees server names and a private local socket. The editor's literal header
// and environment values never pass through settings, argv or the model.
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gohand/internal/files"
	"gohand/internal/obj"
)

const marker = ".acp-mcp.json"

var reconnect = errors.New("session MCP connection unavailable; reconnect the ACP client")
var invalidServer = errors.New("invalid client MCP configuration")

func EditorServers(value any, dir string, global Servers) (Servers, error) {
	list, ok := value.([]any)
	if !ok || len(list) > 64 {
		return nil, invalidServer
	}
	out := Servers{}
	for _, entry := range list {
		m := obj.As(entry)
		name := m.String("name")
		kind := m.String("type")
		if !ValidName.MatchString(name) || len(name) > 128 || out[name].Item != nil || global[name].Item != nil {
			return nil, invalidServer
		}
		key := "env"
		if kind == "http" {
			key = "headers"
		}
		fields, ok := m[key].([]any)
		if !ok {
			return nil, invalidServer
		}
		values := Item{}
		for _, field := range fields {
			p := obj.As(field)
			k := p.String("name")
			v, ok := p["value"].(string)
			if !ok || k == "" || values[k] != nil || strings.ContainsAny(k, "\x00=\r\n") || strings.ContainsRune(v, 0) {
				return nil, invalidServer
			}
			if kind == "http" && (strings.ContainsAny(v, "\r\n") || strings.ContainsAny(k, " :\t")) {
				return nil, invalidServer
			}
			values[k] = v
		}
		spec := Item{key: values, "_literal": true}
		switch kind {
		case "http":
			u, err := url.Parse(m.String("url"))
			if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.Fragment != "" {
				return nil, invalidServer
			}
			if u.Port() != "" {
				n, err := strconv.Atoi(u.Port())
				if err != nil || n < 1 || n > 65535 {
					return nil, invalidServer
				}
			}
			spec["url"] = u.String()
		case "stdio", "":
			args, ok := m["args"].([]any)
			if !ok || m.String("command") == "" || strings.ContainsRune(m.String("command"), 0) {
				return nil, invalidServer
			}
			for _, arg := range args {
				if s, ok := arg.(string); !ok || strings.ContainsRune(s, 0) {
					return nil, invalidServer
				}
			}
			spec["command"] = m["command"]
			spec["args"] = args
		default:
			return nil, invalidServer
		}
		out[name] = Server{Item: spec, Dir: dir}
	}
	return out, nil
}

func SessionServers(path string, servers Servers) error {
	// Nested agents own their logs but borrow the same live editor connection.
	for filepath.Base(filepath.Dir(path)) == "agents" {
		path = filepath.Dir(filepath.Dir(path))
	}
	data, err := files.Object(filepath.Join(path, marker))
	if err != nil {
		return reconnect
	}
	return applySessionServers(data, servers)
}

func applySessionServers(data Item, servers Servers) error {
	for name, on := range data.Get("servers") {
		if !ValidName.MatchString(name) {
			return reconnect
		}
		// Don't substitute a global server if the client stopped offering one.
		delete(servers, name)
		if on == true {
			if data.String("socket") == "" {
				return reconnect
			}
			servers[name] = Server{Item: Item{"_socket": data["socket"]}}
		}
	}
	return nil
}

type slot struct {
	spec   Server
	client *Client
	busy   chan struct{}
}
type Broker struct {
	lease    *os.File
	root     string
	listener *net.UnixListener
	slots    map[string]*slot
	workers  sync.WaitGroup
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
}

func Bind(path string, servers Servers) (*Broker, error) {
	return BindEditor(path, servers, Servers{}, nil)
}

// BindEditor publishes a complete server list and transfers the exclusive
// lease only on success. The caller owns the idle previous broker until then
// and closes it after the swap. Never read the marker back after committing it.
func BindEditor(path string, servers, global Servers, previous *Broker) (*Broker, error) {
	b := &Broker{slots: map[string]*slot{}}
	lease := filepath.Join(path, ".acp.lock")
	if previous == nil {
		lock, err := files.Lock(lease, false)
		if err != nil {
			return nil, err
		}
		b.lease = lock
	} else if previous.lease == nil || previous.lease.Name() != lease {
		return nil, reconnect
	}
	ok := false
	defer func() {
		if !ok {
			b.Close()
		}
	}()
	data, err := files.Object(filepath.Join(path, marker))
	if err != nil {
		return nil, err
	}
	known := Item{}
	for k := range data.Get("servers") {
		known[k] = false
	}
	socket := ""
	if len(servers) > 0 {
		b.root, err = os.MkdirTemp("/tmp", "gohand-acp-")
		if err != nil {
			return nil, err
		}
		socket = filepath.Join(b.root, "mcp.sock")
		b.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			return nil, err
		}
		for name, spec := range servers {
			b.slots[name] = &slot{spec: spec, busy: make(chan struct{}, 1)}
			known[name] = true
		}
	}
	if len(known) > 0 {
		routes := Item{"socket": socket, "servers": known}
		if err := applySessionServers(routes, global); err != nil {
			return nil, err
		}
		if err := files.WriteJSON(filepath.Join(path, marker), routes); err != nil {
			return nil, err
		}
	}
	if previous != nil {
		b.lease, previous.lease = previous.lease, nil
	}
	if b.listener != nil {
		b.workers.Go(b.serve)
	}
	ok = true
	return b, nil
}

func (b *Broker) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ctx, b.cancel = context.WithCancel(ctx)
}

func (b *Broker) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		b.cancel()
	}
	b.ctx = nil
}

func (b *Broker) Close() {
	b.Stop()
	if b.listener != nil {
		b.listener.Close()
		b.workers.Wait()
	}
	for _, s := range b.slots {
		if s.client != nil {
			s.client.Close()
		}
	}
	if b.root != "" {
		os.RemoveAll(b.root)
	}
	if b.lease != nil {
		b.lease.Close()
	}
}

func (b *Broker) serve() {
	capacity := make(chan struct{}, 32)
	for {
		conn, err := b.listener.AcceptUnix()
		if err != nil {
			return
		}
		b.mu.Lock()
		ctx := b.ctx
		b.mu.Unlock()
		if ctx == nil || ctx.Err() != nil {
			conn.Close()
			continue
		}
		select {
		case capacity <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		b.workers.Go(func() {
			defer func() { conn.Close(); <-capacity }()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			conn.SetDeadline(time.Now().Add(120 * time.Second))
			var req Item
			if json.NewDecoder(io.LimitReader(conn, 16<<20)).Decode(&req) != nil {
				return
			}
			s := b.slots[req.String("server")]
			if s == nil || ctx.Err() != nil || !connected(conn) {
				return
			}
			timeout := min(s.spec.Timeout(), time.Duration(req.Number("timeout")*float64(time.Second)))
			if timeout <= 0 {
				return
			}
			deadline := time.Now().Add(timeout)
			if expires := req.Int("expires_us"); expires > 0 {
				if at := time.UnixMicro(int64(expires)); at.Before(deadline) {
					deadline = at
				}
			}
			run, cancel := context.WithDeadline(ctx, deadline)
			defer cancel()
			conn.SetDeadline(deadline)
			go cancelOnDisconnect(conn, cancel)
			// The client and stdio stream are single-owner. Waiting for the
			// previous operation consumes this request's original deadline.
			select {
			case s.busy <- struct{}{}:
				defer func() { <-s.busy }()
			case <-run.Done():
				return
			}
			// Both cases may have become ready together, and the disconnect
			// watcher may not have observed a closed peer yet.
			if run.Err() != nil || !time.Now().Before(deadline) || !connected(conn) {
				return
			}
			var err error
			if s.client == nil {
				s.client, err = Open(run, s.spec, timeout)
			}
			var result Item
			if err == nil && run.Err() == nil {
				s.client.timeout = timeout
				result, err = execute(run, s.client, req)
			}
			if err != nil || run.Err() != nil {
				if s.client != nil {
					s.client.Close()
					s.client = nil
				}
				return
			}
			json.NewEncoder(conn).Encode(result)
		})
	}
}

func remote(ctx context.Context, path, name string, req Item, timeout time.Duration) (Item, error) {
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, reconnect
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline := time.Now().Add(timeout)
	if at, ok := ctx.Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	conn.SetDeadline(deadline)
	var out Item
	if err = json.NewEncoder(conn).Encode(req.With(Item{"server": name, "timeout": timeout.Seconds(), "expires_us": deadline.UnixMicro()})); err != nil {
		return nil, reconnect
	}
	if err = json.NewDecoder(io.LimitReader(conn, 16<<20)).Decode(&out); err != nil {
		return nil, errors.New("session MCP request failed")
	}
	return out, nil
}
