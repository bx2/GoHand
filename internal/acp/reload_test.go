package acp

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/mcp"
)

func TestFailedReloadKeepsOpenSession(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	s := &server{ctx: t.Context(), ready: true, send: func(item) {}, sessions: map[string]*conversation{}, flags: item{"auth": "none", "api_base": "http://127.0.0.1:1"}}
	defer func() {
		for _, c := range s.sessions {
			c.close()
		}
	}()
	p := item{"cwd": t.TempDir(), "mcpServers": []any{item{"name": "editor", "command": "not-started", "args": []any{}, "env": []any{}}}}
	created := s.dispatch("session/new", 1, p)
	id := created.Get("result").String("sessionId")
	old := s.sessions[id]
	if old == nil {
		t.Fatal(created)
	}
	p["sessionId"] = id
	path := old.agent.Session.Path
	servers := mcp.Servers{}
	if err := mcp.SessionServers(path, servers); err != nil {
		t.Fatal(err)
	}
	socket := servers["editor"].String("_socket")
	if socket == "" {
		t.Fatal("no editor socket")
	}
	assertOpen := func() {
		t.Helper()
		if result := s.dispatch("session/cancel", 2, p); result.Get("error") != nil || s.sessions[id] != old {
			t.Fatal("an unsuccessful reload closed the active conversation", result)
		}
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err != nil {
			t.Fatal("old socket unavailable", err)
		}
		conn.Close()
	}
	lock, err := old.agent.Session.Lock()
	if err != nil {
		t.Fatal(err)
	}
	busy := s.dispatch("session/load", 3, p)
	lock.Close()
	if busy.Get("error").Int("code") != -32000 {
		t.Fatal(busy)
	}
	assertOpen()
	prompt := old.agent.Session.File("prompt.md")
	if err := os.Rename(prompt, prompt+".unavailable"); err != nil {
		t.Fatal(err)
	}
	missing := s.dispatch("session/load", 4, p)
	if missing.Get("error").Int("code") != -32603 {
		t.Fatal(missing)
	}
	assertOpen()
	if err := os.Rename(prompt+".unavailable", prompt); err != nil {
		t.Fatal(err)
	}
	// Fail after loading the agent, during broker setup.
	marker := old.agent.Session.File(".acp-mcp.json")
	if err := os.Rename(marker, marker+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if bad := s.dispatch("session/load", 5, p); bad.Get("error").Int("code") != -32602 {
		t.Fatal(bad)
	}
	assertOpen()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(marker+".original", marker); err != nil {
		t.Fatal(err)
	}
	p["mcpServers"] = []any{}
	if result := s.dispatch("session/load", 6, p); result.Get("error") != nil || s.sessions[id] == nil || s.sessions[id] == old {
		t.Fatal("could not retry reload", result)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("retired socket still present: %v", err)
	}
	if err := mcp.SessionServers(path, servers); err != nil || len(servers) != 0 {
		t.Fatal("retired server still visible", servers, err)
	}
	if next, err := mcp.Bind(path, nil); err == nil {
		next.Close()
		t.Fatal("replacement lost the exclusive editor lock")
	}
}

func TestReloadRequiresSavedAndCurrentProjectTrust(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".gohand"), 0700); err != nil {
		t.Fatal(err)
	}
	servers := item{"project-only": item{"command": "not-started"}}
	if err := files.WriteJSON(filepath.Join(dir, ".gohand", "mcp.json"), item{"mcpServers": servers}); err != nil {
		t.Fatal(err)
	}
	s := &server{ctx: t.Context(), ready: true, send: func(item) {}, sessions: map[string]*conversation{}, flags: item{"auth": "none", "api_base": "http://127.0.0.1:1"}}
	defer func() {
		for _, c := range s.sessions {
			c.close()
		}
	}()
	for _, tc := range []struct{ saved, current bool }{{true, false}, {false, true}, {true, true}} {
		if err := config.SetTrust(dir, tc.saved); err != nil {
			t.Fatal(err)
		}
		p := item{"cwd": dir, "mcpServers": []any{}}
		created := s.dispatch("session/new", 1, p)
		id := created.Get("result").String("sessionId")
		if s.sessions[id] == nil || s.sessions[id].agent.Config.Project != tc.saved {
			t.Fatal(created)
		}
		if err := config.SetTrust(dir, tc.current); err != nil {
			t.Fatal(err)
		}
		p["sessionId"] = id
		if r := s.dispatch("session/load", 2, p); r.Get("error") != nil {
			t.Fatal(r)
		}
		c := s.sessions[id]
		want := tc.saved && tc.current
		if c.agent.Config.Project != want || strings.Contains(c.note, "project-only") != want {
			t.Errorf("saved=%t current=%t: project=%t MCP note=%q", tc.saved, tc.current, c.agent.Config.Project, c.note)
		}
	}
}
