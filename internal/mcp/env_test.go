package mcp

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPersistentEnvServer(t *testing.T) {
	if os.Getenv("GOHAND_MCP_TEST_HELPER") != "yes" {
		return
	}
	d := json.NewDecoder(os.Stdin)
	for {
		var req Item
		if d.Decode(&req) != nil {
			return
		}
		if req["id"] != nil {
			json.NewEncoder(os.Stdout).Encode(Item{"id": req["id"], "result": Item{"workspace": os.Getenv("WORKSPACE"), "other": os.Getenv("TEST_OTHER"), "pid": os.Getpid()}})
		}
	}
}

func TestPersistentEnvironment(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := Server{Dir: t.TempDir(), Item: Item{"command": bin, "args": []string{"-test.run=^TestPersistentEnvServer$"}, "persistent": true, "env": Item{"GOHAND_MCP_TEST_HELPER": "yes", "WORKSPACE": "${TEST_WORKSPACE}"}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	running := map[string]chan error{}
	defer func() {
		for path, done := range running {
			if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
				json.NewEncoder(c).Encode(Item{"op": "stop"})
				c.Close()
			}
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(4 * time.Second):
				t.Error("daemon still active")
			}
			os.Remove(path + ".lock")
		}
	}()
	var first int
	for _, env := range [][2]string{{"first", "a"}, {"second", "a"}, {"second", "b"}, {"first", "a"}} {
		t.Setenv("TEST_WORKSPACE", env[0])
		t.Setenv("TEST_OTHER", env[1])
		path, err := socketPath("local", s)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(path, env[0]) {
			t.Fatal("value leaked into socket path")
		}
		if running[path] == nil {
			done := make(chan error, 1)
			running[path] = done
			go func() { done <- Serve(ctx, "local", s) }()
			for until := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
				if _, err := os.Stat(path); err == nil {
					break
				}
				if time.Now().After(until) {
					t.Fatal("no socket")
				}
			}
		}
		result, err := Run(ctx, "local", s, 3*time.Second, Item{"op": "call", "tool": "read"})
		if err != nil {
			t.Fatal(err)
		}
		if result.String("workspace") != env[0] || result.String("other") != env[1] {
			t.Errorf("requested %v, got %v", env, result)
		}
		if env[0] == "first" {
			if first != 0 && result.Int("pid") != first {
				t.Error("identical environment lost process reuse")
			}
			first = result.Int("pid")
		}
	}
}

func TestPersistentEnvCommandChanges(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := Server{Dir: t.TempDir(), Pi: true, Item: Item{"command": bin, "args": []string{"-test.run=^TestPersistentEnvServer$"}, "persistent": true, "env": Item{"GOHAND_MCP_TEST_HELPER": "yes", "WORKSPACE": "!cat selected"}}}
	for _, value := range []string{"first", "second"} {
		if err := os.WriteFile(s.Dir+"/selected", []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		result, err := Run(t.Context(), "local", s, 3*time.Second, Item{"op": "call", "tool": "read"})
		if err != nil || result.String("workspace") != value {
			t.Fatal(err, result)
		}
	}
}
