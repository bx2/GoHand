from copy import deepcopy
import unittest

import episodic as study
import report


class EpisodicTests(unittest.TestCase):
    def setUp(self):
        self.rows = report.read(report.HERE / 'episodic.jsonl')
        self.pilot = study.validate(self.rows)
        self.update = report.read(report.HERE / 'update.jsonl')

    def test_accounting(self):
        study.check_update(self.update, self.pilot)
        usage = report.totals(self.rows + self.update)
        self.assertEqual((usage['runs'], usage['ms'], usage['model_calls']), (37, 903371, 185))
        self.assertEqual((usage['input_tokens'], usage['cached_tokens'], usage['output_tokens']), (430374, 240230, 25535))
        self.assertNotIn('consolidate-solo-offer-files', self.pilot)
        self.assertEqual(sum(r['snapshot']['bytes_out'] > 0 for r in self.rows[:6]), 1)
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            study.validate(self.rows[:-1])
        with self.assertRaisesRegex(ValueError, 'duplicate'):
            study.validate(self.rows + self.rows[-1:])

    def test_no_transcript_in_notes_dream(self):
        row = self.pilot['consolidate-solo-judgment-files']
        row['evidence_files'] = self.pilot['consolidate-solo-judgment-raw']['evidence_files']
        with self.assertRaisesRegex(ValueError, 'episode contents'):
            study.validate(self.rows)

    def test_no_substitute_history(self):
        self.pilot['recall1-solo-judgment-notes']['snapshot'] = self.pilot['recall1-solo-judgment-history']['snapshot']
        with self.assertRaisesRegex(ValueError, 'shared memory'):
            study.validate(self.rows)

    def test_program_grades_and_privacy(self):
        case = self.pilot['code-solo-judgment-notes']['code']['cases'][-1]
        case['passed'] = True
        with self.assertRaisesRegex(ValueError, 'inexact pass'):
            study.validate(self.rows)
        case['passed'] = False
        case['output'] = 'private'
        with self.assertRaisesRegex(ValueError, 'unexpected case'):
            study.validate(self.rows)

    def test_update_provenance(self):
        for index, field, reason in [(0, 'evidence_files', 'previous store'), (1, 'evidence_files', 'revision'),
                                     (1, 'snapshot', 'revision'), (2, 'snapshot', 'reader'), (3, 'snapshot', 'reader')]:
            with self.subTest(index=index, field=field):
                rows = deepcopy(self.update)
                rows[index][field]['before'] = 'a' * 64
                with self.assertRaisesRegex(ValueError, reason):
                    study.check_update(rows, self.pilot)
        self.update[-1]['request_hash'] = 'a' * 64
        with self.assertRaisesRegex(ValueError, 'unmatched'):
            study.check_update(self.update, self.pilot)
