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
	var hold net.Conn
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); {
		hold, err = net.Dial("unix", path)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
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
