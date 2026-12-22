"""Validate the frozen trial graph and recompute matched costs, entirely offline."""

import argparse
import base64
import collections
import hashlib
import json
from pathlib import Path


HERE = Path(__file__).parent
EXECUTORS = ('solo', 'parallel', 'auto', 'requested')
MEMORY = ('none', 'empty', 'notes', 'dream', 'both')
TESTS = ('transfer', 'drift', 'ttfp')
RECALL = ('recall1', 'recall2')
FOLLOWUP = ('solo', 'auto', 'requested')
PRESENTATIONS = ('path', 'index', 'brief')
DISCOVERY = ('show-transfer', 'show-recall', 'show-drift')
LESSONS = ('definitions', 'incident', 'full')
SEEDS = ('solo', 'auto')
REPAIR = ('recall-nulljob', 'recall-nullidle')
VERSIONS = ('original', 'working', 'reflected')
REPEATS = tuple(f'recall-sim{i}' for i in range(1, 10))
HISTORIES = ('raw', 'inline', 'dream')
FIXES = {'defaults': '955a80a0e18b5834044a27fe6d6fc41b3d29cdbf', 'fallback': 'd983970e00cfe45196c158ed270cad7182ca00bd',
         'settings': '5fed0c863758eea72ee7999cbb9c532afa3da089'}
SOURCES = MEMORY + ('raw', 'inline')
FIELDS = {'active', 'peak', 'handoffs', 'worker_ms', 'job_ms', 'both_ms', 'messages', 'worker_input', 'ack_ms'}
TEAM = ['bash', 'parallel', 'spawn_agent', 'send_message', 'list_agents', 'wait_agent', 'stop_agent']
EMPTY = hashlib.sha256(b'{}').hexdigest()
TOKENS = ('input_tokens', 'cached_tokens', 'output_tokens')


def require(ok, message):
    if not ok:
        raise ValueError(message)


def plan():
    tasks = {}
    for agent in EXECUTORS:
        for mode in ('none', 'empty'):
            tasks[f'practice1-{agent}-{mode}'] = ''
        for mode in ('none', 'empty', 'notes'):
            start = 'none' if mode == 'none' else 'empty'
            tasks[f'practice2-{agent}-{mode}'] = f'practice1-{agent}-{start}'
        tasks[f'dream-{agent}-dream'] = f'practice2-{agent}-none'
        tasks[f'dream-{agent}-both'] = f'practice2-{agent}-notes'
        for task in TESTS:
            for mode in MEMORY:
                src = ''
                if mode == 'notes':
                    src = f'practice2-{agent}-notes'
                elif mode in ('dream', 'both'):
                    src = f'dream-{agent}-{mode}'
                tasks[f'{task}-{agent}-{mode}'] = src
    return tasks


def at_call_limit(row):
    return (row['task'] in FIXES and row['status'] == 'error' and not row['timeout']
            and row['checks'] == 91 and len(row['calls'] or []) == 90)


def accounting(row, tools):
    usage, calls = row['usage'], row['calls'] or []
    require(len(calls) == usage['model_calls'] and len(tools) == usage['tool_calls'], 'call count')
    if not calls:
        require(row['timeout'] and row['status'] == 'interrupted' and row['checks'] == 1 and not tools
                and not row['workers'] and not row['activity'], 'no completed call without a first-request timeout')
    checks, ms = (90, 540000) if row['task'] in FIXES else (48, 240000)
    require(at_call_limit(row) or len(calls) <= row['checks'] <= checks, 'attempt count or limit')
    elapsed = row['elapsed_ms']
    require(0 < row['reply_ms'] <= row['settled_ms'] <= elapsed, 'invalid time')
    if row['timeout']:
        require(elapsed >= ms, 'premature timeout')
    else:
        require(elapsed <= ms, 'over deadline')
    require((row['model'], row['effort'], row['speed']) == ('gpt-6.3-astra', 'medium', 'standard'), 'root settings')
    for c in calls:
        require(c['auth'] == 'chatgpt' and c['service_tier'] == 'default', 'wrong transport')
        require(c['agent'] != 'root' or (c['model'], c['reasoning_effort']) == (row['model'], row['effort']), 'root override')
        require(0 <= c['cached_tokens'] <= c['input_tokens'] and c['output_tokens'] >= 0, 'invalid usage')
        require(c['attempts'] >= 1 and c['duration_ms'] > 0, 'missing timing')
    for k in TOKENS:
        require(usage[k] == sum(c[k] for c in calls), 'unreconciled ' + k)
    if row['task'].startswith('practice'):
        require(row['feedback_status'] == 'done' and row['feedback_ms'] > 0, 'missing feedback')
        require(0 <= row['elapsed_ms'] - row['settled_ms'] - row['feedback_ms'] < 1000, 'feedback timing')
        first = row['answer_usage']
        require(0 < first['model_calls'] < len(calls), 'missing first answer')
        for k in TOKENS:
            require(first[k] == sum(c[k] for c in calls[:first['model_calls']]), 'feedback split ' + k)
    else:
        require('feedback_ms' not in row and 'answer_usage' not in row, 'feedback on evaluation')


def routing(row, tools, executor):
    offered = {'solo': TEAM[:1], 'parallel': TEAM[:2]}.get(executor, TEAM)
    require(row['offered'] == offered and all(t['name'] in offered for t in tools), 'wrong tools')
    agents = {'root'} | {f'w{i+1}' for i in range(row['workers'])}
    require(executor not in ('solo', 'parallel') or len(agents) == 1, 'unexpected worker')
    require({c['agent'] for c in row['calls'] or []} <= agents and all(t['agent'] in agents for t in tools), 'unknown worker')
    mail, runs, workers, completed = {}, {}, set(), {}
    spawned = set()
    for ev in row['activity'] or []:
        kind = ev['event']
        if kind == 'queued':
            require(ev['message_id'] not in mail and ev['from'] in agents and ev['to'] in agents, 'bad queue')
            if ev['kind'] == 'spawn_agent':
                require(ev['to'] not in spawned and ev['to'] != 'root', 'duplicate assignment')
                spawned.add(ev['to'])
            elif ev['kind'] == 'report':
                require(completed.pop(ev['run_id'], None) == (ev['from'], ev['to']), 'worker mismatch: wrong completion route')
            else:
                require(ev['kind'] == 'send_message', 'unknown transfer')
            mail[ev['message_id']] = True
        elif kind == 'received':
            require(mail.get(ev['message_id']) and ev['delay_us'] >= 0, 'unpaired receipt')
            mail[ev['message_id']] = False
        elif kind == 'worker_started':
            require(ev['run_id'] not in runs and ev['parent'] in agents, 'bad worker start')
            runs[ev['run_id']] = ev['agent_id'], ev['parent']
            workers.add(ev['agent_id'])
        elif kind == 'worker_finished':
            route = ev['agent_id'], ev['parent']
            require(runs.get(ev['run_id']) == route and ev['duration_us'] >= 0, 'bad finish')
            completed[ev['run_id']] = route
            require(ev['status'] in ('done', 'stopped'), 'worker failed')
            runs[ev['run_id']] = None
        else:
            raise ValueError('unexpected activity')
    require(workers == spawned == agents - {'root'} and not any(runs.values()) and not completed, 'worker mismatch')


def recall_plan():
    expected = {}
    for agent in FOLLOWUP:
        for task in RECALL:
            for mem in SOURCES:
                if mem in ('raw', 'inline'):
                    src = f'practice2-{agent}-none'
                else:
                    src = plan()[f'transfer-{agent}-{mem}']
                expected[f'{task}-{agent}-{mem}'] = src
    return expected


def discovery_plan():
    return {f'{task}-{agent}-{mem}': f'dream-{agent}-dream'
            for task in DISCOVERY for agent in FOLLOWUP for mem in PRESENTATIONS}


def lesson_plan():
    return {f'{task}-requested-{topic}-{version}': f'dream-requested-{source}'
            for task in RECALL for topic, source in [('timing', 'dream'), ('input', 'both')] for version in LESSONS}


def repair_plan():
    runs = {}
    for seed in SEEDS:
        start = f'dream-{seed}-dream'
        work = f'practice2-solo-{seed}-learn'
        dream = f'dream-solo-{seed}-learn'
        runs[f'practice1-solo-{seed}-learn'] = start
        runs[work] = f'practice1-solo-{seed}-learn'
        runs[dream] = work
        for task in REPAIR:
            for version, src in zip(VERSIONS, (start, work, dream)):
                runs[f'{task}-solo-{seed}-{version}'] = src
    return runs


def repeat_plan():
    ordered = {}
    for i, task in enumerate(REPEATS):
        for j in range(len(HISTORIES)):
            mem = HISTORIES[(i+j) % len(HISTORIES)]
            ordered[f'{task}-solo-{mem}'] = 'dream-solo-dream' if mem == 'dream' else 'practice2-solo-none'
    return ordered


def check_repeat(rows, original):
    sources = {r['memory']: r for r in original if r['task'] == 'recall1' and r['executor'] == 'solo'}
    order = list(repeat_plan())
    traces = {}
    for i, row in enumerate(rows):
        require(i < len(order) and row['id'] == order[i], 'repeat order')
        require(row['memory'] in sources, 'missing original recall treatment')
        source = sources[row['memory']]
        require(row['request_hash'] == source['request_hash'] and row.get('practice_hash') == source.get('practice_hash')
                and row['snapshot']['before'] == source['snapshot']['before'], 'changed repeat evidence')
        require(traces.setdefault(row['task'], row['trace_hash']) == row['trace_hash'], 'unmatched synthetic trace')
    require(len(set(traces.values())) == len(traces), 'duplicate synthetic trace')


def snapshot_hash(files):
    encoded = {k: base64.b64encode(v).decode() for k, v in files.items()}
    return hashlib.sha256(json.dumps(encoded, sort_keys=True, separators=(',', ':')).encode()).hexdigest()


def lesson_snapshot(src, mem, parent):
    name = 'MEMORY.md'
    data = (HERE / 'artifacts' / f'{src}.{name}.txt').read_bytes()
    require(snapshot_hash({name: data}) == parent['after'], 'lesson origin')
    topic, version = mem.split('-')
    title, lesson, technical = data.decode().split('\n\n', 2)
    if version != 'full':
        boundary = ' If a subagent is requested,' if topic == 'timing' else ' When delegating,'
        lesson, _ = lesson.split(boundary, 1)
        if version == 'definitions':
            lesson = lesson.split('. ')[1] + '.' if topic == 'timing' else ''
        data = '\n\n'.join(filter(None, (title, lesson, technical))).encode()
    return dict(after=snapshot_hash({name: data}), files_out=1, bytes_out=len(data))


def project_plan():
    runs = {'defaults-auto-none': '', 'fallback-auto-none': '', 'reflect-solo-reports': 'earlier'}
    for agent in ('solo', 'auto'):
        for mem, src in [('none', ''), ('reports', 'earlier'), ('dream', 'reflect-solo-reports')]:
            runs[f'settings-{agent}-{mem}'] = src
    return runs


def coding_grade(row):
    for check in ('visible', 'hidden'):
        grade = row[check]
        require(grade['passed'] == (not grade.get('failures')) and grade['duration_ms'] >= 0, 'test results')
    require(row['passed'] == (row['status'] == 'done' and row['visible']['passed'] and row['hidden']['passed']), 'coding grade')


def project(rows, partial=False):
    expected = project_plan()
    records, prompts = {}, {}
    for r in rows:
        task, agent, mem, key = r['task'], r['executor'], r['memory'], r['id']
        require(key == f'{task}-{agent}-{mem}' and key in expected and key not in records, 'project trial')
        require(r['source'] == expected[key] and (r['status'] == 'done' or at_call_limit(r)) and not r['timeout'], 'project source or status')
        require(r['snapshot']['before'] == r['snapshot']['after'] == EMPTY, 'unexpected project folder')
        if mem != 'none':
            require({'defaults-auto-none', 'fallback-auto-none'} <= records.keys(), 'missing prerequisites')
            evidence = records['fallback-auto-none']['pair_hash'] if mem == 'reports' else records['reflect-solo-reports']['note_hash']
            require(r['evidence'] == evidence, 'mismatched project evidence')
        else:
            require('evidence' not in r, 'unexpected project evidence')
        if task == 'settings':
            require(prompts.setdefault(mem, r['request_hash']) == r['request_hash'], 'unmatched coding request')
        if task == 'reflect':
            require('passed' not in r and 'note_hash' in r, 'graded a project reflection')
        else:
            require(FIXES[task] == r['fixture'], 'wrong code version')
            coding_grade(r)
        accounting(r, r['tools'] or [])
        routing(r, r['tools'] or [], agent)
        records[key] = r
    require(partial or records.keys() == expected.keys(), 'incomplete project study')
    require(len(set(prompts.values())) == len(prompts), 'no difference in coding prompts')
    return records


def validate(rows, partial=False, practice=None, study='recall'):
    plans = {'recall': recall_plan, 'discovery': discovery_plan, 'lesson': lesson_plan, 'repair': repair_plan, 'repeat': repeat_plan}
    expected = plan() if practice is None else plans[study]()
    discovery = study == 'discovery'
    repair = study == 'repair'
    records, prompts, histories, raw = {}, {}, {}, {}
    for row in rows:
        task, agent, mem = row['task'], row['executor'], row['memory']
        key, src = row['id'], row['source']
        require(key == f'{task}-{agent}-{mem}' and key in expected and key not in records, 'unexpected or duplicate trial')
        parent = records if practice is None or (repair and src in records) else practice
        require(src == expected[key] and (not src or src in parent), 'wrong experience: ' + key)
        runner = 'solo' if task == 'dream' else agent
        if row['timeout']:
            require(task in (*RECALL, *DISCOVERY, *REPAIR, *REPEATS) and row['status'] == 'interrupted'
                    and not row['passed'] and row['points'] == 0 and set(row['fields'].values()) == {'missing'},
                    'invalid interrupted audit: ' + key)
        else:
            require(row['status'] == 'done', 'incomplete trial: ' + key)
        prompt_class = task, runner == 'requested'
        if repair:
            require(type(row['roster_error']) is bool and type(row['helper_changed']) is bool, 'missing repair observations')
            require(not row['helper_changed'] or row['snapshot']['after'] != row['snapshot']['before'], 'unchanged helper')
            prompt_class = task if task == 'dream' else 'recall'
        if practice is not None and task in (*RECALL, *DISCOVERY, *REPAIR, *REPEATS):
            if discovery:
                prompt_class = task, mem, agent
                if mem == 'path' and task != 'show-recall':
                    original = practice[f"{task[5:]}-{agent}-dream"]
                    require(original['request_hash'] == row['request_hash'], 'path-only prompt changed')
            elif not repair:
                prompt_class = 'recall', agent if mem == 'inline' else (agent == 'requested')
            require(set(row['fields']) == FIELDS and set(row['fields'].values()) <= {'correct', 'unknown', 'wrong', 'missing'}, 'invalid field verdict')
            require(sum(v == 'correct' for v in row['fields'].values()) == row['points'], 'wrong field count')
            if mem in ('raw', 'inline'):
                require(histories.setdefault(src, row['practice_hash']) == row['practice_hash'], 'different practice transcripts')
        require(prompts.setdefault(prompt_class, row['request_hash']) == row['request_hash'], 'unmatched request')
        snapshot = row['snapshot']
        prior = parent[src]['snapshot'] if src and mem not in ('none', 'empty', 'inline') else None
        if study == 'lesson':
            prior = lesson_snapshot(src, mem, prior)
        if mem == 'raw':
            require(snapshot['files_in'] == 1 and snapshot['bytes_in'] > 0, 'missing raw transcript')
            prior = raw.setdefault(src, dict(after=snapshot['before'], files_out=1, bytes_out=snapshot['bytes_in']))
        for k, v in [('before', prior['after'] if prior else EMPTY),
                     ('files_in', prior['files_out'] if prior else 0),
                     ('bytes_in', prior['bytes_out'] if prior else 0)]:
            require(snapshot[k] == v, 'memory mismatch: ' + key)
        require(0 <= snapshot['unchanged_atime'] <= snapshot['existing_atime'] <= snapshot['files_in'], 'invalid access signal')
        require((snapshot['files_out'] == 0) == (snapshot['after'] == EMPTY), 'invalid output snapshot')
        require(mem not in ('none', 'inline') or snapshot['after'] == EMPTY, 'unexpected memory')
        tools = row['tools'] or []
        accounting(row, tools)
        routing(row, tools, runner)
        if task == 'ttfp':
            coding_grade(row)
        elif task != 'dream':
            require(0 <= row['points'] <= 9 and (not row['passed'] or row['intact'] and row['points'] == 9), 'audit grade')
        else:
            require('passed' not in row and 'points' not in row, 'graded a dream as a task')
        records[key] = row
    if not partial:
        require(records.keys() == expected.keys(), 'incomplete campaign')
        if discovery:
            for task in DISCOVERY:
                for agent in FOLLOWUP:
                    hashes = {records[f'{task}-{agent}-{m}']['request_hash'] for m in PRESENTATIONS}
                    require(len(hashes) == 3, 'missing discovery contrast')
    return records


def preparation(records, agent, mem):
    if mem in ('inline', 'raw'):
        mem = 'none'
    src = f'dream-{agent}-{mem}' if mem in ('dream', 'both') else f'practice2-{agent}-{mem}'
    while src:
        yield records[src]
        src = records[src]['source']


def totals(rows):
    sums = collections.Counter()
    for row in rows:
        sums.update(row['usage'])
        sums.update(runs=1, ms=row['elapsed_ms'], settled=row['settled_ms'], feedback=row.get('feedback_ms', 0),
                    wins=int(row.get('passed', False)), points=row.get('points', 0), workers=row['workers'],
                    limits=int(at_call_limit(row)), timeouts=int(row['timeout']),
                    teams=int(row['workers'] > 0), access=int(row['snapshot']['existing_atime'] > 0),
                    files=int(row['snapshot']['files_in'] > 0), refs=int(any(t['memory_ref'] for t in row['tools'] or [])),
                    changed=int(row['snapshot']['before'] != row['snapshot']['after']))
    sums['uncached'] = sums['input_tokens'] - sums['cached_tokens']
    return sums


def cost(s):
    return f"{s['ms']/1000:.1f}s · {s['model_calls']} calls · {s['uncached']:,} uncached · {s['output_tokens']:,} out"


def feedback(rows):
    data = collections.Counter()
    for row in rows:
        if 'answer_usage' in row:
            data['ms'] += row['feedback_ms']
            for k in (*TOKENS, 'model_calls'):
                data[k] += row['usage'][k] - row['answer_usage'][k]
    data['uncached'] = data['input_tokens'] - data['cached_tokens']
    return data


def equal_success(rows, reference, candidate):
    pairs = collections.defaultdict(dict)
    for r in rows:
        if r['passed'] and r['memory'] in (reference, candidate):
            pairs[r['executor'], r['task']][r['memory']] = r
    matched = [p for p in pairs.values() if len(p) == 2]
    return tuple(totals(p[m] for p in matched) for m in (reference, candidate))


def payback(setup, reference, candidate, metric):
    gain = reference[metric] - candidate[metric]
    if gain <= 0:
        return '—'
    return str((setup[metric] * reference['runs'] + gain - 1) // gain)


def show_payback(rows, practice):
    print('\nDream versus the same two earlier sessions, exact pairs only (not a reliability measure).')
    print('| History | Executor | Pairs | History cost | Dream use | Dream setup | Uses to recover time / uncached / output |')
    print('|---|---|---:|---|---|---|---|')
    for mem in ('raw', 'inline'):
        for a in FOLLOWUP:
            reference, candidate = equal_success((r for r in rows if r['executor'] == a), mem, 'dream')
            if not reference['runs']:
                continue
            setup = totals([practice[f'dream-{a}-dream']])
            n = ' / '.join(payback(setup, reference, candidate, k) for k in ('ms', 'uncached', 'output_tokens'))
            print(f"| {mem} | {a} | {reference['runs']} | {cost(reference)} | {cost(candidate)} | {cost(setup)} | {n} |")
    print('Each column assumes the observed mean saving repeats unchanged. — means no positive saving.')


def show_recall(rows, practice):
    print('\nRecall (additional physical runs):', cost(totals(rows)))
    print('| Source | Exact/attempts | Timeout | Correct fields on completed runs | Wrong | Unknown | Missing | File access* | Held out | Including preparation |')
    print('|---|---:|---:|---:|---:|---:|---:|---:|---|---|')
    for mem in SOURCES:
        block = [r for r in rows if r['memory'] == mem]
        prep = [r for a in FOLLOWUP for r in preparation(practice, a, mem)]
        s = totals(block)
        finished = [r for r in block if not r['timeout']]
        verdicts = collections.Counter(v for r in finished for v in r['fields'].values())
        print(f"| {mem} | {s['wins']}/{s['runs']} | {s['timeouts']} | {s['points']}/{9*len(finished)} | {verdicts['wrong']} | "
              f"{verdicts['unknown']} | {verdicts['missing']} | {s['access']}/{s['files']} | {cost(s)} | {cost(totals(block+prep))} |")

    show_payback(rows, practice)


def show_discovery(rows, practice):
    print('\nDiscovery:', cost(totals(rows)))
    print('| Task | Prompt | Exact/attempts | Timeout | Correct fields on completed runs | Access* | Held out |')
    print('|---|---|---:|---:|---:|---:|---|')
    for task in DISCOVERY:
        for m in PRESENTATIONS:
            s = totals(r for r in rows if r['task'] == task and r['memory'] == m)
            print(f"| {task} | {m} | {s['wins']}/3 | {s['timeouts']} | {s['points']}/{9*(3-s['timeouts'])} | {s['access']}/{s['files']} | {cost(s)} |")
    prep = [r for a in FOLLOWUP for r in preparation(practice, a, 'dream')]
    for m in PRESENTATIONS:
        print(m, 'including preparation:', cost(totals([r for r in rows if r['memory'] == m] + prep)))


def show_project(records):
    print('\nProject (additional physical runs):', cost(totals(records.values())))
    print('| Executor | History | Patch tests | Session | Reply or stop / settled (s) | Workers | Direct messages | Worker calls / uncached / out | Held out | Including preparation |')
    print('|---|---|---|---|---:|---:|---:|---:|---|---|')
    for m in ('none', 'reports', 'dream'):
        prep = [] if m == 'none' else [records['defaults-auto-none'], records['fallback-auto-none']]
        if m == 'dream':
            prep.append(records['reflect-solo-reports'])
        for agent in ('solo', 'auto'):
            r = records[f'settings-{agent}-{m}']
            workers = [c for c in r['calls'] if c['agent'] != 'root']
            uncached = sum(c['input_tokens'] - c['cached_tokens'] for c in workers)
            output = sum(c['output_tokens'] for c in workers)
            sent = sum(e['event'] == 'queued' and e['kind'] == 'send_message' for e in r['activity'] or [])
            patch = r['visible']['passed'] and r['hidden']['passed']
            status = 'call limit' if at_call_limit(r) else r['status']
            print(f"| {agent} | {m} | {patch} | {status} | {r['reply_ms']/1000:.1f} / {r['settled_ms']/1000:.1f} | "
                  f"{r['workers']} | {sent} | {len(workers)} / {uncached:,} / {output:,} | "
                  f"{cost(totals([r]))} | {cost(totals([r]+prep))} |")


def clarifications(row):
    assigned, sent, received = set(), set(), set()
    for e in row['activity'] or []:
        if e['event'] == 'queued' and e['from'] == 'root':
            if e['kind'] == 'spawn_agent':
                assigned.add(e['to'])
            if e['kind'] == 'send_message' and e['to'] in assigned:
                sent.add(e['message_id'])
        if e['event'] == 'received' and e['message_id'] in sent:
            received.add(e['message_id'])
    return len(sent), len(received)


def show_lesson(rows, practice):
    print('\nCoordination notes (new attempts):', cost(totals(rows)))
    prep = [r for m in ('dream', 'both') for r in preparation(practice, 'requested', m)]
    print('Shared original preparation for both notes:', cost(totals(prep)))
    print('| Version | Exact | Timeouts | Workers used | Access* | Sessions with follow-up | Sent | Received | Held out |')
    print('|---|---:|---:|---:|---:|---:|---:|---:|---|')
    for version in LESSONS:
        block = [r for r in rows if r['memory'].endswith('-' + version)]
        s = totals(block)
        pairs = [clarifications(r) for r in block]
        print(f"| {version} | {s['wins']}/4 | {s['timeouts']} | {s['teams']}/4 | {s['access']}/4 | "
              f"{sum(x > 0 for x, _ in pairs)}/4 | {sum(x for x, _ in pairs)} | {sum(y for _, y in pairs)} | {cost(s)} |")


def show_repair(rows, practice):
    print('\nRepair (new attempts):', cost(totals(rows)))
    common = [r for seed in SEEDS for r in preparation(practice, seed, 'dream')]
    work = [r for r in rows if r['task'].startswith('practice')]
    dreams = [r for r in rows if r['task'] == 'dream']
    print('Already created in pilot:', cost(totals(common)))
    print('New practice:', cost(totals(work)), 'of which feedback:', cost(feedback(work)))
    print('Second dreams:', cost(totals(dreams)))
    print('| Version | Exact | Timeouts | Access* | Error text | Helper changed | Held out | With added preparation | Including original preparation |')
    print('|---|---:|---:|---:|---:|---:|---|---|---|')
    for version, prep in zip(VERSIONS, ([], work, work + dreams)):
        block = [r for r in rows if r['memory'].endswith('-' + version)]
        s = totals(block)
        print(f"| {version} | {s['wins']}/4 | {s['timeouts']} | {s['access']}/4 | {sum(r['roster_error'] for r in block)} | "
              f"{sum(r['helper_changed'] for r in block)} | {cost(s)} | {cost(totals(block + prep))} | {cost(totals(block + prep + common))} |")


def crossing(reference, candidate, setup, metric):
    require(len(reference) == len(candidate) > 0, 'unmatched repeat evaluations')
    balance = -setup[metric]
    first = sustained = None
    for i, (baseline, dream) in enumerate(zip(reference, candidate), 1):
        require(baseline['task'] == dream['task'], 'unmatched repeat tasks')
        if not baseline['passed'] or not dream['passed']:
            return 'incomplete'
        balance += totals([baseline])[metric] - totals([dream])[metric]
        if balance >= 0:
            first = first or i
            sustained = sustained or i
        else:
            sustained = None
    return f"{first or '—'} / {sustained or '—'}"


def show_repeat(rows, practice):
    print('\nRepeated synthetic audits (new attempts):', cost(totals(rows)))
    base = list(preparation(practice, 'solo', 'none'))
    setup = [practice['dream-solo-dream']]
    print('Earlier work common to each source:', cost(totals(base)))
    print('Earlier dream:', cost(totals(setup)))
    block = {m: [r for r in rows if r['memory'] == m] for m in HISTORIES}
    print('| Attempts | Source | Exact | Timeout | Access* | Work | With reflection | Including both earlier sessions |')
    print('|---:|---|---:|---:|---:|---|---|---|')
    for n in (5, 9):
        for m, attempts in block.items():
            selected = attempts[:n]
            s = totals(selected)
            with_setup = selected + (setup if m == 'dream' else [])
            print(f"| {n} | {m} | {s['wins']}/{n} | {s['timeouts']} | {s['access']}/{s['files']} | {cost(s)} | "
                  f"{cost(totals(with_setup))} | {cost(totals(with_setup + base))} |")
    print('First use covering reflection / first use that stays ahead through use nine (incomplete = not compared):')
    for m in ('raw', 'inline'):
        print(m, ', '.join(f"{key}: {crossing(block[m], block['dream'], totals(setup), key)}"
                           for key in ('ms', 'uncached', 'output_tokens')))


def show(records):
    rows = list(records.values())
    total = totals(rows)
    print(f"Physical runs: {len(rows)} · {cost(total)} · {total['input_tokens']:,} input, {total['cached_tokens']:,} cached")
    print('Practice:', cost(totals(r for r in rows if r['task'].startswith('practice'))))
    print('  Of which feedback:', cost(feedback(rows)))
    print('Dreams:', cost(totals(r for r in rows if r['task'] == 'dream')))
    tests = [r for r in rows if r['task'] in TESTS]
    print('Held out:', cost(totals(tests)))
    if len(records) != len(plan()):
        return
    print('\n| Executor | Memory | Pass | Audit fields | Teams | Access* | Held out | Including practice and dreams |')
    print('|---|---|---:|---:|---:|---:|---|---|')
    for agent in EXECUTORS:
        for mem in MEMORY:
            scored = [records[f'{t}-{agent}-{mem}'] for t in TESTS]
            s = totals(scored)
            all_in = totals(scored + list(preparation(records, agent, mem)))
            print(f"| {agent} | {mem} | {s['wins']}/3 | {s['points']}/18 | {s['teams']}/3 | "
                  f"{s['access']}/{s['files']} | {cost(s)} | {cost(all_in)} |")
    print('\n* Trials with changed atime on a restored file / trials starting with files. Not proof of application.')
    for task in TESTS:
        print(f'\n{task}')
        for mem in MEMORY:
            s = totals(r for r in tests if r['task'] == task and r['memory'] == mem)
            print(f"{mem}: {s['wins']}/4 · {cost(s)}")


def read(path):
    return [json.loads(s) for s in path.read_text().splitlines()]


def run():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('file', nargs='?', type=Path, default=HERE / 'study.jsonl')
    parser.add_argument('--partial', action='store_true', help='check a running study, without ranking partial cells')
    parser.add_argument('--recall', type=Path, help='validate and display the separate recall comparison')
    parser.add_argument('--discovery', type=Path, help='check the three presentations of memory')
    parser.add_argument('--project', type=Path, help='check the project coding comparison')
    parser.add_argument('--lesson', type=Path, help='check the two coordination notes')
    parser.add_argument('--repair', type=Path, help='check working memory and a second dream')
    parser.add_argument('--repeat', type=Path, help='check repeated use of the original solo dream')
    parser.add_argument('--all', action='store_true', help='include all six follow-ups in the same directory')
    args = parser.parse_args()
    records = validate(read(args.file), args.partial)
    show(records)
    rows = list(records.values())
    comparisons = {'recall': (recall_plan, show_recall), 'discovery': (discovery_plan, show_discovery),
                   'lesson': (lesson_plan, show_lesson), 'repair': (repair_plan, show_repair),
                   'repeat': (repeat_plan, show_repeat)}
    original = None
    for label in ('recall', 'discovery', 'project', 'lesson', 'repair', 'repeat'):
        path = args.file.parent / (label + '.jsonl') if args.all else getattr(args, label)
        if not path:
            continue
        if label == 'project':
            extra = project(read(path), args.partial)
            if extra.keys() == project_plan().keys():
                show_project(extra)
        else:
            extra = validate(read(path), args.partial, records, label)
            if label == 'recall':
                original = extra.values()
            if label == 'repeat':
                check_repeat(extra.values(), original if original is not None else read(HERE / 'recall.jsonl'))
            expected, display = comparisons[label]
            if extra.keys() == expected().keys():
                display(list(extra.values()), records)
        rows.extend(extra.values())
    events = collections.Counter(ev['event'] for r in rows for ev in r['activity'] or [])
    print(f"\nRouting: {events['queued']} queued, {events['received']} received, "
          f"{events['queued'] - events['received']} without receipt")
    t = totals(rows)
    if t['limits']:
        print(f"Stopped at the call limit: {t['limits']}. Counts as incomplete even if the patch passed.")
    if t['timeouts']:
        empty = sum(not r['calls'] for r in rows)
        print(f"Interrupted: {t['timeouts']} ({empty} before any usage receipt). Includes time to deadline "
              "and recorded calls only; missing usage is unknown.")
    print(f"Combined physical usage: {len(rows)} runs · {cost(t)} · {t['input_tokens']:,} input, {t['cached_tokens']:,} cached")


if __name__ == '__main__':
    run()
