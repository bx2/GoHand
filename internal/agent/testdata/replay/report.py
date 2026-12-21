"""Summarize one replay JSONL file. No network calls or dependencies."""

import argparse
import collections
import json
import statistics


MODES = {
    "fixed": ("single", "fresh", "fork"),
    "autonomous": ("single", "unified"),
    "steering": ("single", "unified", "suggested", "required"),
}


def validate(rows):
    seen = set()
    setups = set()
    for r in rows:
        key = (r["task"], r["repeat"], r["mode"])
        if r["mode"] not in MODES[r["experiment"]] or key in seen:
            raise ValueError(f"unknown mode or duplicate trial: {key}")
        seen.add(key)
        setups.add((r["experiment"], r["model"], r["effort"], r["speed"]))
        calls, u = r["calls"], r["usage"]
        if len(calls) != u["model_calls"] or u.get("missing_tokens") or u.get("missing_cache"):
            raise ValueError(f"incomplete usage: {key}")
        for field in ("input_tokens", "cached_tokens", "output_tokens"):
            if sum(c[field] for c in calls) != u[field]:
                raise ValueError(f"{field} total mismatch: {key}")
        for c in calls:
            if r["experiment"] != "fixed" and r["mode"] != "single" and c.get("agent_id"):
                continue  # Worker overrides are experimental outcomes.
            if c["model"] != r["model"] or c.get("reasoning_effort", r["effort"]) != r["effort"]:
                raise ValueError(f"model or effort changed: {key}")
            if r["speed"] == "standard" and c.get("service_tier") not in ("default", None):
                raise ValueError(f"non-standard tier: {key}")
        if r["experiment"] == "fixed":
            count = sum(s["status"] != "running" for s in r["agents"] or [])
            if count != (0 if r["mode"] == "single" else 2):
                raise ValueError(f"unexpected worker count: {key}")
        if r["experiment"] != "fixed":
            workers = {s["id"] for s in r["agents"] or [] if s["status"] == "running"}
            if r["mode"] == "single" and workers:
                raise ValueError(f"single arm delegated: {key}")
            if any(c.get("agent_id") and c["agent_id"] not in workers for c in calls):
                raise ValueError(f"missing worker start: {key}")
            if r["experiment"] == "steering":
                offered = {"bash", "parallel"}
                if r["mode"] != "single":
                    offered.update(("spawn_agent", "send_message", "list_agents", "wait_agent", "stop_agent"))
                starts = [e["name"] for e in r["parent_tools"] or [] if e["event"] == "tool_start"]
                children = r["worker_tools"] or []
                used = set(starts) | {e["name"] for e in children}
                if set(r["offered_tools"]) != offered or not used <= offered:
                    raise ValueError(f"unexpected tool set: {key}")
                if any(e["id"] not in workers for e in children) or len(starts) + len(children) != u["tool_calls"]:
                    raise ValueError(f"missing tool activity: {key}")
                if r["warmup"]["input_tokens"] <= 0:
                    raise ValueError(f"unrecorded warm-up: {key}")
            if not 0 <= r["parent_ms"] <= r["elapsed_ms"]:
                raise ValueError(f"invalid parent duration: {key}")
            passed = (r["status"] == "done" and not r["timeout"] and
                      r["visible"]["passed"] and r["hidden"]["passed"])
            if r["success"] != passed:
                raise ValueError(f"invalid grade: {key}")
        if r.get("deviations"):
            raise ValueError(f"unexpected delegation: {key}: {r['deviations']}")
    if len(setups) != 1:
        raise ValueError("expected one nonempty experiment with identical model settings")
    return setups.pop()


def seconds(ms):
    return f"{ms/1000:.1f}" if ms is not None else "—"


def overlap(r):
    """Time when at least two children were alive, not time the GPU ran."""
    active = set()
    elapsed = previous = 0
    for event in r["agents"] or []:
        now = event["ms"]
        if len(active) > 1:
            elapsed += now - previous
        if event["status"] == "running":
            active.add(event["id"])
        else:
            active.discard(event["id"])
        previous = now
    return elapsed


def timing_table(groups, modes):
    print("\n| Mode | Patch passed | Parent last input⁴ | First edit (s) | Concurrent workers⁵ | Median TTFT (n) | Median TTFP (n) |")
    print("|---|---:|---:|---:|---:|---:|---:|")
    for mode in modes:
        rows = groups[mode]
        if not rows:
            continue
        calls = [c for r in rows for c in r["calls"]]
        contexts = [r["context"] for r in rows if r["context"]]
        edits = [r["first_change_ms"] for r in rows if "first_change_ms" in r]
        patches = sum(r["visible"]["passed"] and r["hidden"]["passed"] for r in rows)
        denominator = sum(r["elapsed_ms"] for r in rows)
        share = f"{sum(overlap(r) for r in rows)/denominator:.1%}" if mode != "single" else "—"
        latencies = []
        for field in ("first_text_ms", "first_preview_ms"):
            values = [c[field] for c in calls if c.get(field)]
            latencies.append(f"{statistics.median(values):,.0f} ms ({len(values)})" if values else "—")
        last = f"{statistics.median(contexts):,.0f} ({len(contexts)})" if contexts else "—"
        edit = seconds(statistics.median(edits)) if edits else "—"
        print(f"| {mode} | {patches}/{len(rows)} | {last} | {edit} | {share} | {' | '.join(latencies)} |")
    print("\n⁴ Median tokens (attempts with recorded parent usage). First edit is also a median.")
    print("⁵ Share of trial wall time with at least two live children, including I/O and waits. "
          "TTFT and TTFP count only calls with a reported first text or tool preview, respectively.")


def details(r):
    n = collections.Counter(c.get("agent_id", "parent") for c in r["calls"])
    agents = {v["id"]: v for v in r["agents"] or [] if v["status"] != "running"}.values()
    worker = ", ".join(f"{a['status']} ({n[a['id']]})" for a in agents) or "—"
    failures = []
    for key in ("visible", "hidden"):
        grade = r[key]
        if grade["passed"]:
            continue
        for name in grade.get("failures", []):
            test = name.removeprefix("missing pass: ")
            if test != name and test in grade["failures"]:
                continue
            failures.append(f"{key}: {name}")
    return (f"| {r['task']} | {r['repeat']} | {r['mode']} | {n['parent']} | {worker} | "
            f"{'; '.join(failures) or '—'} |")


def paired_results(groups):
    # Match by revision as well as task, irrespective of trial order.
    def index(mode):
        return {(r["task"], r["repeat"], r["fix"]): r for r in groups[mode]}

    single, unified = index("single"), index("unified")
    keys = sorted(single.keys() & unified.keys())
    if not keys:
        return
    deltas = []
    print("\n| Task | Rep | Single passed | Unified passed | Unified − single (s) |")
    print("|---|---:|---|---|---:|")
    for key in keys:
        a, b = single[key], unified[key]
        if any(a[k] != b[k] for k in ("max_turns", "time_limit_s", "history_estimate")):
            raise ValueError(f"different limits or history within pair: {key}")
        delta = b["elapsed_ms"] - a["elapsed_ms"]
        deltas.append(delta)
        wins = ["yes" if r["success"] else "no" for r in (a, b)]
        print(f"| {key[0]} | {key[1]} | {wins[0]} | {wins[1]} | {delta/1000:+.1f} |")
    print(f"\nMatched pairs: {len(keys)}. Unified faster: {sum(d < 0 for d in deltas)}; "
          f"slower: {sum(d > 0 for d in deltas)}; tied: {deltas.count(0)}. "
          f"Median paired change: {statistics.median(deltas)/1000:+.1f} s (including failures).")


def activity(r):
    """Intersect worker lifetimes with measured parent intervals, counting overlaps once."""
    active = set()
    windows = []
    previous = 0
    for ev in r["agents"] or []:
        name, now = ev["id"], ev["ms"]
        if not previous <= now <= r["elapsed_ms"]:
            raise ValueError("worker activity out of order or outside trial")
        previous = now
        if ev["status"] == "running":
            if not active:
                start = now
            if name in active:
                raise ValueError("duplicate worker start")
            active.add(name)
        else:
            if name not in active:
                raise ValueError("worker stopped before starting")
            active.remove(name)
            if not active:
                windows.append((start, now))
    if active:
        raise ValueError("worker never stopped")

    def during(a, b):
        return sum(max(0, min(b, end) - max(a, begin)) for begin, end in windows)

    totals = collections.Counter()
    for stream in (r["parent_steps"], r["parent_tools"]):
        current = None
        for ev in stream or []:
            now = ev["ms"]
            if ev["event"] in ("model_call", "tool_start"):
                # A failed request may be followed by a retry without reported usage.
                current = (ev.get("name", "model"), now)
            elif current:
                label, start = current
                totals[label] += during(start, now)
                current = None
        if current and current[0] == "wait_agent":
            totals["wait_agent"] += during(current[1], r["parent_ms"])
    totals["live"] = sum(end - begin for begin, end in windows)
    totals["tail"] = max(0, r["parent_ms"] - windows[-1][1]) if windows else None
    totals["drain"] = r["elapsed_ms"] - r["parent_ms"]
    return totals


def steering_results(rows):
    conditions = {(r["task"], r["fix"], r["repeat"], r["history_estimate"], r["time_limit_s"], r["max_turns"]) for r in rows}
    if len(conditions) != 1:
        raise ValueError("expected one matched steering block")
    print("| Mode | Passed | Parent (s) | All done (s) | Parent + worker calls | Input | Uncached | Output |")
    print("|---|---|---:|---:|---:|---:|---:|---:|")
    for r in rows:
        u = r["usage"]
        parent = [c for c in r["calls"] if not c.get("agent_id")]
        print(f"| {r['mode']} | {'yes' if r['success'] else 'no'} | {seconds(r['parent_ms'])} | {seconds(r['elapsed_ms'])} | "
              f"{len(parent)} + {len(r['calls'])-len(parent)} | {u['input_tokens']:,} | {u['input_tokens']-u['cached_tokens']:,} | "
              f"{u['output_tokens']:,} |")
    print("\n| Mode | Fresh / fork workers | Parent bash / parallel | Worker bash / parallel | Messages | Any worker live (s) | Parent model / shell / wait during workers (s) | Parent after workers (s) | Drain (s) |")
    print("|---|---:|---:|---:|---:|---:|---:|---:|---:|")
    for r in rows:
        t = activity(r)
        workers = {e["id"]: e["context"] for e in r["agents"] or [] if e["status"] == "running"}
        contexts = collections.Counter(workers.values())
        p = collections.Counter(e["name"] for e in r["parent_tools"] or [] if e["event"] == "tool_start")
        w = collections.Counter(e["name"] for e in r["worker_tools"] or [])
        print(f"| {r['mode']} | {contexts['fresh']} / {contexts['fork']} | {p['bash']} / {p['parallel']} | "
              f"{w['bash']} / {w['parallel']} | {p['send_message'] + w['send_message']} | {seconds(t['live'])} | "
              f"{seconds(t['model'])} / {seconds(t['bash']+t['parallel'])} / {seconds(t['wait_agent'])} | "
              f"{seconds(t['tail'])} | {seconds(t['drain'])} |")
    print("\nWorker time includes I/O and waits. Parent intervals measure wall time, not useful work. Messages count send_message calls.")
    print("\n| Mode | Role | Calls | First call cached / input | Uncached input | Output |")
    print("|---|---|---:|---:|---:|---:|")
    for r in rows:
        roles = {"root": "parent"}
        roles.update({e["id"]: e["context"] for e in r["agents"] or [] if e["status"] == "running"})
        for name, role in roles.items():
            calls = [c for c in r["calls"] if c.get("agent_id", "root") == name]
            first = f"{calls[0]['cached_tokens']:,} / {calls[0]['input_tokens']:,}" if calls else "—"
            uncached = sum(c["input_tokens"] - c["cached_tokens"] for c in calls)
            outputs = sum(c["output_tokens"] for c in calls)
            print(f"| {r['mode']} | {role} | {len(calls)} | {first} | {uncached:,} | {outputs:,} |")
    print()
    print(f"Excluded {len(rows)} separate warm-up calls: {sum(r['warmup']['input_tokens'] for r in rows):,} input and "
          f"{sum(r['warmup']['output_tokens'] for r in rows):,} output tokens.")
    for row in rows:
        if row["mode"] == "required" and not row["agents"]:
            print("Required delegation was not observed. Patch correctness is scored separately.")
    if any(r.get("worker_override") for r in rows):
        print("Workers used model or effort overrides. See individual call records.")
    if len(rows) < len(MODES["steering"]):
        print("Incomplete steering block: some modes are missing.")
    print("\n| Task | Rep | Mode | Parent calls | Worker status (calls) | Failed checks |")
    print("|---|---|---|---:|---|---|")
    for r in rows:
        print(details(r))


def summarize(rows):
    experiment, model, effort, speed = validate(rows)
    modes = MODES[experiment]
    print(f"{len(rows)} trials · {experiment} · {model} · {effort} · {speed}\n")
    if experiment == "steering":
        return steering_results(rows)
    print("| Task | Rep | Mode | Parent status | Workers¹ | Visible | Hidden | Success | Seconds | First edit² | Calls | Input | Uncached | Output |")
    print("|---|---:|---|---|---|---|---|---|---:|---:|---:|---:|---:|---:|")
    groups = collections.defaultdict(list)
    for r in rows:
        groups[r["mode"]].append(r)
        u = r["usage"]
        grades = ["yes" if r[k]["passed"] else "no" for k in ("visible", "hidden")]
        before = "—" if "before_review" not in r else ("yes" if r["before_review"]["passed"] else "no")
        status = "timeout" if r["timeout"] else r["status"]
        print(f"| {r['task']} | {r['repeat']} | {r['mode']} | {status} | {before} | {' | '.join(grades)} | "
              f"{'yes' if r['success'] else 'no'} | {seconds(r['elapsed_ms'])} | {seconds(r.get('first_change_ms'))} | "
              f"{len(r['calls'])} | {u['input_tokens']:,} | {u['input_tokens']-u['cached_tokens']:,} | {u['output_tokens']:,} |")
    print("\n¹ Hidden checks before parent review. ² First observed Go/Markdown file change, in seconds.\n")
    print("| Mode | Success | Median seconds³ | Input | Cached | Uncached | Output | First child calls with hits | First child cached / input | Parent input | Child input | Cost / success |")
    print("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for mode in modes:
        group = groups[mode]
        if not group:
            continue
        n = len(group)
        wins = sum(r["success"] for r in group)
        median = statistics.median(r["elapsed_ms"] for r in group)
        calls = [c for r in group for c in r["calls"]]
        inputs = sum(c["input_tokens"] for c in calls)
        cached = sum(c["cached_tokens"] for c in calls)
        outputs = sum(c["output_tokens"] for c in calls)
        child = sum(c["input_tokens"] for c in calls if c.get("agent_id"))
        first = {}
        for i, r in enumerate(group):
            for call in r["calls"]:
                if call.get("agent_id"):
                    first.setdefault((i, call["agent_id"]), call)
        hits = sum(c["cached_tokens"] > 0 for c in first.values())
        first_input = sum(c["input_tokens"] for c in first.values())
        first_cached = sum(c["cached_tokens"] for c in first.values())
        cost = [r["usage"].get("cost_usd") for r in group]
        per_win = f"${sum(cost)/wins:.3f}" if wins and None not in cost else "—"
        reads = f"{hits}/{len(first)} | {first_cached:,} / {first_input:,}" if first else "— | —"
        print(f"| {mode} | {wins}/{n} | {seconds(median)} | {inputs:,} | {cached:,} | {inputs-cached:,} | "
              f"{outputs:,} | {reads} | {inputs-child:,} | {child:,} | {per_win} |")
    print("\n³ Includes unsuccessful and capped attempts. Token totals include the parent and all children.")
    timing_table(groups, modes)
    if experiment == "autonomous":
        print("\n| Mode | Delegated attempts | Fresh / fork workers | Parent bash / parallel calls | Spawn calls | Explicit waits | Median parent reply (s) |")
        print("|---|---:|---:|---:|---:|---:|---:|")
        for mode in modes:
            group = groups[mode]
            if not group:
                continue
            tools = collections.Counter(ev["name"] for r in group for ev in r["parent_tools"] or []
                                        if ev["event"] == "tool_start")
            workers = {(i, ev["id"]): ev["context"] for i, r in enumerate(group) for ev in r["agents"] or []
                       if ev["status"] == "running"}
            contexts = collections.Counter(workers.values())
            delegated = len({i for i, worker in workers})
            replies = statistics.median(r["parent_ms"] for r in group)
            print(f"| {mode} | {delegated}/{len(group)} | {contexts['fresh']} / {contexts['fork']} | "
                  f"{tools['bash']} / {tools['parallel']} | {tools['spawn_agent']} | {tools['wait_agent']} | {seconds(replies)} |")
        paired_results(groups)
        if any(r.get("worker_override") for r in rows):
            print("Some workers used model or effort overrides. See individual call records.")
    print("\n| Task | Rep | Mode | Parent calls | Worker status (calls) | Failed checks |")
    print("|---|---:|---|---:|---|---|")
    for r in rows:
        print(details(r))
    blocks = [{(r['task'], r['repeat'], r['fix']) for r in groups[m]} for m in modes]
    if any(b != blocks[0] for b in blocks[1:]):
        print("\nIncomplete blocks: do not compare unpaired totals.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=argparse.FileType("r"))
    args = parser.parse_args()
    try:
        summarize([json.loads(line) for line in args.results])
    except (ValueError, KeyError, TypeError) as error:
        parser.error(str(error))
