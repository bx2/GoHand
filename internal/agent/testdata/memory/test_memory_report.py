import csv
import json
from copy import deepcopy
import unittest

import export
import handoffs
import report


class MemoryReportTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.rows = report.read(report.HERE / 'study.jsonl')
        cls.records = report.validate(cls.rows)

    def test_schedule(self):
        self.assertEqual(len(self.rows), 88)
        self.assertEqual(len(report.recall_plan()), 42)
        self.assertEqual(len(report.discovery_plan()), 27)
        self.assertEqual(len(report.project_plan()), 9)
        self.assertEqual(len(report.lesson_plan()), 12)
        self.assertEqual(len(report.repair_plan()), 18)
        self.assertEqual(len(report.repeat_plan()), 27)
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            report.validate(self.rows[:-1])
        with self.assertRaisesRegex(ValueError, 'duplicate'):
            report.validate(self.rows + self.rows[-1:])

    def changed(self, key):
        r = deepcopy(self.records[key])
        return r, [r if row['id'] == key else row for row in self.rows]

    def test_memory_sources(self):
        r, rows = self.changed('transfer-solo-dream')
        r['snapshot']['before'] = report.EMPTY
        with self.assertRaisesRegex(ValueError, 'memory mismatch'):
            report.validate(rows)
        r, rows = self.changed('drift-solo-dream')
        r['source'] = 'transfer-solo-dream'
        with self.assertRaisesRegex(ValueError, 'wrong experience'):
            report.validate(rows)
        r, rows = self.changed('practice2-auto-empty')
        r['snapshot']['files_in'] = 1
        with self.assertRaisesRegex(ValueError, 'memory mismatch'):
            report.validate(rows)

    def test_only_one_charge_per_physical_run(self):
        prep = list(report.preparation(self.records, 'solo', 'both'))
        self.assertEqual([r['id'] for r in prep], ['dream-solo-both', 'practice2-solo-notes', 'practice1-solo-empty'])
        self.assertEqual(len(list(report.preparation(self.records, 'auto', 'raw'))), 2)
        self.assertEqual(report.totals(self.rows)['model_calls'], sum(len(r['calls']) for r in self.rows))
        r, rows = self.changed('practice1-requested-none')
        r['usage']['input_tokens'] += sum(c['input_tokens'] for c in r['calls'] if c['agent'] != 'root')
        with self.assertRaisesRegex(ValueError, 'unreconciled'):
            report.validate(rows)
        r, rows = self.changed('practice1-solo-none')
        r['answer_usage']['output_tokens'] += 1
        with self.assertRaisesRegex(ValueError, 'feedback split'):
            report.validate(rows)

    def test_recall_outcomes(self):
        rows = report.read(report.HERE / 'recall.jsonl')
        for r in rows:
            export.check_public(r)
        checked = report.validate(rows, practice=self.records)
        self.assertEqual(len(checked), 42)
        t = report.totals(rows)
        self.assertEqual((t['timeouts'], t['wins'], t['runs'], t['model_calls']), (2, 23, 42, 273))
        self.assertEqual(t['ms'] - report.totals(r for r in rows if not r['timeout'])['ms'], 480035)
        timed = checked['recall2-requested-inline']
        timed['points'] = 1
        with self.assertRaisesRegex(ValueError, 'interrupted'):
            report.validate(rows, practice=self.records)
        timed['points'] = 0
        timed['timeout'] = False
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            report.validate(rows, practice=self.records)

    def test_recall_inputs(self):
        rows = report.read(report.HERE / 'recall.jsonl')
        records = report.validate(rows, practice=self.records)
        r = records['recall2-solo-inline']
        before = r['practice_hash']
        r['practice_hash'] = 'another'
        with self.assertRaisesRegex(ValueError, 'different practice transcripts'):
            report.validate(rows, practice=self.records)
        r['practice_hash'] = before
        r['fields']['active'] = 'unknown'
        with self.assertRaisesRegex(ValueError, 'wrong field count'):
            report.validate(rows, practice=self.records)
        r['fields']['active'] = 'correct'
        records['recall2-auto-raw']['snapshot']['before'] = report.EMPTY
        with self.assertRaisesRegex(ValueError, 'memory mismatch'):
            report.validate(rows, practice=self.records)

    def test_discovery_contrast(self):
        rows = report.read(report.HERE / 'discovery.jsonl')
        for r in rows:
            export.check_public(r)
        checked = report.validate(rows, practice=self.records, study='discovery')
        self.assertEqual(report.totals(rows)['wins'], 27)
        path = checked['show-drift-solo-path']
        indexed = checked['show-drift-solo-index']
        indexed['request_hash'] = path['request_hash']
        with self.assertRaisesRegex(ValueError, 'missing discovery contrast'):
            report.validate(rows, practice=self.records, study='discovery')
        path['request_hash'] = 'another'
        with self.assertRaisesRegex(ValueError, 'path-only'):
            report.validate(rows, practice=self.records, study='discovery')

    def test_project_history_and_completion(self):
        rows = report.read(report.HERE / 'project.jsonl')
        for row in rows:
            export.check_public(row)
        records = report.project(rows)
        targets = [r for r in rows if r['task'] == 'settings']
        self.assertEqual(len(targets), 6)
        self.assertTrue(all(r['visible']['passed'] and r['hidden']['passed'] for r in targets))
        self.assertEqual(report.totals(targets)['wins'], 5)
        self.assertEqual(report.totals(targets)['limits'], 1)
        limit = records['settings-auto-none']
        self.assertEqual((len(limit['calls']), limit['checks'], limit['passed']), (90, 91, False))
        for key, value, reason in [('passed', True, 'coding grade'), ('checks', 90, 'status'),
                                    ('checks', 92, 'status'), ('status', 'done', 'coding grade')]:
            with self.assertRaisesRegex(ValueError, reason):
                report.project([dict(r, **{key: value}) if r is limit else r for r in rows])
        team = records['settings-auto-reports']
        for key, value, reason in [('evidence', records['settings-auto-dream']['evidence'], 'project evidence'),
                                    ('request_hash', limit['request_hash'], 'unmatched coding request'),
                                    ('fixture', report.FIXES['defaults'], 'wrong code version')]:
            with self.assertRaisesRegex(ValueError, reason):
                report.project([dict(r, **{key: value}) if r is team else r for r in rows])

    def test_repair_versions(self):
        rows = report.read(report.HERE / 'repair.jsonl')
        for row in rows:
            export.check_public(row)
        checked = report.validate(rows, practice=self.records, study='repair')
        self.assertEqual(len(checked), 18)
        self.assertFalse(any(r['roster_error'] for r in rows))
        self.assertEqual([r['task'] for r in rows if r['helper_changed']], ['practice1', 'practice1'])
        held = [r for r in rows if r['task'] in report.REPAIR]
        self.assertEqual((len(held), report.totals(held)['wins'], report.totals(held)['changed']), (12, 12, 0))
        wrong = checked['recall-nulljob-solo-auto-original']
        wrong['helper_changed'] = True
        with self.assertRaisesRegex(ValueError, 'unchanged helper'):
            report.validate(rows, practice=self.records, study='repair')
        wrong['helper_changed'] = False
        wrong['snapshot'] = checked['recall-nulljob-solo-auto-working']['snapshot']
        with self.assertRaisesRegex(ValueError, 'memory mismatch'):
            report.validate(rows, practice=self.records, study='repair')

    def test_follow_up_is_directional(self):
        activity = [
            {'event': 'queued', 'kind': 'spawn_agent', 'message_id': 'm1', 'to': 'w1', 'from': 'root'},
            {'event': 'queued', 'kind': 'send_message', 'message_id': 'm2', 'to': 'root', 'from': 'w1'},
            {'event': 'received', 'message_id': 'm2'},
        ]
        row = {'activity': activity}
        self.assertEqual(report.clarifications(row), (0, 0))
        activity.append({'event': 'queued', 'kind': 'send_message', 'message_id': 'm3', 'to': 'w1', 'from': 'root'})
        self.assertEqual(report.clarifications(row), (1, 0))
        activity.append({'event': 'received', 'message_id': 'm3'})
        self.assertEqual(report.clarifications(row), (1, 1))

    def test_coordination_contrast(self):
        rows = report.read(report.HERE / 'lesson.jsonl')
        for row in rows:
            export.check_public(row)
        checked = report.validate(rows, practice=self.records, study='lesson')
        with (report.HERE / 'lesson-handoffs.csv').open() as f:
            claims = handoffs.score(rows, csv.DictReader(f))
        self.assertEqual(len(claims), 12)
        self.assertTrue(all(set(c.values()) == {'right'} for c in claims.values()))
        original = report.read(report.HERE / 'recall.jsonl')
        reference = next(r for r in original if r['id'] == 'recall1-requested-dream')
        self.assertEqual({r['request_hash'] for r in rows}, {reference['request_hash']})
        for version in report.LESSONS:
            block = [r for r in rows if r['memory'].endswith('-' + version)]
            target = 3 if version == 'full' else 0
            self.assertEqual([sum(counts) for counts in zip(*(report.clarifications(r) for r in block))],
                             [target, target])
            self.assertEqual(report.totals(block)['wins'], 4)
        checked['recall1-requested-timing-incident']['snapshot'] = checked['recall1-requested-timing-full']['snapshot']
        with self.assertRaisesRegex(ValueError, 'memory mismatch'):
            report.validate(rows, practice=self.records, study='lesson')

    def test_scored_handoffs(self):
        rows = [r for source in ('study', 'recall', 'discovery') for r in report.read(report.HERE / (source + '.jsonl'))]
        with (report.HERE / 'handoffs.csv').open() as f:
            entries = list(csv.DictReader(f))
        scores = handoffs.score(rows, entries)
        conflicts = [r for r in rows if 'conflict' in scores.get(r['id'], {}).values()]
        self.assertEqual((len(entries), len(conflicts), sum(r['passed'] for r in conflicts)), (28, 9, 8))
        self.assertEqual(scores['show-transfer-requested-path']['ack_ms'], 'unresolved')
        self.assertEqual(scores['show-drift-requested-index'],
                         dict(ack_ms='conflict', messages='conflict', worker_input='right'))
        for broken in (entries[:-1], entries + entries[-1:]):
            with self.assertRaisesRegex(ValueError, 'handoff'):
                handoffs.score(rows, broken)
        timed = next(v for v in entries if v['id'] == 'recall2-requested-inline')
        timed['ack_ms'] = '4940'
        with self.assertRaisesRegex(ValueError, 'unexpected worker value'):
            handoffs.score(rows, entries)

    def test_repeat_matches_and_limits(self):
        rows = report.read(report.HERE / 'repeat.jsonl')
        for row in rows:
            export.check_public(row)
        checked = report.validate(rows, practice=self.records, study='repeat')
        recall = report.read(report.HERE / 'recall.jsonl')
        report.check_repeat(rows, recall)
        self.assertEqual(len(checked), 27)
        self.assertEqual(report.totals(rows)['wins'], 26)
        missing = checked['recall-sim7-solo-inline']
        self.assertTrue(missing['timeout'])
        self.assertFalse(missing['calls'])
        with self.assertRaisesRegex(ValueError, 'first-request timeout'):
            report.accounting(dict(missing, timeout=False), [])
        with self.assertRaisesRegex(ValueError, 'unreconciled'):
            report.accounting(dict(missing, usage=dict(missing['usage'], input_tokens=1)), [])
        with self.assertRaisesRegex(ValueError, 'repeat order'):
            report.check_repeat(rows[::-1], recall)
        with self.assertRaisesRegex(ValueError, 'unmatched synthetic trace'):
            report.check_repeat([rows[0], dict(rows[1], trace_hash=rows[3]['trace_hash'])], recall)
        with self.assertRaisesRegex(ValueError, 'changed repeat evidence'):
            report.check_repeat([dict(rows[0], practice_hash='other')], recall)
        groups = {m: [r for r in rows if r['memory'] == m] for m in report.HISTORIES}
        setup = report.totals([self.records['dream-solo-dream']])
        for metric, expected in [('ms', '9 / 9'), ('uncached', '8 / 8'), ('output_tokens', '7 / 7')]:
            self.assertEqual(report.crossing(groups['raw'], groups['dream'], setup, metric), expected)
            self.assertEqual(report.crossing(groups['inline'], groups['dream'], setup, metric), 'incomplete')

    def test_all_physical_attempts(self):
        blocks = ('study', 'recall', 'discovery', 'project', 'lesson', 'repair', 'repeat')
        rows = [r for block in blocks for r in report.read(report.HERE / (block + '.jsonl'))]
        total = report.totals(rows)
        self.assertEqual(len({r['id'] for r in rows}), total['runs'])
        self.assertEqual((total['runs'], total['timeouts'], total['limits']), (223, 3, 1))
        self.assertEqual((total['workers'], total['model_calls'], total['ms']), (62, 1728, 7954338))
        calls = [c for row in rows for c in row['calls'] or []]
        self.assertEqual(sum(c['agent'] != 'root' for c in calls), 380)
        for field in report.TOKENS:
            self.assertEqual(sum(c[field] for c in calls), total[field])
        self.assertEqual((total['input_tokens'], total['uncached'], total['output_tokens']), (12391717, 2233813, 274189))

    def test_actual_payback_is_not_a_projection(self):
        def batch(times):
            return [dict(self.records['transfer-solo-dream'], task=i, elapsed_ms=t) for i, t in enumerate(times)]
        reference = batch([3, 5, 1, 3, 8])
        candidate = batch([2, 1, 5, 2, 2])
        self.assertEqual(report.crossing(reference, candidate, {'ms': 5}, 'ms'), '2 / 5')
        self.assertEqual(report.crossing(reference[:3], candidate[:3], {'ms': 5}, 'ms'), '2 / —')
        self.assertEqual(report.crossing(reference, candidate, {'ms': 10}, 'ms'), '— / —')
        candidate[2]['passed'] = False
        self.assertEqual(report.crossing(reference, candidate, {'ms': 5}, 'ms'), 'incomplete')
        with self.assertRaisesRegex(ValueError, 'unmatched repeat tasks'):
            report.crossing(reference, candidate[::-1], {'ms': 5}, 'ms')

    def test_payback_is_per_correct_matched_task(self):
        rows = [deepcopy(self.records[f'{t}-solo-{m}']) for t in ('transfer', 'drift') for m in ('dream', 'none')]
        rows[0]['passed'] = False
        rows[2]['elapsed_ms'], rows[3]['elapsed_ms'] = 300, 400
        baseline, dream = report.equal_success(rows, 'none', 'dream')
        self.assertEqual((baseline['runs'], dream['runs']), (1, 1))
        self.assertEqual(report.payback({'ms': 201}, baseline, dream, 'ms'), '3')
        self.assertEqual(report.payback({'ms': 200}, baseline, dream, 'ms'), '2')
        self.assertEqual(report.payback({'ms': 200}, dream, baseline, 'ms'), '—')
        rows[0]['passed'] = True
        rows[0]['elapsed_ms'], rows[1]['elapsed_ms'] = 300, 200
        baseline, dream = report.equal_success(rows, 'none', 'dream')
        self.assertEqual(report.payback({'ms': 100}, baseline, dream, 'ms'), '—')

    def test_routing(self):
        r, rows = self.changed('practice1-requested-none')
        receipt = next(e for e in r['activity'] if e['event'] == 'received')
        r['activity'].append(receipt)
        with self.assertRaisesRegex(ValueError, 'receipt'):
            report.validate(rows)
        r, rows = self.changed('practice1-requested-none')
        r['activity'] = [e for e in r['activity'] if e['event'] != 'worker_finished']
        with self.assertRaisesRegex(ValueError, 'worker mismatch'):
            report.validate(rows)
        r, rows = self.changed('practice1-solo-none')
        r['offered'].append('parallel')
        with self.assertRaisesRegex(ValueError, 'wrong tools'):
            report.validate(rows)

    def test_worker_report_needs_a_matched_run(self):
        r, rows = self.changed('practice1-requested-none')
        final = next(e for e in r['activity'] if e.get('kind') == 'report')
        final['from'], final['to'] = final['to'], final['from']
        with self.assertRaisesRegex(ValueError, 'wrong completion route'):
            report.validate(rows)
        r, rows = self.changed('practice1-requested-none')
        final = next(e for e in r['activity'] if e.get('kind') == 'report')
        r['activity'] = [e for e in r['activity'] if e.get('message_id') != final['message_id']]
        with self.assertRaisesRegex(ValueError, 'worker mismatch'):
            report.validate(rows)

    def test_coding_and_audit_scores(self):
        r, rows = self.changed('ttfp-solo-none')
        r['hidden'] = dict(passed=False, failures=['TestResponseLabel'], duration_ms=10)
        r['passed'] = True
        with self.assertRaisesRegex(ValueError, 'coding grade'):
            report.validate(rows)
        r, rows = self.changed('transfer-auto-empty')
        r['points'] = 8
        with self.assertRaisesRegex(ValueError, 'audit grade'):
            report.validate(rows)

    def test_public_measurements(self):
        for r in self.rows:
            export.check_public(r)
        raw = deepcopy(self.records['practice1-requested-none'])
        raw['started_utc'] = '2026-01-02T03:04:05.001000001Z'
        for ev in raw['activity']:
            ev['timestamp'] = '2026-01-02T03:04:05.201Z'
            ev.pop('ms')
            if 'message_id' in ev:
                ev['message_id'] = 'private-' + ev['message_id']
        published = export.public(raw)
        report.routing(published, published['tools'], 'requested')
        self.assertEqual(published['activity'][0]['ms'], 200)
        self.assertNotIn('private-', json.dumps(published))
        raw['tools'][0]['args'] = {'command': 'not for publication'}
        with self.assertRaisesRegex(ValueError, 'unexpected tools'):
            export.public(raw)
