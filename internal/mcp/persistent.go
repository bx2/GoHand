package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

// A stdio server inherits the caller's environment in addition to the
// configured mappings. Hash both the inherited values and the templates:
// this covers ${NAME} expansion without putting secrets in the socket path.
func socketPath(name string, s Server) (string, error) {
	env := os.Environ()
	slices.Sort(env)
	h := sha256.New()
	h.Write([]byte(obj.Compact([]any{config.Home(), name, s.Dir, s.Item, s.Pi})))
	for _, entry := range env {
		h.Write([]byte{0})
		h.Write([]byte(entry))
	}
	hash := h.Sum(nil)
	dir := config.Path("mcp")
	if len(dir) > 64 {
		dir = fmt.Sprintf("/tmp/gohand-mcp-%d", os.Getuid())
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return "", fmt.Errorf("not a private directory: %s", dir)
	}
	return filepath.Join(dir, fmt.Sprintf("%x.sock", hash[:12])), nil
}

func execute(ctx context.Context, c *Client, req Item) (Item, error) {
	switch req.String("op") {
	case "tools":
		ts, err := c.Tools(ctx)
		return Item{"tools": ts}, err
	case "call":
		return c.Call(ctx, req.String("tool"), req.Get("arguments"))
	}
	return nil, errors.New("unrecognized MCP operation")
}

// A client can disconnect while its request is still in the listener's
// backlog. Check for EOF synchronously: a watcher started after Accept may
// not run until after dispatch. Each socket carries exactly one request.
func connected(conn *net.UnixConn) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	live := false
	err = raw.Control(func(fd uintptr) {
		var b [1]byte
		for {
			n, err := syscall.Read(int(fd), b[:]) // Go sockets are nonblocking.
			if err == syscall.EINTR || n == 1 && (b[0] == '\n' || b[0] == '\r') {
				continue
			}
			live = err == syscall.EAGAIN
			return
		}
	})
	return err == nil && live
}

// One request per socket. The handler closes conn on return, which also
// unblocks the watcher after a successful exchange.
func cancelOnDisconnect(conn *net.UnixConn, cancel context.CancelFunc) {
	_, _ = io.Copy(io.Discard, conn)
	cancel()
}

func Serve(ctx context.Context, name string, s Server) error {
	if !s.Bool("persistent") || s.String("command") == "" {
		return errors.New("not a persistent stdio server")
	}
	path, err := socketPath(name, s)
	if err != nil {
		return err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	// A replacement may already be listening by the time Close returns.
	// Never let UnixListener unlink a different server's socket.
	ln.SetUnlinkOnClose(false)
	original, err := os.Lstat(path)
	if err != nil {
		ln.Close()
		return err
	}
	defer func() {
		ln.Close()
		if current, e := os.Lstat(path); e == nil && os.SameFile(original, current) {
			_ = os.Remove(path)
		}
	}()
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	var c *Client
	defer func() {
		if c != nil {
			c.Close()
		}
	}()
	timeoutReply := Item{"error": "no answer from the server in time"}
	last := time.Now()
	for time.Since(last) < 5*time.Minute && ctx.Err() == nil {
		ln.SetDeadline(time.Now().Add(time.Second))
		conn, err := ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				if c != nil {
					select {
					case <-c.wire.(*process).done:
						return nil
					default:
					}
				}
				continue
			}
			return err
		}
		conn.SetDeadline(time.Now().Add(2 * time.Minute))
		var req Item
		err = json.NewDecoder(conn).Decode(&req)
		if err != nil {
			conn.Close()
			continue
		}
		if req.String("op") == "ping" {
			json.NewEncoder(conn).Encode(Item{"ok": true})
			conn.Close()
			continue
		}
		if req.String("op") == "stop" {
			ln.Close()
			json.NewEncoder(conn).Encode(Item{"ok": true})
			conn.Close()
			return nil
		}
		timeout := time.Duration(req.Number("timeout") * float64(time.Second))
		if timeout <= 0 {
			timeout = s.Timeout()
		}
		// Queueing and server initialization share the caller's deadline.
		deadline := time.Now().Add(timeout)
		if expires := int64(req.Int("expires")); expires > 0 && expires <= deadline.UnixMilli() {
			deadline = time.UnixMilli(expires)
		}
		if !time.Now().Before(deadline) {
			json.NewEncoder(conn).Encode(timeoutReply)
			conn.Close()
			continue
		}
		if ctx.Err() != nil || !connected(conn) {
			conn.Close()
			continue
		}
		// The initial socket deadline is for parsing, not long-running tools.
		conn.SetDeadline(time.Time{})
		run, cancel := context.WithDeadline(ctx, deadline)
		go cancelOnDisconnect(conn, cancel)
		if c == nil {
			c, err = Open(run, s, timeout)
		}
		var result Item
		if err == nil && run.Err() == nil && time.Now().Before(deadline) {
			c.timeout = timeout
			result, err = execute(run, c, req)
		}
		abandoned := run.Err() != nil
		expired := !time.Now().Before(deadline)
		cancel()
		if abandoned || expired {
			if expired {
				json.NewEncoder(conn).Encode(timeoutReply)
			}
			conn.Close()
			// An interrupted stdio exchange may have killed the child or
			// left an unread response. Do not reuse it for another caller.
			if c != nil {
				c.Close()
				c = nil
			}
			continue
		}
		conn.SetWriteDeadline(time.Now().Add(2 * time.Minute))
		dead := c == nil
		if err != nil {
			result = Item{"error": err.Error()}
			if c != nil {
				select {
				case <-c.wire.(*process).done:
					dead = true
				default:
				}
			}
		}
		if dead {
			ln.Close()
		}
		json.NewEncoder(conn).Encode(result)
		conn.Close()
		if dead {
			return err
		}
		last = time.Now()
	}
	return nil
}

func connect(ctx context.Context, name string, s Server) (net.Conn, error) {
	path, err := socketPath(name, s)
	if err != nil {
		return nil, err
	}
	lock, err := files.Lock(path+".lock", true)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("MCP socket path is not a socket")
		}
		conn, e := net.DialTimeout("unix", path, 2*time.Second)
		if e == nil {
			return conn, nil
		}
		if !errors.Is(e, syscall.ECONNREFUSED) && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if now, e := os.Lstat(path); e == nil && os.SameFile(now, fi) {
			if e = os.Remove(path); e != nil {
				return nil, e
			}
		}
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "mcp", "_daemon", name)
	cmd.Dir = s.Dir
	cmd.Env = os.Environ() // keep PWD identical to the environment hashed above
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	cmd.Process.Release()
	for range 100 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
		if conn, e := net.DialTimeout("unix", path, time.Second); e == nil {
			return conn, nil
		}
	}
	return nil, errors.New("the persistent MCP server did not start")
}

// Pi command substitutions can change even with identical environment
// variables. Resolve them once per invocation, never in a reused process.
func (s Server) dynamicEnv() bool {
	if s.Pi && !s.Bool("_literal") {
		for _, value := range s.Get("env") {
			if strings.HasPrefix(fmt.Sprint(value), "!") {
				return true
			}
		}
	}
	return false
}

func Run(ctx context.Context, name string, s Server, timeout time.Duration, req Item) (Item, error) {
	if timeout <= 0 {
		timeout = s.Timeout()
	}
	if path := s.String("_socket"); path != "" {
		return remote(ctx, path, name, req, timeout)
	}
	if !s.Bool("persistent") || s.String("url") != "" || s.dynamicEnv() {
		c, err := Open(ctx, s, timeout)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		return execute(ctx, c, req)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := connect(ctx, name, s)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	// A timed-out waiting client must not leave a queued call to execute
	// later. The same daemon serves one client at a time.
	deadline := time.Now().Add(timeout)
	if at, ok := ctx.Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	conn.SetDeadline(deadline.Add(time.Second))
	if err = json.NewEncoder(conn).Encode(req.With(Item{"timeout": timeout.Seconds(), "expires": deadline.UnixMilli()})); err != nil {
		return nil, err
	}
	var result Item
	if err = json.NewDecoder(conn).Decode(&result); err != nil {
		return nil, err
	}
	if msg := result.String("error"); msg != "" {
		return nil, errors.New(msg)
	}
	return result, nil
}
