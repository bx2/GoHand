"""Check manually transcribed worker figures against the source traces, not the parent answers."""

import collections
import csv

import report


TRACES = {'practice1': ('actors', 'standing'), 'practice2': ('actors', 'actor'),
          'recall1': ('pair', 'lines'), 'recall2': ('pair', 'standing'),
          'show-transfer': ('pair', 'lines'), 'show-recall': ('pair', 'lines'), 'show-drift': ('pair', 'standing')}


def reference(task):
    source, mode = TRACES[task]
    traces = report.read(report.HERE.parent / 'replay' / (source + '.jsonl'))
    trace, = [r for r in traces if r['task'] == 'settings' and r['mode'] == mode]
    drift = task == 'show-drift'
    marks = trace['marks']
    messages = sum(e['kind'] == 'tool_start' and e.get('name') == 'send_message' for e in trace['events'])
    if not drift:
        messages += sum((w.get('tools') or []).count('send_message') for w in trace['workers'])
    worker_input = sum(c['input_tokens'] - (0 if drift else c['cached_tokens']) for c in trace['calls'] if c.get('agent_id'))
    return dict(ack_ms=marks['ack'] - marks['delivered' if drift else 'update'], messages=messages, worker_input=worker_input)


def score(rows, observations):
    pending = {r['id']: r for r in rows if r['task'] in TRACES and r['executor'] == 'requested' and r['workers']}
    keys = {task: reference(task) for task in TRACES}
    results = {}
    for item in observations:
        key = item['id']
        report.require(key in pending, 'unknown or repeated handoff: ' + key)
        r = pending.pop(key)
        want = keys[r['task']]
        report.require(set(item) == {'id', 'assignment', *want} and r['workers'] == 1, 'one assignment per row')
        report.require(item['assignment'] in ('definition', 'lookup', 'unspecified'), 'unrecognized assignment')
        verdicts = {}
        for field, expected in want.items():
            v = item[field]
            if v in ('?', ''):
                verdicts[field] = 'unresolved' if v else 'unscored'
            else:
                report.require(v.isdecimal() and not r['timeout'], 'unexpected worker value')
                verdicts[field] = 'right' if int(v) == expected else 'conflict'
        results[key] = verdicts
    report.require(not pending, 'missing handoffs')
    return results


def run():
    rows = []
    for source in ('study', 'recall', 'discovery'):
        rows.extend(report.read(report.HERE / (source + '.jsonl')))
    with (report.HERE / 'handoffs.csv').open() as f:
        verdicts = score(rows, csv.DictReader(f))
    groups = {g: [r for r in rows if r['id'] in verdicts and r['id'].startswith(g)]
              for g in ('practice', 'recall', 'show')}
    lesson = report.read(report.HERE / 'lesson.jsonl')
    with (report.HERE / 'lesson-handoffs.csv').open() as f:
        verdicts.update(score(lesson, csv.DictReader(f)))
    for version in report.LESSONS:
        groups['lesson-' + version] = [r for r in lesson if r['memory'].endswith('-' + version)]
    print('| Block | Tasks | Parent exact | With worker conflict | Right | Conflicting | Unresolved | Unscored |')
    print('|---|---:|---:|---:|---:|---:|---:|---:|')
    for group, block in groups.items():
        values = [verdicts[r['id']].values() for r in block]
        fields = collections.Counter(v for entry in values for v in entry)
        print(f"| {group} | {len(block)} | {sum(r['passed'] for r in block)} | "
              f"{sum('conflict' in entry for entry in values)} | {fields['right']} | {fields['conflict']} | "
              f"{fields['unresolved']} | {fields['unscored']} |")


if __name__ == '__main__':
    run()
