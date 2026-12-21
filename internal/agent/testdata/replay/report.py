"""Summarize one replay JSONL file. No network calls or dependencies."""

import argparse
import collections
import json
import statistics


MODES = ("single", "fresh", "fork")


def validate(rows):
    seen = set()
    setups = set()
    for r in rows:
        key = (r["task"], r["repeat"], r["mode"])
        if r["mode"] not in MODES or key in seen:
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
            if c["model"] != r["model"] or c.get("reasoning_effort", r["effort"]) != r["effort"]:
                raise ValueError(f"model or effort changed: {key}")
            if r["speed"] == "standard" and c.get("service_tier") not in ("default", None):
                raise ValueError(f"non-standard tier: {key}")
        if r["experiment"] == "fixed":
            count = sum(s["status"] != "running" for s in r["agents"] or [])
            if count != (0 if r["mode"] == "single" else 2):
                raise ValueError(f"unexpected worker count: {key}")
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


def timing_table(groups):
    print("\n| Mode | Patch passed | Parent last input⁴ | First edit (s) | Concurrent workers⁵ | Median TTFT (n) | Median TTFP (n) |")
    print("|---|---:|---:|---:|---:|---:|---:|")
    for mode in MODES:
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
    agents = [v for v in r["agents"] or [] if v["status"] != "running"]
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


def summarize(rows):
    experiment, model, effort, speed = validate(rows)
    print(f"{len(rows)} trials · {experiment} · {model} · {effort} · {speed}\n")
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
    for mode in MODES:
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
    timing_table(groups)
    print("\n| Task | Rep | Mode | Parent calls | Worker status (calls) | Failed checks |")
    print("|---|---:|---|---:|---|---|")
    for r in rows:
        print(details(r))
    blocks = [{(r['task'], r['repeat'], r['fix']) for r in groups[m]} for m in MODES]
    if not (blocks[0] == blocks[1] == blocks[2]):
        print("\nIncomplete blocks: do not compare unpaired totals.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=argparse.FileType("r"))
    args = parser.parse_args()
    try:
        summarize([json.loads(line) for line in args.results])
    except (ValueError, KeyError, TypeError) as error:
        parser.error(str(error))
