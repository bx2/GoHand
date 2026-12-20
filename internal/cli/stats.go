package cli

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/session"
)

type totals struct {
	sessions map[string]bool
	session.Usage
	unpriced bool
}

func records(path string, fn func(Item)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64<<10), 64<<20)
	for scan.Scan() {
		var v Item
		if json.Unmarshal(scan.Bytes(), &v) == nil {
			fn(v)
		}
	}
}

func inPeriod(event Item, since time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, event.String("timestamp"))
	return err == nil && !at.Before(since)
}

// Token counters are per rollout, not per model. Keep the last reading even
// before the cutoff so the first included call doesn't inherit earlier usage.
func codexCalls(path string, since time.Time, add func(string, session.Usage)) {
	var model string
	var previous session.Usage
	records(path, func(e Item) {
		p := e.Get("payload")
		if e["type"] == "turn_context" && p.String("model") != "" {
			model = p.String("model")
		}
		if e["type"] != "event_msg" || p["type"] != "token_count" {
			return
		}
		total := p.Get("info").Get("total_token_usage")
		if total == nil {
			return
		}
		now := session.Usage{Input: total.Int("input_tokens"), Cached: total.Int("cached_input_tokens"), Written: total.Int("cache_write_input_tokens"), Output: total.Int("output_tokens")}
		last := previous
		previous = now
		if now == last || !inPeriod(e, since) {
			return
		}
		if now.Input < last.Input || now.Output < last.Output {
			last = session.Usage{} // counters restarted
		}
		add(model, session.Usage{Calls: 1, Input: now.Input - last.Input, Cached: max(0, now.Cached-last.Cached), Written: max(0, now.Written-last.Written), Output: now.Output - last.Output})
	})
}

func stats(o options) int {
	f := flags("stats")
	days := f.Float64("days", 7, "")
	byModel := f.Bool("by-model", false, "")
	if err := f.Parse(o.args); err != nil {
		return problem(err)
	}
	since, err := cutoff(*days)
	if err != nil {
		return problem(err)
	}
	groups := map[string]*totals{}
	// Resolve each model once per report, including missing prices. Lookup
	// can read the entire synced catalog. Keep the full rate table so each
	// call still selects its own short or long context price.
	prices := map[string]config.Config{}
	add := func(tool, id, model string, u session.Usage, known bool) {
		if *byModel {
			if model == "" {
				model = "None"
			}
			tool += " · " + model
		}
		g := groups[tool]
		if g == nil {
			g = &totals{sessions: map[string]bool{}}
			groups[tool] = g
		}
		g.sessions[id] = true
		g.Calls += u.Calls
		g.Input += u.Input
		g.Cached += u.Cached
		g.MissingCache = g.MissingCache || u.MissingCache
		g.Output += u.Output
		if !known && !u.MissingTokens {
			price, ok := prices[model]
			if !ok {
				price.Model = model
				price.Pricing = price.Rates(0)
				prices[model] = price
			}
			if len(price.Pricing) != 0 {
				u.Cost, known = price.Cost(u.Input, u.Cached, u.Written, u.Output)
			}
		}
		g.Cost += u.Cost
		g.unpriced = g.unpriced || !known
	}
	for _, s := range session.List("", false) {
		if s.Updated.Before(since) {
			continue
		}
		if err := s.ModelCalls(since, func(model string, u session.Usage, known bool) {
			add("GoHand", s.ID, model, u, known)
		}); err != nil {
			return problem(err)
		}
	}
	home, _ := os.UserHomeDir()
	filepath.WalkDir(filepath.Join(home, ".codex", "sessions"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if i, e := d.Info(); e != nil || i.ModTime().Before(since) {
			return nil
		}
		codexCalls(path, since, func(model string, u session.Usage) {
			add("Codex", d.Name(), model, u, false)
		})
		return nil
	})
	// Claude Code repeats a message's usage on multiple content blocks.
	paths, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", "*.jsonl"))
	for _, path := range paths {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.ModTime().Before(since) {
			continue
		}
		seen := map[[2]string]bool{}
		records(path, func(e Item) {
			m := e.Get("message")
			u := m.Get("usage")
			id := [2]string{m.String("id"), e.String("requestId")}
			if e["type"] != "assistant" || u == nil || seen[id] {
				return
			}
			if id != [2]string{} {
				seen[id] = true
			}
			if !inPeriod(e, since) {
				return
			}
			read, written := u.Int("cache_read_input_tokens"), u.Int("cache_creation_input_tokens")
			add("Claude Code", filepath.Base(path), m.String("model"), session.Usage{Calls: 1, Input: u.Int("input_tokens") + read + written, Cached: read, Written: written, Output: u.Int("output_tokens")}, false)
		})
	}
	fmt.Printf("Token use in the last %g days (GoHand sessions; Codex and Claude Code from their local logs)\n", *days)
	names := slices.Sorted(maps.Keys(groups))
	width := 8
	for _, name := range names {
		width = max(width, utf8.RuneCountInString(name))
	}
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(groups[b].Input, groups[a].Input) })
	fmt.Printf("%*s  sessions   calls     input  cached    output  est. cost at API prices\n", width, "")
	for _, name := range names {
		g := groups[name]
		cached := "-"
		if g.Input > 0 && !g.MissingCache {
			cached = fmt.Sprintf("%.0f%%", 100*float64(g.Cached)/float64(g.Input))
		}
		dollars, fraction, _ := strings.Cut(fmt.Sprintf("%.2f", g.Cost), ".")
		var whole int
		fmt.Sscan(dollars, &whole)
		cost := "$" + agent.Number(whole) + "." + fraction
		if g.unpriced && g.Cost == 0 {
			cost = "unpriced"
		} else if g.unpriced {
			cost += " + unpriced"
		}
		fmt.Printf("%-*s  %8d  %6d  %7.2fM  %6s  %7.3fM  %s\n", width, safe(name), len(g.sessions), g.Calls, float64(g.Input)/1e6, cached, float64(g.Output)/1e6, cost)
	}
	if len(names) == 0 {
		fmt.Println("Nothing recorded in this period.")
	}
	return 0
}
