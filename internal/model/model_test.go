package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func request(t *testing.T, provider, base string) Request {
	t.Helper()
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, Item{"provider": provider, "api_base": base, "auth": "none"})
	if err != nil {
		t.Fatal(err)
	}
	return Request{Config: c, ID: "0123456789abcdef0123456789abcdef", Home: t.TempDir(), Prompt: "test", Items: []Item{User(provider, []Item{Input("hello")})}, Tools: Tools("test")}
}

func TestParallelToolSchema(t *testing.T) {
	for _, provider := range []string{config.Responses, config.Chat} {
		r := request(t, provider, "https://example.test")
		tools := r.Body(false, false).Objects("tools")
		names := []string{"bash", "parallel", "spawn_agent", "send_message", "list_agents", "wait_agent", "cancel_agent"}
		if len(tools) != len(names) {
			t.Fatal(tools)
		}
		for i, tool := range tools {
			if provider == config.Chat {
				tool = tool.Get("function")
			}
			if tool["name"] != names[i] || tool.Get("parameters")["type"] != "object" {
				t.Fatalf("bad tool %v", tool)
			}
		}
		bash, parallel := tools[0], tools[1]
		if provider == config.Chat {
			bash, parallel = bash.Get("function"), parallel.Get("function")
		}
		params := parallel.Get("parameters")
		commands := params.Get("properties").Get("commands")
		item := commands.Get("items")
		guide := bash.Get("parameters").Get("properties").Get("description").String("description")
		if guide == "" || item.Get("properties").Get("description").String("description") != "" {
			t.Fatal("the writing guide should appear only on bash")
		}
		item.Get("properties").Get("description")["description"] = guide
		if bash.String("name") != "bash" || parallel.String("name") != "parallel" ||
			commands.String("type") != "array" || commands.Int("minItems") != 2 || commands.Int("maxItems") != MaxParallelCommands ||
			obj.Compact(item) != obj.Compact(bash.Get("parameters")) {
			t.Fatalf("%s: %v", provider, tools)
		}
	}
}

func TestPersistent(t *testing.T) {
	r := request(t, config.Responses, config.OpenAI)
	r.Config.Model = config.PersistentModel
	r.Config.Effort = "persistent"
	r.Config.Stream = false
	r.Config.MaxOutput = 2048
	r.Deadline = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	r.Items = append(r.Items, Item{"type": "current_time_reminder", "id": "time"}, Item{"type": "reasoning", "id": "encrypted", "encrypted_content": "enc"}, Item{"type": "reasoning"}, Assistant(config.Responses, "working").With(Item{"id": "m1", "channel": "analysis", "phase": "commentary"}))
	before := obj.Compact(r.Items)
	hosted := r.Body(false, false)
	local := r.Body(true, false)
	if hosted.Get("reasoning").Get("experimental").Get("persistent").String("deadline") != "24h" || hosted.Bool("stream") || len(hosted.Objects("tools")) != len(r.Tools)+1 || hosted.Objects("tools")[len(r.Tools)]["type"] != "clock" || hosted.Int("max_output_tokens") != 2048 {
		t.Fatal(hosted)
	}
	in := hosted.Objects("input")
	if len(in) != 4 || in[1]["id"] != "time" || in[2]["id"] != nil || in[3]["channel"] != nil || in[3]["phase"] != "commentary" {
		t.Fatal(in)
	}
	if !local.Bool("stream") || local.Get("reasoning")["effort"] != "disabled" || local["max_output_tokens"] != nil || len(local.Objects("tools")) != len(r.Tools)+1 || local.Objects("tools")[len(r.Tools)]["type"] != "namespace" {
		t.Fatal(local)
	}
	in = local.Objects("input")
	if len(in) != 4 || !strings.Contains(Text(in[3]["content"]), UTC(r.Deadline)) {
		t.Fatal(in)
	}
	r.Config.Effort = "high"
	fixed := r.Body(false, false)
	in = fixed.Objects("input")
	if len(in) != 3 || in[2]["channel"] != nil || in[2]["phase"] != nil || len(fixed.Objects("tools")) != len(r.Tools) || obj.Compact(r.Items) != before {
		t.Fatal(in)
	}
}

func TestOpenRouter(t *testing.T) {
	r := request(t, "openrouter", config.OpenRouter)
	r.Config.Model = "anthropic/claude-opus-5.5"
	r.Items = append(r.Items, Item{"role": "assistant", "content": nil, "reasoning_details": []Item{{"type": "reasoning.encrypted", "data": "token"}}, "tool_calls": []Item{{"id": "call"}}}, ToolResult(config.Chat, "call", "OK"))
	b := r.Body(false, false)
	if b.Get("reasoning")["effort"] != "high" || !b.Get("stream_options").Bool("include_usage") {
		t.Fatal(b)
	}
	m := b.Objects("messages")
	if m[2]["content"] != "" || m[2]["reasoning_details"] == nil || m[0].Objects("content")[0].Get("cache_control")["type"] != "ephemeral" || m[3].Objects("content")[0].Get("cache_control") == nil || r.Items[2]["content"] != "OK" {
		t.Fatal(m)
	}
}

func TestStreamAssembly(t *testing.T) {
	chunks := []string{`{"choices":[{"delta":{"reasoning":"thinking","reasoning_details":[{"index":0,"type":"reasoning.encrypted","data":"en"}],"tool_calls":[{"index":0,"id":"c","function":{"name":"ba","arguments":"{"}}]}}]}`, `{"choices":[{"delta":{"reasoning_details":[{"index":0,"type":"reasoning.encrypted","data":"c"}],"tool_calls":[{"index":0,"function":{"name":"sh","arguments":"}"}}]},"finish_reason":"tool_calls"}]}`, `{"usage":{"prompt_tokens":100,"completion_tokens":32,"prompt_tokens_details":{"cached_tokens":25},"cost":0.64}}`, "[DONE]"}
	body := ": heartbeat\r\n\r\ndata: " + strings.Join(chunks, "\r\n\r\ndata: ")
	data, err := decode(strings.NewReader(body), config.Chat, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := data.Get("output")
	if out.String("reasoning_content") != "thinking" || out.Objects("reasoning_details")[0]["data"] != "enc" || !reflect.DeepEqual(Calls(out), []Call{{"c", "bash", "{}"}}) || data.Get("usage").Get("input_tokens_details").Int("cached_tokens") != 25 {
		t.Fatal(data)
	}
	d, err := decode(strings.NewReader("event: response.output_item.done\ndata: {\ndata: \"item\": {\"type\":\"reasoning\",\"encrypted_content\":\"keep\"}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}"), config.Responses, true, nil)
	if err != nil || d.Objects("output")[0]["encrypted_content"] != "keep" {
		t.Fatal(err, d)
	}
	if _, err = decode(strings.NewReader("data: [DONE]\n"), config.Responses, true, nil); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
}

func TestRetryAndSessionAffinity(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.URL.Path != "/responses" || r.Header.Get("session_id") != "01234567-89ab-cdef-0123-456789abcdef" || r.Header.Get("Authorization") != "" {
			t.Error(r.Header, r.URL)
		}
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "busy", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer srv.Close()
	r := request(t, config.Responses, srv.URL)
	cl := NewClient()
	var retries int
	cl.Listen = func(k string, d Item) {
		if k == "retry" {
			retries++
		}
	}
	result, err := cl.Do(t.Context(), r)
	if err != nil || result.Text != "ok" || retries != 1 {
		t.Fatal(result, err, retries)
	}
}

func TestSpeedOnResponses(t *testing.T) {
	r := request(t, config.Responses, config.OpenAI)
	if got := r.Body(false, false)["service_tier"]; got != nil {
		t.Fatalf("unselected tier: %v", got)
	}
	for speed, tier := range map[string]string{"standard": "default", "fast": "priority", "ultrafast": "ultrafast"} {
		if err := r.Config.SetSpeed(speed); err != nil {
			t.Fatal(err)
		}
		for _, plan := range []bool{false, true} {
			b := r.Body(plan, false)
			if b["service_tier"] != tier || b.Get("reasoning")["effort"] != "high" || r.Config.Speed() != speed {
				t.Fatal(b)
			}
		}
	}
}

func TestUnsupportedServiceTier(t *testing.T) {
	r := request(t, config.Responses, config.OpenAI)
	r.Config.Model, r.Config.Tier = config.PersistentModel, "fast"
	if got := r.Body(true, false)["service_tier"]; got != "priority" || r.Config.Tier != "fast" {
		t.Fatalf("saved Fast preference: sent=%v saved=%s", got, r.Config.Tier)
	}
	r.Config.Base = "https://example.test/v1"
	if got := r.Body(false, false)["service_tier"]; got != "fast" {
		t.Fatalf("changed a custom API's configured service tier to %v", got)
	}
	for _, status := range []int{200, 400} {
		e := failure(status, `{"type":"error","error":{"message":"Unsupported service_tier: fast"}}`)
		msg := e.Message(r.Config, "chatgpt")
		if !e.permanent() || !strings.Contains(msg, "/speed standard") || strings.Contains(msg, "could not be read") {
			t.Fatal(msg)
		}
	}
}

func TestSteering(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var v Item
		if err := ws.ReadJSON(&v); err != nil || v["type"] != "response.create" || v["stream"] != nil || v["service_tier"] != "priority" {
			t.Error(v, err)
			return
		}
		send := func(kind string, d Item) {
			if err := ws.WriteJSON(Item{"type": kind, "response": d}); err != nil {
				t.Error(err)
			}
		}
		send("response.created", Item{"id": "r1"})
		close(started)
		if err := ws.ReadJSON(&v); err != nil || v["input"] != "steer" || v["previous_response_id"] != "r1" {
			t.Error(v, err)
			return
		}
		send("response.steer.accepted", nil)
		send("response.completed", Item{"status": "completed", "service_tier": "default", "usage": Item{"input_tokens": 10}})
		send("response.created", Item{"id": "r2"})
		send("response.completed", Item{"status": "completed", "service_tier": "fast", "output": []Item{Assistant(config.Responses, "yes")}})
	}))
	defer srv.Close()
	r := request(t, config.Responses, srv.URL)
	r.Config.Tier = "fast"
	r.Config.Steering = true
	r.Steerable = true
	cl := NewClient()
	cl.Credentials = func(context.Context, config.Config, string) (string, string, error) {
		return "fixture-token", "chatgpt", nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		select {
		case <-started:
			cl.Steering.Send(Steer{Text: "steer"})
		case <-ctx.Done():
		}
	}()
	result, err := cl.Do(ctx, r)
	if err != nil || result.Text != "yes" || len(result.Earlier) != 1 || len(result.Steered) != 1 || Text(result.Items[0]["content"]) != "steer" {
		b, _ := json.Marshal(result)
		t.Fatal(string(b), err)
	}
	if result.Earlier[0]["service_tier"] != "default" || result.Usage["service_tier"] != "fast" {
		t.Fatal("lost per-response service tier", result.Earlier, result.Usage)
	}
}

func TestMalformedStreamRejectsWholeResponse(t *testing.T) {
	// The fragments on either side of the bad event are valid together. They
	// must not be mistaken for the provider's complete tool arguments.
	prefix := `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"label","arguments":"{\"text\":\"first"}}]}}]}`
	suffix := `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"last\"}"}}]},"finish_reason":"tool_calls"}]}`
	for _, tc := range []struct{ provider, before, after string }{
		{config.Chat, prefix, suffix + "\n\ndata: [DONE]"},
		{config.Responses, `{"type":"response.output_item.done","item":{"type":"function_call","name":"label","arguments":"{}"}}`, `{"type":"response.completed","response":{"status":"completed"}}`},
	} {
		for _, bad := range []string{`{"arguments":"middle"`, `null`, `[]`, "\xff"} {
			body := "data: " + tc.before + "\n\ndata: " + bad + "\n\ndata: " + tc.after + "\n\n"
			if result, err := decode(strings.NewReader(body), tc.provider, true, nil); err != errMalformed || result != nil {
				t.Fatalf("%s: wanted a rejected stream, got %v, %v", tc.provider, result, err)
			}
		}
	}
}

func TestFallbackCallIDsAreDistinct(t *testing.T) {
	var previous string
	for range 2 {
		s := chatStream{done: true}
		s.mergeCalls([]Item{{"function": Item{"name": "bash"}}, {"id": "supplied", "function": Item{"name": "bash"}}})
		data, err := s.result()
		if err != nil {
			t.Fatal(err)
		}
		calls := Calls(data.Get("output"))
		if len(calls) != 2 || calls[0].ID == previous || calls[1].ID != "supplied" {
			t.Fatalf("bad call IDs: %+v, previous=%q", calls, previous)
		}
		previous = calls[0].ID
	}
}

func TestRepairOnlyUnansweredOccurrences(t *testing.T) {
	for _, provider := range []string{config.Chat, config.Responses} {
		call := Item{"type": "function_call", "call_id": "call_0", "name": "bash"}
		if provider == config.Chat {
			call = Item{"role": "assistant", "tool_calls": []Item{{"id": "call_0", "function": Item{"name": "bash"}}}}
		}
		user := User(provider, []Item{Input("next")})
		answered := ToolResult(provider, "call_0", "done")
		for _, items := range [][]Item{{call, answered, user, call}, {call, user, call, answered}} {
			if ids := Open(items); len(ids) != 1 || ids[0] != "call_0" {
				t.Fatalf("%s: %v", provider, ids)
			}
			repaired, n := Pair(provider, items, "missing")
			if n != 1 || len(repaired) != 5 || len(Open(repaired)) != 0 || AnswerID(repaired[1]) != "call_0" || AnswerID(repaired[4]) != "call_0" {
				t.Fatalf("%s repaired %d: %+v", provider, n, repaired)
			}
			if reflect.DeepEqual(items[1], answered) != reflect.DeepEqual(repaired[1], answered) {
				t.Fatal("wrong occurrence repaired")
			}
		}
	}
}

func TestRepairMissingLegacyCallIDOnce(t *testing.T) {
	items := []Item{{"type": "function_call", "name": "bash"}}
	repaired, n := Pair(config.Responses, items, "missing")
	if n != 1 || len(Open(repaired)) != 0 {
		t.Fatal(n, repaired)
	}
}

func TestChatCacheReporting(t *testing.T) {
	for _, tc := range []struct {
		report Item
		want   any
	}{
		{nil, nil},
		{Item{"prompt_tokens_details": Item{"cached_tokens": 0}}, 0},
		{Item{"prompt_cache_hit_tokens": 128}, 128},
		{Item{"prompt_tokens_details": Item{"cached_tokens": 256}, "prompt_cache_hit_tokens": 128}, 256},
	} {
		stream := chatStream{done: true, usage: tc.report}
		result, err := stream.result()
		if err != nil {
			t.Fatal(err)
		}
		if got := result.Get("usage").Get("input_tokens_details")["cached_tokens"]; got != tc.want {
			t.Fatalf("got %v, want %v", got, tc.want)
		}
	}
}

func TestPersistentPrefixScope(t *testing.T) {
	base := request(t, config.Responses, config.OpenAI)
	base.Config.Model, base.Config.Effort = config.PersistentModel, "high"
	base.PersistentPrefix = true
	base.Items = append(base.Items, Assistant(config.Responses, "done").With(Item{"id": "prior", "phase": "final_answer"}), Item{"type": "current_time_reminder"})
	before := obj.Compact(base.Items)
	for _, tc := range []struct {
		name string
		plan bool
		edit func(*Request)
	}{
		{"ordinary only", true, func(r *Request) { r.PersistentPrefix = false }},
		{"API key", false, func(r *Request) {}},
		{"other model", true, func(r *Request) { r.Config.Model = "other" }},
		{"cache disabled", true, func(r *Request) { r.Config.Cache = false }},
		{"no tools", true, func(r *Request) { r.Tools = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.edit(&r)
			body := r.Body(tc.plan, false)
			input := body.Objects("input")
			if len(input) != 2 || input[1]["phase"] != nil || input[1]["id"] != nil || body["tool_choice"] != nil || len(body.Objects("tools")) != len(r.Tools) || obj.Compact(r.Items) != before {
				t.Fatal(body)
			}
		})
	}
	body := base.Body(true, false)
	if in := body.Objects("input"); len(in) != 2 || in[1]["phase"] != "final_answer" || in[1]["id"] != nil || body.Get("tool_choice")["mode"] != "auto" || obj.Compact(base.Items) != before {
		t.Fatal(body)
	}
}
