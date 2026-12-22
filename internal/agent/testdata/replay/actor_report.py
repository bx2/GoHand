"""Recompute the interruption, private reply and integration pilots offline."""

import argparse
import collections
import json
from pathlib import Path


HERE = Path(__file__).parent
MODES = ("single", "unified", "actor", "standing")
TASKS = ("ttfp", "settings")


def load(path):
    return [json.loads(line) for line in path.read_text().splitlines()]


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def coding(row):
    m, u, calls = row["marks"], row["usage"], row["calls"]
    check(0 <= m["baseline"] < m["update"] < m["receipt"] <= m["settled"] and
          m["update"] <= m["delivered"] <= m["reply"] <= m["settled"], "invalid timeline")
    ack = m.get("ack")
    if ack is not None:
        check(m["delivered"] <= ack <= m["reply"], "invalid acknowledgment")
    check(row["script_ok"] and m["update"] - m["baseline"] >= 1000, "baseline changed")
    check(row["auth_checks"] == len(calls) == u["model_calls"] and
          not u.get("missing_tokens") and not u.get("missing_cache"), "missing usage or extra requests")
    for key in ("input_tokens", "cached_tokens", "output_tokens"):
        check(sum(c[key] for c in calls) == u[key], f"{key} total mismatch")
    for c in calls:
        check(c["model"] == row["model"] and c["reasoning_effort"] == row["effort"] and
              c["auth"] == "chatgpt" and c["service_tier"] == "default" and c["attempts"] == 1,
              "different provider, model, effort, tier or retries")
        check(0 <= c["cached_tokens"] <= c["input_tokens"], "invalid cache data")

    events = row["events"]
    check([e["ms"] for e in events if e["kind"] == "delivered"] == [m["delivered"]], "delivery missing")
    starts = [e for e in events if e["kind"] == "tool_start"]
    check(starts and starts[0].get("baseline"), "wrong first command")
    check([e["name"] for e in starts] == [e["name"] for e in events if e["kind"] == "tool_end"],
          "unpaired parent tools")
    workers = row["workers"] or []
    idle = {w["id"] for w in workers if w["status"] == "idle"}
    active = {w["id"] for w in workers} - idle
    seen = {e["agent"] for e in events if e["kind"] == "agent_progress" and e["status"] == "running"}
    check(active == seen and all(c.get("agent_id", "root") in active | {"root"} for c in calls),
          "worker call without activation")
    check(sum(w["standby"] for w in workers) == (3 if row["mode"] in ("standing", "lines") else 0),
          "standby count")
    check(not workers or row["mode"] != "single", "single delegated")
    commands = [e["name"] for e in starts] + [n for w in workers for n in w["tools"] or []]
    tools = {"bash", "parallel"}
    if row["mode"] != "single":
        tools.update(("spawn_agent", "send_message", "list_agents", "wait_agent", "stop_agent"))
    if row["mode"] in ("actor", "standing", "lines"):
        tools.update(("wait_event", "cancel_job"))
    if row["mode"] == "lines":
        tools.add("ask_agent")
    check(set(row["offered_tools"]) == tools and set(commands) <= tools and
          len(commands) == u["tool_calls"], "tool set or count mismatch")
    jobs = {}
    previous = 0
    for e in events:
        check(previous <= e["ms"] <= m["settled"], "event order")
        previous = e["ms"]
        if e["kind"] == "job_start":
            check(e["job"] not in jobs and e["agent"] in active | {"root"}, "invalid job owner or ID")
            jobs[e["job"]] = e["agent"]
        if e["kind"] == "job_end":
            check(jobs.pop(e["job"], None) == e["agent"], "unmatched job end")
    check(not jobs, "missing job completion")
    check(len(active | idle) == len(workers), "duplicate worker ID")
    check(not any(w["tools"] for w in workers if w["id"] in idle), "idle worker reported activity")
    check(sum(e["kind"] == "model_call" for e in events) == sum("agent_id" not in c for c in calls),
          "missing parent model event")
    passed = (row["status"] == "done" and not row["timeout"] and row["receipt_ok"] and
              row["visible"]["passed"] and row["hidden"]["passed"])
    return dict(passed=passed, ack=None if ack is None else ack - m["update"],
                early=ack is not None and ack < m["receipt"], elapsed=m["settled"],
                messages=commands.count("send_message"), asks=commands.count("ask_agent"),
                workers=len(active), standby=sum(w["standby"] and w["id"] in active for w in workers),
                calls=len(calls), total=u["input_tokens"], uncached=u["input_tokens"] - u["cached_tokens"],
                output=u["output_tokens"])


def matched(rows, tasks=TASKS, modes=MODES):
    records = {(r["task"], r["mode"]): r for r in rows}
    check(len(records) == len(rows) and set(records) == {(t, m) for t in tasks for m in modes},
          "incomplete comparison or duplicate trial")
    check(len({(r["model"], r["effort"], r["speed"]) for r in rows}) == 1, "mixed model settings")
    for task in tasks:
        check(len({(r["fix"], r["history"], r["limit_s"], r["max_turns"]) for r in rows
                   if r["task"] == task}) == 1, "unmatched revision, history or limits")
    return {key: coding(r) for key, r in records.items()}


def show_coding(rows, tasks=TASKS, modes=MODES):
    groups = matched(rows, tasks, modes)
    print("| Task | Mode | Pass | Acknowledge (s) | Before receipt | Total (s) | Workers (standby) | Calls | Input | Uncached | Output |")
    print("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for task in (*tasks, "both") if len(tasks) > 1 else tasks:
        for mode in modes:
            trials = [groups[t, mode] for t in tasks] if task == "both" else [groups[task, mode]]
            ack = trials[0]["ack"]
            latency = "—" if len(trials) > 1 or ack is None else f"{ack / 1000:.3f}"
            totals = {k: sum(t[k] for t in trials) for k in trials[0] if k != "ack"}
            print(f"| {task} | {mode} | {totals['passed']}/{len(trials)} | {latency} | {totals['early']} | "
                  f"{totals['elapsed']/1000:.3f} | {totals['workers']} ({totals['standby']}) | {totals['calls']} | "
                  f"{totals['total']:,} | {totals['uncached']:,} | {totals['output']:,} |")
    if "lines" in modes:
        for (_, mode), totals in groups.items():
            print(f"\n{mode}: send_message × {totals['messages']}, ask_agent × {totals['asks']}.")


def peer_result(row):
    if row.get("private_error"):
        return "rejected"
    check(row["injected_ms"] <= row["public_last_ms"] <= row["public_end_ms"] <= row["settled_ms"] and
          row["injected_ms"] <= row["private_end_ms"] <= row["settled_ms"], "invalid reply timing")
    if not (row["public_ok"] and row["record_ok"]) or row["leaked"]:
        return "public failed"
    if not row["answered"]:
        return "no exact reply"
    check(row["sent"] == (0 if row["mode"].startswith("direct") else 1), "wrong delivery path")
    return "in time" if row["private_end_ms"] < row["public_last_ms"] else "late"


def show_peers(rows):
    check(len({(r["mode"], r["repeat"]) for r in rows}) == len(rows), "duplicate peer probe")
    groups = collections.defaultdict(list)
    for r in rows:
        groups[r["mode"]].append(r)
    print("\n| Mode | Outcomes in order | Exact private reply latency (s) | Input | Output |")
    print("|---|---|---|---:|---:|")
    for mode, trials in groups.items():
        trials.sort(key=lambda t: t["repeat"])
        results = ", ".join(map(peer_result, trials))
        latency = ", ".join(f"{(t['private_end_ms'] - t['injected_ms']) / 1000:.3f}" for t in trials if t.get("answered"))
        calls = [c for t in trials for c in t["calls"]]
        print(f"| {mode} | {results} | {latency or '—'} | {sum(c['input'] for c in calls):,} | {sum(c['output'] for c in calls):,} |")


def activity(events):
    """Use only the root journal. It already includes each worker charge once."""
    calls = collections.defaultdict(list)
    transfers = {}
    for e in events:
        if e.get("type") == "model_call":
            calls[e.get("agent_id", "root")].append(e)
        if e.get("type") != "agent_activity":
            continue
        label, stamp = e["event"], e["timestamp"]
        if label == "queued":
            key = e["message_id"]
            check(key not in transfers, "duplicate message ID")
            transfers[key] = e
            target = f" (snapshot of {e['target_id']})" if e.get("target_id") else ""
            yield f"{stamp}  {e['from']} → {e['to']}  {e['kind']} {key}{target}"
        elif label == "received":
            key = e["message_id"]
            check(key in transfers and e["delay_us"] >= 0, "missing send or duplicate receipt")
            recipient = transfers.pop(key)["to"]
            yield f"{stamp}  {recipient} received {key} via {e['via']} after {e['delay_us']/1000:.3f} ms"
        elif label in ("worker_started", "worker_finished", "job_started", "job_finished"):
            detail = e.get("context", e.get("name", ""))
            duration = f" {e['duration_us']/1e6:.3f} s" if "duration_us" in e else ""
            yield f"{stamp}  {e['agent_id']} {label} {e.get('run_id', e.get('job_id'))} {detail}{duration}"
    for key in transfers:
        yield f"No receipt recorded for {key}"
    for agent, rows in calls.items():
        def total(key):
            if any(r.get(key) is None for r in rows):
                return "unknown"
            return f"{sum(r[key] for r in rows):,}"
        yield (f"{agent}: {len(rows)} model calls · {total('duration_ms')} model ms · "
               f"{total('input_tokens')} input ({total('cached_tokens')} cached) · {total('output_tokens')} output")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--session", type=Path, help="show a local root session.jsonl instead of the pilot")
    parser.add_argument("--coding", type=Path, default=HERE / "actors.jsonl")
    parser.add_argument("--pair", type=Path, default=HERE / "pair.jsonl")
    parser.add_argument("--peers", type=Path, default=HERE / "peers.jsonl")
    parser.add_argument("--lines", type=Path, default=HERE / "lines.jsonl")
    args = parser.parse_args()
    try:
        if args.session:
            with args.session.open() as journal:
                for line in activity(json.loads(row) for row in journal):
                    print(line)
            return
        coding_rows, peers, lines = map(load, (args.coding, args.peers, args.lines))
        show_coding(coding_rows)
        pair = load(args.pair)
        print("\nSeparate follow-up (updated runtime)\n")
        show_coding(pair, ("settings",), ("lines", "standing"))
        show_peers(peers)
        for line in lines:
            if line["passed"]:
                check(line["public_first_ms"] < line["asked_ms"] <= line["private_ms"] <=
                      line["next_caller_ms"] < line["public_last_ms"], "missing live overlap")
            print(f"\nLive tool {line['commit']}: {line.get('reason', 'passed')}; {line['calls']} calls.")
        calls = [dict(input=c["input_tokens"], cached=c["cached_tokens"], output=c["output_tokens"])
                 for r in coding_rows + pair for c in r["calls"]] + [c for r in peers for c in r["calls"]]
        usage = {k: sum(c[k] for c in calls + lines) for k in ("input", "cached", "output")}
        print(f"\nRecorded usage: {len(calls) + sum(r['calls'] for r in lines)} rows; "
              f"{usage['input']:,} input ({usage['cached']:,} cached), {usage['output']:,} output.")
    except (ValueError, KeyError, TypeError, OSError) as err:
        parser.error(str(err))


if __name__ == "__main__":
    main()
