"""Export only the measured data from a local memory study, not its sessions."""

import argparse
from copy import deepcopy
from datetime import datetime
import json
from pathlib import Path
import re

import report


TOP = '''id task source executor memory status timeout model effort speed offered request_hash
reply_ms settled_ms elapsed_ms checks usage calls tools activity snapshot workers visible hidden
feedback_ms feedback_status answer_usage points passed intact fields practice_hash fixture evidence
report_hash pair_hash note_hash helper_changed roster_error trace_hash at_reply evidence_files code'''.split()
SCHEMA = {
    'calls': 'agent attempts auth cached_tokens duration_ms first_preview_ms first_text_ms input_tokens model output_tokens reasoning_effort service_tier',
    'tools': 'agent name memory_ref',
    'activity': 'agent_id context delay_us duration_us event from kind message_id parent run_id status to via ms',
    'snapshot': 'before after files_in files_out bytes_in bytes_out existing_atime unchanged_atime',
    'usage': 'input_tokens cached_tokens output_tokens model_calls tool_calls',
    'answer_usage': 'input_tokens cached_tokens output_tokens model_calls',
    'visible': 'passed duration_ms failures', 'hidden': 'passed duration_ms failures',
    'fields': ' '.join(report.FIELDS),
}

SCHEMA['at_reply'] = SCHEMA['evidence_files'] = SCHEMA['snapshot']


def timestamp(text):
    # Python 3.9 expects fractions to have three or six decimal places.
    clock, _, fraction = text.rstrip('Z').partition('.')
    return datetime.fromisoformat(clock + '.' + (fraction + '000000')[:6])


def check_public(row):
    report.require(row.keys() <= set(TOP), 'unexpected top-level field')
    for key, columns in SCHEMA.items():
        if key not in row:
            continue
        values = row[key] or []
        for entry in [values] if isinstance(values, dict) else values:
            report.require(isinstance(entry, dict) and entry.keys() <= set(columns.split()), 'unexpected ' + key + ' field')
    if 'code' in row:
        grade = row['code']
        report.require(grade.keys() == {'built', 'cases'}, 'unexpected code fields')
        for case in grade['cases']:
            report.require(case.keys() == {'name', 'passed', 'points', 'fields'} and
                           case['fields'].keys() == report.FIELDS, 'unexpected case fields')
    for e in row['activity'] or []:
        for field in ('message_id', 'run_id'):
            if field in e:
                report.require(re.fullmatch('[mr][1-9][0-9]*', e[field]), 'unmapped event identifier')
    for value in strings(row):
        report.require(re.fullmatch(r'[\w.:-]+', value, re.ASCII) or value in ('', 'build or test execution', 'documentation')
                       or re.fullmatch(r'(?:missing pass: )?Test[A-Za-z0-9_]+(?:/[A-Za-z0-9_-]+)*', value),
                       'unexpected text in measurement')


def strings(x):
    if isinstance(x, str):
        yield x
    elif isinstance(x, (list, dict)):
        for v in x.values() if isinstance(x, dict) else x:
            yield from strings(v)


def public(raw):
    row = deepcopy(raw)
    start = timestamp(row.pop('started_utc'))
    ids = {'message_id': {}, 'run_id': {}}
    for e in row['activity'] or []:
        e['ms'] = round((timestamp(e.pop('timestamp')) - start).total_seconds() * 1000)
        for field, mapping in ids.items():
            if field in e:
                e[field] = mapping.setdefault(e[field], f'{field[0]}{len(mapping)+1}')
    check_public(row)
    return row


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path)
    parser.add_argument('dest', type=Path)
    args = parser.parse_args()
    clean = [public(row) for row in report.read(args.source)]
    with args.dest.open('x') as out:
        for row in clean:
            print(json.dumps(row, separators=(',', ':'), sort_keys=True), file=out)
