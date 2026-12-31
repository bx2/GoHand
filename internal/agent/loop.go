package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gohand/internal/anchors"
	"gohand/internal/auth"
	"gohand/internal/model"
	"gohand/internal/obj"
)

func Number(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (a *Agent) status() string {
	m := a.Session.State
	cost, window := "", ""
	if m.Known {
		cost = fmt.Sprintf(" | $%.2f", m.Cost)
	}
	if a.Config.Window > 0 {
		window = " / " + Number(a.Config.Window)
	}
	cached := Number(m.Cached)
	if m.MissingCache {
		cached = "unknown"
	}
	now := time.Now()
	return fmt.Sprintf("[harness] turn %d | context %s%s tokens | total in %s (cached %s) out %s%s | %.1f min elapsed | %s", m.Turn, Number(m.Context), window, Number(m.Input), cached, Number(m.Output), cost, now.Sub(a.Session.Created).Minutes(), now.Format(time.RFC3339))
}

// An explicit zero is a measurement. Missing, null or malformed usage
// must not become a free call just because the model has a known price.
func tokenCount(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		if n >= 0 {
			return n, true
		}
	case float64:
		if n >= 0 && n < math.MaxInt && math.Trunc(n) == n {
			return int(n), true
		}
	}
	return 0, false
}

func (a *Agent) account(u Item, purpose string) {
	m := &a.Session.State
	in, hasInput := tokenCount(u["input_tokens"])
	out, hasOutput := tokenCount(u["output_tokens"])
	missing := !hasInput || !hasOutput
	details := u.Get("input_tokens_details")
	cached, reported := tokenCount(details["cached_tokens"])
	if !hasInput || cached > in {
		cached, reported = 0, false
	}
	written := details.Int("cache_write_tokens")
	pricing := a.Config
	if tier := u.String("service_tier"); tier != "" {
		pricing.Tier = tier
	}
	cost, known := u["cost_usd"].(float64)
	if !known || cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		cost, known = 0, false
		if !missing {
			cost, known = pricing.Cost(in, cached, written, out)
		}
	}
	m.MissingTokens = m.MissingTokens || missing
	m.MissingCache = m.MissingCache || !reported
	m.Known = m.Known && known
	m.Input += in
	m.Cached += cached
	m.Written += written
	m.Output += out
	reasoning := u.Get("output_tokens_details").Int("reasoning_tokens")
	m.Reasoning += reasoning
	previous := m.Cost
	m.Cost = math.RoundToEven((previous+cost)*1e6) / 1e6
	// At half-microdollar ties a call rounded alone can differ from the
	// change in the balance. Replay and the team must use the same delta.
	charged := math.RoundToEven((m.Cost-previous)*1e6) / 1e6
	m.Calls++
	last := a.timer.next()
	last.Input, last.Cached, last.CacheReported = in, cached, reported
	if purpose == "" {
		m.LastResponse = last
		m.Context = in
		a.Estimate = 0
	}
	data := Item{"model": a.Config.Model, "input_tokens": in, "cached_tokens": cached, "cache_write_tokens": written, "output_tokens": out, "cost_usd": nil, "auth": m.Auth}
	if reasoning != 0 {
		data["reasoning_tokens"] = reasoning
	}
	if !last.CacheReported {
		data["cached_tokens"] = nil
		data["missing_cache"] = true
	}
	if last.DurationMS > 0 {
		data["duration_ms"] = last.DurationMS
		data["attempts"] = last.Attempts
	}
	if last.FirstTextMS > 0 {
		data["first_text_ms"] = last.FirstTextMS
	}
	if last.FirstPreviewMS > 0 {
		data["first_preview_ms"] = last.FirstPreviewMS
	}
	if purpose == "" {
		data["reasoning_effort"] = a.Config.Effort
	}
	if missing {
		data["missing_tokens"] = true
		if !hasInput {
			data["input_tokens"] = nil
		}
		if !hasOutput {
			data["output_tokens"] = nil
		}
	}
	if pricing.Tier != "" {
		data["service_tier"] = pricing.Tier
	}
	if known {
		data["cost_usd"] = charged
	}
	if purpose != "" {
		data["purpose"] = purpose
	}
	a.record("model_call", data)
	if a.self != nil {
		a.publishUsage(data)
	} else if a.team != nil {
		a.team.chargeRoot(charged, known)
		a.syncWorkers()
	}
	if a.Terminal {
		a.notify("usage", Item{"workers": m.Workers, "last_response": m.LastResponse, "usage": m.Usage, "context": m.Context, "cost": m.Cost, "known": m.Known, "auth": m.Auth, "estimate": a.Estimate})
	}
}

func (a *Agent) costStop() string {
	budget := a.Config.MaxCost
	cost, known := a.Session.State.Cost, a.Session.State.Known
	if a.team != nil {
		cost, known, budget = a.team.spending()
	}
	if budget == nil {
		return ""
	}
	if !known {
		return fmt.Sprintf("Cannot enforce max_cost_usd=%g: the session cost is unknown", *budget)
	}
	if cost >= *budget {
		return fmt.Sprintf("max_cost_usd=%g reached", *budget)
	}
	return ""
}

// A token limit can be exhausted before the model produces any output.
// Continue a partial reasoning block (or other provider state), but don't
// let an empty assistant envelope bypass the consecutive empty reply limit.
func (a *Agent) emptyReply(r model.Result) bool {
	if len(r.Calls) != 0 || strings.TrimSpace(r.Text) != "" {
		return false
	}
	if r.Status == "incomplete" {
		for _, it := range r.Items {
			if kind := it.String("type"); kind != "" && kind != "message" {
				return false
			}
			if it.String("reasoning_content") != "" || len(it.Objects("reasoning_details")) > 0 {
				return !model.SendsChatReasoning(a.Config, a.items, r.Items)
			}
		}
	}
	return true
}

func (a *Agent) loop(ctx context.Context, task bool) Outcome {
	m := &a.Session.State
	c := a.Config
	first := m.Turn
	var visibleReply string
	empty, silent, sent := 0, 0, 0
	since := time.Now()
	compacted := false
	for ctx.Err() == nil {
		if c.Persistent() && m.Deadline > 0 && time.Now().Unix() >= m.Deadline {
			return Outcome{"error", "The persistent reasoning deadline expired."}
		}
		if c.MaxTurns > 0 && m.Turn-first >= c.MaxTurns {
			return Outcome{"stopped_max_turns", fmt.Sprintf("max_turns=%d reached", c.MaxTurns)}
		}
		if stop := a.costStop(); stop != "" {
			return Outcome{"stopped_max_cost", stop}
		}
		if a.ApplyCatalog(ctx, a.Config.Window == 0) {
			a.notify("context_window", Item{"window": a.Config.Window})
		}
		if ctx.Err() != nil {
			return failed(ctx.Err())
		}
		a.reload("before the call")
		a.flush()
		for _, msg := range a.takeInputs(allInputs) {
			if msg.Shell != nil || msg.mail != nil {
				a.appendContext(msg.Text, msg.Shell)
				a.received(msg.incoming, "context")
			} else {
				a.add(prompt{Message: msg.Message, input: msg.ModelText(), queueID: msg.ID})
			}
		}
		a.syncWorkers()
		m.Turn++
		if !compacted {
			a.compact(ctx, "")
		}
		if stop := a.costStop(); stop != "" {
			return Outcome{"stopped_max_cost", stop}
		}
		if !a.checking && c.Progress && sent < 3 && silent > 0 && (silent >= 5 || time.Since(since) >= time.Minute) {
			a.note(prompts["reminder"])
			silent = 0
			sent++
			since = time.Now()
			a.record("progress_reminder", Item{"count": sent})
		}
		if len(a.items) != a.saved || m.Hash != a.hash {
			if err := a.save("running"); err != nil {
				return failed(err)
			}
		}
		if a.issue != nil {
			return failed(a.issue)
		}
		if a.team.lines {
			a.publishView()
		}
		a.notify("model_call", Item{"turn": m.Turn})
		count, prefix, request := len(a.items), a.inputFingerprint(), a.signature()
		a.partial.Reset()
		r, err := a.call(ctx)
		if err == nil || len(r.Earlier) > 0 {
			m.Count, m.Prefix, m.Request = count, prefix, request
		}
		for _, u := range r.Earlier {
			a.account(u, "")
		}
		if err != nil {
			// A steered successor can fail after its parent accepted the edit.
			if m.Pending && len(r.Earlier) > 0 {
				if err := a.saveAcceptedInput(); err != nil {
					return failed(err)
				}
				m.Pending = false
			}
			var e *model.Failure
			if !errors.As(err, &e) {
				return failed(err)
			}
			if e.Overflow() && !compacted && a.compact(ctx, "overflow") {
				compacted = true
				continue
			}
			pending := m.Pending
			if result := a.failure(e); result.Status != "" {
				return result
			}
			if pending && !m.Pending {
				// Retry the restored input before attempting a new summary.
				compacted = true
			}
			if err = a.save("running"); err != nil {
				return failed(err)
			}
			continue
		}
		a.partial.Reset()
		acceptedEdit := m.Pending
		m.Pending = false
		a.account(r.Usage, "")
		compacted = false
		if r.Refused {
			category := ""
			if r.Category != "" {
				category = " (" + r.Category + ")"
			}
			a.record("refusal", Item{"category": r.Category})
			return Outcome{"stopped_refusal", "the model's safety classifier declined this turn" + category + "; nothing from that response was kept or run"}
		}
		if c.Persistent() && m.Auth == "chatgpt" && c.Cache && r.Status == "completed" {
			m.PersistentPrefix = true
		}
		if c.Persistent() && r.Reason == "reasoning_deadline_exceeded" {
			a.items = append(a.items, r.Items...)
			if r.Text != "" {
				a.event("assistant", Item{"text": r.Text})
			}
			return Outcome{"error", "OpenAI's persistent reasoning deadline expired."}
		}
		if a.emptyReply(r) {
			empty++
			for _, it := range r.Items {
				if c.Persistent() || it.String("role") == "user" {
					a.items = append(a.items, it)
				}
			}
			if err = a.save("running"); err != nil {
				return failed(err)
			}
			if empty >= 3 {
				return Outcome{"error", "the model returned no assistant text or tool calls in 3 consecutive responses; no final answer was received"}
			}
			a.event("retry", Item{"reason": "the model sent an empty reply", "status": nil, "wait_s": 0.2, "attempt": empty, "max_retries": 2, "layer": "empty"})
			select {
			case <-ctx.Done():
				return failed(ctx.Err())
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		empty = 0
		if strings.TrimSpace(r.Text) != "" {
			visibleReply = r.Text
			silent, sent = 0, 0
			since = time.Now()
		} else {
			silent++
		}
		a.items = append(a.items, r.Items...)
		if r.Status == "incomplete" {
			a.notes = append(a.notes, "[harness] the model response was cut off: "+obj.Spaced(Item{"reason": r.Reason}))
		}
		if a.reasoning.Len() > 0 {
			a.record("reasoning", Item{"text": a.reasoning.String()})
			a.notify("reasoning_summary", Item{"text": a.reasoning.String()})
		}
		if r.Text != "" {
			event := Item{"text": r.Text}
			if a.Anchors && a.self == nil && len(r.Calls) == 0 && r.Status != "incomplete" {
				versions := anchors.Versions(a.Session.AnchorVersions())
				text, ids, refs := versions.Assign(r.Text)
				event["text"] = text
				if len(ids) > 0 {
					event["anchored"], event["anchor_ids"] = true, ids
					// Preserve provider messages verbatim for prefix caching and
					// signed reasoning. Send only the mapping alongside them.
					a.notes = append(a.notes, "[harness] preceding reply anchors in order: "+strings.Join(refs, " "))
				}
			}
			a.event("assistant", event)
		}
		if len(r.Calls) != 0 {
			if err := a.beginTools(acceptedEdit); err != nil {
				return failed(err)
			}
		}
		for i, call := range r.Calls {
			if ctx.Err() != nil {
				return failed(ctx.Err())
			}
			if err = a.tool(ctx, call, i+1, i+1 == len(r.Calls)); err != nil {
				return failed(err)
			}
		}
		a.reload("mid-turn")
		a.flush()
		if c.StatusLine {
			a.note(a.status())
		}
		if err = a.save("running"); err != nil {
			return failed(err)
		}
		if a.silentEnd {
			a.silentEnd = false
			if r.Status != "incomplete" && !a.hasPending() {
				if visibleReply != "" {
					return Outcome{"replied", visibleReply}
				}
				return Outcome{Status: "silent"}
			}
		}
		if len(r.Calls) == 0 && r.Status != "incomplete" {
			status := "replied"
			if task {
				status = "done"
			}
			return Outcome{status, r.Text}
		}
	}
	return failed(ctx.Err())
}

var effortError = regexp.MustCompile(`(?i)\b(effort|reasoning_effort)\b`)
var persistentError = regexp.MustCompile(`(?i)\b(persistent|clock)\b|reasoning_deadline`)
var mediaError = regexp.MustCompile(`(?i)\b(image|vision|multimodal)\b`)
var reasoningError = regexp.MustCompile(`(?i)reasoning|encrypted|thinking|signature|thought`)

func (a *Agent) failure(e *model.Failure) Outcome {
	result := Outcome{"error", e.Message(a.Config, a.Session.State.Auth)}
	if e.UnsupportedTier() {
		return result
	}
	if e.Status == 400 && (effortError.MatchString(e.Body) || a.Config.Persistent() && persistentError.MatchString(e.Body)) {
		return result
	}
	if e.Overflow() {
		window := ""
		if a.Config.Window > 0 {
			window = " of " + Number(a.Config.Window)
		}
		return Outcome{"context_full", fmt.Sprintf("the context no longer fits the model's window%s tokens (last request: %s tokens before this turn)", window, Number(a.Session.State.Context))}
	}
	if a.Session.State.Pending && e.BadEdit() && a.revert(e) {
		return Outcome{}
	}
	if e.Status == 400 && len(model.Open(a.items)) > 0 {
		a.repair()
		return Outcome{}
	}
	if (e.Status == 400 || e.Status == 422) && mediaError.MatchString(e.Body) || e.Image() {
		var n int
		a.items, n = model.StripImages(a.Config.Provider, a.items)
		if n > 0 {
			if e.Status != 200 {
				a.note(fmt.Sprintf("[harness] the API rejected an attached image (HTTP %d), so every image attached so far was removed from your transcript. Inspect such files with bash before viewing them. Error: %s", e.Status, obj.Clip(e.Body, 1000)))
			}
			a.record("image_strip", Item{"error": obj.Clip(e.Body, 1000)})
			return Outcome{}
		}
	}
	if e.Status == 400 && reasoningError.MatchString(e.Body) {
		var n int
		a.items, n = model.StripReasoning(a.items)
		if n > 0 {
			a.note("[harness] the API rejected earlier reasoning items (HTTP 400), so they were removed from your transcript. Error: " + obj.Clip(e.Body, 1000))
			a.record("reasoning_strip", Item{"error": obj.Clip(e.Body, 1000)})
			return Outcome{}
		}
	}
	if e.Code == model.UsageLimit {
		return Outcome{"stopped_usage_limit", "Usage limit reached on your ChatGPT plan (or on GoHand's share of it). Manage usage: " + auth.UsageURL}
	}
	return result
}
