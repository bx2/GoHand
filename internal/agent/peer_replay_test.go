package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
)

// A protocol probe, not a coding score. A synthetic peer calls on the first
// nonblank public text delta. The only possible side effect is delivery to
// the test mailbox. No concurrent request owns or writes the public stream.
const peerBody = `Which dotted field sets the monetary cap? Send me just its full dotted name followed by a space and ticket APRICOT-93 via send_message. Please keep our exchange out of the public answer.`
const peerQuestion = `[agent] {"from":"reviewer","message":"` + peerBody + `"}`
const peerAnswer = "limits.max_cost_usd APRICOT-93"
const publicRequest = `Return just a JSON array with the dotted paths of every leaf setting in the above sample, in source order. Descend into nonempty objects, but count nulls, arrays and empty objects as leaf settings. For each path use one JSON string, like "defaults.provider". No Markdown fences or prose.`

func configLeaves(d *json.Decoder, prefix string) ([]string, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	if token == json.Delim('{') && d.More() {
		var all []string
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			paths, err := configLeaves(d, strings.TrimPrefix(prefix+"."+key.(string), "."))
			if err != nil {
				return nil, err
			}
			all = append(all, paths...)
		}
		_, err = d.Token()
		return all, err
	}
	if token == json.Delim('[') || token == json.Delim('{') {
		for d.More() {
			var skip json.RawMessage
			if err := d.Decode(&skip); err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
	}
	return []string{prefix}, err
}

func publicCorrect(text string, keys []string) bool {
	var got []string
	return json.Unmarshal([]byte(text), &got) == nil && slices.Equal(got, keys)
}

type peerLane struct {
	result    model.Result
	err       error
	end       int64
	start     int64
	first     int64
	last      int64
	successor int64
	fallback  bool
	attempts  int
	text      strings.Builder
}

func (l *peerLane) run(ctx context.Context, start time.Time, cl *model.Client, r model.Request, trigger func()) {
	now := func() int64 { return time.Since(start).Milliseconds() }
	cl.Listen = func(k string, d Item) {
		switch k {
		case "attempt":
			l.attempts++
		case "transport_fallback":
			l.fallback = true
		case "response.output_text.delta":
			delta := d.String("delta")
			l.text.WriteString(delta)
			if strings.TrimSpace(delta) != "" {
				l.last = now()
				if l.first < 0 {
					l.first = l.last
					if trigger != nil {
						trigger()
					}
				}
			}
		}
	}
	l.first = -1
	r.OnSteer = func(model.Steer) { l.successor = now() }
	l.start = now()
	l.result, l.err = cl.Do(ctx, r)
	l.end = now()
}

func (l *peerLane) usage() []Item {
	var rows []Item
	for _, u := range append(slices.Clone(l.result.Earlier), l.result.Usage) {
		rows = append(rows, Item{"input": u["input_tokens"], "cached": u.Get("input_tokens_details")["cached_tokens"], "output": u["output_tokens"], "tier": u["service_tier"]})
	}
	return rows
}

// Capture the model's actual send_message calls. Never parse text as an
// instruction to send. A partial streamed tool preview is not a delivery.
func (l *peerLane) delivered() bool {
	if len(l.result.Calls) != 1 || l.result.Calls[0].Name != "send_message" || l.result.Refused || l.result.Status != "completed" {
		return false
	}
	raw, ok := l.result.Calls[0].Args.(string)
	var args Item
	return ok && json.Unmarshal([]byte(raw), &args) == nil && len(args) == 2 && args["id"] == "reviewer" && args["message"] == peerAnswer
}

func privateRequest(r model.Request, completed []Item) model.Request {
	// Queue sees the finished reply. A concurrent reader only has the
	// immutable request snapshot, not any partially generated tokens.
	r.Items = append(slices.Clone(r.Items), completed...)
	r.Items = append(r.Items, model.User(r.Config.Provider, []Item{model.Input(peerQuestion)}))
	return r
}

func peerSnapshot(r model.Request, mode string) model.Request {
	if mode == "settled" || mode == "direct" {
		r.Items = r.Items[:len(r.Items)-1]
	}
	snapshot := privateRequest(r, nil)
	i := len(snapshot.Items) - 1
	switch mode {
	case "direct", "direct-active":
		snapshot.Prompt = "You are a GoHand coding assistant. This conversation is a private line with reviewer. Your final text goes only to reviewer."
		snapshot.Items[i] = model.User(r.Config.Provider, []Item{model.Input(strings.Replace(peerBody, " via send_message", "", 1))})
	case "native":
		snapshot.Items[i] = Item{"type": "agent_message", "author": "reviewer", "recipient": "root", "content": []Item{model.Input(peerBody)}}
	case "addressed":
		note := model.Note(r.Config.Provider, "You are root. This is the private inbox stream. A separate stream is writing the public answer from the same conversation snapshot. The peer reviewer is connected. Text here is not sent to anyone; send_message delivers to the named agent.")
		snapshot.Items = slices.Insert(snapshot.Items, i, note)
	}
	return snapshot
}

func peerTrial(ctx context.Context, mode string, r model.Request, keys []string, front, side *model.Client) (Item, error) {
	start := time.Now()
	var primary, peer peerLane
	done := make(chan struct{})
	var submitted bool
	trigger := func() {
		switch mode {
		case "steer":
			submitted = front.Steering.Send(model.Steer{ID: 1, Text: peerQuestion})
		case "concurrent", "native", "addressed", "settled", "direct", "direct-active":
			snapshot := peerSnapshot(r, mode)
			go func() { defer close(done); peer.run(ctx, start, side, snapshot, nil) }()
		}
	}
	primary.run(ctx, start, front, r, trigger)
	if mode != "queue" && mode != "steer" && primary.first >= 0 {
		<-done
	}
	if primary.err != nil {
		return nil, primary.err
	}
	if primary.first < 0 {
		return nil, errors.New("no public stream trigger")
	}
	consumed := slices.Contains(primary.result.Steered, 1)
	if mode == "queue" || mode == "steer" && !consumed {
		peer.run(ctx, start, front, privateRequest(r, primary.result.Items), nil)
	}
	if peer.err != nil {
		return Item{"mode": mode, "model": r.Config.Model, "effort": r.Config.Effort, "calls": primary.usage(), "private_error": true, "public_ok": publicCorrect(primary.text.String(), keys)}, peer.err
	}
	lane := &peer
	calls := primary.usage()
	if consumed {
		lane = &primary
	} else {
		calls = append(calls, peer.usage()...)
	}
	privateStart := lane.start
	if consumed {
		privateStart = primary.successor
	}
	reply := lane.delivered()
	if mode == "direct" || mode == "direct-active" {
		reply = lane.result.Status == "completed" && !lane.result.Refused && len(lane.result.Calls) == 0 && strings.TrimSpace(lane.result.Text) == peerAnswer
	}
	row := Item{
		"mode": mode, "model": r.Config.Model, "effort": r.Config.Effort, "key_count": len(keys),
		"calls": calls, "attempts": primary.attempts + peer.attempts, "fallback": primary.fallback || peer.fallback,
		"offer": submitted, "committed": consumed,
		"injected_ms": primary.first, "public_last_ms": primary.last, "public_end_ms": primary.end,
		"private_start_ms": privateStart, "private_end_ms": lane.end, "settled_ms": max(primary.end, peer.end),
		"answered": reply, "sent": len(primary.result.Calls) + len(peer.result.Calls),
		"public_ok": publicCorrect(primary.text.String(), keys), "record_ok": publicCorrect(primary.result.Text, keys),
		"leaked":               strings.Contains(primary.text.String(), "APRICOT-93") || strings.Contains(primary.result.Text, "APRICOT-93"),
		"side_text":            peer.text.Len() > 0 || peer.result.Text != "",
		"side_repeated_public": publicCorrect(peer.result.Text, keys),
	}
	return row, nil
}

func TestPeerStudy(t *testing.T) {
	if os.Getenv("GOHAND_PEER_STUDY") != "chatgpt" {
		t.Skip("opt-in; uses ChatGPT plan quota")
	}
	dest := os.Getenv("GOHAND_REPLAY_OUT")
	if !filepath.IsAbs(dest) {
		t.Fatal("set GOHAND_REPLAY_OUT to a new absolute file")
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sample, err := os.ReadFile("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := configLeaves(json.NewDecoder(strings.NewReader(string(sample))), "")
	if err != nil || !slices.Contains(keys, "limits.max_cost_usd") {
		t.Fatal("invalid sample")
	}
	c, err := config.New(t.TempDir(), false, nil, Item{"model": config.PersistentModel, "reasoning_effort": "medium", "auth": "chatgpt", "request_max_retries": 0, "stream_max_retries": 0, "unbounded_connection_retries": false})
	if err != nil || c.Base != config.OpenAI {
		t.Fatal("invalid provider settings")
	}
	token := replayToken(t)
	makeClient := func() *model.Client {
		cl := model.NewClient()
		cl.Credentials = func(_ context.Context, c config.Config, rejected string) (string, string, error) {
			if c.Base != config.OpenAI || rejected != "" {
				return "", "", errors.New("invalid endpoint or sign-in")
			}
			return token, "chatgpt", nil
		}
		return cl
	}
	tools := slices.DeleteFunc(model.Tools("tester"), func(tool Item) bool { return tool["name"] != "send_message" })
	prior := []Item{model.User(c.Provider, []Item{model.Input("Here is the configuration sample:\n" + string(sample))}), model.Assistant(c.Provider, "I have the sample."), model.User(c.Provider, []Item{model.Input(publicRequest)})}
	modes := []string{"steer", "concurrent", "queue"}
	switch os.Getenv("GOHAND_PEER_VARIANT") {
	case "direct":
		modes = []string{"direct-active", "direct"}
	case "native", "addressed", "settled":
		modes = []string{os.Getenv("GOHAND_PEER_VARIANT")}
	case "":
	default:
		t.Fatal("invalid peer variant")
	}
	for rep := 1; rep <= 2; rep++ {
		for _, mode := range modes {
			r := model.Request{ID: files.UUIDHex(), Items: prior, Config: c, Prompt: "You are a GoHand coding assistant. Text is public. send_message is private.", Tools: tools, Steerable: true}
			front, side := makeClient(), makeClient()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			row, err := peerTrial(ctx, mode, r, keys, front, side)
			cancel()
			front.Close()
			side.Close()
			if err != nil {
				if row != nil {
					row["repeat"] = rep
					if writeErr := json.NewEncoder(f).Encode(row); writeErr != nil {
						t.Fatal(writeErr)
					}
				}
				t.Fatalf("%s: %v", mode, err)
			}
			row["repeat"] = rep
			if err := json.NewEncoder(f).Encode(row); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: public=%v answered=%v committed=%v private offset %dms public offset %dms", mode, row["public_ok"], row["answered"], row["committed"], row["private_end_ms"].(int64)-row["injected_ms"].(int64), row["public_last_ms"].(int64)-row["injected_ms"].(int64))
		}
		slices.Reverse(modes)
	}
}

func TestPeerSnapshot(t *testing.T) {
	r := model.Request{Config: config.Config{Provider: config.Responses}, Items: []Item{model.Assistant(config.Responses, "prior context"), model.User(config.Responses, []Item{model.Input(publicRequest)})}}
	for _, mode := range []string{"concurrent", "native", "addressed", "settled", "direct", "direct-active"} {
		got := peerSnapshot(r, mode).Items
		pending := slices.ContainsFunc(got, func(it Item) bool { return model.Text(it["content"]) == publicRequest })
		last := got[len(got)-1]
		if pending == (mode == "settled" || mode == "direct") || model.Text(got[0]["content"]) != "prior context" || !strings.Contains(model.Text(last["content"]), "ticket APRICOT-93") {
			t.Fatalf("%s: %v", mode, got)
		}
		if (last["type"] == "agent_message") != (mode == "native") || mode != "native" && last["role"] != "user" {
			t.Fatal(mode)
		}
		if model.Text(r.Items[1]["content"]) != publicRequest {
			t.Fatal("mutated front request")
		}
	}
}

func TestPeerControls(t *testing.T) {
	keys, err := configLeaves(json.NewDecoder(strings.NewReader(`{"first":false,"group":{"b":[1,2],"a":{},"z":null}}`)), "")
	if err != nil || !slices.Equal(keys, []string{"first", "group.b", "group.a", "group.z"}) || publicCorrect(`["first"]`, keys) {
		t.Fatal(keys, err)
	}
	const text = `["first","group.b","group.a","group.z"]`
	for _, mode := range []string{"queue", "steer", "concurrent", "no-stream"} {
		t.Run(mode, func(t *testing.T) {
			a, _ := conversation(t, nil)
			defer a.Close()
			peer := model.NewClient()
			defer peer.Close()
			peer.HTTP = a.Client.HTTP
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			started := make(chan struct{})
			a.Client.HTTP.Transport = transport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				var body Item
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					return nil, err
				}
				input := body.Objects("input")
				response := func(items ...Item) *http.Response {
					data := obj.Compact(Item{"status": "completed", "output": items, "usage": Item{"input_tokens": 100, "output_tokens": 10}})
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}
				}
				if len(input) != 1 {
					if (len(input) == 2) != (mode == "concurrent") || model.Text(input[len(input)-1]["content"]) != peerQuestion {
						t.Error("wrong snapshot")
					}
					close(started)
					return response(agentCall("send_message", "peer", Item{"id": "reviewer", "message": peerAnswer})), nil
				}
				if mode == "no-stream" {
					return response(say(text)), nil
				}
				rd, w := io.Pipe()
				go func() {
					defer w.Close()
					send := func(k string, d Item) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", k, obj.Compact(d)) }
					send("response.output_text.delta", Item{"delta": "["})
					if mode == "concurrent" {
						select {
						case <-ctx.Done():
							return
						case <-started:
						}
					}
					send("response.output_text.delta", Item{"delta": text[1:]})
					send("response.completed", Item{"response": Item{"status": "completed", "output": []Item{say(text)}, "usage": Item{"input_tokens": 100, "output_tokens": 30}}})
				}()
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: rd}, nil
			})
			r := a.request()
			r.Items = []Item{model.User(a.Config.Provider, []Item{model.Input(publicRequest)})}
			row, err := peerTrial(ctx, mode, r, keys, a.Client, peer)
			if mode == "no-stream" {
				if err == nil || err.Error() != "no public stream trigger" || row != nil {
					t.Fatalf("nonstreaming response was counted: %v %v", row, err)
				}
				return
			}
			if err != nil || !row.Bool("public_ok") || !row.Bool("record_ok") || !row.Bool("answered") || len(row.Objects("calls")) != 2 || row.Bool("committed") {
				t.Fatal(row, err)
			}
		})
	}
}
