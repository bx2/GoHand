package model

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/obj"
)

const UsageLimit = "subscription_sharing_usage_limit_exceeded"

type Failure struct {
	Status             int
	Body, Code, Detail string
	RetryAfter         *time.Duration
	Waited             time.Duration
}

func (e *Failure) Error() string { return e.Detail }
func failure(code int, body string) *Failure {
	var data Item
	_ = json.Unmarshal([]byte(body), &data)
	inner := data.Get("error")
	if inner == nil {
		inner = data
	}
	e := &Failure{Status: code, Body: body, Code: inner.String("code"), Detail: detail(body, 0)}
	if e.Code == "" {
		e.Code = inner.String("type")
	}
	if e.Code == UsageLimit {
		e.Status = 429
	}
	if v, ok := inner["retry_after_ms"].(float64); ok && v >= 0 {
		d := time.Duration(v * 1e6)
		e.RetryAfter = &d
	}
	return e
}

var titleRE = regexp.MustCompile(`(?is)<title>(.*?)</title>`)
var tagRE = regexp.MustCompile(`<[^>]+>`)

func detail(body string, depth int) string {
	text := body
	var v any
	if json.Unmarshal([]byte(text), &v) == nil {
		if arr, ok := v.([]any); ok && len(arr) > 0 {
			v = arr[0]
		}
		o := obj.As(v)
		inner := o.Get("error")
		if inner == nil {
			inner = o
		}
		for _, s := range []string{o.String("error"), inner.String("message"), inner.String("detail"), inner.String("error_description"), o.String("detail")} {
			if strings.TrimSpace(s) != "" {
				text = s
				break
			}
		}
		if i := strings.IndexByte(text, '{'); i >= 0 && text != body && depth < 3 {
			var raw json.RawMessage
			if json.NewDecoder(strings.NewReader(text[i:])).Decode(&raw) == nil {
				if deep := detail(string(raw), depth+1); !strings.HasPrefix(deep, "{") && deep != "no details" {
					return deep
				}
			}
		}
	} else if title := titleRE.FindStringSubmatch(text); len(title) > 0 {
		text = obj.Clip(title[1], 200)
	} else {
		text = tagRE.ReplaceAllString(text, " ")
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "no details"
	}
	return obj.Clip(text, 400)
}

var overflowRE = regexp.MustCompile(`(?i)context[_ ](length|window).*(exceed|limit)|exceeds.*context (window|length)|maximum context|prompt (is )?too long|input token count.*exceeds|maximum prompt length|exceeded model token limit|context window exceeds|reduce the length of the messages|exceeds the available context size|exceeded the model's context size`)
var tooFast = regexp.MustCompile(`(?i)rate limit|too many requests|throttl`)
var badImage = regexp.MustCompile(`(?i)input_image image_url normalization error|\binvalid_image(_[a-z]+)?\b|\binvalid image\b|\bimage data\b.*\b(invalid|valid image|decode)\b`)
var unpaired = regexp.MustCompile(`(?i)no tool call found|tool (call|output).*missing|tool_calls.*must be followed|tool_use.*tool_result|no tool output found|unpaired|without a corresponding`)
var badPart = regexp.MustCompile(`(?i)\b(messages|input)(\[\d+\]|\.\d+)(\.content)?(\s|:|$)`)
var schemaError = regexp.MustCompile(`(?i)\b(missing field|invalid type|unknown variant|unknown field)\b`)

func (e *Failure) Overflow() bool {
	return !tooFast.MatchString(e.Body) && (e.Status == 413 || e.Code == "context_length_exceeded" || overflowRE.MatchString(e.Body))
}

func (e *Failure) Image() bool { return badImage.MatchString(e.Body) }
func (e *Failure) BadEdit() bool {
	return e.Status == 400 || e.Status == 422 && badPart.MatchString(e.Detail) && schemaError.MatchString(e.Detail) || e.Status == 200 && (e.Code == "validation_error" || e.Code == "invalid_request_error") && unpaired.MatchString(e.Detail)
}

func (e *Failure) UnsupportedTier() bool {
	return e.Code == "unsupported_service_tier" || strings.HasPrefix(strings.ToLower(e.Detail), "unsupported service_tier:")
}

func (e *Failure) permanent() bool {
	if e.UnsupportedTier() {
		return true
	}
	return strings.HasPrefix(e.Code, "subscription_sharing_") || strings.HasPrefix(e.Code, "chatpass_v2_") || slices.Contains([]string{"insufficient_quota", "quota_exceeded", "usage_limit_reached", "billing_hard_limit_reached", "invalid_api_key", "authentication_error", "permission_error", "invalid_request_error", "context_length_exceeded", "model_not_found", "content_policy_violation", "reasoning_deadline_exceeded"}, e.Code) || e.Overflow() || e.Image()
}

func (e *Failure) Message(c config.Config, kind string) string {
	h := host(c.Base)
	if h == "" {
		h = "the service"
	}
	if e.UnsupportedTier() && c.Accelerated() {
		return fmt.Sprintf("%s rejected %s speed for %s. Try /speed standard or --speed standard.", h, c.Speed(), c.Model)
	}
	d := e.Detail
	if d == "" {
		d = "no details"
	}
	if !strings.ContainsAny(d[len(d)-1:], ".!?") && !strings.Contains(d, "http") {
		d += "."
	}
	retried := ""
	if e.Waited > 0 {
		retried = fmt.Sprintf(", still after retrying for %.0fs", e.Waited.Seconds())
	}
	if e.Code == "insufficient_quota" || e.Status == 402 {
		return fmt.Sprintf("%s says the account has no credit or quota left (HTTP %d): %s", h, e.Status, d)
	}
	switch e.Status {
	case 0:
		return "No answer from " + h + retried + ": " + d
	case 401:
		if kind == "chatgpt" {
			return h + " did not accept the ChatGPT sign-in (HTTP 401): " + d + " Run `gohand auth chatgpt` to sign in again."
		}
		env := c.APIKeyEnv()
		if env == "" {
			return h + " asked for an API key and none was sent (HTTP 401): " + d + ` Name the variable that holds the key for this address with --api-key-env (or "key_env" under "api" in config.json).`
		}
		return h + " did not accept the API key (HTTP 401): " + d + " Check the key in $" + env + ", or save a new one with `" + auth.KeyCommand(env) + "`."
	case 403:
		return h + " refused the request (HTTP 403): " + d
	case 404:
		return h + " does not know the model " + c.Model + " or the address (HTTP 404): " + d + " Pick another model with /model, or check api_base."
	case 413:
		return "The request is too large for " + h + " (HTTP 413): " + d
	case 429:
		return h + " is limiting requests from this account (HTTP 429)" + retried + ": " + d
	case 200:
		return h + " sent a reply that could not be read" + retried + ": " + d
	}
	if e.Status >= 500 {
		return fmt.Sprintf("%s is failing (HTTP %d)%s: %s", h, e.Status, retried, d)
	}
	return fmt.Sprintf("%s answered HTTP %d: %s", h, e.Status, d)
}
