package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
)

// Run two independent editor connections. On reload GoHand should replay the
// original image and tool events, without issuing another model request.
func editorReload(t *testing.T, s *sandbox) {
	image := []byte("\x89PNG\r\n\x1a\neditor")
	encoded := base64.StdEncoding.EncodeToString(image)
	s.provider(t, nil, func(w http.ResponseWriter, req message) {
		if !strings.Contains(obj.Compact(req["input"]), model.DataURL(image)) {
			t.Error("editor attachment missing from request")
		}
		reply(tool("bash", message{"command": "printf ready"}))(w, req)
	}, reply(answer("editor answer")))
	var id string
	for _, method := range []string{"session/new", "session/load"} {
		cmd := s.command(t, "acp")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		enc, dec := json.NewEncoder(in), json.NewDecoder(out)
		var images, tools, seq int
		send := func(op string, params message) message {
			t.Helper()
			seq++
			if err := enc.Encode(message{"jsonrpc": "2.0", "id": seq, "method": op, "params": params}); err != nil {
				t.Fatal(err)
			}
			for {
				var m message
				if err := dec.Decode(&m); err != nil {
					t.Fatal(op, err)
				}
				if m["id"] != nil {
					if m.Int("id") != seq || m.Get("error") != nil {
						t.Fatal(op, m)
					}
					return m.Get("result")
				}
				u := m.Get("params").Get("update")
				switch u["sessionUpdate"] {
				case "tool_call":
					tools++
				case "user_message_chunk":
					block := u.Get("content")
					if block["type"] == "image" {
						images++
						if block["data"] != encoded || block["mimeType"] != "image/png" {
							t.Error("image changed")
						}
					}
				}
			}
		}
		if hello := send("initialize", message{"protocolVersion": 1}); !hello.Get("agentCapabilities").Bool("loadSession") {
			t.Fatal("no editor reload support")
		}
		params := message{"cwd": s.dir, "mcpServers": []message{}}
		if method == "session/new" {
			id = send(method, params).String("sessionId")
			prompt := []message{{"type": "image", "data": encoded, "mimeType": "image/png"}}
			if send("session/prompt", message{"sessionId": id, "prompt": prompt})["stopReason"] != "end_turn" {
				t.Fatal("editor prompt failed")
			}
		} else {
			send(method, params.With(message{"sessionId": id}))
			if images != 1 {
				t.Fatalf("replayed %d images", images)
			}
		}
		if tools != 1 {
			t.Fatalf("%s: %d tool events", method, tools)
		}
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func mcpHTTP(t *testing.T, s *sandbox) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req message
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Header.Get("X-Test") != "local-key" {
			t.Error("bad MCP header or body", err)
			http.Error(w, "bad request", 400)
			return
		}
		var result message
		switch req["method"] {
		case "initialize":
			result = message{"protocolVersion": req.Get("params")["protocolVersion"]}
			w.Header().Set("Mcp-Session-Id", "local-session")
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = message{"tools": []message{{"name": "echo", "description": "Return text"}}}
		case "tools/call":
			if r.Header.Get("Mcp-Session-Id") != "local-session" || req.Get("params")["name"] != "echo" {
				t.Error("wrong MCP session or tool")
			}
			result = message{"content": []message{{"type": "text", "text": req.Get("params").Get("arguments")["text"]}}}
		default:
			t.Error("unexpected method", req["method"])
			http.Error(w, "bad method", 400)
			return
		}
		json.NewEncoder(w).Encode(message{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer server.Close()
	s.output(t, "mcp", "add", "local", "--url", server.URL, "--header", "X-Test=${TEST_TOKEN}")
	if strings.Contains(files.Text(filepath.Join(s.home, "config.json")), "local-key") {
		t.Fatal("stored expanded credential")
	}
	if out := s.output(t, "mcp", "tools", "local"); !strings.Contains(out, "echo") {
		t.Fatal(out)
	}
	if out := s.output(t, "mcp", "call", "local", "echo", `{"text":"hello"}`); strings.TrimSpace(out) != "hello" {
		t.Fatal(out)
	}
	s.output(t, "mcp", "remove", "local")
	if out := s.output(t, "mcp", "list"); !strings.Contains(out, "No MCP servers") {
		t.Fatal(out)
	}
}
