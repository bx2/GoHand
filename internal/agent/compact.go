// Context compaction adapts the pi-mono policy. Only old items
// become text; the retained suffix never goes through a lossy conversion.
package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

const summaryPrefix = "The conversation history before this point was compacted into the following summary:\n\n<summary>\n"
const summarySuffix = "\n</summary>"

func chars(v any) int {
	n := 0
	switch v := v.(type) {
	case string:
		return utf8.RuneCountInString(v)
	case []Item:
		for _, i := range v {
			n += chars(i)
		}
	case []any:
		for _, i := range v {
			n += chars(i)
		}
	case []string:
		for _, s := range v {
			n += chars(s)
		}
	default:
		it := obj.As(v)
		switch it.String("type") {
		case "image", "input_image", "image_url":
			return 4800
		}
		for k, x := range it {
			switch k {
			case "id", "signature", "encrypted_content", "thought_signature":
				continue
			}
			n += chars(x)
		}
	}
	return n
}

func estimate(v any) int { return (chars(v) + 3) / 4 }
func (a *Agent) signature() string {
	return fingerprint([]any{a.Config.Model, a.Config.Provider, a.prompt, a.tools})
}

func (a *Agent) tokens() int {
	m := a.Session.State
	// An external window check may supply a different slice. Only trust
	// cached digests for the just-persisted transcript, never arbitrary input.
	if len(a.items) == a.saved && m.Context > 0 && m.Prefix != "" && m.Count == a.encoded.count && m.Prefix == a.encoded.prefix && m.Request == a.signature() {
		return m.Context + estimate(a.items[m.Count:])
	}
	return a.contextTokens(a.items)
}

func (a *Agent) contextTokens(items []Item) int {
	m := a.Session.State
	if m.Context > 0 && m.Count >= 0 && m.Count <= len(items) && m.Prefix == fingerprint(items[:m.Count]) && m.Request == a.signature() {
		return m.Context + estimate(items[m.Count:])
	}
	return estimate(a.prompt) + estimate(a.tools) + estimate(items)
}

// Check the active transcript under the writer lock. Do not silently run a
// paid summary, accept an offline edit or truncate history on a shortcut.
func (a *Agent) checkWindow(previous int, next config.Config) error {
	if next.Window <= 0 || previous > 0 && next.Window >= previous {
		return nil
	}
	items := a.items
	raw, err := os.ReadFile(a.Session.File(session.TranscriptFile))
	if err != nil && !(errors.Is(err, os.ErrNotExist) && a.Session.State.Hash == "") {
		return err
	}
	edited := err == nil && sum(raw) != a.hash
	if edited {
		items, err = parse(raw)
		if err != nil {
			return fmt.Errorf("transcript.json: %w", err)
		}
	}
	used := a.contextTokens(items)
	// The last measured input is a useful floor across a model change,
	// but becomes stale after an edit, rewind or manual compaction.
	if !edited && !a.Session.State.Pending {
		used = max(used, a.Session.State.Context)
	}
	_, _, reserve, _ := next.Budgets()
	if used > next.Window-reserve {
		return fmt.Errorf("%s tokens won't fit: about %s in use + %s reserved for the reply. Run /compact or /trim first or keep the larger window.", Number(next.Window), Number(used), Number(reserve))
	}
	return nil
}

func userStart(it Item) bool {
	text := model.Text(it["content"])
	return it.String("role") == "user" && !strings.HasPrefix(text, "[harness]") && !strings.HasPrefix(text, summaryPrefix)
}

func assistant(it Item) bool {
	return it.String("role") == "assistant" || it.String("type") == "reasoning" || it.String("type") == "function_call"
}

type plan struct {
	previous              string
	history, prefix, kept []Item
}

func prepare(items []Item, keep int) *plan {
	if len(items) == 0 {
		return nil
	}
	p := &plan{}
	first := model.Text(items[0]["content"])
	start := 0
	if strings.HasPrefix(first, summaryPrefix) && strings.HasSuffix(first, summarySuffix) {
		start = 1
		p.previous = strings.TrimSuffix(strings.TrimPrefix(first, summaryPrefix), summarySuffix)
	}
	target := len(items)
	for n := 0; target > start; {
		target--
		n += estimate(items[target])
		if n >= keep {
			break
		}
	}
	// A boundary can never split an assistant output or strand a tool result.
	pending := map[string]bool{}
	cut := start
	turn := start
	for i, it := range items {
		result := model.AnswerID(it)
		if i > start && i <= target && len(pending) == 0 && result == "" && (userStart(it) || assistant(it) && !assistant(items[i-1])) {
			cut = i
		}
		if userStart(it) && i <= target && i >= start {
			turn = i
		}
		for _, call := range model.Calls(it) {
			pending[call.ID] = true
		}
		delete(pending, result)
	}
	if len(pending) > 0 || cut <= start {
		return nil
	}
	p.kept = items[cut:]
	p.history = items[start:cut]
	if !userStart(items[cut]) && turn < cut {
		p.prefix = items[turn:cut]
		p.history = items[start:turn]
	}
	return p
}

func serialize(items []Item, provider string) string {
	if provider == config.Chat {
		items = model.Convert(items, config.Responses)
	}
	var lines []string
	for _, it := range items {
		switch it.String("type") {
		case "reasoning":
			continue
		case "function_call":
			args := it.String("arguments")
			if args == "" {
				args = "{}"
			}
			lines = append(lines, "[Assistant tool call]: "+it.String("name")+"("+args+")")
		case "function_call_output":
			text := model.Text(it["output"])
			if n := utf8.RuneCountInString(text); n > 2000 {
				text = obj.Clip(text, 2000) + fmt.Sprintf("\n[... %d more characters truncated]", n-2000)
			}
			lines = append(lines, "[Tool result]: "+text)
		default:
			if text := model.Text(it["content"]); text != "" {
				role := it.String("role")
				if role == "" {
					role = "user"
				}
				lines = append(lines, "["+strings.ToUpper(role[:1])+role[1:]+"]: "+text)
			}
		}
	}
	return strings.Join(lines, "\n\n")
}

// The owner renders the input before starting any concurrent request. Neither
// the editable transcript nor its nested provider maps cross that boundary.
type summaryPart struct {
	text  string
	split bool
}

func summaryInput(provider string, items []Item, previous string, split bool) summaryPart {
	text := "<conversation>\n" + serialize(items, provider) + "\n</conversation>\n\n"
	if previous != "" {
		text += "<previous-summary>\n" + previous + "\n</previous-summary>\n\n"
	}
	if split {
		text += prompts["split"]
	} else {
		text += prompts["format"]
	}
	return summaryPart{text, split}
}

func (p *plan) inputs(provider string) []summaryPart {
	var parts []summaryPart
	if len(p.history) > 0 || p.previous != "" {
		parts = append(parts, summaryInput(provider, p.history, p.previous, false))
	}
	if len(p.prefix) > 0 {
		parts = append(parts, summaryInput(provider, p.prefix, "", true))
	}
	return parts
}

func (a *Agent) runSummary(ctx context.Context, parts []summaryPart, charge func(Item)) (string, error) {
	var replies []string
	for _, part := range parts {
		if stop := a.costStop(); stop != "" {
			return "", fmt.Errorf("session cost limit: %s", stop)
		}
		reply, err := a.summaryReply(ctx, part, charge)
		if err != nil {
			return "", err
		}
		replies = append(replies, reply)
	}
	if len(replies) == 0 {
		return "", errors.New("the summary would not reduce the context")
	}
	return strings.Join(replies, "\n\n"), nil
}

func (a *Agent) summaryReply(ctx context.Context, part summaryPart, charge func(Item)) (string, error) {
	c := a.Config
	input := []Item{model.User(c.Provider, []Item{model.Input(part.text)})}
	if c.MaxOutput <= 0 {
		c.MaxOutput = 16384
	}
	if c.Window > 0 {
		c.MaxOutput = min(c.MaxOutput, c.Window-estimate(input)-estimate(prompts["summary"])-1024)
	}
	if c.MaxOutput < 256 {
		return "", errors.New("not enough context space to generate a summary")
	}
	c.Extra = c.Extra.Without("tools", "tool_choice", "parallel_tool_calls", "messages", "input", "system", "instructions", "max_tokens", "max_completion_tokens", "max_output_tokens", "response_format", "text")
	c.Parallel = true
	if c.Persistent() {
		c.Effort = "low"
	}
	r, err := a.generate(ctx, model.Request{Config: c, ID: a.Session.CacheID, Home: a.Session.Path, Prompt: prompts["summary"], Items: input})
	if err != nil {
		return "", err
	}
	charge(r.Usage)
	reply := strings.TrimSpace(r.Text)
	if r.Status != "completed" || r.Refused || len(r.Calls) > 0 || reply == "" {
		return "", errors.New("the summary was empty, incomplete, refused, or contained tool calls")
	}
	if part.split {
		reply = "## Current Task (Early Messages)\n" + reply
	}
	return reply, nil
}

// Trim shortens long older tool results in place. No model call is made and
// the retained recent suffix is never modified.
func (a *Agent) Trim(ctx context.Context) error {
	return a.withWriter(func() error {
		a.reload("between turns")
		a.trimOlder(ctx, "manual")
		return a.save("idle")
	})
}

const trimNote = "\n[... %d more characters trimmed ...]\n"

// shortenOutput keeps a 2,000-character budget across both ends so evidence
// near either edge of an old result survives, mirroring serialize's clip.
func shortenOutput(text string) (string, bool) {
	n := utf8.RuneCountInString(text)
	if n <= 2100 {
		return text, false
	}
	short := obj.Truncate(text, 2000, fmt.Sprintf(trimNote, n-2000))
	return short, utf8.RuneCountInString(short) < n
}

// trimToolOutputs replaces plain-text results older than the retained suffix.
func trimToolOutputs(items []Item, p *plan) ([]Item, int) {
	end := len(items) - len(p.kept)
	out := slices.Clone(items)
	n := 0
	for i := range out[:end] {
		it := out[i]
		key := ""
		switch {
		case it.String("type") == "function_call_output":
			key = "output"
		case it.String("role") == "tool":
			key = "content"
		default:
			continue
		}
		text, ok := it[key].(string)
		if !ok {
			continue
		}
		if short, changed := shortenOutput(text); changed {
			out[i] = it.With(Item{key: short})
			n++
		}
	}
	return out, n
}

// trimOlder applies a local reduction without spending tokens. Automatic
// callers fall through to summarizing when nothing meaningful changes.
func (a *Agent) trimOlder(ctx context.Context, reason string) bool {
	enabled, _, _, keep := a.Config.Budgets()
	fail := func(msg string) bool {
		a.event("compaction_failed", Item{"error": msg, "method": "trim"})
		return false
	}
	p := prepare(a.items, keep)
	if p == nil {
		if reason == "manual" {
			return fail("no older messages to trim safely while keeping the most recent " + Number(keep) + " tokens")
		}
		return false
	}
	items, trimmed := trimToolOutputs(a.items, p)
	if trimmed == 0 {
		if reason == "manual" {
			return fail("no long tool results outside the most recent " + Number(keep) + " tokens")
		}
		return false
	}
	before, hash := a.tokens(), a.hash
	a.notify("compaction_start", Item{"tokens_before": before, "reason": reason, "method": "trim"})
	return a.commitContext(ctx, before, hash, items, Item{"reason": reason, "method": "trim", "trimmed_results": trimmed, "fallback": reason != "manual" && !enabled}, "trimming", "trimming older tool results would not reduce the context")
}

// Publish a compaction or trim result behind one writer. The pre-edit
// transcript is archived first; the retained suffix rides along untouched.
func (a *Agent) commitContext(ctx context.Context, before int, hash string, replacement []Item, ev Item, verb, tooBig string) bool {
	fail := func(msg string) bool {
		fields := ev.Pick("method")
		fields["error"] = msg
		a.event("compaction_failed", fields)
		return false
	}
	if estimate(replacement) >= estimate(a.items) {
		return fail(tooBig)
	}
	if ctx.Err() != nil {
		return fail("cancelled")
	}
	a.reload("before the call")
	if hash != a.hash {
		return fail(fmt.Sprintf("the transcript changed while %s; kept the edit", verb))
	}
	dir := a.Session.File("log/outputs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fail(err.Error())
	}
	archive := fmt.Sprintf("%s/compaction-%04d-%s.json", dir, a.Session.State.Turn, files.ID(4))
	if err := files.WriteJSON(archive, Item{"items": a.items}); err != nil {
		return fail(err.Error())
	}
	n := len(a.items)
	a.items = slices.Clone(replacement)
	a.Session.State.Prefix = ""
	a.Estimate = a.tokens()
	a.Session.State.Pending = true
	if err := a.save(a.Session.Status); err != nil {
		a.issue = err
		return false
	}
	a.event("compaction", ev.With(Item{"tokens_before": before, "estimated_tokens_after": a.Estimate, "old_items": n, "new_items": len(replacement), "archive": archive}))
	return true
}

func (a *Agent) Compact(ctx context.Context) error {
	return a.withWriter(func() error {
		a.reload("between turns")
		a.compact(ctx, "manual")
		return a.save("idle")
	})
}

func (a *Agent) compactionLimit() int {
	enabled, limit, reserve, _ := a.Config.Budgets()
	if !enabled {
		limit = 0
	}
	if w := a.Config.Window; w > 0 {
		cap := max(1, w-reserve)
		if limit == 0 || limit > cap {
			limit = cap
		}
	}
	return limit
}

func (a *Agent) compact(ctx context.Context, reason string) bool {
	enabled, _, _, keep := a.Config.Budgets()
	limit := a.compactionLimit()
	if reason == "" && limit == 0 {
		return false
	}
	before := a.tokens()
	if reason == "" {
		if before <= limit {
			return false
		}
		reason = "threshold"
		if !enabled {
			reason = "fallback"
		}
	}
	// Trimming is free and lossless beyond the retained ends. Only reach
	// for the model when it cannot make enough room on its own.
	if reason != "manual" {
		if a.trimOlder(ctx, reason) && reason != "overflow" && a.tokens() <= limit {
			return true
		}
	}
	fail := func(msg string) bool { a.event("compaction_failed", Item{"error": msg}); return false }
	p := prepare(a.items, keep)
	if p == nil {
		if reason == "manual" {
			return fail("no older messages to summarize safely while keeping the most recent " + Number(keep) + " tokens")
		}
		return false
	}
	a.notify("compaction_start", Item{"tokens_before": a.tokens(), "reason": reason, "method": "summary"})
	a.compacting = true
	defer func() { a.compacting = false }()
	hash := a.hash
	summary, err := a.runSummary(ctx, p.inputs(a.Config.Provider), func(u Item) { a.account(u, "compaction") })
	if err != nil {
		return fail(err.Error())
	}
	return a.applySummary(ctx, hash, reason, summary, len(a.items)-len(p.kept))
}

func (a *Agent) applySummary(ctx context.Context, hash, reason, summary string, cut int) bool {
	replacement := []Item{model.User(a.Config.Provider, []Item{model.Input(summaryPrefix + summary + summarySuffix)})}
	if a.Config.Persistent() {
		for i := len(a.items) - 1; i >= 0; i-- {
			if a.items[i].String("type") == "reasoning_deadline" {
				if i < cut {
					replacement = append(replacement, a.items[i])
				}
				break
			}
		}
	}
	replacement = append(replacement, a.items[cut:]...)
	on, _, _, _ := a.Config.Budgets()
	return a.commitContext(ctx, a.tokens(), hash, replacement, Item{"reason": reason, "method": "summary", "fallback": reason != "manual" && !on}, "summarizing", "the summary would not reduce the context")
}
