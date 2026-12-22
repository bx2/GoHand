import unittest

import actor_report as report


class ActorReportTests(unittest.TestCase):
    def setUp(self):
        self.rows = report.load(report.HERE / 'actors.jsonl')

    def test_matched(self):
        comparison = report.matched(self.rows[::-1])
        self.assertEqual(len(comparison), 8)
        self.assertEqual(comparison['ttfp', 'actor']['ack'], 1395)
        self.assertEqual(comparison['ttfp', 'standing']['workers'], 0)
        self.assertEqual(comparison['settings', 'standing']['standby'], 1)
        self.assertEqual(comparison['settings', 'standing']['workers'], 3)
        self.assertFalse(comparison['settings', 'single']['early'])
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            report.matched(self.rows[:-1])
        with self.assertRaisesRegex(ValueError, 'duplicate'):
            report.matched(self.rows + self.rows[:1])
        self.rows[-1]['history'] += 1
        with self.assertRaisesRegex(ValueError, 'unmatched'):
            report.matched(self.rows)

    def test_ack_and_grade_independent(self):
        row = self.rows[0]
        row['marks'].pop('ack')
        self.assertIsNone(report.coding(row)['ack'])
        self.assertTrue(report.coding(row)['passed'])
        row['receipt_ok'] = False
        self.assertFalse(report.coding(row)['passed'])
        row['marks']['ack'] = row['marks']['baseline']
        with self.assertRaisesRegex(ValueError, 'invalid acknowledgment'):
            report.coding(row)

    def test_activity(self):
        row = self.rows[0]
        row['events'] = [e for e in row['events'] if e['kind'] != 'job_end']
        with self.assertRaisesRegex(ValueError, 'job completion'):
            report.coding(row)
        row = self.rows[1]
        row['calls'][0]['agent_id'] = 'ghost'
        with self.assertRaisesRegex(ValueError, 'activation'):
            report.coding(row)
        row['calls'][0]['cached_tokens'] += 1
        with self.assertRaisesRegex(ValueError, 'total mismatch'):
            report.coding(row)

    def test_follow_up_is_separate(self):
        pair = report.load(report.HERE / 'pair.jsonl')
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            report.matched(self.rows + pair)
        data = report.matched(pair, ('settings',), ('standing', 'lines'))
        self.assertEqual(data['settings', 'lines']['asks'], 0)
        self.assertEqual(data['settings', 'standing']['messages'], 13)

    def test_local_session(self):
        send = {'type': 'agent_activity', 'timestamp': 'T1', 'event': 'queued', 'kind': 'ask_agent',
                'from': 'caller', 'to': 'worker', 'message_id': 'a', 'target_id': 'root'}
        received = dict(send, event='received', delay_us=1540, via='first', timestamp='T2')
        events = [send, received, dict(send, message_id='b'),
                  {'type': 'user', 'text': 'not repeated'},
                  {'type': 'model_call', 'agent_id': 'worker', 'input_tokens': 1024,
                   'cached_tokens': None, 'duration_ms': 9, 'output_tokens': 18}]
        text = '\n'.join(report.activity(events))
        for part in ('snapshot of root', 'received a via first after 1.540 ms',
                     'No receipt recorded for b', 'unknown cached', 'worker: 1 model calls'):
            self.assertIn(part, text)
        self.assertNotIn('not repeated', text)
        with self.assertRaisesRegex(ValueError, 'duplicate receipt'):
            list(report.activity(events + [received]))

    def test_delivery_vs_correctness(self):
        trials = report.load(report.HERE / 'peers.jsonl')
        late = next(r for r in trials if r['mode'] == 'steer' and r['answered'])
        self.assertEqual(report.peer_result(late), 'late')
        direct = next(r for r in trials if r['mode'] == 'direct')
        self.assertEqual(report.peer_result(direct), 'in time')
        self.assertEqual(report.peer_result(dict(direct, leaked=True)), 'public failed')
        self.assertEqual(report.peer_result(dict(direct, record_ok=False)), 'public failed')
        self.assertEqual(report.peer_result(dict(direct, answered=False)), 'no exact reply')
        self.assertEqual(report.peer_result(dict(direct, private_end_ms=direct['public_last_ms'])), 'late')
        with self.assertRaisesRegex(ValueError, 'delivery path'):
            report.peer_result(dict(direct, sent=1))


if __name__ == '__main__':
    unittest.main()
