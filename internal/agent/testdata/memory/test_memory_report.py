import json
from copy import deepcopy
import unittest

import export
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
