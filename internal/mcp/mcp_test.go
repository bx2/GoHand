package mcp

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/files"
)

func TestPersonalServersIgnoreProjectWithoutHome(t *testing.T) {
	dir, app := t.TempDir(), t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOHAND_HOME", app)
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for path, name := range map[string]string{".pi/agent": "pi", ".config/pi": "xdg", app: "personal"} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		servers := Item{name: Item{"command": "not-started"}}
		if err := files.WriteJSON(filepath.Join(path, "mcp.json"), Item{"mcpServers": servers}); err != nil {
			t.Fatal(err)
		}
	}
	for _, pi := range []string{"", "~/.pi/agent"} {
		t.Setenv("PI_CODING_AGENT_DIR", pi)
		servers, err := Load(dir, false)
		if err != nil || len(servers) != 1 || servers["personal"].Item == nil {
			t.Errorf("PI_CODING_AGENT_DIR=%q: %v, %v", pi, servers.Names(), err)
		}
	}
}

func TestPiTrustAndExposure(t *testing.T) {
	pi, work := t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", pi)
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("DEMO", "value")
	user := Item{"command": "./not-launched", "env": Item{"TOKEN": "${DEMO}", "FROM_COMMAND": "!touch ran; echo ok"}, "toolExposure": Item{"write*": "hidden", "write_public": "direct"}}
	if err := files.WriteJSON(filepath.Join(pi, "mcp.json"), Item{"mcpServers": Item{"demo": user, "other": Item{"enabled": false, "command": "none"}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(work, ".pi", "mcp.json")
	if err := files.WriteJSON(local, Item{"mcpServers": Item{"demo": Item{"enabled": false}, "local": Item{"url": "http://localhost:9999"}}}); err != nil {
		t.Fatal(err)
	}
	s, err := Load(work, false)
	if err != nil || len(s) != 1 || s["demo"].Visible("write_all") || !s["demo"].Visible("write_public") {
		t.Fatal(s, err)
	}
	if files.Exists(filepath.Join(work, "ran")) {
		t.Fatal("listing expanded a credential")
	}
	env, err := s["demo"].expand(t.Context(), "env")
	if err != nil || env["TOKEN"] != "value" || env["FROM_COMMAND"] != "ok" {
		t.Fatal(env, err)
	}
	s, err = Load(work, true)
	if err != nil || len(s) != 1 || s["local"].String("url") == "" {
		t.Fatal(s, err)
	}
}

func dialDaemon(t *testing.T, path string) net.Conn {
	t.Helper()
	for until := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("unix", path)
		if err == nil {
			return conn
		}
		if time.Now().After(until) {
			t.Fatal(err)
		}
	}
}

func TestPersistentRequestCarriesCallerDeadline(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := Server{Dir: t.TempDir(), Item: Item{"command": "not-run", "persistent": true}}
	path, err := socketPath("deadline", s)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path + ".lock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, "deadline", s, time.Minute, Item{"op": "call", "tool": "read"})
		done <- err
	}()
	ln.SetDeadline(deadline)
	conn, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	var req Item
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(conn).Encode(Item{}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := int64(req.Int("expires")); got != deadline.UnixMilli() {
		t.Fatalf("daemon expiry %d, want caller deadline %d", got, deadline.UnixMilli())
	}
}

func TestPersistentCallExpiresDuringInitialization(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const server = `
		while read -r request; do
			echo "$request" >> requests
			case "$request" in
				*'"initialize"'*) sleep 2; echo '{"id":1,"result":{}}' ;;
				*'"tools/call"'*) echo '{"id":2,"result":{}}' ;;
			esac
		done`
	s := Server{Dir: t.TempDir(), Item: Item{"command": "sh", "args": []string{"-c", server}, "persistent": true}}
	path, err := socketPath("slow", s)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "slow", s) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	conn := dialDaemon(t, path)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	// Only one second of the original timeout remains after queuing.
	req := Item{"op": "call", "tool": "read", "timeout": 10, "expires": time.Now().Add(time.Second).UnixMilli()}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		t.Fatal(err)
	}
	var reply Item
	err = json.NewDecoder(conn).Decode(&reply)
	requests := files.Text(filepath.Join(s.Dir, "requests"))
	if !strings.Contains(requests, `"initialize"`) || strings.Contains(requests, `"tools/call"`) {
		t.Fatalf("expected initialization without a tool call, got %s", requests)
	}
	if err != nil || !strings.Contains(reply.String("error"), "no answer") {
		t.Fatal(err, reply)
	}
}

// Deliberately hold an accepted connection open. No other client is allowed
// to replace this daemon, or run a pending tool after its caller timed out.
func TestBusyDaemonKeepsItsSocket(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := Server{Item: Item{"command": "not-run", "persistent": true}, Dir: t.TempDir()}
	path, err := socketPath("busy", s)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path + ".lock")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "busy", s) }()
	hold := dialDaemon(t, path)
	defer hold.Close()
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	// This request is within its deadline but the caller has already left.
	// Dispatch would try to open the nonexistent server and kill the daemon.
	abandoned, err := connect(ctx, "busy", s)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(abandoned).Encode(Item{"op": "call", "expires": time.Now().Add(time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err := abandoned.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := connect(ctx, "busy", s)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := json.NewEncoder(second).Encode(Item{"op": "call", "expires": time.Now().Add(20 * time.Millisecond).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	hold.Close()
	var result Item
	second.SetDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewDecoder(second).Decode(&result); err != nil || !strings.Contains(result.String("error"), "no answer") {
		t.Fatal(err, result)
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(original, current) {
		t.Fatal("socket replaced", err)
	}
	stop, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer stop.Close()
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if err = os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(stop).Encode(Item{"op": "stop"}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not stop")
	}
	if files.Text(path) != "replacement" {
		t.Fatal("daemon removed a replacement file")
	}
}

func TestCompiledToolExposure(t *testing.T) {
	c := Client{server: Server{Item: Item{"exposure": "hidden", "toolExposure": Item{"read*": "hidden", "read_a*": "shown", "read_all": "shown", "list.*": "shown"}}}}
	for name, want := range map[string]bool{"read_all": true, "read_any": false, "list.one": true, "list_one": false, "write": false} {
		if c.allows(name) != want {
			t.Error(name)
		}
	}
}
