package model

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"gohand/internal/config"
)

//go:embed bash.json
var bashData []byte

//go:embed agents.json
var agentData []byte
var agentTools []Item

//go:embed clock.json
var clockData []byte
var bashTool, clock Item

func init() {
	if err := json.Unmarshal(agentData, &agentTools); err != nil {
		panic(err)
	}
	if err := json.Unmarshal(bashData, &bashTool); err != nil {
		panic(err)
	}
	if err := json.Unmarshal(clockData, &clock); err != nil {
		panic(err)
	}
}

const MaxParallelCommands = 8

func Tools(user string) []Item {
	bash := bashTool.With(Item{"description": strings.ReplaceAll(bashTool.String("description"), "{user}", user)})
	// Use the Bash argument schema without repeating its long writing guide.
	params := bash.Get("parameters")
	props := params.Get("properties")
	command := params.With(Item{"properties": props.With(Item{"description": Item{"type": "string"}})})
	parallel := Item{
		"type": "function", "name": "parallel",
		"description": "Run independent bash commands concurrently in the same working directory. Use bash's description guidelines. Results return together in input order. Use separate bash calls for dependencies or conflicting writes.",
		"parameters": Item{
			"type": "object", "additionalProperties": false, "required": []string{"commands"},
			"properties": Item{"commands": Item{
				"type": "array", "minItems": 2, "maxItems": MaxParallelCommands, "items": command,
			}},
		},
	}
	return append([]Item{bash, parallel}, agentTools...)
}

func UTC(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") }

type Request struct {
	Config           config.Config
	ID, Prompt, Home string
	Tools, Items     []Item
	Deadline         time.Time
	PersistentPrefix bool
	Steerable        bool
	OnSteer          func(Steer) // successor started, not just accepted
	OnSteerFailed    func(int)   // explicitly rejected, safe to retract
}

func (r Request) keepPersistentPrefix(plan bool) bool {
	if r.Config.Persistent() {
		return true
	}
	return plan && r.PersistentPrefix && r.Config.Cache && len(r.Tools) > 0 && r.Config.SupportsPersistent()
}

func (r Request) Body(plan, skipOptions bool) Item {
	if r.Config.Provider == config.Chat {
		return r.chat(skipOptions)
	}
	body, reminder := r.responses(plan)
	body["input"] = Outgoing(r.Config.Provider, r.Home, body.Objects("input"))
	if reminder != "" {
		body["input"] = append(body.Objects("input"), Note(r.Config.Provider, reminder))
	}
	return body
}

// Normalize both the full input and a completed response the same way. The
// raw output from OpenAI has IDs and other fields we don't send back.
func (r Request) responseInput(plan bool) []Item {
	c := r.Config
	keepPhase := r.keepPersistentPrefix(plan)
	items := make([]Item, 0, len(r.Items)+1)
	// Keep snapshot references compact until the transport selects the sent range.
	for _, it := range r.Items {
		switch it.String("type") {
		case "reasoning_deadline", "current_time_reminder", "clock_call", "clock_call_output":
			if !c.Persistent() || plan {
				continue
			}
		case "reasoning", "function_call", "message":
			if it.String("type") == "reasoning" && it.String("encrypted_content") == "" {
				continue
			}
			if keepPhase {
				it = it.Without("id", "channel")
			} else {
				it = it.Without("id", "channel", "phase")
			}
		}
		items = append(items, it)
	}
	return items
}

// The ChatGPT clock is request-local, not part of the conversation history.
func (r Request) responses(plan bool) (Item, string) {
	c := r.Config
	var reminder string
	effort := c.Effort
	if effort == "" {
		effort = "medium"
	}
	reasoning := Item{"effort": effort}
	tools := slices.Clone(r.Tools)
	if tools == nil {
		tools = []Item{}
	}
	if c.Persistent() {
		if plan {
			reasoning = Item{"effort": "disabled"}
			tools = append(tools, clock)
			now := time.Now()
			if r.Deadline.IsZero() {
				r.Deadline = now.Add(24 * time.Hour)
			}
			reminder = "<persistent_mode>Work independently until the task is complete. Check your assumptions, try alternatives if needed, and verify the result before finishing. Use the available time when it helps. Finish early when the goal is met.</persistent_mode>\nThe task deadline is " + UTC(r.Deadline) + ".\n<current_time_reminder>It is " + UTC(now) + ".</current_time_reminder>"
		} else {
			reasoning = Item{"experimental": Item{"persistent": Item{"deadline": "24h"}}}
			tools = append(tools, Item{"type": "clock"})
		}
	}
	body := Item{"model": c.Model, "instructions": r.Prompt, "input": r.responseInput(plan), "tools": tools, "parallel_tool_calls": c.Parallel, "reasoning": reasoning, "store": false, "include": []string{"reasoning.encrypted_content"}, "stream": c.Stream || plan}
	if !c.Persistent() && r.keepPersistentPrefix(plan) {
		allowed := make([]Item, 0, len(tools))
		for _, tool := range tools {
			allowed = append(allowed, tool.Pick("type", "name"))
		}
		body["tools"] = append(tools, clock)
		body["tool_choice"] = Item{"type": "allowed_tools", "mode": "auto", "tools": allowed}
	}
	if c.Summary != "" {
		reasoning["summary"] = c.Summary
	}
	if c.Cache {
		body["prompt_cache_key"] = r.ID
	}
	if c.MaxOutput > 0 && !plan {
		body["max_output_tokens"] = c.MaxOutput
	}
	if tier := c.Tier; tier != "" {
		// OpenAI accepts priority for Fast. ChatGPT sign-in rejects the
		// newer fast spelling. Keep saved preferences and custom APIs intact.
		if tier == "fast" && (plan || host(c.Base) == "api.openai.com") {
			tier = "priority"
		}
		body["service_tier"] = tier
	}
	return body, reminder
}

func host(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func Router(c config.Config) bool { return host(c.Base) == "openrouter.ai" }

var interleaved = regexp.MustCompile(`^(deepseek-|kimi-|glm-|minimax-|qwen)`)
var fill = regexp.MustCompile(`^(deepseek-(reasoner|r\d|v[4-9])|kimi-k[2-9]|glm-)`)
var gpt = regexp.MustCompile(`^(o1|o3|o4|gpt-[56])`)

// SendsChatReasoning also lets the agent check whether an incomplete reply
// can actually be continued, before appending it to the transcript.
func SendsChatReasoning(c config.Config, groups ...[]Item) bool {
	switch fmt.Sprint(c.SendReasoning) {
	case "false", "off", "never":
		return false
	case "true", "on", "always":
		return true
	}
	if Router(c) || interleaved.MatchString(strings.ToLower(config.BaseModel(c.Model))) {
		return true
	}
	for _, items := range groups {
		for _, it := range items {
			if len(it.Objects("reasoning_details")) != 0 {
				return true
			}
		}
	}
	return false
}

func (r Request) chat(skipOptions bool) Item {
	c := r.Config
	router := Router(c)
	slug := strings.ToLower(config.BaseModel(c.Model))
	send := SendsChatReasoning(c, r.Items)
	messages := []Item{{"role": "system", "content": r.Prompt}}
	for _, it := range Outgoing(c.Provider, r.Home, r.Items) {
		m := maps.Clone(it)
		if blocks := m.Objects("content"); blocks != nil {
			parts := make([]Item, len(blocks))
			for j, p := range blocks {
				parts[j] = chatBlock(p)
			}
			m["content"] = parts
		}
		switch m.String("role") {
		case "assistant":
			if !send {
				m = m.Without("reasoning_content", "reasoning", "reasoning_details")
			}
			calls := len(m.Objects("tool_calls")) > 0
			if Text(m["content"]) == "" && !calls && m.String("reasoning_content") == "" && m.String("reasoning") == "" && len(m.Objects("reasoning_details")) == 0 {
				continue
			}
			if m["content"] == nil {
				m["content"] = ""
			}
			if send && calls && fill.MatchString(slug) && m["reasoning_content"] == nil {
				m["reasoning_content"] = m.String("reasoning")
			}
		case "tool":
			m["content"] = Text(m["content"])
		}
		messages = append(messages, m)
	}
	if router && (strings.Contains(c.Model, "anthropic/") || strings.HasPrefix(slug, "claude-")) {
		for _, i := range []int{0, len(messages) - 1} {
			m := messages[i]
			parts := slices.Clone(m.Objects("content"))
			if s := m.String("content"); s != "" {
				parts = []Item{{"type": "text", "text": s}}
			}
			if n := len(parts); n > 0 && parts[n-1]["cache_control"] == nil {
				parts[n-1] = parts[n-1].With(Item{"cache_control": Item{"type": "ephemeral"}})
				m["content"] = parts
			}
		}
	}
	tools := make([]Item, 0, len(r.Tools))
	for _, tool := range r.Tools {
		tools = append(tools, Item{"type": "function", "function": tool.Pick("name", "description", "parameters")})
	}
	body := Item{"model": c.Model, "messages": messages, "tools": tools, "stream": c.Stream}
	if c.Stream && !skipOptions {
		body["stream_options"] = Item{"include_usage": true}
	}
	if c.MaxOutput > 0 {
		key := "max_tokens"
		if gpt.MatchString(slug) {
			key = "max_completion_tokens"
		}
		body[key] = c.MaxOutput
	}
	if c.Effort != "" {
		if router {
			body["reasoning"] = Item{"effort": c.Effort}
		} else if gpt.MatchString(slug) || strings.HasPrefix(slug, "gemini-") || strings.HasPrefix(slug, "qwen") {
			body["reasoning_effort"] = c.Effort
		}
	}
	return body.With(c.Extra)
}

func chatBlock(p Item) Item {
	cache := p.Pick("cache_control")
	switch p.String("type") {
	case "input_text", "output_text":
		return cache.With(Item{"type": "text", "text": p.String("text")})
	case "image_url", "image", "input_image":
		if p.String("type") == "image_url" && p.Get("image_url").String("url") != "" {
			return p
		}
		if u := imageURL(p); u != "" {
			return imagePart(config.Chat, p, u)
		}
		return cache.With(Item{"type": "text", "text": "[harness] image not sent: missing or invalid image URL or source."})
	}
	return p
}
