"""Reconcile the episode-only study separately from the seven original experiments."""

import argparse
import hashlib
import json
from pathlib import Path
import re

import export
from report import EMPTY, FIELDS, HERE, accounting, read, require, routing, totals


CUES = ('offer', 'judgment')
WORK = ('practiceA', 'practiceB')
EVAL = ('recall1', 'recall2', 'code')
COVERAGE = {'active', 'peak', 'worker_ms', 'job_ms', 'both_ms'}
CASES = ['standing', 'null', 'unified', 'sim4']


def key(task, mode):
    return f'{task}-solo-{mode}'


def plan(available):
    runs = {key(t, m): '' for t in WORK for m in ('none', *CUES)}
    modes = {'none': ''}
    for cue in CUES:
        for direct, dream in [('raw', 'history'), ('files', 'notes')]:
            if direct == 'files' and not available[cue]:
                modes['empty'] = ''
                continue
            mode = cue + '-' + direct
            parent = key('consolidate', mode)
            runs[parent] = modes[mode] = 'pair-' + cue
            modes[cue + '-' + dream] = parent
    for task in EVAL:
        runs.update({key(task, mode): src for mode, src in modes.items()})
    return runs


def snapshot(s):
    for side, slot in [('in', 'before'), ('out', 'after')]:
        n, size = s['files_' + side], s['bytes_' + side]
        require(n >= 0 and size >= 0 and (n or not size), 'invalid file count or size')
        require(re.fullmatch('[a-f0-9]{64}', s[slot]) and (n == 0) == (s[slot] == EMPTY), 'invalid snapshot')
    require(0 <= s['unchanged_atime'] <= s['existing_atime'] <= s['files_in'], 'invalid access')
    return s['before'], s['files_in'], s['bytes_in']


def result(s):
    return s['after'], s['files_out'], s['bytes_out']


def grade(row, fields):
    verdict = row['fields']
    require(set(verdict) == fields and set(verdict.values()) <= {'correct', 'unknown', 'wrong', 'missing'}, 'invalid fields')
    require(sum(v == 'correct' for v in verdict.values()) == row['points'], 'incorrect field total')
    require(not row['passed'] or row['points'] == len(fields), 'inexact pass')


def check_code(row):
    g = row['code']
    require([c['name'] for c in g['cases']] == CASES, 'hidden inputs')
    for c in g['cases']:
        grade(c, FIELDS)
        require(g['built'] or (not c['passed'] and set(c['fields'].values()) == {'missing'}), 'result without build')
    require(row['passed'] == (row['status'] == 'done' and g['built'] and all(c['passed'] for c in g['cases'])), 'coding grade')


def check_session(row):
    if 'started_utc' in row:
        export.public(row)
    else:
        export.check_public(row)
    task, mode = row['task'], row['memory']
    require(row['id'] == key(task, mode) and row['executor'] == 'solo', 'invalid trial')
    require((row['status'] == 'done' and not row['timeout']) or
            (task in EVAL and row['timeout'] and row['status'] == 'interrupted' and not row['passed']), 'incomplete session')
    tools = row['tools'] or []
    accounting(row, tools)
    routing(row, tools, 'solo')
    return snapshot(row['snapshot'])


def validate(rows, partial=False):
    records, evidence, prompts, fixtures = {}, {}, {}, {}
    available = {cue: any(r['memory'] == cue and r['task'] in WORK and r['snapshot']['bytes_out'] for r in rows)
                 for cue in CUES}
    expected = plan(available)
    empty = EMPTY, 0, 0
    phases = (*WORK, 'consolidate', *EVAL)
    phase = 0
    for row in rows:
        task, mode, name, src = (row[k] for k in ('task', 'memory', 'id', 'source'))
        require(name not in records, 'duplicate trial')
        require(name in expected and src == expected[name], 'unexpected source or blocked path')
        require(phases.index(task) >= phase, 'out of order')
        phase = phases.index(task)
        s = row['snapshot']
        incoming = check_session(row)
        prompt_class = task if task not in EVAL[:2] else 'recall'
        require(prompts.setdefault(prompt_class, row['request_hash']) == row['request_hash'], 'unmatched request')
        if task != 'consolidate':
            require(fixtures.setdefault(task, row['trace_hash']) == row['trace_hash'], 'unmatched trace')
        if task in WORK:
            require(snapshot(row['at_reply']) == incoming == empty, 'preloaded private episode')
            if mode == 'none':
                require(result(row['at_reply']) == result(s) == empty, 'unexpected episode')
        if src.startswith('pair-'):
            cue = src[5:]
            pair = [records[key(t, cue)] for t in WORK]
            hashes = [r['report_hash'] for r in pair]
            pair_hash = hashlib.sha256(json.dumps(hashes, separators=(',', ':')).encode()).hexdigest()
            require(pair_hash == row['pair_hash'], 'wrong pair')
            if task == 'consolidate':
                require(incoming == empty and 'passed' not in row, 'preloaded or graded dream')
                supplied = snapshot(row['evidence_files'])
                evidence[mode] = supplied
                if mode.endswith('-files'):
                    require(supplied[1:] == tuple(sum(r['snapshot'][k] for r in pair) for k in ('files_out', 'bytes_out')),
                            'unexpected episode contents')
                else:
                    require(supplied[1] == 1 and supplied[2] > 0, 'missing records')
            else:
                require(incoming == evidence[mode], 'different evidence for direct control')
        elif src:
            require(incoming == result(records[src]['snapshot']), 'different shared memory')
        elif task in EVAL:
            require(incoming == empty and (mode != 'none' or result(s) == empty), 'baseline leak')
        if task == 'code':
            require(fixtures.setdefault('suite', row['fixture']) == row['fixture'], 'unmatched coding suite')
            check_code(row)
        elif task != 'consolidate':
            grade(row, {'practiceA': COVERAGE, 'practiceB': FIELDS - COVERAGE}.get(task, FIELDS))
            require(row['intact'] or not row['passed'], 'trace modified')
        records[name] = row
    require(partial or records.keys() == expected.keys(), 'incomplete study')
    require(len(set(fixtures.values())) == len(fixtures), 'reused trace')
    return records


def check_update(rows, pilot):
    original = key('consolidate', 'judgment-files')
    prior = result(pilot[original]['snapshot'])
    work = key('practiceC', 'judgment')
    dream = key('consolidate', 'revision')
    expected = [(work, original), (dream, work), (key('recall3', 'before'), original), (key('recall3', 'after'), dream)]
    require(rows and [(r['id'], r['source']) for r in rows] == expected[:len(rows)], 'unexpected update plan')
    inputs = [check_session(r) for r in rows]
    capture = rows[0]
    changes = {'ack_ms', 'job_ms', 'both_ms'}
    grade(capture, changes)
    require(capture['intact'] and inputs[0] == snapshot(capture['at_reply']) == (EMPTY, 0, 0), 'preloaded correction')
    require(snapshot(capture['evidence_files']) == prior, 'wrong previous store')
    episode = result(capture['snapshot'])
    if not episode[2]:
        require(len(rows) == 1, 'dream without a correction')
        return
    require(len(rows) == 4, 'incomplete update')
    _, reflection, before, after = rows
    require(inputs[1] == prior and snapshot(reflection['evidence_files']) == episode and 'passed' not in reflection,
            'wrong evidence for revision')
    require(inputs[2] == prior and inputs[3] == result(reflection['snapshot']), 'wrong store for reader')
    require(before['request_hash'] == after['request_hash'] and capture['trace_hash'] != before['trace_hash'] == after['trace_hash'],
            'unmatched update comparison')
    for r in (before, after):
        require(r['intact'], 'changed trace')
        grade(r, changes | {'messages', 'worker_input'})


def cost(rows):
    s = totals(rows)
    return (f"{s['ms']/1000:.3f}s · {s['model_calls']} calls · {s['input_tokens']:,} input · "
            f"{s['cached_tokens']:,} cached · {s['uncached']:,} uncached · {s['output_tokens']:,} output")


def show(records):
    print(f'{len(records)} physical sessions: {cost(records.values())}')
    for cue in ('none', *CUES):
        pair = [records[key(t, cue)] for t in WORK]
        capture = tuple(sum(r[k]['bytes_out'] > 0 for r in pair) for k in ('at_reply', 'snapshot'))
        print(f'{cue} · saved before/after feedback: {capture} · {cost(pair)}')
    print('\nDreams (one-time)')
    for r in records.values():
        if r['task'] == 'consolidate':
            e = r['evidence_files']
            print(f"{r['memory']} · {e['existing_atime']}/{e['files_in']} accessed · {e['bytes_in']:,} → "
                  f"{r['snapshot']['bytes_out']:,} bytes · {cost([r])}")
    print('\nEvaluations (three sessions per row; the four hidden cases grade one program)')
    for mode in sorted(r['memory'] for r in records.values() if r['task'] == 'code'):
        tests = [records[key(t, mode)] for t in EVAL]
        recall, code = tests[:2], tests[-1]
        cases = code['code']['cases']
        cue, _, kind = mode.partition('-')
        dreams = [records[code['source']]] if kind in ('notes', 'history') else []
        work = [records[key(t, cue)] for t in WORK] if cue in CUES else []
        print(f"{mode} · exact recall {sum(r['passed'] for r in recall)}/2 ({sum(r['points'] for r in recall)}/18 fields) · "
              f"code {sum(c['passed'] for c in cases)}/4 cases ({sum(c['points'] for c in cases)}/36 fields) · "
              f"files accessed {totals(tests)['access']}/3 · {cost(tests)}")
        if dreams:
            print('  with dream: ' + cost(dreams + tests))
        if work:
            print('  with all preparation: ' + cost(work + dreams + tests))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('file', nargs='?', type=Path, default=HERE / 'episodic.jsonl')
    parser.add_argument('--partial', action='store_true')
    parser.add_argument('--update', type=Path, help='check the separate revision against its original shared store')
    args = parser.parse_args()
    if args.partial and args.update:
        parser.error('the revision check requires the complete pilot')
    records = validate(read(args.file), args.partial)
    if args.partial:
        print(f'Checked {len(records)} completed records')
    else:
        show(records)
        if args.update:
            revision = read(args.update)
            check_update(revision, records)
            print('\nSeparate update: ' + cost(revision))
            for row in revision:
                print(row['id'], row.get('fields', 'reflection'), cost([row]))
            print(f'{len(records) + len(revision)} physical sessions: ' + cost([*records.values(), *revision]))
