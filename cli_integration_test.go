package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

type message = obj.Object

// Exercise the real executable, not another implementation of the CLI.
// Each case gets its own working directory, home, and loopback provider.
func TestCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gohand")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(name string, test func(*testing.T, *sandbox)) {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			test(t, &sandbox{bin, dir, home})
		})
	}
	run("HeadlessTTY", headlessTTY)
	run("TerminalResume", terminalResume)
	run("TerminalQueue", terminalQueue)
	run("TerminalSteer", func(t *testing.T, s *sandbox) { terminalTransport(t, s, false) })
	run("TerminalFallback", func(t *testing.T, s *sandbox) { terminalTransport(t, s, true) })
	run("TerminalInterrupt", terminalInterrupt)
	run("TerminalRewind", terminalRewind)
	run("ParallelResponses", func(t *testing.T, s *sandbox) { parallelTool(t, s, config.Responses) })
	run("ParallelChat", func(t *testing.T, s *sandbox) { parallelTool(t, s, config.Chat) })
	run("TraceRequests", traceRequests)
	run("LegacyImage", legacyImage)
	run("EditorReload", editorReload)
	run("MCPHTTP", mcpHTTP)
	run("Catalog", catalogSync)
	t.Run("ThirdPartyNotices", func(t *testing.T) {
		info, err := buildinfo.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if len(info.Deps) == 0 {
			t.Fatal("no dependency information in executable")
		}
		b, err := os.ReadFile("THIRD_PARTY_NOTICES.md")
		if err != nil {
			t.Fatal(err)
		}
		notices := string(b)
		for _, dep := range info.Deps {
			if !strings.Contains(notices, "`"+dep.Path+"`") {
				t.Errorf("add %s %s to THIRD_PARTY_NOTICES.md", dep.Path, dep.Version)
			}
		}
	})
}

type sandbox struct{ bin, dir, home string }

func (s *sandbox) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, s.bin, args...)
	cmd.Dir = s.dir
	cmd.Env = []string{
		"HOME=" + s.home, "GOHAND_HOME=" + s.home, "PI_CODING_AGENT_DIR=" + filepath.Join(s.home, "pi"),
		"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "COLORTERM=truecolor",
		"LANG=en_US.UTF-8", "TEST_TOKEN=local-key",
	}
	return cmd
}

func (s *sandbox) output(t *testing.T, args ...string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := s.command(t, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v: %s", args, err, &stderr)
	}
	return string(out)
}

func (s *sandbox) configure(t *testing.T, url string, options message) {
	t.Helper()
	settings := message{
		"api_base": url, "api_key_env": "TEST_TOKEN", "model": "gpt-6.3-astra",
		"projects": message{config.ProjectKey(s.dir): "trusted"}, "theme": "dark",
		"session_titles": "off", "preconnect": false, "request_max_retries": 0, "stream_max_retries": 0,
	}
	if err := files.WriteJSON(filepath.Join(s.home, "config.json"), settings.With(options)); err != nil {
		t.Fatal(err)
	}
}

// A script step can wait for input or stream events instead of returning a full response.
type step func(http.ResponseWriter, message)

func (s *sandbox) provider(t *testing.T, options message, steps ...step) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		var body message
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local-key" || i >= len(steps) || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Errorf("unexpected provider request %d: %s %s", i, r.Method, r.URL.Path)
			http.Error(w, "unexpected request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		steps[i](w, body)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(calls.Load()); got != len(steps) {
			t.Errorf("got %d requests, want %d", got, len(steps))
		}
	})
	s.configure(t, server.URL, options)
}

func reply(output ...message) step {
	return func(w http.ResponseWriter, _ message) {
		json.NewEncoder(w).Encode(message{"status": "completed", "output": output, "usage": message{"input_tokens": 1000, "output_tokens": 50}})
	}
}

func answer(text string) message { return model.Assistant(config.Responses, text) }

func tool(name string, args message) message {
	return message{"type": "function_call", "name": name, "call_id": "tool-1", "arguments": obj.Compact(args)}
}

func (s *sandbox) task(t *testing.T, args ...string) []message {
	t.Helper()
	raw := s.output(t, append([]string{"--json"}, args...)...)
	var events []message
	for line := range strings.Lines(raw) {
		var event message
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	if len(events) < 2 || events[0]["type"] != "session" || events[0]["version"] != config.Version || events[len(events)-1]["type"] != "result" {
		t.Fatal("missing session or result event")
	}
	return events
}

func parallelTool(t *testing.T, s *sandbox, provider string) {
	args := message{"commands": []message{{"command": "echo one; exit 7", "description": "Fail one command"}, {"command": "echo two", "description": "Print another result"}}}
	chat := provider == config.Chat
	outputs := make(chan string, 1)
	s.provider(t, message{"provider": provider, "model": "local-test"}, func(w http.ResponseWriter, req message) {
		var names []string
		for _, fn := range req.Objects("tools") {
			if chat {
				fn = fn.Get("function")
			}
			names = append(names, fn.String("name"))
		}
		if strings.Join(names, ",") != "bash,parallel" {
			t.Error("unexpected tools", names)
		}
		if !chat {
			reply(tool("parallel", args))(w, req)
			return
		}
		fn := message{"type": "function", "id": "tool-1", "function": message{"name": "parallel", "arguments": obj.Compact(args)}}
		json.NewEncoder(w).Encode(message{"choices": []message{{"finish_reason": "tool_calls", "message": message{"role": "assistant", "tool_calls": []message{fn}}}}})
	}, func(w http.ResponseWriter, req message) {
		if chat {
			var out string
			for _, m := range req.Objects("messages") {
				if m["role"] == "tool" {
					out += m.String("content")
				}
			}
			outputs <- out
			json.NewEncoder(w).Encode(message{"choices": []message{{"finish_reason": "stop", "message": model.Assistant(config.Chat, "Done")}}})
			return
		}
		var out string
		for _, part := range req.Objects("input") {
			if part["type"] == "function_call_output" {
				out += part.String("output")
			}
		}
		outputs <- out
		reply(answer("Done"))(w, req)
	})
	events := s.task(t, "-p", "run both")
	var start, end message
	for _, ev := range events {
		switch ev["type"] {
		case "tool_start":
			start = ev
		case "tool_end":
			end = ev
		}
	}
	results := end.Objects("results")
	if obj.Compact(start["args"]) != obj.Compact(args) || len(results) != 2 || results[0].Int("exit_code") != 7 || results[1].Int("exit_code") != 0 || events[len(events)-1]["summary"] != "Done" {
		t.Fatal("bad parallel tool events")
	}
	var out string
	select {
	case out = <-outputs:
	default:
		t.Fatal("missing follow-up request")
	}
	if out != end["result"] || !strings.Contains(out, "[1]\none\n[exit 7,") || !strings.Contains(out, "[2]\ntwo\n[exit 0,") {
		t.Fatalf("wrong model tool output: %q", out)
	}
}

func traceRequests(t *testing.T, s *sandbox) {
	s.provider(t, nil, reply(answer("one")), reply(answer("two")), reply(answer("three")))
	first := s.task(t, "-p", "first")[0]
	id := first.String("id")
	check := func(calls, traces int) {
		t.Helper()
		saved, err := session.Open(first.String("path"))
		if err != nil {
			t.Fatal(err)
		}
		events, err := saved.Events()
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int{}
		for _, e := range events {
			counts[e.String("type")]++
		}
		if counts["trace_request"] != traces || counts["trace_response"] != traces {
			t.Fatalf("after %d calls want %d request/response pairs, got %v", calls, traces, counts)
		}
		if counts["user"] != calls || counts["assistant"] != calls || saved.State.Calls != calls || saved.State.Input != 1000*calls {
			t.Fatalf("missing history or usage after %d calls: %v, %d input tokens", calls, counts, saved.State.Input)
		}
	}
	check(1, 0)
	if out, err := s.command(t, "trace", id).CombinedOutput(); err == nil || !bytes.Contains(out, []byte(`"trace_requests": true`)) {
		t.Fatalf("expected opt-in instructions without a trace, got %s (%v)", out, err)
	}
	for i, enabled := range []bool{true, false} {
		if err := files.Update(filepath.Join(s.home, "config.json"), func(settings message) error {
			settings["trace_requests"] = enabled
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		s.task(t, "--resume", id, "-p", fmt.Sprintf("follow-up %d", i))
		check(i+2, 1)
	}
	if out := s.output(t, "trace", id, "--verify"); !strings.Contains(out, "1 of 1 requests rebuild exactly as sent") {
		t.Fatal(out)
	}
	out := s.output(t, "trace", id, "--request", "1")
	if !strings.Contains(out, "follow-up 0") || strings.Contains(out, "follow-up 1") {
		t.Fatal("expected only the request recorded while tracing was enabled")
	}
}

func legacyImage(t *testing.T, s *sandbox) {
	data := []byte("\x89PNG\r\n\x1a\nlegacy")
	s.provider(t, message{"trace_requests": true}, reply(answer("first")), func(w http.ResponseWriter, req message) {
		if strings.Count(obj.Compact(req), model.DataURL(data)) != 1 {
			t.Error("missing legacy data on the wire")
		}
		reply(answer("resumed"))(w, req)
	})
	ev := s.task(t, "-p", "first")[0]
	dir := ev.String("path")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := os.Mkdir(filepath.Join(dir, "image-blobs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := files.Write(filepath.Join(dir, "image-blobs", hash), data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.json")
	var transcript message
	if err := files.ReadJSON(path, &transcript); err != nil {
		t.Fatal(err)
	}
	first := transcript.Objects("items")[0]
	first["content"] = append(first.Objects("content"), message{"type": "input_image", "image_url": "freehand-image:" + hash})
	if err := files.WriteJSON(path, transcript); err != nil {
		t.Fatal(err)
	}
	id := ev.String("id")
	if !s.task(t, "--resume", id, "-p", "next")[0].Bool("resumed") {
		t.Fatal("wrong session")
	}
	if out := s.output(t, "trace", id, "--verify"); !strings.Contains(out, "2 of 2 requests") {
		t.Fatal(out)
	}
}

func catalogSync(t *testing.T, s *sandbox) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			if r.Header.Get("Authorization") != "Bearer local-key" {
				t.Error("missing discovery credential")
			}
			fmt.Fprint(w, `{"data":[{"id":"account-model"}]}`)
		case "/catalog":
			if r.Header.Get("Authorization") != "" {
				t.Error("sent discovery credential to public catalog")
			}
			fmt.Fprint(w, `{"provider":{"models":{"public-model":{"limit":{"context":1234},"reasoning_options":[{"type":"effort","values":["medium","high","unknown"]}]}}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.configure(t, server.URL, nil)
	if out := s.output(t, "models"); !strings.Contains(out, "account-model") {
		t.Fatal(out)
	}
	s.output(t, "models", "--sync", "--catalog-url", server.URL+"/catalog")
	var cache config.Catalog
	if err := files.ReadJSON(filepath.Join(s.home, "models.json"), &cache); err != nil {
		t.Fatal(err)
	}
	if cache.Models["public-model"].Int("context_window") != 1234 || cache.Models["account-model"] != nil || cache.Efforts["provider"]["public-model"] != "medium high" {
		t.Fatal("wrong model catalog")
	}
}
